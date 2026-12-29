package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type restoredDesktopBroadcast struct {
	theme          string
	hotkeyStatuses []HotkeyStatus
	hasHotkeys     bool
	hasUpdate      bool
	updateCfg      settings.UpdateSettings
}

func (s *Server) beginHistoryRollback() bool {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	if s.historyInFlight {
		return false
	}
	s.historyInFlight = true
	return true
}

func (s *Server) endHistoryRollback() {
	s.historyMu.Lock()
	s.historyInFlight = false
	s.historyMu.Unlock()
}

func (s *Server) executeSettingsHistoryRollback(
	w http.ResponseWriter,
	r *http.Request,
	action model.ManagementAction,
	snapshotID string,
	expectedRevision *uint64,
) {
	if !s.beginHistoryRollback() {
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: "已有配置回退操作正在执行，请等待当前回退完成",
		})
		return
	}
	defer s.endHistoryRollback()

	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("执行配置历史回退前初始化设置失败", "error", err)
	}
	writeOpts := localWriteOptions{
		expectedRevision: expectedRevision,
		revisionErrMsg:   "设置页面版本已过期，请刷新后重试",
		checkFileUnknown: true,
		fileUnknownMsg:   "配置文件上次写入结果未知，请先重新读取核对",
	}
	precheckOpts := writeOpts
	precheckOpts.skipRefresh = true
	snap, err := m.prepareLocalWrite(r.Context(), precheckOpts)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if s.daemonConnected() {
		s.executeOnlineHistoryRollback(w, r, action, snapshotID, snap.backend, snap.path)
		return
	}

	// 离线回退前在锁外静默刷新写基线（不递增 revision），避免外部改盘后触发假 409 或拿旧文档作基线。
	snap, err = m.prepareLocalWrite(r.Context(), writeOpts)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.executeOfflineHistoryRollback(w, r, action, snapshotID, snap)
}

func (s *Server) settleOnlineHistoryCommit(
	ctx context.Context,
	resp model.ManagementResponse,
	actionRes *model.ManagementHistoryActionResult,
) (bool, error) {
	if resp.Commit == nil || resp.Commit.ID == "" {
		return !actionRes.Changed, nil
	}
	settled, synced := settleHotReloadCommit(ctx, s.service, resp.Commit.ID, resp)
	if settled.Commit != nil && settled.Commit.Phase == model.CommitFailed {
		if settled.Commit.Error != nil {
			return false, settled.Commit.Error
		}
		return false, &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeIO,
			message: "后台配置历史回退未生效",
		}
	}
	if settled.Commit == nil || settled.Commit.Phase != model.CommitApplied {
		return false, &apiError{
			status:    http.StatusGatewayTimeout,
			code:      model.CodeTimeout,
			message:   "后台配置历史回退仍在生效中，请稍后刷新核对",
			retryable: true,
		}
	}
	if settled.Commit.EffectiveGeneration != "" {
		actionRes.Generation = settled.Commit.EffectiveGeneration
	} else if gen := s.service.ManagementGeneration(); gen != "" {
		actionRes.Generation = gen
	}
	return synced, nil
}

func (s *Server) syncLocalDocAfterOnlineRollback(ctx context.Context, backend startup.Backend, cfgPath string) *settings.Document {
	// 只读重读磁盘已落盘的 settings.json，确保本地 documentRevision 及桌面偏好/快捷键/日志全部热同步。
	if backend != nil && cfgPath != "" {
		if snap := refreshPersistedSnapshot(ctx, backend, cfgPath, "后台配置回退后只读刷新本地配置文档失败"); snap != nil {
			docCopy := snap.Document
			s.settingsMod.mu.Lock()
			s.settingsMod.acceptDocumentLocked(*snap)
			s.settingsMod.revision++
			s.settingsMod.mu.Unlock()
			return &docCopy
		}
		return nil
	}
	s.settingsMod.mu.Lock()
	s.settingsMod.revision++
	s.settingsMod.mu.Unlock()
	return nil
}

