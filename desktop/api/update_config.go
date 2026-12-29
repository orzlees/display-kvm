package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type updateConfigPutRequest struct {
	Revision          *uint64 `json:"revision,omitempty"`
	AutoCheck         *bool   `json:"auto_check,omitempty"`
	AutoInstall       *bool   `json:"auto_install,omitempty"`
	IncludePrerelease *bool   `json:"include_prerelease,omitempty"`
	CheckIntervalDays *int    `json:"check_interval_days,omitempty"`
}

func (s *Server) updateSnapshotForSSE(ctx context.Context) updateViewResponse {
	if s.updateMod == nil {
		return updateViewResponse{
			DesktopVersion: buildinfo.Version, ManagerSource: updateManagerSourceOffline,
			TrustedKeyIDs: []string{}, Config: settings.DefaultUpdateSettings(), State: update.NewIdleState(),
		}
	}
	bounded, cancel := s.updateMod.boundedContext(ctx, s.updateMod.sseSnapshotTimeout)
	defer cancel()
	if view, ok := s.updateMod.buildAuthoritativeView(bounded); ok {
		s.updateMod.cacheView(view)
		return view
	}
	s.updateMod.mu.Lock()
	cached := s.updateMod.cachedView
	s.updateMod.mu.Unlock()
	if cached != nil {
		cp := *cached
		cp.State = cached.State.Clone()
		cp.TrustedKeyIDs = append([]string(nil), cached.TrustedKeyIDs...)
		return cp
	}
	cfg := settings.DefaultUpdateSettings()
	if s.settingsMod != nil {
		s.settingsMod.mu.Lock()
		cfg = s.settingsMod.document.EffectiveUpdateSettings()
		s.settingsMod.mu.Unlock()
	}
	keys := buildinfo.TrustedKeyIDs()
	if keys == nil {
		keys = []string{}
	}
	return updateViewResponse{
		DesktopVersion: buildinfo.Version, DaemonConnected: s.daemonConnected(),
		ManagerSource: updateManagerSourceOffline, TrustedKeyIDs: keys,
		Config: cfg, State: update.NewIdleState(),
		EffectiveAutoInstall: cfg.EffectiveAutoInstall(len(keys) > 0, true, buildinfo.IsDevBuild()),
	}
}

func (s *Server) syncOfflineUpdateConfig(cfg settings.UpdateSettings) {
	if s.updateMod != nil {
		s.updateMod.syncConfig(cfg)
	}
}

func (s *Server) notifyUpdateConfigChanged(ctx context.Context, cfg settings.UpdateSettings) {
	if s.updateMod == nil {
		return
	}
	bounded, cancel := s.updateMod.boundedContext(ctx, s.updateMod.sseSnapshotTimeout)
	defer cancel()
	if !s.daemonConnected() {
		s.updateMod.syncConfig(cfg)
	}
	view, ok := s.updateMod.buildAuthoritativeView(bounded)
	if !ok {
		return
	}
	if view.ManagerSource != updateManagerSourceDaemon {
		s.updateMod.syncConfig(cfg)
	}
	s.updateMod.cacheView(view)
	s.Broadcast("desktop:update", view)
}

