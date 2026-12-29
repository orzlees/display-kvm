package api

import (
	"bytes"
	"context"
	"encoding/json"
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
	lastConnected := m.server.daemonConnected()
	lastOnlineSync := m.nowFn()
	m.reconcileOfflineFallback(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-svcChanges:
			m.reconcileOfflineFallback(ctx)
			curConnected := m.server.daemonConnected()
			if curConnected != lastConnected {
				lastConnected = curConnected
				lastOnlineSync = m.nowFn()
				if view, ok := m.refreshAndBroadcastAuthoritative(ctx, false); ok && curConnected && update.IsActiveStatus(view.State.Status) {
					m.startOnlineFollowUp(0)
				}
			}
		case <-ticker.C:
			m.reconcileOfflineFallback(ctx)
			curConnected := m.server.daemonConnected()
			if curConnected != lastConnected {
				lastConnected = curConnected
				lastOnlineSync = m.nowFn()
				if view, ok := m.refreshAndBroadcastAuthoritative(ctx, false); ok && curConnected && update.IsActiveStatus(view.State.Status) {
					m.startOnlineFollowUp(0)
				}
			} else if curConnected && m.nowFn().Sub(lastOnlineSync) >= m.onlineSyncInterval {
				lastOnlineSync = m.nowFn()
				if view, ok := m.refreshAndBroadcastAuthoritative(ctx, false); ok && update.IsActiveStatus(view.State.Status) {
					m.startOnlineFollowUp(0)
				}
			}
		}
	}
}

func (m *updateModule) boundedContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := parent
	if base == nil {
		if m.server != nil && m.server.ctx != nil {
			base = m.server.ctx
		} else {
			base = context.Background()
		}
	}
	if timeout <= 0 {
		timeout = defaultSSESnapshotTimeout
	}
	bounded, cancel := context.WithTimeout(base, timeout)
	if m.server != nil && m.server.ctx != nil && base != m.server.ctx {
		stop := context.AfterFunc(m.server.ctx, cancel)
		return bounded, func() {
			stop()
			cancel()
		}
	}
	return bounded, cancel
}

func updateViewsEqual(a, b updateViewResponse) bool {
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(rawA, rawB)
}

func (m *updateModule) cacheAndBroadcast(view updateViewResponse, force bool) {
	m.mu.Lock()
	changed := m.cachedView == nil || !updateViewsEqual(*m.cachedView, view)
	cp := view
	cp.State = view.State.Clone()
	cp.TrustedKeyIDs = append([]string(nil), view.TrustedKeyIDs...)
	m.cachedView = &cp
	m.mu.Unlock()
	if (force || changed) && m.server != nil {
		m.server.Broadcast("desktop:update", view)
	}
}

func (m *updateModule) refreshAndBroadcastAuthoritative(ctx context.Context, force bool) (updateViewResponse, bool) {
	bounded, cancel := m.boundedContext(ctx, m.sseSnapshotTimeout)
	defer cancel()
	view, ok := m.buildAuthoritativeView(bounded)
	if !ok {
		return updateViewResponse{}, false
	}
	m.cacheAndBroadcast(view, force)
	return view, true
}

func (m *updateModule) startOnlineFollowUp(targetSeq uint64) {
	if m.server == nil || m.server.ctx == nil || m.server.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if targetSeq > m.followUpTargetSeq {
		m.followUpTargetSeq = targetSeq
	}
	if m.onlineFollowUp {
		m.onlineFollowUpExt = true
		m.mu.Unlock()
		return
	}
	m.onlineFollowUp = true
	m.bgWG.Add(1)
	m.mu.Unlock()
	go m.runOnlineFollowUp(m.server.ctx)
}

func (m *updateModule) runOnlineFollowUp(ctx context.Context) {
	defer func() {
		m.mu.Lock()
		m.onlineFollowUp = false
		m.onlineFollowUpExt = false
		m.mu.Unlock()
		m.bgWG.Done()
	}()
	deadline := time.Now().Add(m.followUpTimeout)
	timer := time.NewTimer(m.followUpInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !m.server.daemonConnected() {
			m.refreshAndBroadcastAuthoritative(ctx, false)
			return
		}
		bounded, cancel := m.boundedContext(ctx, m.sseSnapshotTimeout)
		status, err := m.server.service.UpdateGet(bounded, m.installDir)
		cancel()
		done := false
		if err == nil {
			view := m.viewFromDaemonStatus(status)
			m.cacheAndBroadcast(view, false)
			m.mu.Lock()
			targetSeq := m.followUpTargetSeq
			m.mu.Unlock()
			seqDone := targetSeq == 0 || status.CompletedTriggerSeq >= targetSeq || status.TriggerSeq < targetSeq
			if seqDone && !update.IsActiveStatus(view.State.Status) {
				done = true
			}
		} else if model.CodeOf(err) == model.CodeDaemonUnavailable || model.CodeOf(err) == model.CodeUnsupportedOperation {
			m.refreshAndBroadcastAuthoritative(ctx, false)
			return
		}
		m.mu.Lock()
		extended := m.onlineFollowUpExt
		m.onlineFollowUpExt = false
		m.mu.Unlock()
		if extended {
			deadline = time.Now().Add(m.followUpTimeout)
			done = false
		}
		if done || time.Now().After(deadline) {
			return
		}
		timer.Reset(m.followUpInterval)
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
		LockTimeout:   m.opts.LockTimeout,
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

func (m *updateModule) buildAuthoritativeView(ctx context.Context) (updateViewResponse, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.server != nil && m.server.daemonConnected() {
		status, err := m.server.service.UpdateGet(ctx, m.installDir)
		if err == nil {
			return m.viewFromDaemonStatus(status), true
		}
		if ctx.Err() != nil {
			return updateViewResponse{}, false
		}
		code := model.CodeOf(err)
		if code != model.CodeDaemonUnavailable && code != model.CodeUnsupportedOperation {
			slog.Warn("查询在线后台更新状态失败", "error", err)
			return updateViewResponse{}, false
		}
	}
	if ctx.Err() != nil {
		return updateViewResponse{}, false
	}
	view := m.buildOfflineView(ctx, nil)
	if ctx.Err() != nil {
		return updateViewResponse{}, false
	}
	return view, true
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
		CanApplyRestart:      !busy && st.Status == update.StatusStagedPendingRestart && m.canApplyRestart(),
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
		CanApplyRestart:      !busy && st.Status == update.StatusStagedPendingRestart && m.canApplyRestart(),
	}
}