func (s *Server) executeOnlineHistoryRollback(
	w http.ResponseWriter,
	r *http.Request,
	action model.ManagementAction,
	snapshotID string,
	backend startup.Backend,
	cfgPath string,
) {
	var (
		resp      model.ManagementResponse
		actionRes model.ManagementHistoryActionResult
		err       error
	)
	if action == model.ManagementHistoryUndo {
		resp, actionRes, err = s.service.HistoryUndo(r.Context())
	} else {
		resp, actionRes, err = s.service.HistoryRestore(r.Context(), snapshotID)
	}
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	daemonSynced, err := s.settleOnlineHistoryCommit(r.Context(), resp, &actionRes)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	restoredDoc := s.syncLocalDocAfterOnlineRollback(r.Context(), backend, cfgPath)
	desktopSynced := true
	var pendingBroadcast restoredDesktopBroadcast
	if restoredDoc != nil {
		desktopSynced, pendingBroadcast = s.applyRestoredDesktopState(*restoredDoc, true)
	}

	view, refreshWarning := s.queryHistoryViewWithFallback(r.Context(), "后台配置回退后刷新历史列表失败")
	var restoredView *historyEntryView
	if actionRes.RestoredSnapshot != nil {
		v := fromModelHistoryEntry(*actionRes.RestoredSnapshot)
		restoredView = &v
	}
	slog.Info("桌面协同在线后台完成配置历史回退",
		"action", action,
		"snapshot_id", snapshotID,
		"changed", actionRes.Changed,
		"generation", actionRes.Generation,
		"daemon_synced", daemonSynced,
		"desktop_synced", desktopSynced,
	)
	s.writeJSON(w, http.StatusOK, buildHistoryActionResponse(
		action, actionRes.Changed, restoredView, actionRes.BackupSnapshotID,
		true, daemonSynced, desktopSynced, actionRes.Generation, view, refreshWarning,
	))
	// 严格在释放业务锁且写出 HTTP 响应后广播，与响应体 revision 对齐，避免客户端 SSE 抢跑。
	s.broadcastRestoredDesktopState(pendingBroadcast)
	s.Broadcast("settings:history", map[string]any{
		"action":     action,
		"changed":    actionRes.Changed,
		"generation": actionRes.Generation,
		"revision":   view.Revision,
	})
}

func (s *Server) loadOfflineHistorySnapshot(cfgPath string, isUndo bool, snapshotID string) (settings.HistorySnapshot, error) {
	var (
		snap settings.HistorySnapshot
		err  error
	)
	if isUndo {
		snap, err = s.historyStore.Latest(cfgPath)
	} else {
		snap, err = s.historyStore.Load(cfgPath, snapshotID)
	}
	if err != nil {
		return settings.HistorySnapshot{}, err
	}
	if err := snap.Document.Validate(); err != nil {
		return settings.HistorySnapshot{}, err
	}
	return snap, nil
}

func (s *Server) handleOfflineRollbackUnknownSave(
	ctx context.Context,
	action model.ManagementAction,
	isUndo bool,
	cfgPath, snapshotID string,
	currentDoc, targetDoc settings.Document,
	saveErr error,
) {
	var unknownBackupID string
	if !isUndo && s.canRecordLocalHistory(cfgPath) {
		backupEntry, recorded, recErr := s.historyStore.Record(
			ctx,
			cfgPath,
			currentDoc,
			targetDoc,
			"history_restore_unknown",
			currentDoc.EffectiveHistoryMaxSteps(),
		)
		if recErr != nil {
			slog.Warn("离线回退落盘结果未知后补录备份快照失败", "path", cfgPath, "error", recErr)
		} else if recorded && backupEntry != nil {
			unknownBackupID = backupEntry.ID
		}
	}
	slog.Warn("离线配置历史回退落盘结果未知",
		"action", action,
		"path", cfgPath,
		"snapshot_id", snapshotID,
		"backup_snapshot_id", unknownBackupID,
		"error", saveErr,
	)
	s.settingsMod.mu.Lock()
	s.settingsMod.fileUnknown = cfgPath
	s.settingsMod.revision++
	s.settingsMod.mu.Unlock()
}

func (s *Server) recordOfflineRollbackHistory(
	ctx context.Context,
	isUndo bool,
	cfgPath string,
	currentDoc settings.Document,
	histSnap settings.HistorySnapshot,
) string {
	var backupID string
	if !isUndo {
		backupEntry, recorded, recErr := s.historyStore.Record(
			ctx,
			cfgPath,
			currentDoc,
			histSnap.Document,
			"history_restore",
			currentDoc.EffectiveHistoryMaxSteps(),
		)
		if recErr != nil {
			slog.Warn("离线回退成功后备份当前配置失败", "path", cfgPath, "error", recErr)
		} else if recorded && backupEntry != nil {
			backupID = backupEntry.ID
		}
	} else {
		if delErr := s.historyStore.Delete(ctx, cfgPath, histSnap.Entry.ID); delErr != nil {
			slog.Warn("离线撤销成功后消费历史条目失败", "snapshot_id", histSnap.Entry.ID, "error", delErr)
		}
	}
	if _, pruneErr := s.historyStore.Prune(ctx, cfgPath, histSnap.Document.EffectiveHistoryMaxSteps()); pruneErr != nil {
		slog.Warn("离线回退后按目标步数裁剪历史失败", "max_steps", histSnap.Document.EffectiveHistoryMaxSteps(), "error", pruneErr)
	}
	return backupID
}

