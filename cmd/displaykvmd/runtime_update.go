package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

const updateStopTimeout = 3 * time.Second

func (m *runtimeManager) startUpdateManager(parentCtx context.Context, mgr *update.Manager) {
	if mgr == nil {
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	triggerCh := make(chan update.TriggerRequest, 1)
	topo := mgr.DetectCurrentTopology(ctx).Topology
	m.updateMu.Lock()
	m.updateManager, m.updateCancel, m.updateTriggerCh = mgr, cancel, triggerCh
	m.updateTopology, m.updateStarted = topo, true
	m.updateMu.Unlock()
	if err := mgr.Start(ctx); err != nil {
		slog.Warn("启动后台更新周期调度器失败", "error", err)
	}
	m.updateWorkerWG.Add(1)
	go m.runUpdateTriggerWorker(ctx, mgr, triggerCh)
}

func (m *runtimeManager) runUpdateTriggerWorker(ctx context.Context, mgr *update.Manager, triggerCh <-chan update.TriggerRequest) {
	defer m.updateWorkerWG.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-triggerCh:
			if _, err := mgr.Trigger(ctx, req); err != nil && ctx.Err() == nil {
				slog.Warn("后台异步更新触发执行失败", "mode", req.Mode, "error", err)
			}
			m.updateMu.Lock()
			if len(triggerCh) == 0 {
				m.updateTriggerInFlight, m.updateTriggerMode = false, ""
			}
			m.updateMu.Unlock()
		}
	}
}

func (m *runtimeManager) stopUpdateManager() {
	m.updateMu.Lock()
	cancel, mgr, started := m.updateCancel, m.updateManager, m.updateStarted
	m.updateStarted, m.updateCancel = false, nil
	m.updateTriggerInFlight, m.updateTriggerMode = false, ""
	m.updateMu.Unlock()
	deadline := time.Now().Add(updateStopTimeout)
	if cancel != nil {
		cancel()
	}
	if mgr != nil {
		if err := mgr.Stop(max(time.Until(deadline), 0)); err != nil {
			slog.Warn("停止后台更新调度器超时", "error", err)
		}
	}
	if !started {
		return
	}
	done := make(chan struct{})
	go func() { m.updateWorkerWG.Wait(); close(done) }()
	timer := time.NewTimer(max(time.Until(deadline), 0))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		select {
		case <-done:
		default:
			slog.Warn("等待后台异步更新工作协程退出超时")
		}
	}
}

func (m *runtimeManager) reloadUpdateManager(cfg settings.UpdateSettings) {
	m.updateMu.Lock()
	mgr := m.updateManager
	m.updateMu.Unlock()
	if mgr != nil {
		if err := mgr.ReloadSettings(cfg); err != nil {
			slog.Warn("热重载后台更新策略失败", "error", err)
		}
	}
}

func (m *runtimeManager) reloadUpdateManagerFromSettings() {
	m.settingsMu.Lock()
	cfg := m.settingsSnapshot.Document.EffectiveUpdateSettings()
	m.settingsMu.Unlock()
	m.reloadUpdateManager(cfg)
}

func (m *runtimeManager) hasUnexpiredTrialLocked() bool {
	now := time.Now()
	for _, sess := range m.sessions {
		if sess != nil && sess.trial != nil && now.Before(sess.view.ExpiresAt) {
			return true
		}
	}
	return false
}

// busyForUpdateRestartReasonLocked 要求调用方已持有 m.mu。
func (m *runtimeManager) busyForUpdateRestartReasonLocked(round *runtimeRound) string {
	m.expireSessions()
	switch {
	case m.shuttingDown:
		return "shutting_down"
	case m.applying:
		return "applying_commit"
	case round != nil && round.activePreview != "":
		return "active_preview"
	case m.hasUnexpiredTrialLocked():
		return "active_trial"
	default:
		return ""
	}
}

