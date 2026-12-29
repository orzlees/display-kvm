package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

// desktopManagedLogFileBases 严格限定立即清理仅作用于 displaykvmd 与 desktop 归档文件，
// 绝不接受外部传入自定义基名或误删目录内其他用户文件。
var desktopManagedLogFileBases = []string{"displaykvmd", "desktop"}

func (s *Server) registerLoggingRoutes() {
	s.mux.HandleFunc("GET /api/v1/logging", s.handleLoggingGet)
	s.mux.HandleFunc("PUT /api/v1/logging", s.handleLoggingPut)
	s.mux.HandleFunc("POST /api/v1/logging/reset", s.handleLoggingReset)
	s.mux.HandleFunc("POST /api/v1/logging/pick-dir", s.handleLoggingPickDir)
	s.mux.HandleFunc("POST /api/v1/logging/open-dir", s.handleLoggingOpenDir)
	s.mux.HandleFunc("POST /api/v1/logging/clean", s.handleLoggingClean)
}

type loggingResponse struct {
	Revision          uint64                   `json:"revision"`
	Config            settings.LoggingSettings `json:"config"`
	EffectiveDir      string                   `json:"effective_dir"`
	DefaultDir        string                   `json:"default_dir"`
	DesktopActivePath string                   `json:"desktop_active_path,omitempty"`
	DaemonActivePath  string                   `json:"daemon_active_path,omitempty"`
	DaemonConnected   bool                     `json:"daemon_connected"`
	DaemonSynced      bool                     `json:"daemon_synced,omitempty"`
	DesktopSynced     bool                     `json:"desktop_synced,omitempty"`
	Persisted         bool                     `json:"persisted"`
	ConfigPath        string                   `json:"config_path,omitempty"`
	FileUnknown       bool                     `json:"file_unknown"`
	CanPickDir        bool                     `json:"can_pick_dir"`
	CanOpenDir        bool                     `json:"can_open_dir"`
}

type loggingUpdateRequest struct {
	Revision      *uint64 `json:"revision,omitempty"`
	Dir           *string `json:"dir,omitempty"`
	Level         *string `json:"level,omitempty"`
	MaxSizeMB     *int    `json:"max_size_mb,omitempty"`
	AutoClean     *bool   `json:"auto_clean,omitempty"`
	RetentionDays *int    `json:"retention_days,omitempty"`
}

type loggingPickDirRequest struct {
	Dir string `json:"dir,omitempty"`
}

type loggingPickDirResponse struct {
	Path     string `json:"path"`
	Canceled bool   `json:"canceled"`
}

type loggingOpenDirRequest struct {
	Dir string `json:"dir,omitempty"`
}

type loggingOpenDirResponse struct {
	Opened bool   `json:"opened"`
	Dir    string `json:"dir"`
}

type loggingCleanRequest struct {
	RetentionDays *int `json:"retention_days,omitempty"`
}

type loggingCleanResponse struct {
	Dir          string `json:"dir"`
	RemovedFiles int    `json:"removed_files"`
	FreedBytes   int64  `json:"freed_bytes"`
	Source       string `json:"source"`
}

func (s *Server) directoryPicker() DirectoryDialogBridge {
	if s.settingsMod == nil || s.settingsMod.dialogs == nil {
		return nil
	}
	picker, _ := s.settingsMod.dialogs.(DirectoryDialogBridge)
	return picker
}

func (s *Server) directoryOpener() DirectoryOpener {
	if s.settingsMod == nil || s.settingsMod.dialogs == nil {
		return nil
	}
	opener, _ := s.settingsMod.dialogs.(DirectoryOpener)
	return opener
}

func (s *Server) daemonConnected() bool {
	return s.service != nil && s.service.Snapshot().Connected
}

func (s *Server) syncDesktopLoggingOffline(cfg settings.LoggingSettings) {
	if s.logging == nil || s.daemonConnected() {
		return
	}
	if err := s.logging.Reconfigure(cfg.ToLoggingConfig("desktop")); err != nil {
		slog.Warn("加载配置文档后同步桌面日志策略失败，保留当前日志配置", "error", err)
	}
}