func (s *Server) executeOfflineHistoryRollback(
	w http.ResponseWriter,
	r *http.Request,
	action model.ManagementAction,
	snapshotID string,
	writeSnap localWriteSnapshot,
) {
	if !writeSnap.needPersist() || !s.canRecordLocalHistory(writeSnap.path) {
		s.writeError(w, http.StatusNotFound, &apiError{
			status:  http.StatusNotFound,
			code:    model.CodeNotFound,
			message: "当前未绑定已保存的配置文件或没有可回退的历史记录",
		})
		return
	}
	isUndo := action == model.ManagementHistoryUndo
	histSnap, err := s.loadOfflineHistorySnapshot(writeSnap.path, isUndo, snapshotID)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	restoredView := fromSettingsHistoryEntry(histSnap.Entry)
	same, err := settings.DocumentEqual(writeSnap.document, histSnap.Document)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if same {
		if isUndo {
			if delErr := s.historyStore.Delete(r.Context(), writeSnap.path, histSnap.Entry.ID); delErr != nil {
				slog.Warn("离线撤销消费幂等栈顶快照失败", "snapshot_id", histSnap.Entry.ID, "error", delErr)
			}
		}
		view, refreshWarning := s.queryHistoryViewWithFallback(r.Context(), "离线配置回退幂等返回后刷新历史列表失败")
		s.writeJSON(w, http.StatusOK, buildHistoryActionResponse(
			action, false, &restoredView, "", false, false, true, "", view, refreshWarning,
		))
		return
	}

	prevDesktopLogCfg, logSwitched, logErr := s.reconfigureDesktopLogForRollback(writeSnap.document, histSnap.Document)
	if logErr != nil {
		s.writeError(w, 0, logErr)
		return
	}

	// 严格先落盘再记录/消费历史，避免撞锁或版本冲突时提前驱逐最旧快照。
	res, saveErr := writeSnap.backend.SaveDocument(r.Context(), writeSnap.path, histSnap.Document, writeSnap.documentRevision)
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		if logSwitched {
			_ = s.logging.Reconfigure(prevDesktopLogCfg)
		}
		s.handleOfflineRollbackUnknownSave(r.Context(), action, isUndo, writeSnap.path, snapshotID, writeSnap.document, histSnap.Document, saveErr)
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeIO,
			message: "配置历史回退落盘结果未知，请重新读取核对",
			cause:   saveErr,
		})
		return
	}
	if saveErr != nil || !*res.Saved {
		if logSwitched {
			_ = s.logging.Reconfigure(prevDesktopLogCfg)
		}
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeOf(saveErr),
			message: "配置历史回退保存失败（可能被外部修改或后台持有写锁）",
			cause:   saveErr,
		})
		return
	}

	s.finishOfflineHistoryRollback(w, r, action, isUndo, writeSnap, histSnap, restoredView, *res.Snapshot, logSwitched)
}

func (s *Server) reconfigureDesktopLogForRollback(currentDoc, targetDoc settings.Document) (logging.Config, bool, error) {
	if s.logging == nil || currentDoc.Logging.Effective() == targetDoc.Logging.Effective() {
		return logging.Config{}, false, nil
	}
	prevCfg := s.logging.Config()
	if err := s.logging.Reconfigure(targetDoc.Logging.ToLoggingConfig("desktop")); err != nil {
		return logging.Config{}, false, classifyDesktopLoggingError("回退切换桌面日志目录或参数失败", "dir", err, http.StatusBadRequest)
	}
	return prevCfg, true, nil
}

