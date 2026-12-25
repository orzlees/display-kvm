package api

import (
	"net/http"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
)

// handleRulesSave 通过共享提交流水线一键校验、保存并热重载自动化规则列表，返回刷新后的 RulesView。
func (s *Server) handleRulesSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Rules      []automation.Rule       `json:"rules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	if s.targets.hasActivePreview(r.Context()) {
		s.writeError(w, http.StatusConflict, &apiError{
			status:    http.StatusConflict,
			code:      model.CodeBackendUnavailable,
			retryable: true,
			message:   "5 秒安全预览正在运行或状态未决，请等待恢复完成后再保存规则",
		})
		return
	}
	doc, snapshot, err := s.rules.validateDraft(r.Context(), req.Generation, req.Rules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	gen := req.Generation
	if gen == "" {
		gen = snapshot.Generation
	}
	if _, _, err := s.rules.commits.executeOneClick(r.Context(), oneClickCommitOptions{
		Scope:             "rules",
		PrepareAction:     model.ManagementPrepareRules,
		Generation:        gen,
		Data:              doc,
		PrepareInvalidMsg: "后台未返回有效的规则预备回执",
		ApplyInvalidMsg:   "后台未返回匹配的规则提交回执",
		FailedFallbackMsg: "保存自动化规则失败",
		VerifyPrepare:     verifyRuleCommit,
		VerifyApply:       verifyRuleCommit,
	}); err != nil {
		s.writeError(w, 0, err)
		return
	}
	state, err := s.buildRulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleRulesPrepare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id,omitempty"`
		Rules      []automation.Rule       `json:"rules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	doc, _, err := s.rules.validateDraft(r.Context(), req.Generation, req.Rules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	resp, err := s.rules.commits.prepare(r.Context(), commitPrepareOptions{
		Scope:      "rules",
		Action:     model.ManagementPrepareRules,
		Generation: req.Generation,
		CommitID:   req.CommitID,
		Data:       doc,
		Verify:     verifyRuleCommit,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRulesApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "应用规则变更前需要明确确认"})
		return
	}
	resp, _, err := s.rules.commits.apply(r.Context(), commitApplyOptions{
		Scope:            "rules",
		ExpectedKind:     model.ManagementPrepareRules,
		Generation:       req.Generation,
		CommitID:         req.CommitID,
		VerifyPrior:      true,
		PriorConflictMsg: "规则提交状态或运行代已变化，不能重复应用",
		Verify:           verifyRuleCommit,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRulesCommitQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CommitID model.RequestID `json:"commit_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	resp, err := s.rules.commits.query(r.Context(), "rules", req.CommitID, model.ManagementPrepareRules, "后台未返回匹配的规则提交回执", verifyRuleCommit)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRulesToggle(w http.ResponseWriter, r *http.Request) {
	ruleID := r.PathValue("id")
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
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
	snapshot, _, rules, err := s.rules.loadSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化"})
		return
	}
	found := false
	for i := range rules {
		if rules[i].ID == ruleID {
			rules[i].Enabled = *req.Enabled
			found = true
			break
		}
	}
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的自动化规则"})
		return
	}
	doc, _, err := s.rules.validateDraft(r.Context(), snapshot.Generation, rules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	resp, err := s.rules.commits.prepare(r.Context(), commitPrepareOptions{
		Scope:      "rules",
		Action:     model.ManagementPrepareRules,
		Generation: snapshot.Generation,
		CommitID:   req.CommitID,
		Data:       doc,
		Verify:     verifyRuleCommit,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": resp.Generation,
		"commit":     resp.Commit,
		"rules":      rules,
	})
}

func (s *Server) handleRulesDelete(w http.ResponseWriter, r *http.Request) {
	ruleID := r.PathValue("id")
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
	snapshot, _, rules, err := s.rules.loadSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化"})
		return
	}
	filtered := make([]automation.Rule, 0, len(rules))
	found := false
	for _, item := range rules {
		if item.ID == ruleID {
			found = true
			continue
		}
		filtered = append(filtered, item)
	}
	if !found {
		s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的自动化规则"})
		return
	}
	doc, _, err := s.rules.validateDraft(r.Context(), snapshot.Generation, filtered)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	resp, err := s.rules.commits.prepare(r.Context(), commitPrepareOptions{
		Scope:      "rules",
		Action:     model.ManagementPrepareRules,
		Generation: snapshot.Generation,
		CommitID:   req.CommitID,
		Data:       doc,
		Verify:     verifyRuleCommit,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": resp.Generation,
		"commit":     resp.Commit,
		"rules":      filtered,
	})
}

func verifyRuleCommit(response model.ManagementResponse, id model.RequestID) error {
	if err := response.Validate(); err != nil {
		return err
	}
	if response.Commit == nil || response.Commit.ID != id || response.Commit.Kind != model.ManagementPrepareRules {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的规则提交回执"}
	}
	return nil
}
