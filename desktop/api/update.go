package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

const (
	defaultUpdateOfflineGrace     = 20 * time.Second
	defaultUpdateSuperviseTick    = 1 * time.Second
	defaultUpdateRestartDelay     = 120 * time.Millisecond
	defaultSSESnapshotTimeout     = 1500 * time.Millisecond
	defaultOnlineFollowUpInterval = 500 * time.Millisecond
	defaultOnlineFollowUpTimeout  = 2 * time.Minute
	defaultOnlineSyncInterval     = 15 * time.Second
	updateManagerSourceDaemon     = "daemon"
	updateManagerSourceOffline    = "desktop_offline"
)

// DesktopUpdateBridge 为桌面更新协调重启与安全外链打开提供可选原生宿主能力，
// 独立于既有 HostBridge 以确保既有纯 Go 契约测试桩零改动。
type DesktopUpdateBridge interface {
	InitialDaemonConnectDone() bool
	RequestQuitForUpdate(delay time.Duration)
	OpenReleaseURL(rawURL string) error
}

// UpdateOptions 允许测试与宿主注入更新状态目录、钟、宽限期与离线调度替身。
type UpdateOptions struct {
	StateDir           string
	InstallDir         string
	GOOS               string
	CurrentVersion     string
	Client             update.ReleaseFetcher
	StageFunc          func(context.Context, update.StageRequest) (update.StageResult, error)
	StartRelayFunc     func(exe string, args []string) error
	NowFunc            func() time.Time
	OfflineGracePeriod time.Duration
	SupervisorInterval time.Duration
	QuitDelay          time.Duration
	SSESnapshotTimeout time.Duration
	FollowUpInterval   time.Duration
	FollowUpTimeout    time.Duration
	OnlineSyncInterval time.Duration
	LockTimeout        time.Duration
}

type updateViewResponse struct {
	DesktopVersion       string                  `json:"desktop_version"`
	DaemonVersion        string                  `json:"daemon_version,omitempty"`
	DaemonConnected      bool                    `json:"daemon_connected"`
	ManagerSource        string                  `json:"manager_source"`
	Topology             string                  `json:"topology"`
	TrustedKeyIDs        []string                `json:"trusted_key_ids"`
	BusyForRestart       bool                    `json:"busy_for_restart"`
	BusyReason           string                  `json:"busy_reason,omitempty"`
	Config               settings.UpdateSettings `json:"config"`
	State                update.State            `json:"state"`
	EffectiveAutoInstall bool                    `json:"effective_auto_install"`
	CanApplyRestart      bool                    `json:"can_apply_restart"`
}

type updateTriggerHTTPRequest struct {
	Force bool `json:"force,omitempty"`
}

type updateModule struct {
	server             *Server
	opts               UpdateOptions
	startedAt          time.Time
	nowFn              func() time.Time
	gracePeriod        time.Duration
	superviseTick      time.Duration
	quitDelay          time.Duration
	sseSnapshotTimeout time.Duration
	followUpInterval   time.Duration
	followUpTimeout    time.Duration
	onlineSyncInterval time.Duration
	installDir         string
	goos               string
	currentVersion     string
	mu                 sync.Mutex
	closed             bool
	offlineMgr         *update.Manager
	offlineActive      bool
	offlineStaging     bool
	onlineFollowUp     bool
	onlineFollowUpExt  bool
	followUpTargetSeq  uint64
	applyingRestart    bool
	cachedView         *updateViewResponse
	supervisorDoneCh   chan struct{}
	bgWG               sync.WaitGroup
}

