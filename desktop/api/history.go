package api

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func (s *Server) registerHistoryRoutes() {
	s.mux.HandleFunc("GET /api/v1/settings/history", s.handleSettingsHistoryGet)
	s.mux.HandleFunc("PUT /api/v1/settings/history/config", s.handleSettingsHistoryConfigPut)
	s.mux.HandleFunc("POST /api/v1/settings/history/undo", s.handleSettingsHistoryUndo)
	s.mux.HandleFunc("POST /api/v1/settings/history/restore", s.handleSettingsHistoryRestore)
}

type historyEntryView struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Summary   string    `json:"summary"`
	Revision  string    `json:"revision"`
}

type historyListResponse struct {
	Revision        uint64             `json:"revision"`
	MaxSteps        int                `json:"max_steps"`
	MinSteps        int                `json:"min_steps"`
	MaxAllowedSteps int                `json:"max_allowed_steps"`
	Enabled         bool               `json:"enabled"`
	CanUndo         bool               `json:"can_undo"`
	DaemonConnected bool               `json:"daemon_connected"`
	ConfigPath      string             `json:"config_path,omitempty"`
	FileUnknown     bool               `json:"file_unknown"`
	Source          string             `json:"source"`
	Items           []historyEntryView `json:"items"`
}

type historyConfigResponse struct {
	historyListResponse
	Persisted    bool `json:"persisted"`
	DaemonSynced bool `json:"daemon_synced,omitempty"`
}

type historyActionResponse struct {
	Action                model.ManagementAction  `json:"action"`
	Changed               bool                    `json:"changed"`
	RestoredSnapshot      *historyEntryView       `json:"restored_snapshot,omitempty"`
	BackupSnapshotID      string                  `json:"backup_snapshot_id,omitempty"`
	DaemonConnected       bool                    `json:"daemon_connected"`
	DaemonSynced          bool                    `json:"daemon_synced,omitempty"`
	DesktopSynced         bool                    `json:"desktop_synced"`
	Persisted             bool                    `json:"persisted"`
	Generation            model.RuntimeGeneration `json:"generation,omitempty"`
	Revision              uint64                  `json:"revision"`
	MaxSteps              int                     `json:"max_steps"`
	MinSteps              int                     `json:"min_steps"`
	MaxAllowedSteps       int                     `json:"max_allowed_steps"`
	Enabled               bool                    `json:"enabled"`
	CanUndo               bool                    `json:"can_undo"`
	Items                 []historyEntryView      `json:"items"`
	HistoryRefreshWarning string                  `json:"history_refresh_warning,omitempty"`
}

func fromSettingsHistoryEntry(e settings.HistoryEntry) historyEntryView {
	return historyEntryView{
		ID:        e.ID,
		CreatedAt: e.CreatedAt.UTC(),
		Source:    e.Source,
		Summary:   e.Summary,
		Revision:  string(e.Revision),
	}
}

func fromModelHistoryEntry(e model.ManagementHistoryEntry) historyEntryView {
	return historyEntryView{
		ID:        e.ID,
		CreatedAt: e.CreatedAt.UTC(),
		Source:    e.Source,
		Summary:   e.Summary,
		Revision:  e.Revision,
	}
}

// canRecordLocalHistory 判断当前是否允许读写本地历史仓库：
// 显式注入 HistoryStore 时始终启用；使用默认用户目录仓库时仅当配置文件真实存在于磁盘才记录，
// 避免纯内存伪后端单测向宿主用户目录写入无关快照。
func (s *Server) canRecordLocalHistory(path string) bool {
	if s.historyStore == nil || strings.TrimSpace(path) == "" {
		return false
	}
	if s.historyExplicit {
		return true
	}
	_, err := os.Lstat(path)
	return err == nil
}

