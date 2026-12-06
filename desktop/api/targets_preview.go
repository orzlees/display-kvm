package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func (m *targetsModule) previewViewLocked() targetPreviewView {
	pv := targetPreviewView{
		SessionID: m.previewID,
		Unknown:   m.previewUnknown,
		Pending:   m.previewPending,
		Error:     m.previewError,
	}
	if m.preview != nil {
		cloned := m.preview.Clone()
		pv.Status = &cloned
		pv.Active = cloned.State == "queued" || cloned.State == "running"
	}
	return pv
}

func (s *Server) handleTargetsPreviewStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID model.TargetID `json:"target_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	// 上一次预览尚在运行或结果未知时只查询状态，绝不重复发起第二次切换预览。
	if m.previewPending || m.previewUnknown || (m.preview != nil && (m.preview.State == "queued" || m.preview.State == "running")) {
		m.queryPreviewLocked(r.Context())
		s.writeJSON(w, http.StatusOK, m.viewLocked())
		return
	}
	if !m.previewChecked {
		m.queryPreviewLocked(r.Context())
		if m.previewUnknown || (m.preview != nil && (m.preview.State == "queued" || m.preview.State == "running")) {
			s.writeJSON(w, http.StatusOK, m.viewLocked())
			return
		}
	}
	if m.dirtyLocked() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "5 秒安全预览仅支持已保存的目标，请先保存当前草稿"})
		return
	}
	snapshot, err := m.service.ManagementSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	var displays []model.DisplayID
	for _, target := range cfg.Targets {
		if target.ID == req.TargetID {
			for _, in := range target.Inputs {
				displays = append(displays, in.DisplayID)
			}
			break
		}
	}
	if len(displays) == 0 {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "target_id", message: "所选目标尚未保存或没有已映射的显示器"})
		return
	}
	reqID, err := coreclient.NewCommitID(snapshot.Generation)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	data, err := json.Marshal(model.ManagementPreviewStartData{
		Request: model.SwitchRequest{
			ID:         reqID,
			TargetID:   req.TargetID,
			DisplayIDs: displays,
		},
	})
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	m.previewID, m.preview, m.previewError = "", nil, nil
	m.previewGeneration, m.previewPending, m.previewUnknown = snapshot.Generation, true, true
	response, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPreviewStart,
		ExpectedGeneration: snapshot.Generation,
		Data:               data,
	})
	if err != nil {
		m.previewError = presentation.DiagnosticFromError(err)
		m.queryPreviewLocked(r.Context())
		s.writeJSON(w, http.StatusOK, m.viewLocked())
		return
	}
	if err := m.acceptPreviewLocked(response); err != nil {
		m.previewError = presentation.DiagnosticFromError(err)
		m.queryPreviewLocked(r.Context())
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsPreviewStatus(w http.ResponseWriter, r *http.Request) {
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if id := r.URL.Query().Get("session_id"); id != "" {
		if !model.ValidID(id) {
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "session_id", message: "预览会话编号无效"})
			return
		}
		if id != m.previewID {
			m.previewID, m.preview, m.previewGeneration = id, nil, ""
		}
	}
	m.queryPreviewLocked(r.Context())
	s.writeJSON(w, http.StatusOK, m.previewViewLocked())
}

func (m *targetsModule) queryPreviewLocked(ctx context.Context) {
	m.previewUnknown = true
	if m.service == nil {
		m.previewError = presentation.DiagnosticFromError(model.NewError(model.CodeDaemonUnavailable, "共享后台服务不可用", nil))
		return
	}
	if !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(ctx); err != nil {
			m.previewError = presentation.DiagnosticFromError(err)
			return
		}
	}
	if m.previewGeneration == "" {
		snapshot, err := m.service.ManagementSnapshot(ctx)
		if err != nil {
			m.previewError = presentation.DiagnosticFromError(err)
			return
		}
		m.previewGeneration = snapshot.Generation
	}
	response, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementPreviewStatus,
		ExpectedGeneration: m.previewGeneration,
		SessionID:          m.previewID,
	})
	if err != nil {
		m.previewError = presentation.DiagnosticFromError(err)
		return
	}
	if response.Session == nil && m.previewID == "" && !m.previewPending && response.Generation == m.previewGeneration {
		m.preview, m.previewError = nil, nil
		m.previewChecked, m.previewUnknown = true, false
		return
	}
	if err := m.acceptPreviewLocked(response); err != nil {
		m.previewError = presentation.DiagnosticFromError(err)
	}
}

func (m *targetsModule) acceptPreviewLocked(response model.ManagementResponse) error {
	if response.Session == nil || response.Session.Kind != "input_preview" ||
		response.Session.Generation != m.previewGeneration || response.Generation != m.previewGeneration ||
		!model.ValidID(response.Session.ID) || (m.previewID != "" && response.Session.ID != m.previewID) {
		return model.NewError(model.CodeInvalidRequest, "后台预览会话回执无效", nil)
	}
	m.previewID = response.Session.ID
	var status model.InputPreviewStatus
	if err := json.Unmarshal(response.Data, &status); err != nil || !validInputPreviewStatus(status) {
		return model.NewError(model.CodeInvalidRequest, "后台预览状态负载无效", err)
	}
	m.preview, m.previewError = &status, nil
	m.previewPending, m.previewUnknown, m.previewChecked = false, false, true
	return nil
}

func validInputPreviewStatus(s model.InputPreviewStatus) bool {
	switch s.State {
	case "queued", "running", "completed", "failed", "cancelled":
	default:
		return false
	}
	switch s.Phase {
	case "queued", "pre_read", "switching", "holding", "restoring", "finished":
	default:
		return false
	}
	if !model.ValidID(string(s.TargetID)) {
		return false
	}
	for _, row := range s.Displays {
		if !model.ValidID(string(row.DisplayID)) {
			return false
		}
		switch row.SwitchStatus {
		case "pending", "skipped", "verified", "unknown", "failed":
		default:
			return false
		}
		switch row.RestoreStatus {
		case "pending", "not_needed", "restored", "unknown", "failed", "conflict":
		default:
			return false
		}
	}
	return true
}
