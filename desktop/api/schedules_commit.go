package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

// handleSchedulesSave 通过共享提交流水线一键校验、保存并热重载定时日程列表，返回刷新后的 SchedulesView。
func (s *Server) handleSchedulesSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Schedules  []scheduler.Schedule    `json:"schedules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	if s.targets.hasActivePreview(r.Context()) {
		s.writeError(w, http.StatusConflict, &apiError{
			status:    http.StatusConflict,
			code:      model.CodeBackendUnavailable,
			retryable: true,
			message:   "5 秒安全预览正在运行或状态未决，请等待恢复完成后再保存日程",
		})
		return
	}
	doc, validatedSnap, err := s.schedules.validateDraft(r.Context(), req.Generation, req.Schedules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m := s.schedules
	verify := func(resp model.ManagementResponse, id model.RequestID) error {
		return verifyScheduleCommit(resp, id, validatedSnap.Generation)
	}
	applyResp, _, err := m.commits.executeOneClick(r.Context(), oneClickCommitOptions{
		Scope:             "schedules",
		PrepareAction:     model.ManagementPrepareSchedules,
		Generation:        validatedSnap.Generation,
		Data:              json.RawMessage(doc),
		ApplyErrorStatus:  http.StatusServiceUnavailable,
		PrepareInvalidMsg: "后台未返回有效的日程预备回执",
		ApplyInvalidMsg:   "后台未返回匹配的日程提交回执",
		FailedFallbackMsg: "保存定时日程失败",
		BeforePrepare: func(commitID model.RequestID) {
			m.mu.Lock()
			m.generation = validatedSnap.Generation
			m.commit = &model.CommitStatus{
				ID:                 commitID,
				Kind:               model.ManagementPrepareSchedules,
				Phase:              model.CommitUnknown,
				PreparedGeneration: validatedSnap.Generation,
			}
			m.applySent = false
			m.mu.Unlock()
		},
		BeforeApply: func(commitID model.RequestID) {
			m.mu.Lock()
			m.applySent = true
			m.mu.Unlock()
		},
		OnRejected: func(commitID model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == commitID {
				m.commit = nil
				m.applySent = false
			}
			m.mu.Unlock()
		},
		VerifyPrepare: verify,
		VerifyApply:   verify,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	if applyResp.Commit == nil || (m.commit != nil && m.commit.ID == applyResp.Commit.ID) {
		m.commit = nil
		m.applySent = false
	}
	m.mu.Unlock()

	state, err := s.buildSchedulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleSchedulesPrepare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id,omitempty"`
		Schedules  []scheduler.Schedule    `json:"schedules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	resp, err := s.schedules.prepare(r.Context(), req.Generation, req.CommitID, req.Schedules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (m *schedulesModule) prepare(ctx context.Context, generation model.RuntimeGeneration, commitID model.RequestID, schedules []scheduler.Schedule) (model.ManagementResponse, error) {
	doc, snapshot, err := m.validateDraft(ctx, generation, schedules)
	if err != nil {
		return model.ManagementResponse{}, err
	}
	response, err := m.commits.prepare(ctx, commitPrepareOptions{
		Scope:      "schedules",
		Action:     model.ManagementPrepareSchedules,
		Generation: snapshot.Generation,
		CommitID:   commitID,
		Data:       json.RawMessage(doc),
		BeforeSend: func(id model.RequestID) {
			m.mu.Lock()
			m.generation = snapshot.Generation
			m.commit = &model.CommitStatus{
				ID:                 id,
				Kind:               model.ManagementPrepareSchedules,
				Phase:              model.CommitUnknown,
				PreparedGeneration: snapshot.Generation,
			}
			m.applySent = false
			m.mu.Unlock()
		},
		OnRejected: func(id model.RequestID) {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == id {
				m.commit = nil
				m.applySent = false
			}
			m.mu.Unlock()
		},
		Verify: func(resp model.ManagementResponse, id model.RequestID) error {
			return verifyScheduleCommit(resp, id, snapshot.Generation)
		},
	})
	if err != nil {
		return model.ManagementResponse{}, err
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	m.mu.Unlock()
	return response, nil
}

func (s *Server) handleSchedulesApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "应用日程变更前需要明确确认"})
		return
	}
	m := s.schedules
	response, _, err := m.commits.apply(r.Context(), commitApplyOptions{
		Scope:            "schedules",
		ExpectedKind:     model.ManagementPrepareSchedules,
		Generation:       req.Generation,
		CommitID:         req.CommitID,
		VerifyPrior:      true,
		PriorConflictMsg: "预备提交已失效或已被应用，请刷新后核对",
		ErrorStatus:      http.StatusServiceUnavailable,
		BeforeSend: func() {
			m.mu.Lock()
			m.applySent = true
			m.commit = &model.CommitStatus{
				ID:                 req.CommitID,
				Kind:               model.ManagementPrepareSchedules,
				Phase:              model.CommitUnknown,
				PreparedGeneration: req.Generation,
			}
			m.mu.Unlock()
		},
		OnRejected: func() {
			m.mu.Lock()
			if m.commit != nil && m.commit.ID == req.CommitID {
				m.applySent = false
				m.commit = &model.CommitStatus{
					ID:                 req.CommitID,
					Kind:               model.ManagementPrepareSchedules,
					Phase:              model.CommitAccepted,
					PreparedGeneration: req.Generation,
				}
			}
			m.mu.Unlock()
		},
		Verify: func(resp model.ManagementResponse, id model.RequestID) error {
			return verifyScheduleCommit(resp, id, req.Generation)
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
	if response.Generation != "" {
		m.generation = response.Generation
	}
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleSchedulesCommitQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CommitID model.RequestID `json:"commit_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.schedules
	response, err := m.commits.query(r.Context(), "schedules", req.CommitID, model.ManagementPrepareSchedules, "后台未返回匹配的日程提交回执", func(resp model.ManagementResponse, id model.RequestID) error {
		return verifyScheduleCommit(resp, id, "")
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	commitCopy := *response.Commit
	m.mu.Lock()
	if m.commit != nil && m.commit.ID == req.CommitID {
		preparedGen := m.commit.PreparedGeneration
		sameGen := (preparedGen != "" && response.Generation == preparedGen) || (preparedGen == "" && response.Generation == m.generation)
		if commitCopy.Phase == model.CommitUnknown && commitCopy.Kind == "" && !m.applySent &&
			m.service != nil && m.service.Snapshot().Connected && sameGen {
			// 同代活连接确认未发 Apply 的预备单在后台无记录，安全解锁孤儿占位。
			m.commit = nil
			m.applySent = false
		} else {
			if commitCopy.Phase == model.CommitAccepted && sameGen {
				m.applySent = false
			}
			m.commit = &commitCopy
		}
	}
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleSchedulesToggle(w http.ResponseWriter, r *http.Request) {
	scheduleID := r.PathValue("id")
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Enabled    *bool                   `json:"enabled"`
		CommitID   model.RequestID         `json:"commit_id,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.Enabled == nil {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "enabled", message: "必须指定目标启停状态 enabled"})
		return
	}
	snapshot, _, items, _, _, _, err := s.schedules.loadState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化"})
		return
	}
	found := false
	for i := range items {
		if items[i].ID == scheduleID {
			items[i].Enabled = *req.Enabled
			found = true
			break
		}
	}
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的定时日程"})
		return
	}
	resp, err := s.schedules.prepare(r.Context(), snapshot.Generation, req.CommitID, items)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": resp.Generation,
		"commit":     resp.Commit,
		"schedules":  items,
	})
}

func (s *Server) handleSchedulesDelete(w http.ResponseWriter, r *http.Request) {
	scheduleID := r.PathValue("id")
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		CommitID   model.RequestID         `json:"commit_id,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if req.Generation == "" {
		req.Generation = model.RuntimeGeneration(r.URL.Query().Get("generation"))
	}
	snapshot, _, items, _, _, _, err := s.schedules.loadState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化"})
		return
	}
	filtered := make([]scheduler.Schedule, 0, len(items))
	found := false
	for _, item := range items {
		if item.ID == scheduleID {
			found = true
			continue
		}
		filtered = append(filtered, item)
	}
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的定时日程"})
		return
	}
	resp, err := s.schedules.prepare(r.Context(), snapshot.Generation, req.CommitID, filtered)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": resp.Generation,
		"commit":     resp.Commit,
		"schedules":  filtered,
	})
}

func verifyScheduleCommit(response model.ManagementResponse, id model.RequestID, expectedGen model.RuntimeGeneration) error {
	if err := response.Validate(); err != nil {
		return err
	}
	c := response.Commit
	// 仅在查询态（expectedGen == ""）放行后台未登记的孤儿未知提交（CommitUnknown && Kind == ""）；
	// Prepare / Apply 正式回执及任何非空错配 Kind 仍严格返回 502。
	validKind := c != nil && (c.Kind == model.ManagementPrepareSchedules ||
		(expectedGen == "" && c.Phase == model.CommitUnknown && c.Kind == ""))
	if c == nil || c.ID != id || !validKind ||
		(expectedGen != "" && c.PreparedGeneration != "" && c.PreparedGeneration != expectedGen) {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的日程提交回执"}
	}
	return nil
}