func (s *Server) finishOfflineHistoryRollback(
	w http.ResponseWriter,
	r *http.Request,
	action model.ManagementAction,
	isUndo bool,
	writeSnap localWriteSnapshot,
	histSnap settings.HistorySnapshot,
	restoredView historyEntryView,
	savedSnap settings.Snapshot,
	logSwitched bool,
) {
	backupID := s.recordOfflineRollbackHistory(r.Context(), isUndo, writeSnap.path, writeSnap.document, histSnap)

	s.settingsMod.mu.Lock()
	s.settingsMod.acceptDocumentLocked(savedSnap)
	s.settingsMod.revision++
	s.settingsMod.mu.Unlock()

	desktopSynced, pendingBroadcast := s.applyRestoredDesktopState(histSnap.Document, !logSwitched)
	view, refreshWarning := s.queryHistoryViewWithFallback(r.Context(), "离线配置回退后刷新历史列表失败")
	slog.Info("桌面离线完成配置历史原子回退",
		"action", action,
		"snapshot_id", histSnap.Entry.ID,
		"backup_snapshot_id", backupID,
		"desktop_synced", desktopSynced,
	)
	s.writeJSON(w, http.StatusOK, buildHistoryActionResponse(
		action, true, &restoredView, backupID, false, false, desktopSynced, "", view, refreshWarning,
	))
	// 严格在释放业务锁且写出 HTTP 响应后广播，与响应体 revision 对齐，避免客户端 SSE 抢跑。
	s.broadcastRestoredDesktopState(pendingBroadcast)
	s.Broadcast("settings:history", map[string]any{
		"action":   action,
		"changed":  true,
		"revision": view.Revision,
	})
}

func buildHistoryActionResponse(
	action model.ManagementAction,
	changed bool,
	restored *historyEntryView,
	backupID string,
	daemonConnected, daemonSynced, desktopSynced bool,
	generation model.RuntimeGeneration,
	view historyListResponse,
	refreshWarning string,
) historyActionResponse {
	return historyActionResponse{
		Action:                action,
		Changed:               changed,
		RestoredSnapshot:      restored,
		BackupSnapshotID:      backupID,
		DaemonConnected:       daemonConnected,
		DaemonSynced:          daemonSynced,
		DesktopSynced:         desktopSynced,
		Persisted:             true,
		Generation:            generation,
		Revision:              view.Revision,
		MaxSteps:              view.MaxSteps,
		MinSteps:              settings.MinHistoryMaxSteps,
		MaxAllowedSteps:       settings.MaxHistoryMaxSteps,
		Enabled:               view.Enabled,
		CanUndo:               view.CanUndo,
		Items:                 view.Items,
		HistoryRefreshWarning: refreshWarning,
	}
}

// applyRestoredDesktopState 将回退后的完整配置文档同步热生效到桌面端语言、主题、全局快捷键与日志管理器；
// SSE 广播载荷交由调用方在 s.writeJSON(...) 之后统一调用 broadcastRestoredDesktopState 派发。
func (s *Server) applyRestoredDesktopState(doc settings.Document, syncLogging bool) (bool, restoredDesktopBroadcast) {
	allOK := true
	lang := doc.Desktop.Language
	if lang == "" {
		lang = "system"
	}
	if s.language != nil {
		if err := s.language.SetPreference(lang); err != nil {
			slog.Warn("回退配置后同步桌面语言失败", "language", lang, "error", err)
			allOK = false
		}
	}

	theme := doc.Desktop.Theme
	if theme == "" {
		theme = "system"
	}
	if s.service != nil {
		if err := s.service.SetAppearance(theme); err != nil {
			slog.Warn("回退配置后同步共享服务主题失败", "theme", theme, "error", err)
			allOK = false
		}
	}
	if s.host != nil {
		if err := s.host.SetTheme(theme); err != nil {
			slog.Warn("回退配置后同步原生宿主主题失败", "theme", theme, "error", err)
			allOK = false
		}
	}

	broadcast := restoredDesktopBroadcast{theme: theme}
	if s.hotkeys != nil {
		broadcast.hotkeyStatuses = s.hotkeys.Sync(doc.Desktop.Hotkeys)
		broadcast.hasHotkeys = true
	}

	if syncLogging && s.logging != nil {
		if err := s.logging.Reconfigure(doc.Logging.ToLoggingConfig("desktop")); err != nil {
			slog.Warn("回退配置后同步桌面日志策略失败", "error", err)
			allOK = false
		}
	}
	effUpdate := doc.EffectiveUpdateSettings()
	s.syncOfflineUpdateConfig(effUpdate)
	broadcast.hasUpdate = true
	broadcast.updateCfg = effUpdate
	return allOK, broadcast
}

func (s *Server) broadcastRestoredDesktopState(b restoredDesktopBroadcast) {
	if b.theme != "" {
		s.Broadcast("desktop:theme", map[string]string{"theme": b.theme})
	}
	if b.hasHotkeys {
		s.Broadcast("desktop:hotkeys", b.hotkeyStatuses)
	}
	if b.hasUpdate {
		s.notifyUpdateConfigChanged(context.Background(), b.updateCfg)
	}
}