// saveDocumentWithHistory 统一先执行本地原子保存，确认落盘成功后再写入历史快照与执行裁剪；
// 撞锁或版本冲突等确认未保存场景零触碰 HistoryStore，避免提前驱逐最旧快照。
func (m *settingsModule) saveDocumentWithHistory(
	ctx context.Context,
	backend startup.Backend,
	savePath string,
	beforeDoc, candidateDoc settings.Document,
	docRev settings.Revision,
	source string,
	recordSnapshot bool,
) (settings.SaveResult, error) {
	res, err := backend.SaveDocument(ctx, savePath, candidateDoc, docRev)
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		return res, err
	}
	if err != nil || !*res.Saved {
		return res, err
	}
	s := m.server
	if s != nil && s.canRecordLocalHistory(savePath) {
		if recordSnapshot {
			if _, _, histErr := s.historyStore.Record(ctx, savePath, beforeDoc, candidateDoc, source, beforeDoc.EffectiveHistoryMaxSteps()); histErr != nil {
				slog.Warn("桌面本地保存成功后记录配置历史快照失败",
					"source", source,
					"path", savePath,
					"error", histErr,
				)
			}
		}
		if candidateDoc.EffectiveHistoryMaxSteps() != beforeDoc.EffectiveHistoryMaxSteps() {
			if _, pruneErr := s.historyStore.Prune(ctx, savePath, candidateDoc.EffectiveHistoryMaxSteps()); pruneErr != nil {
				slog.Warn("桌面本地保存后按新步数裁剪配置历史失败", "max_steps", candidateDoc.EffectiveHistoryMaxSteps(), "error", pruneErr)
			}
		}
	}
	return res, err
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

func (s *Server) localHistorySnapshot(ctx context.Context) (revision uint64, maxSteps int, cfgPath string, persisted bool, fileUnknown bool) {
	m := s.settingsMod
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("读取本地配置历史前初始化设置失败", "error", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision, m.document.EffectiveHistoryMaxSteps(), m.path, !m.unsavedDocument && m.path != "", m.fileUnknown != ""
}

func (s *Server) queryHistoryView(ctx context.Context) (historyListResponse, error) {
	revision, maxSteps, cfgPath, _, fileUnknown := s.localHistorySnapshot(ctx)
	connected := s.daemonConnected()
	items := []historyEntryView{}
	source := "local"

	if connected {
		daemonList, err := s.service.HistoryList(ctx)
		if err == nil {
			maxSteps = daemonList.MaxSteps
			if daemonList.SettingsPath != "" {
				cfgPath = daemonList.SettingsPath
			}
			for _, item := range daemonList.Items {
				items = append(items, fromModelHistoryEntry(item))
			}
			source = "daemon"
			return historyListResponse{
				Revision:        revision,
				MaxSteps:        maxSteps,
				MinSteps:        settings.MinHistoryMaxSteps,
				MaxAllowedSteps: settings.MaxHistoryMaxSteps,
				Enabled:         maxSteps > 0,
				CanUndo:         len(items) > 0,
				DaemonConnected: true,
				ConfigPath:      cfgPath,
				FileUnknown:     fileUnknown,
				Source:          source,
				Items:           items,
			}, nil
		}
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			return historyListResponse{}, err
		}
	}

	if s.canRecordLocalHistory(cfgPath) {
		entries, err := s.historyStore.List(cfgPath)
		if err != nil {
			return historyListResponse{}, err
		}
		for _, entry := range entries {
			items = append(items, fromSettingsHistoryEntry(entry))
		}
	}
	return historyListResponse{
		Revision:        revision,
		MaxSteps:        maxSteps,
		MinSteps:        settings.MinHistoryMaxSteps,
		MaxAllowedSteps: settings.MaxHistoryMaxSteps,
		Enabled:         maxSteps > 0,
		CanUndo:         len(items) > 0,
		DaemonConnected: connected,
		ConfigPath:      cfgPath,
		FileUnknown:     fileUnknown,
		Source:          source,
		Items:           items,
	}, nil
}

