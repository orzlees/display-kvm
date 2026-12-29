package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

func (m *updateModule) superviseOfflineFallback(ctx context.Context) {
	defer close(m.supervisorDoneCh)
	var svcChanges <-chan struct{}
	if m.server != nil && m.server.service != nil {
		var unsub func()
		svcChanges, unsub = m.server.service.SubscribeChanges()
		defer unsub()
	}
	ticker := time.NewTicker(m.superviseTick)
	defer ticker.Stop()
	m.reconcileOfflineFallback(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-svcChanges:
			m.reconcileOfflineFallback(ctx)
		case <-ticker.C:
			m.reconcileOfflineFallback(ctx)
		}
	}
}

func (m *updateModule) reconcileOfflineFallback(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	if m.server.daemonConnected() {
		m.stopOfflineScheduler()
		return
	}
	bridge := m.server.updateBridge()
	if bridge == nil || !bridge.InitialDaemonConnectDone() || m.nowFn().Sub(m.startedAt) < m.gracePeriod {
		return
	}
	mgr, err := m.ensureOfflineManager(ctx)
	if err != nil {
		slog.Warn("初始化桌面离线更新兜底管理器失败", "error", err)
		return
	}
	m.mu.Lock()
	if m.offlineActive || m.server.daemonConnected() {
		m.mu.Unlock()
		return
	}
	m.offlineActive = true
	m.mu.Unlock()
	if err := mgr.Start(ctx); err != nil {
		m.mu.Lock()
		m.offlineActive = false
		m.mu.Unlock()
		slog.Warn("启动桌面离线更新兜底调度失败", "error", err)
	}
}

func (m *updateModule) stopOfflineScheduler() {
	m.mu.Lock()
	mgr, wasActive := m.offlineMgr, m.offlineActive
	m.offlineActive = false
	m.mu.Unlock()
	if mgr != nil && wasActive {
		if err := mgr.Stop(3 * time.Second); err != nil {
			slog.Warn("停止桌面离线更新兜底调度超时", "error", err)
		}
	}
}

func (m *updateModule) ensureOfflineManager(ctx context.Context) (*update.Manager, error) {
	m.mu.Lock()
	if m.offlineMgr != nil {
		mgr := m.offlineMgr
		m.mu.Unlock()
		return mgr, nil
	}
	m.mu.Unlock()
	stateDir, err := m.resolveStateDir()
	if err != nil {
		return nil, err
	}
	client, stageFn := m.opts.Client, m.opts.StageFunc
	if client == nil {
		ghClient, cErr := update.NewGitHubClient(update.GitHubClientOptions{})
		if cErr != nil {
			return nil, cErr
		}
		client = ghClient
		if stageFn == nil {
			stageFn = update.NewStageFunc(update.StageOptions{Downloader: ghClient})
		}
	} else if stageFn == nil {
		if dl, ok := client.(update.ArchiveDownloader); ok {
			stageFn = update.NewStageFunc(update.StageOptions{Downloader: dl})
		}
	}
	mgr, err := update.NewManager(update.ManagerOptions{
		Client: client, StateDir: stateDir, InstallDir: m.installDir, GOOS: m.goos,
		CurrentVersion: m.currentVersion, Role: update.RoleDesktop,
		InitialSettings: m.localUpdateConfig(ctx), NowFunc: m.nowFn, StageFunc: stageFn,
		OnStateChange: m.onOfflineStateChange,
	})
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.offlineMgr == nil {
		m.offlineMgr = mgr
	}
	out := m.offlineMgr
	m.mu.Unlock()
	return out, nil
}

func (m *updateModule) onOfflineStateChange(st update.State) {
	if m.server == nil || m.server.ctx.Err() != nil {
		return
	}
	view := m.buildOfflineView(context.Background(), &st)
	m.cacheView(view)
	m.server.Broadcast("desktop:update", view)
}

func (m *updateModule) buildView(ctx context.Context) updateViewResponse {
	if m.server.daemonConnected() {
		if status, err := m.server.service.UpdateGet(ctx, m.installDir); err == nil {
			return m.viewFromDaemonStatus(status)
		} else if model.CodeOf(err) != model.CodeDaemonUnavailable && model.CodeOf(err) != model.CodeUnsupportedOperation {
			slog.Warn("查询在线后台更新状态失败，回退本地离线视图", "error", err)
		}
	}
	return m.buildOfflineView(ctx, nil)
}

func (m *updateModule) viewFromDaemonStatus(status model.ManagementUpdateStatusData) updateViewResponse {
	cfg := settings.UpdateSettings{
		AutoCheck:         status.Config.AutoCheck,
		AutoInstall:       status.Config.AutoInstall,
		IncludePrerelease: status.Config.IncludePrerelease,
		CheckIntervalDays: status.Config.CheckIntervalDays,
	}
	st := fromModelUpdateState(status.State)
	keys := append([]string(nil), status.TrustedKeyIDs...)
	if keys == nil {
		keys = []string{}
	}
	busy := status.BusyForRestart
	reason := status.BusyReason
	if !busy && m.isDesktopServiceBusy() {
		busy, reason = true, "desktop_busy"
	}
	return updateViewResponse{
		DesktopVersion:       m.currentVersion,
		DaemonVersion:        status.DaemonVersion,
		DaemonConnected:      true,
		ManagerSource:        updateManagerSourceDaemon,
		Topology:             status.Topology,
		TrustedKeyIDs:        keys,
		BusyForRestart:       busy,
		BusyReason:           reason,
		Config:               cfg,
		State:                st,
		EffectiveAutoInstall: cfg.EffectiveAutoInstall(len(keys) > 0, true, buildinfo.IsDevBuild()),
		CanApplyRestart:      !busy && st.Status == update.StatusStagedPendingRestart && m.hasValidStagedReady(),
	}
}

func (m *updateModule) buildOfflineView(ctx context.Context, override *update.State) updateViewResponse {
	cfg := m.localUpdateConfig(ctx)
	var st update.State
	if override != nil {
		st = override.Clone()
	} else {
		m.mu.Lock()
		mgr := m.offlineMgr
		m.mu.Unlock()
		if mgr != nil {
			st = mgr.Snapshot()
		} else {
			st = update.NewIdleState()
			if stateDir, err := m.resolveStateDir(); err == nil {
				if snap, rErr := update.ReadStateSnapshot(update.StateFilePath(stateDir)); rErr == nil {
					st = snap
				} else if !errors.Is(rErr, os.ErrNotExist) {
					slog.Warn("读取离线更新状态快照失败，返回默认 idle 视图", "error", rErr)
				}
			}
		}
	}
	topo := string(st.Topology)
	if topo == "" {
		topo = string(update.DetectTopology(update.DetectOptions{
			GOOS: m.goos, LastDesktopInstallDir: m.installDir,
		}).Topology)
	}
	keys := buildinfo.TrustedKeyIDs()
	if keys == nil {
		keys = []string{}
	}
	busy := m.isDesktopServiceBusy()
	reason := ""
	if busy {
		reason = "desktop_busy"
	}
	return updateViewResponse{
		DesktopVersion:       m.currentVersion,
		DaemonConnected:      false,
		ManagerSource:        updateManagerSourceOffline,
		Topology:             topo,
		TrustedKeyIDs:        keys,
		BusyForRestart:       busy,
		BusyReason:           reason,
		Config:               cfg,
		State:                st,
		EffectiveAutoInstall: cfg.EffectiveAutoInstall(len(keys) > 0, true, buildinfo.IsDevBuild()),
		CanApplyRestart:      !busy && st.Status == update.StatusStagedPendingRestart && m.hasValidStagedReady(),
	}
}