func toModelLoggingConfig(cfg settings.LoggingSettings) model.ManagementLoggingConfig {
	eff := cfg.Effective()
	return model.ManagementLoggingConfig{
		Dir:           eff.Dir,
		Level:         eff.Level,
		MaxSizeMB:     eff.MaxSizeMB,
		AutoClean:     eff.AutoClean,
		RetentionDays: eff.RetentionDays,
	}
}

func fromModelLoggingConfig(cfg model.ManagementLoggingConfig) settings.LoggingSettings {
	return settings.LoggingSettings{
		Dir:           strings.TrimSpace(cfg.Dir),
		Level:         strings.TrimSpace(cfg.Level),
		MaxSizeMB:     cfg.MaxSizeMB,
		AutoClean:     cfg.AutoClean,
		RetentionDays: cfg.RetentionDays,
	}
}

func (s *Server) localLoggingSnapshot(ctx context.Context) (cfg settings.LoggingSettings, revision uint64, configPath string, persisted bool, fileUnknown bool) {
	m := s.settingsMod
	m.mu.Lock()
	needRead := m.backend != nil && !m.loaded && m.pendingPath == "" && m.fileUnknown == ""
	m.mu.Unlock()
	if needRead {
		if err := m.refreshFromBackend(ctx, true, false); err != nil {
			slog.Warn("读取本地日志策略快照前初始化设置失败", "error", err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.document.Logging.Effective(), m.revision, m.path, !m.unsavedDocument && m.path != "", m.fileUnknown != ""
}

func (s *Server) buildLoggingResponse(
	cfg settings.LoggingSettings,
	revision uint64,
	configPath string,
	persisted bool,
	fileUnknown bool,
	daemonConnected bool,
	daemonState *model.ManagementLoggingState,
	daemonSynced bool,
	desktopSynced bool,
) loggingResponse {
	effCfg := cfg.Effective()
	effectiveDir := effCfg.ToLoggingConfig("desktop").EffectiveDir()
	var desktopActivePath, daemonActivePath string
	if s.logging != nil {
		desktopActivePath = s.logging.ActivePath()
		effectiveDir = s.logging.EffectiveConfig().Dir
	}
	if daemonState != nil {
		daemonActivePath = daemonState.ActivePath
		if daemonState.EffectiveDir != "" {
			effectiveDir = daemonState.EffectiveDir
		}
	}
	return loggingResponse{
		Revision:          revision,
		Config:            effCfg,
		EffectiveDir:      effectiveDir,
		DefaultDir:        logging.DefaultDir(),
		DesktopActivePath: desktopActivePath,
		DaemonActivePath:  daemonActivePath,
		DaemonConnected:   daemonConnected,
		DaemonSynced:      daemonSynced,
		DesktopSynced:     desktopSynced,
		Persisted:         persisted,
		ConfigPath:        configPath,
		FileUnknown:       fileUnknown,
		CanPickDir:        s.directoryPicker() != nil,
		CanOpenDir:        s.directoryOpener() != nil,
	}
}

func (s *Server) handleLoggingGet(w http.ResponseWriter, r *http.Request) {
	cfg, revision, configPath, persisted, fileUnknown := s.localLoggingSnapshot(r.Context())
	connected := s.daemonConnected()
	var daemonState *model.ManagementLoggingState
	if connected {
		if st, err := s.service.LoggingState(r.Context()); err == nil {
			daemonState = &st
			cfg = fromModelLoggingConfig(st.Config)
		} else if model.CodeOf(err) != model.CodeUnsupportedOperation {
			slog.Warn("查询在线后台日志状态失败，回退本地配置视图", "error", err)
		}
	}
	s.writeJSON(w, http.StatusOK, s.buildLoggingResponse(
		cfg, revision, configPath, persisted, fileUnknown, connected, daemonState, false, false,
	))
}

// classifyDesktopLoggingError 将 internal/logging 哨兵错误映射为精确 HTTP 状态与模型错误码：
// 路径安全或权限错误映射为 403 CodePermissionDenied，配置参数错误映射为 400 CodeInvalidConfig。
func classifyDesktopLoggingError(msg, field string, err error, defaultStatus int) *apiError {
	if defaultStatus == 0 {
		defaultStatus = http.StatusBadRequest
	}
	switch {
	case errors.Is(err, logging.ErrUnsafePath), errors.Is(err, os.ErrPermission):
		return &apiError{
			status:  http.StatusForbidden,
			code:    model.CodePermissionDenied,
			field:   field,
			message: msg,
			cause:   err,
		}
	case errors.Is(err, logging.ErrInvalidConfig):
		return &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidConfig,
			field:   field,
			message: msg,
			cause:   err,
		}
	default:
		return &apiError{
			status:  defaultStatus,
			code:    model.CodeIO,
			field:   field,
			message: msg,
			cause:   err,
		}
	}
}

func (s *Server) handleLoggingPut(w http.ResponseWriter, r *http.Request) {
	var req loggingUpdateRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	fullUpdate := req.Dir != nil && req.Level != nil && req.MaxSizeMB != nil && req.AutoClean != nil && req.RetentionDays != nil
	var baseCfg settings.LoggingSettings
	if !fullUpdate {
		if s.daemonConnected() {
			// 在线局部更新必须以实时后台日志配置作为合并基线；若读取失败则直接报错，
			// 绝不静默回退可能陈旧的本地快照去覆盖后台配置。
			st, err := s.service.LoggingState(r.Context())
			if err != nil {
				s.writeError(w, 0, err)
				return
			}
			baseCfg = fromModelLoggingConfig(st.Config)
		} else {
			if s.settingsMod != nil {
				if err := s.settingsMod.ensureLoaded(r.Context()); err != nil {
					slog.Warn("局部更新日志配置前初始化设置失败", "error", err)
				}
				s.settingsMod.refreshWriteBaseline(r.Context())
			}
			baseCfg, _, _, _, _ = s.localLoggingSnapshot(r.Context())
		}
	}
	candidate := baseCfg.Effective()
	if req.Dir != nil {
		candidate.Dir = strings.TrimSpace(*req.Dir)
	}
	if req.Level != nil {
		candidate.Level = strings.TrimSpace(*req.Level)
	}
	if req.MaxSizeMB != nil {
		candidate.MaxSizeMB = *req.MaxSizeMB
	}
	if req.AutoClean != nil {
		candidate.AutoClean = *req.AutoClean
	}
	if req.RetentionDays != nil {
		candidate.RetentionDays = *req.RetentionDays
	}
	s.applyLoggingUpdate(w, r, candidate, req.Revision)
}

func (s *Server) handleLoggingReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *uint64 `json:"revision,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	s.applyLoggingUpdate(w, r, settings.DefaultLoggingSettings(), req.Revision)
}

// applyLoggingUpdate 统一处理日志策略更新与恢复默认，按后台在线/离线采取不同落盘协同路径：
//   - 后台在线：通过 IPC 交由 displaykvmd 在唯一 settings.json 排他锁内原子落盘并热切换 displaykvmd.log，
//     随后同步热切换桌面端 desktop.log 并以无锁只读重读刷新本地 Revision，彻底规避跨进程写锁冲突；
//   - 后台离线：先热切换桌面端 desktop.log 验证目录可写，再直接原子落盘 settings.json，落盘失败则回滚热切换。
func (s *Server) applyLoggingUpdate(w http.ResponseWriter, r *http.Request, candidate settings.LoggingSettings, expectedRevision *uint64) {
	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("更新日志配置前初始化设置失败", "error", err)
	}
	m.mu.Lock()
	if expectedRevision != nil && *expectedRevision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "日志设置版本已过期，请刷新后重试",
		})
		return
	}
	if m.fileUnknown != "" {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: "配置文件上次写入结果未知，请先重新读取核对",
		})
		return
	}

	connected := s.daemonConnected()
	if connected {
		backend := m.backend
		cfgPath := m.path
		// 释放 settingsMod 锁后再发起网络 IPC 与磁盘只读重读，避免持锁执行外部通信或 IO。
		m.mu.Unlock()

		daemonState, err := s.service.UpdateLogging(r.Context(), toModelLoggingConfig(candidate))
		if err != nil {
			s.writeError(w, 0, err)
			return
		}

		var refreshed *settings.Snapshot
		if backend != nil && cfgPath != "" {
			if snapshot, readErr := backend.ReadDocument(r.Context(), cfgPath); readErr == nil {
				refreshed = &snapshot
			} else {
				slog.Warn("后台日志落盘后只读刷新本地配置快照失败", "path", cfgPath, "error", readErr)
			}
		}

		// 后台落盘已成功，无论桌面端日志热切换成败都先更新本地快照与 Revision，
		// 避免后续桌面偏好写入仍携带旧 documentRevision 触发假版本冲突。
		m.mu.Lock()
		if refreshed != nil {
			m.acceptDocumentLocked(*refreshed)
		} else {
			m.document.Logging = candidate
		}
		m.revision++
		rev, latestPath, fileUnknown := m.revision, m.path, m.fileUnknown != ""
		m.mu.Unlock()

		desktopSynced := false
		if s.logging != nil {
			if err := s.logging.Reconfigure(candidate.ToLoggingConfig("desktop")); err != nil {
				s.writeError(w, 0, classifyDesktopLoggingError("后台日志配置已保存并热生效，但桌面端日志热切换失败", "dir", err, http.StatusInternalServerError))
				return
			}
			desktopSynced = true
		}

		s.writeJSON(w, http.StatusOK, s.buildLoggingResponse(
			candidate, rev, latestPath, true, fileUnknown, true, &daemonState, true, desktopSynced,
		))
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": rev,
		})
		return
	}

	// 离线模式：先释放 mu 在锁外静默刷新写前基线（不递增 revision），再复核版本与未知写状态。
	m.mu.Unlock()
	m.refreshWriteBaseline(r.Context())

	m.mu.Lock()
	if expectedRevision != nil && *expectedRevision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "日志设置版本已过期，请刷新后重试",
		})
		return
	}
	if m.fileUnknown != "" {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: "配置文件上次写入结果未知，请先重新读取核对",
		})
		return
	}

	// 仅在锁内快照文档与版本，随后释放 mu 在锁外执行日志目录热切换与磁盘原子保存。
	beforeDoc := m.document
	candidateDoc := beforeDoc
	candidateDoc.Logging = candidate
	backend := m.backend
	needPersist := backend != nil && !m.unsavedDocument && m.path != ""
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	if err := candidateDoc.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	var (
		prevDesktopCfg logging.Config
		desktopSynced  bool
	)
	if s.logging != nil {
		prevDesktopCfg = s.logging.Config()
		if err := s.logging.Reconfigure(candidate.ToLoggingConfig("desktop")); err != nil {
			s.writeError(w, 0, classifyDesktopLoggingError("切换桌面端日志目录或参数失败", "dir", err, http.StatusBadRequest))
			return
		}
		desktopSynced = true
	}

	persisted := false
	if needPersist {
		res, err := m.saveDocumentWithHistory(r.Context(), backend, savePath, beforeDoc, candidateDoc, docRev, "logging", true)
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			if desktopSynced {
				if rollbackErr := s.logging.Reconfigure(prevDesktopCfg); rollbackErr != nil {
					slog.Warn("日志配置写入结果未知后回滚桌面日志策略失败", "error", rollbackErr)
				}
			}
			m.mu.Lock()
			m.fileUnknown = savePath
			m.revision++
			m.mu.Unlock()
			s.writeError(w, http.StatusServiceUnavailable, &apiError{
				status:  http.StatusServiceUnavailable,
				code:    model.CodeIO,
				message: "日志配置写入结果未知，请重新读取配置文件核对",
				cause:   err,
			})
			return
		}
		if err != nil || !*res.Saved {
			if desktopSynced {
				if rollbackErr := s.logging.Reconfigure(prevDesktopCfg); rollbackErr != nil {
					slog.Warn("日志配置落盘失败后回滚桌面日志策略失败", "error", rollbackErr)
				}
			}
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeOf(err),
				message: "保存日志配置至配置文件失败（可能被外部修改或后台持有写锁）",
				cause:   err,
			})
			return
		}
		m.mu.Lock()
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		rev, latestPath, fileUnknown := m.revision, m.path, m.fileUnknown != ""
		m.mu.Unlock()
		persisted = true
		s.writeJSON(w, http.StatusOK, s.buildLoggingResponse(
			candidate, rev, latestPath, persisted, fileUnknown, false, nil, false, desktopSynced,
		))
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": rev,
		})
		return
	}

	m.mu.Lock()
	m.document = candidateDoc
	m.revision++
	rev, latestPath, fileUnknown := m.revision, m.path, m.fileUnknown != ""
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, s.buildLoggingResponse(
		candidate, rev, latestPath, persisted, fileUnknown, false, nil, false, desktopSynced,
	))
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": rev,
	})
}

func (s *Server) handleLoggingPickDir(w http.ResponseWriter, r *http.Request) {
	var req loggingPickDirRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	picker := s.directoryPicker()
	if picker == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用原生目录选择器",
		})
		return
	}
	initialDir := strings.TrimSpace(req.Dir)
	if initialDir == "" {
		initialDir = s.currentEffectiveLogDir(r.Context())
	}
	chosen, canceled, err := picker.PickDirectory(r.Context(), initialDir)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, loggingPickDirResponse{
		Path:     chosen,
		Canceled: canceled,
	})
}

func (s *Server) handleLoggingOpenDir(w http.ResponseWriter, r *http.Request) {
	var req loggingOpenDirRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	opener := s.directoryOpener()
	if opener == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用打开系统文件管理器能力",
		})
		return
	}
	targetDir := strings.TrimSpace(req.Dir)
	usingEffectiveDir := false
	if targetDir == "" {
		targetDir = s.currentEffectiveLogDir(r.Context())
		usingEffectiveDir = true
	}
	// 拒绝空路径、控制字符、非绝对路径与 UNC 网络路径（含混合斜杠），
	// 先 Clean 再统一校验前缀，避免在 Windows 下触发 SMB 外联探测。
	cleaned := filepath.Clean(targetDir)
	if targetDir == "" ||
		strings.ContainsAny(targetDir, "\x00\r\n\t") ||
		strings.HasPrefix(targetDir, `\\`) ||
		strings.HasPrefix(targetDir, "//") ||
		strings.HasPrefix(targetDir, `\/`) ||
		strings.HasPrefix(targetDir, `/\`) ||
		strings.HasPrefix(cleaned, `\\`) ||
		strings.HasPrefix(cleaned, "//") ||
		strings.HasPrefix(filepath.VolumeName(cleaned), `\\`) ||
		!filepath.IsAbs(cleaned) {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "日志目录必须为有效的本地绝对路径",
		})
		return
	}
	targetDir = cleaned
	if !usingEffectiveDir && !s.isAllowedLogOpenDir(r.Context(), targetDir) {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "只允许打开当前生效、已配置或默认的日志目录",
		})
		return
	}
	info, statErr := os.Lstat(targetDir)
	if errors.Is(statErr, os.ErrNotExist) && usingEffectiveDir {
		// 首次打开尚未产生日志的默认/生效目录时先安全创建目录，提升一键打开体验。
		if mkErr := os.MkdirAll(targetDir, 0o700); mkErr != nil {
			s.writeError(w, http.StatusInternalServerError, &apiError{
				status:  http.StatusInternalServerError,
				code:    model.CodeIO,
				message: "创建日志目录失败",
				cause:   mkErr,
			})
			return
		}
		info, statErr = os.Lstat(targetDir)
	}
	if statErr != nil {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeNotFound,
			field:   "dir",
			message: "日志目录不存在或无法访问",
			cause:   statErr,
		})
		return
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "dir",
			message: "日志目录不能是符号链接或普通文件",
		})
		return
	}
	if err := opener.OpenDirectory(r.Context(), targetDir); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeIO,
			message: "打开日志目录失败",
			cause:   err,
		})
		return
	}
	s.writeJSON(w, http.StatusOK, loggingOpenDirResponse{
		Opened: true,
		Dir:    targetDir,
	})
}

func (s *Server) handleLoggingClean(w http.ResponseWriter, r *http.Request) {
	var req loggingCleanRequest
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.RetentionDays != nil && *req.RetentionDays < logging.MinRetentionDays {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidConfig,
			field:   "retention_days",
			message: "清理保留天数不能为负数",
		})
		return
	}

	if s.daemonConnected() {
		daemonRes, err := s.service.CleanLogs(r.Context(), req.RetentionDays)
		if err == nil {
			removed := daemonRes.RemovedFiles
			freed := daemonRes.FreedBytes
			// 正常双端同目录，若罕见情况下桌面端仍停留在旧目录，按同一白名单补清桌面目录归档。
			if s.logging != nil {
				desktopEff := s.logging.EffectiveConfig()
				if filepath.Clean(desktopEff.Dir) != filepath.Clean(daemonRes.Dir) {
					retention := desktopEff.RetentionDays
					if req.RetentionDays != nil {
						retention = *req.RetentionDays
					}
					if extra, extraErr := logging.CleanDir(desktopEff.Dir, desktopManagedLogFileBases, retention); extraErr == nil {
						removed += extra.RemovedFiles
						freed += extra.FreedBytes
					} else {
						slog.Warn("在线清理日志后补清异目录桌面端归档失败", "dir", desktopEff.Dir, "error", extraErr)
					}
				}
			}
			s.writeJSON(w, http.StatusOK, loggingCleanResponse{
				Dir:          daemonRes.Dir,
				RemovedFiles: removed,
				FreedBytes:   freed,
				Source:       "daemon",
			})
			return
		}
		// 仅当在线后台是旧版本不支持 logging_clean 时才回退本地清理；其他错误直接透传。
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			s.writeError(w, 0, err)
			return
		}
	}

	cfg, _, _, _, _ := s.localLoggingSnapshot(r.Context())
	eff := cfg.ToLoggingConfig("desktop")
	dir := eff.EffectiveDir()
	retentionDays := eff.RetentionDays
	if s.logging != nil {
		live := s.logging.EffectiveConfig()
		dir = live.Dir
		retentionDays = live.RetentionDays
	}
	if req.RetentionDays != nil {
		retentionDays = *req.RetentionDays
	}
	cleanRes, err := logging.CleanDir(dir, desktopManagedLogFileBases, retentionDays)
	if err != nil {
		s.writeError(w, 0, classifyDesktopLoggingError("清理历史日志归档失败", "dir", err, http.StatusInternalServerError))
		return
	}
	s.writeJSON(w, http.StatusOK, loggingCleanResponse{
		Dir:          dir,
		RemovedFiles: cleanRes.RemovedFiles,
		FreedBytes:   cleanRes.FreedBytes,
		Source:       "local",
	})
}

func (s *Server) isAllowedLogOpenDir(ctx context.Context, targetDir string) bool {
	candidates := []string{logging.DefaultDir()}
	if s.logging != nil {
		if eff := s.logging.EffectiveConfig().Dir; eff != "" {
			candidates = append(candidates, eff)
		}
	}
	if s.daemonConnected() {
		if st, err := s.service.LoggingState(ctx); err == nil {
			if st.EffectiveDir != "" {
				candidates = append(candidates, st.EffectiveDir)
			}
			if st.Config.Dir != "" {
				candidates = append(candidates, st.Config.Dir)
			}
		}
	}
	cfg, _, _, _, _ := s.localLoggingSnapshot(ctx)
	if cfg.Dir != "" {
		candidates = append(candidates, cfg.Dir)
	}
	if effDir := cfg.ToLoggingConfig("desktop").EffectiveDir(); effDir != "" {
		candidates = append(candidates, effDir)
	}
	for _, allowed := range candidates {
		if sameSettingsFilePath(targetDir, allowed) {
			return true
		}
	}
	return false
}

func (s *Server) currentEffectiveLogDir(ctx context.Context) string {
	if s.daemonConnected() {
		if st, err := s.service.LoggingState(ctx); err == nil && st.EffectiveDir != "" {
			return st.EffectiveDir
		}
	}
	if s.logging != nil {
		return s.logging.EffectiveConfig().Dir
	}
	cfg, _, _, _, _ := s.localLoggingSnapshot(ctx)
	return cfg.ToLoggingConfig("desktop").EffectiveDir()
}