// queryHistoryViewWithFallback 在回退落盘后尝试刷新历史列表；刷新失败时以本地快照兜底并记录告警，
// 同时保证 view.Items 永远为非 nil 空切片，避免 JSON 序列化出 "items":null。
func (s *Server) queryHistoryViewWithFallback(ctx context.Context, warnMsg string) (historyListResponse, string) {
	view, viewErr := s.queryHistoryView(ctx)
	var refreshWarning string
	if viewErr != nil {
		slog.Warn(warnMsg, "error", viewErr)
		refreshWarning = viewErr.Error()
		rev, maxSteps, _, _, _ := s.localHistorySnapshot(ctx)
		if view.Revision == 0 {
			view.Revision = rev
		}
		if view.MaxSteps == 0 {
			view.MaxSteps = maxSteps
			view.Enabled = maxSteps > 0
		}
	}
	if view.Items == nil {
		view.Items = []historyEntryView{}
	}
	return view, refreshWarning
}

func (s *Server) handleSettingsHistoryGet(w http.ResponseWriter, r *http.Request) {
	view, err := s.queryHistoryView(r.Context())
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleSettingsHistoryConfigPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *uint64 `json:"revision,omitempty"`
		MaxSteps *int    `json:"max_steps"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.MaxSteps == nil {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "max_steps",
			message: "必须提供配置历史保存步数 max_steps（0–50）",
		})
		return
	}
	if err := settings.ValidateHistoryMaxSteps(*req.MaxSteps); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	maxSteps := *req.MaxSteps

	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("更新配置历史步数前初始化设置失败", "error", err)
	}
	m.mu.Lock()
	if req.Revision != nil && *req.Revision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "配置历史设置版本已过期，请刷新后重试",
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

	if s.daemonConnected() {
		backend := m.backend
		cfgPath := m.path
		m.mu.Unlock()

		if _, err := s.service.HistorySetConfig(r.Context(), maxSteps); err != nil {
			s.writeError(w, 0, err)
			return
		}
		var refreshed *settings.Snapshot
		if backend != nil && cfgPath != "" {
			if snap, readErr := backend.ReadDocument(r.Context(), cfgPath); readErr == nil {
				refreshed = &snap
			}
		}
		m.mu.Lock()
		if refreshed != nil {
			m.acceptDocumentLocked(*refreshed)
		} else {
			m.document.SetHistoryMaxSteps(maxSteps)
		}
		m.revision++
		m.mu.Unlock()

		view, err := s.queryHistoryView(r.Context())
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
		s.Broadcast("settings:history", map[string]any{"action": "config", "max_steps": maxSteps, "revision": view.Revision})
		s.writeJSON(w, http.StatusOK, historyConfigResponse{
			historyListResponse: view,
			Persisted:           true,
			DaemonSynced:        true,
		})
		return
	}

	// 离线修改历史步数前在锁外静默刷新写基线（不递增 revision），再复核版本与未知写状态。
	m.mu.Unlock()
	m.refreshWriteBaseline(r.Context())

	m.mu.Lock()
	if req.Revision != nil && *req.Revision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "配置历史设置版本已过期，请刷新后重试",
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
	beforeDoc := m.document
	candidateDoc := beforeDoc
	candidateDoc.SetHistoryMaxSteps(maxSteps)
	backend := m.backend
	needPersist := backend != nil && !m.unsavedDocument && m.path != ""
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	if err := candidateDoc.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	persisted := false
	if needPersist {
		res, err := backend.SaveDocument(r.Context(), savePath, candidateDoc, docRev)
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.mu.Lock()
			m.fileUnknown = savePath
			m.revision++
			m.mu.Unlock()
			s.writeError(w, http.StatusServiceUnavailable, &apiError{
				status:  http.StatusServiceUnavailable,
				code:    model.CodeIO,
				message: "配置历史步数保存结果未知，请重新读取核对",
				cause:   err,
			})
			return
		}
		if err != nil || !*res.Saved {
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeOf(err),
				message: "保存配置历史步数失败（可能被外部修改或后台持有写锁）",
				cause:   err,
			})
			return
		}
		m.mu.Lock()
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		m.mu.Unlock()
		persisted = true
		if s.canRecordLocalHistory(savePath) {
			if _, pruneErr := s.historyStore.Prune(r.Context(), savePath, maxSteps); pruneErr != nil {
				slog.Warn("离线更新配置历史步数后裁剪快照失败", "max_steps", maxSteps, "error", pruneErr)
			}
		}
	} else {
		m.mu.Lock()
		m.document = candidateDoc
		m.revision++
		m.mu.Unlock()
	}

	view, err := s.queryHistoryView(r.Context())
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	slog.Info("桌面配置历史保存步数已更新", "max_steps", maxSteps, "persisted", persisted)
	s.Broadcast("settings:history", map[string]any{"action": "config", "max_steps": maxSteps, "revision": view.Revision})
	s.writeJSON(w, http.StatusOK, historyConfigResponse{
		historyListResponse: view,
		Persisted:           persisted,
	})
}

func (s *Server) handleSettingsHistoryUndo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *uint64 `json:"revision,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	s.executeSettingsHistoryRollback(w, r, model.ManagementHistoryUndo, "", req.Revision)
}

