package api

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/desktop/views/startup"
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
	writeOpts := localWriteOptions{
		expectedRevision: req.Revision,
		revisionErrMsg:   "配置历史设置版本已过期，请刷新后重试",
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
		s.updateHistoryConfigOnline(w, r, snap, maxSteps)
		return
	}
	s.updateHistoryConfigOffline(w, r, writeOpts, maxSteps)
}

func (s *Server) updateHistoryConfigOnline(w http.ResponseWriter, r *http.Request, snap localWriteSnapshot, maxSteps int) {
	if _, err := s.service.HistorySetConfig(r.Context(), maxSteps); err != nil {
		s.writeError(w, 0, err)
		return
	}
	refreshed := refreshPersistedSnapshot(r.Context(), snap.backend, snap.path, "")
	m := s.settingsMod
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
	s.writeJSON(w, http.StatusOK, historyConfigResponse{
		historyListResponse: view,
		Persisted:           true,
		DaemonSynced:        true,
	})
	s.Broadcast("settings:history", map[string]any{"action": "config", "max_steps": maxSteps, "revision": view.Revision})
}

func (s *Server) updateHistoryConfigOffline(w http.ResponseWriter, r *http.Request, writeOpts localWriteOptions, maxSteps int) {
	m := s.settingsMod
	// 离线修改历史步数前在锁外静默刷新写基线（不递增 revision），再复核版本与未知写状态。
	snap, err := m.prepareLocalWrite(r.Context(), writeOpts)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	candidateDoc := snap.document
	candidateDoc.SetHistoryMaxSteps(maxSteps)
	if err := candidateDoc.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	persisted := false
	if snap.needPersist() {
		res, saveErr := snap.backend.SaveDocument(r.Context(), snap.path, candidateDoc, snap.documentRevision)
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.mu.Lock()
			m.fileUnknown = snap.path
			m.revision++
			m.mu.Unlock()
			s.writeError(w, http.StatusServiceUnavailable, &apiError{
				status:  http.StatusServiceUnavailable,
				code:    model.CodeIO,
				message: "配置历史步数保存结果未知，请重新读取核对",
				cause:   saveErr,
			})
			return
		}
		if saveErr != nil || !*res.Saved {
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeOf(saveErr),
				message: "保存配置历史步数失败（可能被外部修改或后台持有写锁）",
				cause:   saveErr,
			})
			return
		}
		m.mu.Lock()
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		m.mu.Unlock()
		persisted = true
		if s.canRecordLocalHistory(snap.path) {
			if _, pruneErr := s.historyStore.Prune(r.Context(), snap.path, maxSteps); pruneErr != nil {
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
	s.writeJSON(w, http.StatusOK, historyConfigResponse{
		historyListResponse: view,
		Persisted:           persisted,
	})
	s.Broadcast("settings:history", map[string]any{"action": "config", "max_steps": maxSteps, "revision": view.Revision})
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
