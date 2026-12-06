package api

import (
	"bytes"
	"log/slog"
	"net/http"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func (s *Server) handleTargetsPrepare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Revision   *uint64                 `json:"revision,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDraftEditableLocked(req.Revision); err != nil {
		s.writeError(w, 0, err)
		return
	}
	if req.Generation != m.generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "expected_generation", message: "后台运行代已变更，草稿保留但不能直接提交，请刷新后再核对"})
		return
	}
	if err := m.draft.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	current, err := m.service.ManagementSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if current.Generation != m.generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "expected_generation", message: "后台配置在编辑期间已变更，草稿已保留"})
		return
	}
	var encoded bytes.Buffer
	if err := config.Encode(&encoded, *m.draft); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	gen := m.generation
	response, err := m.commits.prepare(r.Context(), commitPrepareOptions{
		Scope:             "targets",
		Action:            model.ManagementPrepareConfig,
		Generation:        gen,
		Data:              encoded.Bytes(),
		RequireAccepted:   true,
		CheckResponseGen:  true,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "预备提交结果未知，请查询原提交编号",
		InvalidReceiptMsg: "后台未返回有效的 accepted 预备回执",
		BeforeSend: func(commitID model.RequestID) {
			// 发送 Prepare 前先登记原 CommitID，防应答丢失时重复创建第二次提交。
			m.commit = &model.CommitStatus{
				ID:                 commitID,
				Kind:               model.ManagementPrepareConfig,
				Phase:              model.CommitUnknown,
				PreparedGeneration: gen,
			}
			m.applySent = false
		},
		Verify: func(resp model.ManagementResponse, commitID model.RequestID) error {
			if resp.Commit == nil || resp.Commit.ID != commitID || resp.Commit.Kind != model.ManagementPrepareConfig ||
				resp.Generation != gen || resp.Commit.PreparedGeneration != gen || resp.Commit.Phase != model.CommitAccepted {
				return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的 accepted 预备回执"}
			}
			return nil
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	commitCopy := *response.Commit
	m.commit = &commitCopy
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsCommitCancel(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.commit == nil {
		s.writeJSON(w, http.StatusOK, m.viewLocked())
		return
	}
	// 仅允许取消尚未发起 Apply 的 accepted 预备记录，并且 100% 保留当前草稿编辑内容不丢失。
	if m.applySent || m.commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前提交已进入应用或未知状态，不能本地取消，请先查询结果"})
		return
	}
	m.commit = nil
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsApply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CommitID   model.RequestID         `json:"commit_id"`
		Confirmed  bool                    `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if !req.Confirmed || m.commit == nil || m.applySent || m.commit.Phase != model.CommitAccepted ||
		m.commit.ID != req.CommitID || m.commit.PreparedGeneration != m.generation || req.Generation != m.generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前没有可应用的有效预备提交，请核对提交编号与确认状态"})
		return
	}
	commitID := m.commit.ID
	gen := m.generation
	response, synced, err := m.commits.apply(r.Context(), commitApplyOptions{
		Scope:             "targets",
		ExpectedKind:      model.ManagementPrepareConfig,
		Generation:        gen,
		CommitID:          commitID,
		ErrorStatus:       http.StatusServiceUnavailable,
		UnknownErrorMsg:   "应用结果未知，请查询原提交编号而非重试",
		InvalidReceiptMsg: "后台未返回匹配的提交回执",
		BeforeSend: func() {
			m.applySent = true
			m.commit = &model.CommitStatus{
				ID:                 commitID,
				Kind:               model.ManagementPrepareConfig,
				Phase:              model.CommitUnknown,
				PreparedGeneration: gen,
			}
		},
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	commitCopy := *response.Commit
	m.commit = &commitCopy
	if synced {
		m.syncTargetsFromServiceLocked(&commitCopy)
	}
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsCommitQuery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CommitID model.RequestID `json:"commit_id"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.commit == nil || req.CommitID != m.commit.ID {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "commit_id", message: "只能查询本页面登记的原提交编号"})
		return
	}
	response, err := m.commits.query(r.Context(), "targets", m.commit.ID, model.ManagementPrepareConfig, "后台未返回匹配的提交状态", nil)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	commitCopy := *response.Commit
	m.commit = &commitCopy
	if commitCopy.Saved != nil && *commitCopy.Saved && commitCopy.Effective != nil && *commitCopy.Effective && m.draft != nil {
		if cloned, err := cloneFullConfig(*m.draft); err == nil {
			m.base = cloned
		}
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

// handleTargetsSave 一键保存目标主机、屏组与按需自动补充的输入方案（auto_schemes）：
// 通过共享提交流水线在单次原子请求内执行 Validate -> PrepareConfig -> ApplyCommit -> settleHotReloadCommit -> HotReloadSync，
// 保留显示器身份与校准依据不丢失，并返回刷新后的 TargetsView。
func (s *Server) handleTargetsSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation  model.RuntimeGeneration `json:"generation,omitempty"`
		Targets     []model.Target          `json:"targets"`
		Groups      []model.Group           `json:"groups"`
		AutoSchemes []model.InputScheme     `json:"auto_schemes,omitempty"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	if m.unresolvedLocked() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未确认结果的提交，请先查询原提交编号"})
		return
	}
	snapshot, err := m.service.ManagementSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != "" && req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变更，请刷新后再保存"})
		return
	}
	baseCfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	cfg, err := cloneFullConfig(baseCfg)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, sc := range req.AutoSchemes {
		if sc.Protocol == "" {
			sc.Protocol = model.ProtocolVCP
		}
		if sc.Protocol == model.ProtocolVCP && sc.VCPCode == 0 {
			sc.VCPCode = 0x60
		}
		if err := sc.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
		replaced := false
		for i := range cfg.InputSchemes {
			if cfg.InputSchemes[i].ID == sc.ID {
				cfg.InputSchemes[i] = sc
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.InputSchemes = append(cfg.InputSchemes, sc)
		}
	}

	targets := make([]model.Target, 0, len(req.Targets))
	for _, t := range req.Targets {
		if t.ID == "" {
			id, idErr := randomTargetItemID("target")
			if idErr != nil {
				s.writeError(w, http.StatusInternalServerError, idErr)
				return
			}
			t.ID = model.TargetID(id)
		}
		inputs := append([]model.TargetInput{}, t.Inputs...)
		if inputs == nil {
			inputs = []model.TargetInput{}
		}
		t.Inputs = inputs
		targets = append(targets, t)
	}
	groups := make([]model.Group, 0, len(req.Groups))
	for _, g := range req.Groups {
		if g.ID == "" {
			id, idErr := randomTargetItemID("group")
			if idErr != nil {
				s.writeError(w, http.StatusInternalServerError, idErr)
				return
			}
			g.ID = model.GroupID(id)
		}
		ids := append([]model.DisplayID{}, g.DisplayIDs...)
		if ids == nil {
			ids = []model.DisplayID{}
		}
		g.DisplayIDs = ids
		groups = append(groups, g)
	}
	cfg.Targets = targets
	cfg.Groups = groups

	if err := cfg.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	var encoded bytes.Buffer
	if err := config.Encode(&encoded, cfg); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	applyResp, synced, err := m.commits.executeOneClick(r.Context(), oneClickCommitOptions{
		Scope:             "targets",
		PrepareAction:     model.ManagementPrepareConfig,
		Generation:        snapshot.Generation,
		Data:              encoded.Bytes(),
		PrepareConfirmed:  true,
		ApplyErrorStatus:  http.StatusServiceUnavailable,
		PrepareInvalidMsg: "后台未返回有效的预备提交回执",
		ApplyInvalidMsg:   "后台未返回匹配的应用提交回执",
		FailedFallbackMsg: "保存目标与屏组配置失败",
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if synced {
		m.syncTargetsFromServiceLocked(applyResp.Commit)
	} else if loadErr := m.loadLocked(r.Context(), false); loadErr != nil {
		slog.Warn("保存目标配置后回退加载快照失败", "error", loadErr)
	}
	m.commit = nil
	m.applySent = false
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (m *targetsModule) syncTargetsFromServiceLocked(commit *model.CommitStatus) {
	if m.service == nil {
		return
	}
	if newCfg, devGen, ok := m.service.ConfigSnapshot(); ok {
		if clonedDraft, err := cloneFullConfig(newCfg); err == nil {
			if clonedBase, err := cloneFullConfig(newCfg); err == nil {
				m.draft = &clonedDraft
				m.base = clonedBase
			}
		}
		if newGen := m.service.ManagementGeneration(); newGen != "" {
			m.generation = newGen
		} else if commit != nil && commit.EffectiveGeneration != "" {
			m.generation = commit.EffectiveGeneration
		}
		m.deviceGeneration = devGen
	}
}