func (s *Server) handleSettingsHistoryRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SnapshotID string  `json:"snapshot_id"`
		Revision   *uint64 `json:"revision,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	req.SnapshotID = strings.TrimSpace(req.SnapshotID)
	if !model.ValidID(req.SnapshotID) {
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "snapshot_id",
			message: "必须提供有效的历史快照 ID",
		})
		return
	}
	s.executeSettingsHistoryRollback(w, r, model.ManagementHistoryRestore, req.SnapshotID, req.Revision)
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
	m.mu.Lock()
	if expectedRevision != nil && *expectedRevision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "设置页面版本已过期，请刷新后重试",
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
	if s.daemonConnected() {
		backend := m.backend
		cfgPath := m.path
		m.mu.Unlock()
		s.executeOnlineHistoryRollback(w, r, action, snapshotID, backend, cfgPath)
		return
	}
	m.mu.Unlock()

	// 离线回退前在锁外静默刷新写基线（不递增 revision），避免外部改盘后触发假 409 或拿旧文档作基线。
	m.refreshWriteBaseline(r.Context())
	m.mu.Lock()
	if expectedRevision != nil && *expectedRevision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: "设置页面版本已过期，请刷新后重试",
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
	backend := m.backend
	cfgPath := m.path
	unsaved := m.unsavedDocument
	docRev := m.documentRevision
	currentDoc := m.document
	m.mu.Unlock()

	s.executeOfflineHistoryRollback(w, r, action, snapshotID, backend, cfgPath, unsaved, docRev, currentDoc)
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

	daemonSynced := !actionRes.Changed
	if resp.Commit != nil && resp.Commit.ID != "" {
		settled, synced := settleHotReloadCommit(r.Context(), s.service, resp.Commit.ID, resp)
		if settled.Commit != nil && settled.Commit.Phase == model.CommitFailed {
			if settled.Commit.Error != nil {
				s.writeError(w, 0, settled.Commit.Error)
				return
			}
			s.writeError(w, http.StatusInternalServerError, &apiError{
				status:  http.StatusInternalServerError,
				code:    model.CodeIO,
				message: "后台配置历史回退未生效",
			})
			return
		}
		if settled.Commit == nil || settled.Commit.Phase != model.CommitApplied {
			s.writeError(w, http.StatusGatewayTimeout, &apiError{
				status:    http.StatusGatewayTimeout,
				code:      model.CodeTimeout,
				message:   "后台配置历史回退仍在生效中，请稍后刷新核对",
				retryable: true,
			})
			return
		}
		if settled.Commit.EffectiveGeneration != "" {
			actionRes.Generation = settled.Commit.EffectiveGeneration
		} else if gen := s.service.ManagementGeneration(); gen != "" {
			actionRes.Generation = gen
		}
		daemonSynced = synced
	}

	// 只读重读磁盘已落盘的 settings.json，确保本地 documentRevision 及桌面偏好/快捷键/日志全部热同步。
	var restoredDoc *settings.Document
	if backend != nil && cfgPath != "" {
		if snap, readErr := backend.ReadDocument(r.Context(), cfgPath); readErr == nil {
			docCopy := snap.Document
			restoredDoc = &docCopy
			s.settingsMod.mu.Lock()
			s.settingsMod.acceptDocumentLocked(snap)
			s.settingsMod.revision++
			s.settingsMod.mu.Unlock()
		} else {
			slog.Warn("后台配置回退后只读刷新本地配置文档失败", "path", cfgPath, "error", readErr)
		}
	} else {
		s.settingsMod.mu.Lock()
		s.settingsMod.revision++
		s.settingsMod.mu.Unlock()
	}

	desktopSynced := true
	if restoredDoc != nil {
		desktopSynced = s.applyRestoredDesktopState(*restoredDoc, true)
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
	s.writeJSON(w, http.StatusOK, historyActionResponse{
		Action:                action,
		Changed:               actionRes.Changed,
		RestoredSnapshot:      restoredView,
		BackupSnapshotID:      actionRes.BackupSnapshotID,
		DaemonConnected:       true,
		DaemonSynced:          daemonSynced,
		DesktopSynced:         desktopSynced,
		Persisted:             true,
		Generation:            actionRes.Generation,
		Revision:              view.Revision,
		MaxSteps:              view.MaxSteps,
		MinSteps:              settings.MinHistoryMaxSteps,
		MaxAllowedSteps:       settings.MaxHistoryMaxSteps,
		Enabled:               view.Enabled,
		CanUndo:               view.CanUndo,
		Items:                 view.Items,
		HistoryRefreshWarning: refreshWarning,
	})
	// 严格在释放业务锁且写出 HTTP 响应后广播，与响应体 revision 对齐，避免客户端 SSE 抢跑。
	s.Broadcast("settings:history", map[string]any{
		"action":     action,
		"changed":    actionRes.Changed,
		"generation": actionRes.Generation,
		"revision":   view.Revision,
	})
}

func (s *Server) executeOfflineHistoryRollback(
	w http.ResponseWriter,
	r *http.Request,
	action model.ManagementAction,
	snapshotID string,
	backend startup.Backend,
	cfgPath string,
	unsaved bool,
	docRev settings.Revision,
	currentDoc settings.Document,
) {
	if backend == nil || unsaved || cfgPath == "" || !s.canRecordLocalHistory(cfgPath) {
		s.writeError(w, http.StatusNotFound, &apiError{
			status:  http.StatusNotFound,
			code:    model.CodeNotFound,
			message: "当前未绑定已保存的配置文件或没有可回退的历史记录",
		})
		return
	}
	isUndo := action == model.ManagementHistoryUndo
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
		s.writeError(w, 0, err)
		return
	}
	if err := snap.Document.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	restoredView := fromSettingsHistoryEntry(snap.Entry)
	same, err := settings.DocumentEqual(currentDoc, snap.Document)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if same {
		if isUndo {
			if delErr := s.historyStore.Delete(r.Context(), cfgPath, snap.Entry.ID); delErr != nil {
				slog.Warn("离线撤销消费幂等栈顶快照失败", "snapshot_id", snap.Entry.ID, "error", delErr)
			}
		}
		view, refreshWarning := s.queryHistoryViewWithFallback(r.Context(), "离线配置回退幂等返回后刷新历史列表失败")
		s.writeJSON(w, http.StatusOK, historyActionResponse{
			Action:                action,
			Changed:               false,
			RestoredSnapshot:      &restoredView,
			DaemonConnected:       false,
			DesktopSynced:         true,
			Persisted:             true,
			Revision:              view.Revision,
			MaxSteps:              view.MaxSteps,
			MinSteps:              settings.MinHistoryMaxSteps,
			MaxAllowedSteps:       settings.MaxHistoryMaxSteps,
			Enabled:               view.Enabled,
			CanUndo:               view.CanUndo,
			Items:                 view.Items,
			HistoryRefreshWarning: refreshWarning,
		})
		return
	}

	var (
		prevDesktopLogCfg logging.Config
		logSwitched       bool
	)
	if s.logging != nil && currentDoc.Logging.Effective() != snap.Document.Logging.Effective() {
		prevDesktopLogCfg = s.logging.Config()
		if err := s.logging.Reconfigure(snap.Document.Logging.ToLoggingConfig("desktop")); err != nil {
			s.writeError(w, 0, classifyDesktopLoggingError("回退切换桌面日志目录或参数失败", "dir", err, http.StatusBadRequest))
			return
		}
		logSwitched = true
	}

	// 严格先落盘再记录/消费历史，避免撞锁或版本冲突时提前驱逐最旧快照。
	res, saveErr := backend.SaveDocument(r.Context(), cfgPath, snap.Document, docRev)
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		if logSwitched {
			_ = s.logging.Reconfigure(prevDesktopLogCfg)
		}
		var unknownBackupID string
		if !isUndo && s.canRecordLocalHistory(cfgPath) {
			backupEntry, recorded, recErr := s.historyStore.Record(
				r.Context(),
				cfgPath,
				currentDoc,
				snap.Document,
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

	var backupID string
	if !isUndo {
		backupEntry, recorded, recErr := s.historyStore.Record(
			r.Context(),
			cfgPath,
			currentDoc,
			snap.Document,
			"history_restore",
			currentDoc.EffectiveHistoryMaxSteps(),
		)
		if recErr != nil {
			slog.Warn("离线回退成功后备份当前配置失败", "path", cfgPath, "error", recErr)
		} else if recorded && backupEntry != nil {
			backupID = backupEntry.ID
		}
	} else {
		if delErr := s.historyStore.Delete(r.Context(), cfgPath, snap.Entry.ID); delErr != nil {
			slog.Warn("离线撤销成功后消费历史条目失败", "snapshot_id", snap.Entry.ID, "error", delErr)
		}
	}
	if _, pruneErr := s.historyStore.Prune(r.Context(), cfgPath, snap.Document.EffectiveHistoryMaxSteps()); pruneErr != nil {
		slog.Warn("离线回退后按目标步数裁剪历史失败", "max_steps", snap.Document.EffectiveHistoryMaxSteps(), "error", pruneErr)
	}

	s.settingsMod.mu.Lock()
	s.settingsMod.acceptDocumentLocked(*res.Snapshot)
	s.settingsMod.revision++
	s.settingsMod.mu.Unlock()

	desktopSynced := s.applyRestoredDesktopState(snap.Document, !logSwitched)
	view, refreshWarning := s.queryHistoryViewWithFallback(r.Context(), "离线配置回退后刷新历史列表失败")
	slog.Info("桌面离线完成配置历史原子回退",
		"action", action,
		"snapshot_id", snap.Entry.ID,
		"backup_snapshot_id", backupID,
		"desktop_synced", desktopSynced,
	)
	s.writeJSON(w, http.StatusOK, historyActionResponse{
		Action:                action,
		Changed:               true,
		RestoredSnapshot:      &restoredView,
		BackupSnapshotID:      backupID,
		DaemonConnected:       false,
		DesktopSynced:         desktopSynced,
		Persisted:             true,
		Revision:              view.Revision,
		MaxSteps:              view.MaxSteps,
		MinSteps:              settings.MinHistoryMaxSteps,
		MaxAllowedSteps:       settings.MaxHistoryMaxSteps,
		Enabled:               view.Enabled,
		CanUndo:               view.CanUndo,
		Items:                 view.Items,
		HistoryRefreshWarning: refreshWarning,
	})
	// 严格在释放业务锁且写出 HTTP 响应后广播，与响应体 revision 对齐，避免客户端 SSE 抢跑。
	s.Broadcast("settings:history", map[string]any{
		"action":   action,
		"changed":  true,
		"revision": view.Revision,
	})
}

// applyRestoredDesktopState 将回退后的完整配置文档同步热生效到桌面端语言、主题、全局快捷键与日志管理器。
func (s *Server) applyRestoredDesktopState(doc settings.Document, syncLogging bool) bool {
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
	s.Broadcast("desktop:theme", map[string]string{"theme": theme})

	if s.hotkeys != nil {
		statuses := s.hotkeys.Sync(doc.Desktop.Hotkeys)
		s.Broadcast("desktop:hotkeys", statuses)
	}

	if syncLogging && s.logging != nil {
		if err := s.logging.Reconfigure(doc.Logging.ToLoggingConfig("desktop")); err != nil {
			slog.Warn("回退配置后同步桌面日志策略失败", "error", err)
			allOK = false
		}
	}
	return allOK
}