func (s *Server) handleUpdateConfigPut(w http.ResponseWriter, r *http.Request) {
	var req updateConfigPutRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	patch := model.ManagementUpdateSettingsPatch{
		AutoCheck:         req.AutoCheck,
		AutoInstall:       req.AutoInstall,
		IncludePrerelease: req.IncludePrerelease,
		CheckIntervalDays: req.CheckIntervalDays,
	}
	if err := patch.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	sm := s.settingsMod
	if err := sm.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存更新配置前初始化设置失败", "error", err)
	}
	snap, err := sm.prepareLocalWrite(r.Context(), localWriteOptions{
		expectedRevision: req.Revision,
		revisionErrMsg:   "设置页面版本已过期，请刷新后重试",
		checkFileUnknown: true,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	updatedCfg, rev, usedDaemon, ok := s.persistUpdateConfigPatch(w, r, snap, patch)
	if !ok {
		return
	}
	view := s.updateMod.buildView(r.Context())
	if usedDaemon || view.ManagerSource != updateManagerSourceDaemon {
		s.updateMod.syncConfig(updatedCfg)
		view.Config = updatedCfg
		view.EffectiveAutoInstall = updatedCfg.EffectiveAutoInstall(len(view.TrustedKeyIDs) > 0, true, buildinfo.IsDevBuild())
	}
	s.updateMod.cacheView(view)
	s.writeJSON(w, http.StatusOK, view)
	s.Broadcast("desktop:update", view)
	s.Broadcast("settings:history", map[string]any{"action": "save", "revision": rev})
}

func (s *Server) persistUpdateConfigPatch(
	w http.ResponseWriter, r *http.Request, snap localWriteSnapshot, patch model.ManagementUpdateSettingsPatch,
) (settings.UpdateSettings, uint64, bool, bool) {
	sm := s.settingsMod
	candidate := snap.document
	nextCfg := candidate.EffectiveUpdateSettings()
	applyDesktopUpdatePatch(&nextCfg, patch)
	if err := settings.ValidateUpdateSettings(nextCfg); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return settings.UpdateSettings{}, 0, false, false
	}
	candidate.SetUpdateSettings(nextCfg)

	useDaemon := false
	if snap.needPersist() {
		var rpcErr error
		useDaemon, rpcErr = sm.shouldUseDaemonSettingsRPC(r.Context(), snap.path)
		if rpcErr != nil {
			s.writeError(w, 0, rpcErr)
			return settings.UpdateSettings{}, 0, false, false
		}
	} else if snap.backend == nil && s.daemonConnected() {
		useDaemon = true
	}
	if useDaemon {
		if cfg, rev, handled, wroteErr := s.persistUpdateConfigOnline(w, r, snap, patch, nextCfg); wroteErr || handled {
			return cfg, rev, true, !wroteErr
		}
	}
	if snap.needPersist() {
		cfg, rev, ok := s.persistUpdateConfigOffline(w, r, snap, candidate, nextCfg)
		return cfg, rev, false, ok
	}
	sm.mu.Lock()
	sm.document = candidate
	sm.revision++
	rev := sm.revision
	sm.mu.Unlock()
	return nextCfg, rev, false, true
}

func (s *Server) persistUpdateConfigOnline(
	w http.ResponseWriter, r *http.Request, snap localWriteSnapshot,
	patch model.ManagementUpdateSettingsPatch, nextCfg settings.UpdateSettings,
) (settings.UpdateSettings, uint64, bool, bool) {
	sm := s.settingsMod
	_, localGen, mgmtGen := sm.daemonConnKey()
	res, err := s.service.UpdateSettings(r.Context(), model.ManagementSettingsUpdateRequest{
		Update: &patch, Source: "update",
	})
	if err != nil {
		if model.CodeOf(err) == model.CodeUnsupportedOperation {
			return settings.UpdateSettings{}, 0, false, false
		}
		s.writeError(w, 0, err)
		return settings.UpdateSettings{}, 0, true, true
	}
	sm.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
	refreshed := refreshPersistedSnapshot(r.Context(), snap.backend, snap.path, "后台保存更新配置后刷新本地文档失败")
	sm.mu.Lock()
	if refreshed != nil {
		sm.acceptDocumentLocked(*refreshed)
	} else {
		sm.document.SetUpdateSettings(nextCfg)
	}
	sm.revision++
	rev := sm.revision
	sm.mu.Unlock()
	return nextCfg, rev, true, false
}

func (s *Server) persistUpdateConfigOffline(
	w http.ResponseWriter, r *http.Request, snap localWriteSnapshot, candidate settings.Document, nextCfg settings.UpdateSettings,
) (settings.UpdateSettings, uint64, bool) {
	sm := s.settingsMod
	res, err := sm.saveDocumentWithHistory(r.Context(), snap.backend, snap.path, snap.document, candidate, snap.documentRevision, "update", true)
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		sm.mu.Lock()
		sm.fileUnknown = snap.path
		sm.revision++
		sm.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "更新配置落盘结果未知，请重新读取核对", cause: err})
		return settings.UpdateSettings{}, 0, false
	}
	if err != nil || !*res.Saved {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "更新配置保存失败（可能被外部修改或后台持有写锁）", cause: err})
		return settings.UpdateSettings{}, 0, false
	}
	sm.mu.Lock()
	sm.acceptDocumentLocked(*res.Snapshot)
	sm.revision++
	rev := sm.revision
	sm.mu.Unlock()
	return nextCfg, rev, true
}

func applyDesktopUpdatePatch(dst *settings.UpdateSettings, patch model.ManagementUpdateSettingsPatch) {
	if patch.AutoCheck != nil {
		dst.AutoCheck = *patch.AutoCheck
	}
	if patch.AutoInstall != nil {
		dst.AutoInstall = *patch.AutoInstall
	}
	if patch.IncludePrerelease != nil {
		dst.IncludePrerelease = *patch.IncludePrerelease
	}
	if patch.CheckIntervalDays != nil {
		dst.CheckIntervalDays = *patch.CheckIntervalDays
	}
}

func updateSettingsPtrEqual(a, b *settings.UpdateSettings) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
