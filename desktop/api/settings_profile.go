package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func (s *Server) handleSettingsProfileNew(w http.ResponseWriter, r *http.Request) {
	s.handleSettingsProfileSave(w, r, true)
}

func (s *Server) handleSettingsProfileSaveAs(w http.ResponseWriter, r *http.Request) {
	s.handleSettingsProfileSave(w, r, false)
}

func (s *Server) handleSettingsProfileSave(w http.ResponseWriter, r *http.Request, replacingDraft bool) {
	var req struct {
		Path string `json:"path,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存配置档案前初始化加载失败", "error", err)
	}
	if !replacingDraft {
		// 另存前先只读同步磁盘最新文档，避免导出 t=0 陈旧配置丢失在线变更。
		m.reloadPersistedDocument(r.Context())
	}

	m.mu.Lock()
	backend := m.backend
	dialogs := m.dialogs
	if backend == nil {
		m.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if m.fileUnknown != "" {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次文件写入结果未知，请先重新读取文件"})
		return
	}
	candidate := m.document
	if replacingDraft {
		candidate = settings.NewDocument()
	} else if !m.documentAvailable {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidConfig, message: "当前配置文档不可用，无法另存"})
		return
	}
	currentPath := m.path
	unsaved := m.unsavedDocument
	m.mu.Unlock()

	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	targetPath := req.Path
	if dialogs != nil && targetPath == "" {
		defaultSuggestion := suggestedSettingsPath()
		suggestion := currentPath
		if suggestion == "" || unsaved || replacingDraft {
			suggestion = defaultSuggestion
		}
		if suggestion != "" && suggestion == defaultSuggestion {
			// 仅当建议路径为默认 ~/.config/displaykvm/settings.json 时预先创建目录，
			// 避免 macOS NSSavePanel / Windows cfd 因目录不存在而忽略初始目录。
			if err := os.MkdirAll(filepath.Dir(suggestion), 0o700); err != nil {
				slog.Warn("预创建默认配置目录失败，继续打开保存对话框", "dir", filepath.Dir(suggestion), "error", err)
			}
		}
		// 在锁外等待原生保存对话框，防止阻塞并发设置读取或引导接口。
		chosen, canceled, err := dialogs.SaveFile(r.Context(), suggestion)
		if err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		if canceled {
			m.mu.Lock()
			resp := m.viewLocked()
			m.mu.Unlock()
			resp.Canceled = true
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
		targetPath = chosen
	}
	if err := validateAbsoluteSettingsPath(targetPath); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	isActive, activeErr := m.isDaemonActivePath(r.Context(), targetPath)
	if activeErr != nil {
		s.writeError(w, 0, activeErr)
		return
	}
	if isActive {
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeBackendUnavailable,
			message: "后台服务正在运行并持有当前活动配置文件，请先停止后台服务或另存为其他路径",
		})
		return
	}

	existing, err := backend.ReadDocument(r.Context(), targetPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		outcome, writeErr := m.writeDocument(r.Context(), backend, targetPath, "", nil, candidate)
		m.mu.Lock()
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()
		resp.FileResult = &outcome
		if writeErr != nil {
			s.writeError(w, http.StatusConflict, writeErr)
			return
		}
		slog.Info("已创建并保存新配置文件", "path", targetPath, "new_draft", replacingDraft)
		s.writeJSON(w, http.StatusOK, resp)
		s.notifyUpdateConfigChanged(context.Background(), resp.Update)
	case err != nil:
		slog.Warn("检查目标配置文件状态失败", "path", targetPath, "error", err)
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "无法检查目标配置文件状态", cause: err})
	default:
		// 目标文件已存在时不静默覆盖：保存当前目标 Revision 供后续显式 confirm-overwrite 复核。
		m.mu.Lock()
		m.pendingPath = targetPath
		m.pendingRevision = existing.Revision
		docCopy := candidate
		m.pendingDocument = &docCopy
		existingCopy := existing.Document
		m.pendingExistingDoc = &existingCopy
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()
		resp.OverwriteRequired = true
		s.writeJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) handleSettingsProfileOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("打开配置档案前初始化加载失败", "error", err)
	}

	m.mu.Lock()
	backend := m.backend
	dialogs := m.dialogs
	if backend == nil {
		m.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if m.fileUnknown != "" {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次文件写入结果未知，请先重新读取文件"})
		return
	}
	m.mu.Unlock()

	targetPath := req.Path
	if dialogs != nil && targetPath == "" {
		chosen, canceled, err := dialogs.PickFile(r.Context(), "config")
		if err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		if canceled {
			m.mu.Lock()
			resp := m.viewLocked()
			m.mu.Unlock()
			resp.Canceled = true
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
		targetPath = chosen
	}
	if err := validateAbsoluteSettingsPath(targetPath); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	snapshot, err := backend.ReadDocument(r.Context(), targetPath)
	if err != nil {
		slog.Warn("加载所选配置文件失败", "path", targetPath, "error", err)
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeOf(err), message: "无法加载所选配置文件", cause: err})
		return
	}

	m.mu.Lock()
	m.acceptDocumentLocked(snapshot)
	m.revision++
	resp := m.viewLocked()
	m.mu.Unlock()

	s.syncDesktopLoggingOffline(snapshot.Document.Logging)
	slog.Info("已打开配置文件", "path", targetPath)
	s.writeJSON(w, http.StatusOK, resp)
	s.notifyUpdateConfigChanged(context.Background(), resp.Update)
}

func (s *Server) handleSettingsProfileConfirmOverwrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "覆盖已有配置文件需要 confirmed=true"})
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	if m.pendingPath == "" || m.pendingDocument == nil {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前没有待确认覆盖的目标文件"})
		return
	}
	targetPath := m.pendingPath
	pendingDoc := m.pendingDocument
	m.mu.Unlock()

	// 在锁外校验目标是否为后台活动路径；遇忙/超时等错误保留 m.pending* 供用户重试。
	isActive, activeErr := m.isDaemonActivePath(r.Context(), targetPath)
	if activeErr != nil {
		s.writeError(w, 0, activeErr)
		return
	}

	m.mu.Lock()
	// 重获锁后同时复核路径与待确认文档指针身份，防止并发 cancel + 同路径 save-as 造成 ABA 误覆盖。
	if m.pendingPath != targetPath || m.pendingDocument == nil || m.pendingDocument != pendingDoc {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "待确认覆盖的目标文件已变更或已取消"})
		return
	}
	if isActive {
		m.pendingPath, m.pendingRevision, m.pendingDocument, m.pendingExistingDoc = "", "", nil, nil
		m.revision++
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeBackendUnavailable,
			message: "后台服务正在运行并持有当前活动配置文件，请先停止后台服务或另存为其他路径",
		})
		return
	}
	backend := m.backend
	path, rev, doc, existingDoc := m.pendingPath, m.pendingRevision, *m.pendingDocument, m.pendingExistingDoc
	m.pendingPath, m.pendingRevision, m.pendingDocument, m.pendingExistingDoc = "", "", nil, nil
	m.mu.Unlock()

	outcome, writeErr := m.writeDocument(r.Context(), backend, path, rev, existingDoc, doc)
	m.mu.Lock()
	m.revision++
	resp := m.viewLocked()
	m.mu.Unlock()
	resp.FileResult = &outcome
	if writeErr != nil {
		s.writeError(w, http.StatusConflict, writeErr)
		return
	}
	slog.Info("已确认覆盖配置文件", "path", path)
	s.writeJSON(w, http.StatusOK, resp)
	s.notifyUpdateConfigChanged(context.Background(), resp.Update)
}

func (s *Server) handleSettingsProfileCancelOverwrite(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	m.pendingPath = ""
	m.pendingRevision = ""
	m.pendingDocument = nil
	m.pendingExistingDoc = nil
	m.revision++
	resp := m.viewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsProfileReload(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	backend := m.backend
	unknownPath := m.fileUnknown
	m.mu.Unlock()
	if backend == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if unknownPath != "" {
		snapshot, err := backend.ReadDocument(r.Context(), unknownPath)
		if errors.Is(err, os.ErrNotExist) {
			m.mu.Lock()
			m.fileUnknown = ""
			m.mu.Unlock()
		} else if err != nil {
			slog.Warn("重新读取原目标配置文件核对失败", "path", unknownPath, "error", err)
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "无法核对原目标配置文件", cause: err})
			return
		} else {
			m.mu.Lock()
			m.acceptDocumentLocked(snapshot)
			m.fileUnknown = ""
			m.mu.Unlock()
		}
	}

	err := m.refreshFromBackend(r.Context(), true, true)

	m.mu.Lock()
	m.uncertain = false
	m.pendingPath, m.pendingRevision, m.pendingDocument, m.pendingExistingDoc = "", "", nil, nil
	m.revision++
	docAvail := m.documentAvailable
	loggingCfg := m.document.Logging
	canEdit := m.canEditAnyLocked()
	resp := m.viewLocked()
	m.mu.Unlock()

	if docAvail {
		s.syncDesktopLoggingOffline(loggingCfg)
	}
	if err != nil && !canEdit {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	slog.Info("已重新加载桌面设置与配置档案", "path", resp.ConfigPath)
	s.writeJSON(w, http.StatusOK, resp)
	if docAvail {
		s.notifyUpdateConfigChanged(context.Background(), resp.Update)
	}
}

func (m *settingsModule) writeDocument(ctx context.Context, backend startup.Backend, path string, rev settings.Revision, existingDoc *settings.Document, doc settings.Document) (startup.Outcome, error) {
	m.mu.Lock()
	m.pendingPath, m.pendingRevision, m.pendingDocument, m.pendingExistingDoc = "", "", nil, nil
	m.mu.Unlock()

	var (
		res settings.SaveResult
		err error
	)
	if rev != "" && existingDoc != nil {
		res, err = m.saveDocumentWithHistory(ctx, backend, path, *existingDoc, doc, rev, "profile", true)
	} else {
		res, err = backend.SaveDocument(ctx, path, doc, rev)
	}
	outcome := startup.Outcome{Attempted: true}
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		m.mu.Lock()
		m.fileUnknown = path
		m.mu.Unlock()
		outcome.Unknown = true
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		slog.Warn("配置文件写入结果未知", "path", path, "error", err)
		return outcome, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "文件写入结果未知，请重新读取核对后再操作", cause: err}
	}
	if !*res.Saved || err != nil {
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		slog.Warn("配置文件保存失败", "path", path, "error", err)
		return outcome, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "配置文件未能保存（可能被外部修改或后台持有写锁）", cause: err}
	}
	outcome.Succeeded = true
	m.mu.Lock()
	m.acceptDocumentLocked(*res.Snapshot)
	m.mu.Unlock()
	return outcome, nil
}

func suggestedSettingsPath() string {
	// 三端（macOS / Linux / Windows）统一默认配置目录为 ~/.config/displaykvm/settings.json，
	// 仅在无法解析用户主目录时回退到系统配置目录；内部 IPC/锁/登录自启目录仍保持 os.UserConfigDir()。
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		return filepath.Join(homeDir, ".config", "displaykvm", "settings.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "displaykvm", "settings.json")
}

func validateAbsoluteSettingsPath(path string) error {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "path", message: "配置文件路径必须为有效的绝对路径"}
	}
	return nil
}