func newUpdateModule(server *Server, opts *UpdateOptions) *updateModule {
	var cfg UpdateOptions
	if opts != nil {
		cfg = *opts
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	grace := cfg.OfflineGracePeriod
	if grace <= 0 {
		grace = defaultUpdateOfflineGrace
	}
	tick := cfg.SupervisorInterval
	if tick <= 0 {
		tick = defaultUpdateSuperviseTick
	}
	quitDelay := cfg.QuitDelay
	if quitDelay <= 0 {
		quitDelay = defaultUpdateRestartDelay
	}
	sseTimeout := cfg.SSESnapshotTimeout
	if sseTimeout <= 0 {
		sseTimeout = defaultSSESnapshotTimeout
	}
	followUpInterval := cfg.FollowUpInterval
	if followUpInterval <= 0 {
		followUpInterval = defaultOnlineFollowUpInterval
	}
	followUpTimeout := cfg.FollowUpTimeout
	if followUpTimeout <= 0 {
		followUpTimeout = defaultOnlineFollowUpTimeout
	}
	onlineSyncInterval := cfg.OnlineSyncInterval
	if onlineSyncInterval <= 0 {
		onlineSyncInterval = defaultOnlineSyncInterval
	}
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	curVer := cfg.CurrentVersion
	if curVer == "" {
		curVer = buildinfo.Version
	}
	m := &updateModule{
		server: server, opts: cfg, startedAt: nowFn(), nowFn: nowFn,
		gracePeriod: grace, superviseTick: tick, quitDelay: quitDelay,
		sseSnapshotTimeout: sseTimeout, followUpInterval: followUpInterval,
		followUpTimeout: followUpTimeout, onlineSyncInterval: onlineSyncInterval,
		installDir: resolveDesktopInstallDir(cfg.InstallDir), goos: goos, currentVersion: curVer,
		supervisorDoneCh: make(chan struct{}),
	}
	if server != nil && server.ctx != nil {
		go m.superviseOfflineFallback(server.ctx)
	} else {
		close(m.supervisorDoneCh)
	}
	return m
}

func (s *Server) registerUpdateRoutes() {
	s.mux.HandleFunc("GET /api/v1/update", s.handleUpdateGet)
	s.mux.HandleFunc("PUT /api/v1/update/config", s.handleUpdateConfigPut)
	s.mux.HandleFunc("POST /api/v1/update/check", s.handleUpdateCheck)
	s.mux.HandleFunc("POST /api/v1/update/stage", s.handleUpdateStage)
	s.mux.HandleFunc("POST /api/v1/update/apply-restart", s.handleUpdateApplyRestart)
	s.mux.HandleFunc("POST /api/v1/update/open-release", s.handleUpdateOpenRelease)
}

func (s *Server) updateBridge() DesktopUpdateBridge {
	if s.host == nil {
		return nil
	}
	bridge, _ := s.host.(DesktopUpdateBridge)
	return bridge
}

func (m *updateModule) Close() {
	if m == nil {
		return
	}
	<-m.supervisorDoneCh
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.bgWG.Wait()
	m.stopOfflineScheduler()
}

func (m *updateModule) IsOfflineSchedulerActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.offlineActive
}

func (m *updateModule) resolveStateDir() (string, error) {
	if m.opts.StateDir != "" {
		return m.opts.StateDir, nil
	}
	return update.DefaultStateDir()
}

func (m *updateModule) syncConfig(cfg settings.UpdateSettings) {
	if m == nil {
		return
	}
	m.mu.Lock()
	mgr := m.offlineMgr
	m.mu.Unlock()
	if mgr != nil {
		if err := mgr.ReloadSettings(cfg); err != nil {
			slog.Warn("同步桌面离线更新配置失败", "error", err)
		}
	}
}

