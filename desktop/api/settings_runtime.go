package api

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type runtimePutRequest struct {
	Revision    *uint64 `json:"revision,omitempty"`
	ToolPath    *string `json:"tool_path,omitempty"`
	BusctlPath  *string `json:"busctl_path,omitempty"`
	UdevadmPath *string `json:"udevadm_path,omitempty"`
}

type runtimePatch struct {
	toolPath    *string
	busctlPath  *string
	udevadmPath *string
}

func (p runtimePatch) empty() bool {
	return p.toolPath == nil && p.busctlPath == nil && p.udevadmPath == nil
}

func applyRuntimePatch(base settings.Document, req runtimePutRequest) (settings.Document, runtimePatch) {
	candidate := base
	var patch runtimePatch
	if req.ToolPath != nil {
		v := strings.TrimSpace(*req.ToolPath)
		candidate.Runtime.ToolPath = v
		patch.toolPath = &v
	}
	if req.BusctlPath != nil {
		v := strings.TrimSpace(*req.BusctlPath)
		candidate.Runtime.BusctlPath = v
		patch.busctlPath = &v
	}
	if req.UdevadmPath != nil {
		v := strings.TrimSpace(*req.UdevadmPath)
		candidate.Runtime.UdevadmPath = v
		patch.udevadmPath = &v
	}
	return candidate, patch
}

func (s *Server) handleSettingsRuntimeGet(w http.ResponseWriter, r *http.Request) {
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("读取运行时设置前初始化状态失败", "error", err)
	}
	m.reloadPersistedDocument(r.Context())
	m.mu.Lock()
	resp := m.runtimeViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsRuntimePut(w http.ResponseWriter, r *http.Request) {
	// 仅接受运行时工具路径字段，指针语义支持局部更新而不清空未提交字段。
	var req runtimePutRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存运行时工具路径前初始化状态失败", "error", err)
	}

	writeOpts := localWriteOptions{
		expectedRevision: req.Revision,
		revisionErrMsg:   "运行时设置版本已过期，请刷新后重试",
		checkFileUnknown: true,
		fileUnknownMsg:   "配置文件上次写入结果未知，请先重新读取",
	}
	precheckOpts := writeOpts
	precheckOpts.skipRefresh = true
	snap, err := m.prepareLocalWrite(r.Context(), precheckOpts)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}

	useDaemonRPC := false
	if snap.needPersist() {
		useDaemonRPC, err = m.shouldUseDaemonSettingsRPC(r.Context(), snap.path)
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
		// 无论走在线 RPC 还是离线写盘，在锁外探测结束后均在短锁内复核 revision/fileUnknown 并重读最新快照；
		// 在线路径跳过额外磁盘读取，离线路径顺带静默刷新写基线。
		recheckOpts := writeOpts
		recheckOpts.skipRefresh = useDaemonRPC
		snap, err = m.prepareLocalWrite(r.Context(), recheckOpts)
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
	}

	candidate, patch := applyRuntimePatch(snap.document, req)
	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	if useDaemonRPC {
		if s.saveRuntimeOnline(w, r, snap, candidate, patch) {
			return
		}
		// 仅旧版后台不支持 settings_set 时才刷新写基线并回退本地保存。
		snap, err = m.prepareLocalWrite(r.Context(), writeOpts)
		if err != nil {
			s.writeError(w, 0, err)
			return
		}
		candidate, _ = applyRuntimePatch(snap.document, req)
		if err := candidate.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
	}

	s.saveRuntimeOffline(w, r, snap, candidate)
}

func (s *Server) saveRuntimeOnline(
	w http.ResponseWriter,
	r *http.Request,
	snap localWriteSnapshot,
	candidate settings.Document,
	patch runtimePatch,
) bool {
	m := s.settingsMod
	if patch.empty() {
		m.mu.Lock()
		resp := m.runtimeViewLocked()
		m.mu.Unlock()
		s.writeJSON(w, http.StatusOK, resp)
		return true
	}

	_, localGen, mgmtGen := m.daemonConnKey()
	res, err := s.service.UpdateSettings(r.Context(), model.ManagementSettingsUpdateRequest{
		ToolPath:    patch.toolPath,
		BusctlPath:  patch.busctlPath,
		UdevadmPath: patch.udevadmPath,
		Source:      "runtime",
	})
	if err != nil {
		if model.CodeOf(err) == model.CodeUnsupportedOperation {
			return false
		}
		// 在线异路径/不存在路径校验拒绝（400 CodeInvalidConfig）或忙态（409）严禁回退本地写入。
		s.writeError(w, 0, err)
		return true
	}

	m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
	refreshed := refreshPersistedSnapshot(r.Context(), snap.backend, snap.path, "后台协同更新运行时工具路径后只读刷新本地文档失败")

	m.mu.Lock()
	if refreshed != nil {
		m.acceptDocumentLocked(*refreshed)
	} else {
		m.document.Runtime = candidate.Runtime
	}
	m.revision++
	resp := m.runtimeViewLocked()
	m.mu.Unlock()

	slog.Info("已通过后台协同更新运行时工具路径", "path", snap.path)
	s.writeJSON(w, http.StatusOK, resp)
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": resp.Revision,
	})
	return true
}

func (s *Server) saveRuntimeOffline(
	w http.ResponseWriter,
	r *http.Request,
	snap localWriteSnapshot,
	candidate settings.Document,
) {
	m := s.settingsMod
	if snap.needPersist() {
		res, err := m.saveDocumentWithHistory(r.Context(), snap.backend, snap.path, snap.document, candidate, snap.documentRevision, "runtime", true)
		m.mu.Lock()
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = snap.path
			m.revision++
			m.mu.Unlock()
			slog.Warn("写入运行时工具路径结果未知", "path", snap.path, "error", err)
			s.writeError(w, http.StatusServiceUnavailable, &apiError{
				status:  http.StatusServiceUnavailable,
				code:    model.CodeIO,
				message: "运行时路径写入结果未知，请重新读取文件核对",
				cause:   err,
			})
			return
		}
		if err != nil || !*res.Saved {
			m.mu.Unlock()
			slog.Warn("写入运行时工具路径失败", "path", snap.path, "error", err)
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeOf(err),
				message: "保存运行时工具路径失败",
				cause:   err,
			})
			return
		}
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		resp := m.runtimeViewLocked()
		m.mu.Unlock()

		slog.Info("已更新并持久化运行时工具路径", "path", snap.path)
		s.writeJSON(w, http.StatusOK, resp)
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": resp.Revision,
		})
		return
	}

	m.mu.Lock()
	m.document = candidate
	m.revision++
	resp := m.runtimeViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": resp.Revision,
	})
}

func (s *Server) handleSettingsRuntimePickTool(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Field string `json:"field,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	field := strings.TrimSpace(req.Field)
	switch field {
	case "", "tool_path", "busctl_path", "udevadm_path":
	default:
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "field",
			message: "不支持的工具路径字段，仅支持 tool_path、busctl_path 或 udevadm_path",
		})
		return
	}
	dialogs := s.dialogBridge()
	if dialogs == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用原生文件选择器",
		})
		return
	}
	chosen, canceled, err := dialogs.PickFile(r.Context(), "tool")
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, runtimePickToolResponse{
		Field:    field,
		Path:     chosen,
		Canceled: canceled,
	})
}