func (m *runtimeManager) handleUpdateGetLocked(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	busyReason := m.busyForUpdateRestartReasonLocked(round)
	m.mu.Unlock()
	if trimmed := bytes.TrimSpace(request.Data); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var req model.ManagementUpdateGetRequest
		if err := managementData(request.Data, &req); err != nil {
			return response, err
		}
		if err := req.Validate(); err != nil {
			return response, err
		}
		if req.DesktopInstallDir != "" {
			m.updateMu.Lock()
			mgr := m.updateManager
			m.updateMu.Unlock()
			if mgr != nil {
				mgr.SyncDesktopInstallDir(req.DesktopInstallDir)
			}
		}
	}
	var err error
	response.Data, err = json.Marshal(m.buildUpdateStatusData(busyReason))
	return response, err
}

func (m *runtimeManager) handleUpdateTrigger(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	var req model.ManagementUpdateTriggerRequest
	if err := managementData(request.Data, &req); err != nil {
		return response, err
	}
	if err := req.Validate(); err != nil {
		return response, err
	}
	m.mu.Lock()
	busyReason := m.busyForUpdateRestartReasonLocked(round)
	m.mu.Unlock()
	m.updateMu.Lock()
	mgr, triggerCh := m.updateManager, m.updateTriggerCh
	if mgr == nil || triggerCh == nil {
		m.updateMu.Unlock()
		return response, model.NewError(model.CodeBackendUnavailable, "后台更新管理器尚未就绪", nil)
	}
	trigReq := update.TriggerRequest{Mode: update.TriggerMode(req.Mode), Force: req.Force, DesktopInstallDir: req.DesktopInstallDir}
	select {
	case triggerCh <- trigReq:
		m.updateTriggerInFlight, m.updateTriggerMode = true, trigReq.Mode
	default:
	}
	m.updateMu.Unlock()
	if req.DesktopInstallDir != "" {
		mgr.SyncDesktopInstallDir(req.DesktopInstallDir)
	}
	var err error
	response.Data, err = json.Marshal(m.buildUpdateStatusData(busyReason))
	return response, err
}

func (m *runtimeManager) buildUpdateStatusData(busyReason string) model.ManagementUpdateStatusData {
	info := buildinfo.Current()
	if info.TrustedKeyIDs == nil {
		info.TrustedKeyIDs = []string{}
	}
	m.updateMu.Lock()
	mgr, cachedTopo, inFlight, trigMode := m.updateManager, m.updateTopology, m.updateTriggerInFlight, m.updateTriggerMode
	m.updateMu.Unlock()
	st, cfg := update.NewIdleState(), settings.DefaultUpdateSettings()
	if mgr != nil {
		st, cfg = mgr.Snapshot(), mgr.CurrentSettings()
	} else {
		m.settingsMu.Lock()
		cfg = m.settingsSnapshot.Document.EffectiveUpdateSettings()
		m.settingsMu.Unlock()
	}
	if inFlight && !update.IsActiveStatus(st.Status) {
		if trigMode == update.TriggerModeStageInstall {
			st.Status = update.StatusStaging
		} else {
			st.Status = update.StatusChecking
		}
	}
	topo := string(st.Topology)
	if topo == "" {
		topo = string(cachedTopo)
	}
	if topo == "" {
		topo = string(update.TopologyCoreOnly)
	}
	var dtoState model.ManagementUpdateState
	if raw, err := json.Marshal(st); err == nil {
		_ = json.Unmarshal(raw, &dtoState)
	}
	if dtoState.Status == "" {
		dtoState.Status = string(update.StatusIdle)
	}
	return model.ManagementUpdateStatusData{
		DaemonVersion: info.Version, DaemonCommit: info.Commit, UpdaterSchemaVersion: info.UpdaterSchemaVersion,
		Topology: topo, TrustedKeyIDs: info.TrustedKeyIDs, BusyForRestart: busyReason != "", BusyReason: busyReason,
		Config: model.ManagementUpdateConfig{
			AutoCheck: cfg.AutoCheck, AutoInstall: cfg.AutoInstall,
			IncludePrerelease: cfg.IncludePrerelease, CheckIntervalDays: cfg.CheckIntervalDays,
		},
		State: dtoState,
	}
}