func (m *updateModule) localUpdateConfig(ctx context.Context) settings.UpdateSettings {
	if m.server == nil || m.server.settingsMod == nil {
		return settings.DefaultUpdateSettings()
	}
	sm := m.server.settingsMod
	if err := sm.ensureLoaded(ctx); err != nil {
		slog.Debug("读取本地更新设置前加载文档失败，沿用内存配置", "error", err)
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.document.EffectiveUpdateSettings()
}

func (m *updateModule) cacheView(view updateViewResponse) {
	m.mu.Lock()
	cp := view
	cp.State = view.State.Clone()
	cp.TrustedKeyIDs = append([]string(nil), view.TrustedKeyIDs...)
	m.cachedView = &cp
	m.mu.Unlock()
}

func (s *Server) handleUpdateGet(w http.ResponseWriter, r *http.Request) {
	view := s.updateMod.buildView(r.Context())
	s.updateMod.cacheView(view)
	s.writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var req updateTriggerHTTPRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	s.executeUpdateTrigger(w, r, model.UpdateTriggerModeCheckOnly, req.Force)
}

func (s *Server) handleUpdateStage(w http.ResponseWriter, r *http.Request) {
	var req updateTriggerHTTPRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	s.executeUpdateTrigger(w, r, model.UpdateTriggerModeStageInstall, req.Force)
}

func (s *Server) executeUpdateTrigger(w http.ResponseWriter, r *http.Request, mode string, force bool) {
	m := s.updateMod
	if s.daemonConnected() {
		status, err := s.service.UpdateTrigger(r.Context(), model.ManagementUpdateTriggerRequest{
			Mode: mode, Force: force, DesktopInstallDir: m.installDir,
		})
		if err == nil {
			view := m.viewFromDaemonStatus(status)
			m.cacheView(view)
			s.writeJSON(w, http.StatusOK, view)
			s.Broadcast("desktop:update", view)
			m.startOnlineFollowUp(status.TriggerSeq)
			return
		}
		if model.CodeOf(err) != model.CodeDaemonUnavailable && model.CodeOf(err) != model.CodeUnsupportedOperation {
			s.writeError(w, 0, err)
			return
		}
	}
	mgr, err := m.ensureOfflineManager(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	if mode == model.UpdateTriggerModeStageInstall {
		view := m.buildOfflineView(r.Context(), nil)
		if !update.IsActiveStatus(view.State.Status) {
			view.State.Status = update.StatusStaging
		}
		m.cacheView(view)
		s.writeJSON(w, http.StatusOK, view)
		s.Broadcast("desktop:update", view)
		m.triggerOfflineStageAsync(mgr, force)
		return
	}
	st, err := mgr.Trigger(r.Context(), update.TriggerRequest{
		Mode: update.TriggerModeCheckOnly, Force: force, DesktopInstallDir: m.installDir,
	})
	if err != nil {
		s.writeError(w, http.StatusConflict, classifyDesktopUpdateErr(err))
		return
	}
	view := m.buildOfflineView(r.Context(), &st)
	m.cacheView(view)
	s.writeJSON(w, http.StatusOK, view)
	s.Broadcast("desktop:update", view)
}

func (m *updateModule) triggerOfflineStageAsync(mgr *update.Manager, force bool) {
	if m.server == nil || m.server.ctx == nil || m.server.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	if m.closed || m.offlineStaging {
		m.mu.Unlock()
		return
	}
	m.offlineStaging = true
	m.bgWG.Add(1)
	m.mu.Unlock()
	go func() {
		defer func() {
			m.mu.Lock()
			m.offlineStaging = false
			m.mu.Unlock()
			if m.server != nil && m.server.ctx != nil && m.server.ctx.Err() == nil {
				m.refreshAndBroadcastAuthoritative(m.server.ctx, true)
			}
			m.bgWG.Done()
		}()
		if _, err := mgr.Trigger(m.server.ctx, update.TriggerRequest{
			Mode: update.TriggerModeStageInstall, Force: force, DesktopInstallDir: m.installDir,
		}); err != nil && m.server.ctx.Err() == nil {
			slog.Warn("桌面离线暂存更新失败", "error", err)
		}
	}()
}

func resolveDesktopInstallDir(explicit string) string {
	if explicit != "" {
		return filepath.Clean(explicit)
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	return filepath.Dir(filepath.Clean(exe))
}

func classifyDesktopUpdateErr(err error) error {
	var rl *update.RateLimitError
	if errors.As(err, &rl) {
		return &apiError{status: http.StatusTooManyRequests, code: model.CodeTimeout, message: rl.Error(), retryable: true, cause: err}
	}
	if errors.Is(err, update.ErrLockBusy) {
		return &apiError{status: http.StatusConflict, code: model.CodeBackendUnavailable, message: err.Error(), retryable: true, cause: err}
	}
	var me *model.Error
	if errors.As(err, &me) && me != nil {
		return err
	}
	return &apiError{status: http.StatusBadGateway, code: model.CodeTransport, message: err.Error(), cause: err}
}

func fromModelUpdateState(src model.ManagementUpdateState) update.State {
	var out update.State
	if raw, err := json.Marshal(src); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	if out.SchemaVersion == 0 {
		out.SchemaVersion = update.StateSchemaVersion
	}
	if out.Status == "" {
		out.Status = update.StatusIdle
	}
	return out
}
