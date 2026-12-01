package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type targetsModule struct {
	mu                sync.Mutex
	service           *app.Service
	draft             *config.Config
	base              config.Config
	generation        model.RuntimeGeneration
	deviceGeneration  uint64
	revision          uint64
	commit            *model.CommitStatus
	applySent         bool
	previewID         string
	previewGeneration model.RuntimeGeneration
	preview           *model.InputPreviewStatus
	previewPending    bool
	previewUnknown    bool
	previewChecked    bool
	previewError      *presentation.Diagnostic
}

func newTargetsModule(service *app.Service) *targetsModule {
	return &targetsModule{service: service}
}

func (s *Server) registerTargetRoutes() {
	s.mux.HandleFunc("GET /api/v1/targets", s.handleTargetsGet)
	s.mux.HandleFunc("POST /api/v1/targets/reload", s.handleTargetsReload)
	s.mux.HandleFunc("POST /api/v1/targets/groups", s.handleTargetsCreateGroup)
	s.mux.HandleFunc("PUT /api/v1/targets/groups/{id}", s.handleTargetsUpdateGroup)
	s.mux.HandleFunc("DELETE /api/v1/targets/groups/{id}", s.handleTargetsDeleteGroup)
	s.mux.HandleFunc("POST /api/v1/targets/items", s.handleTargetsCreateTarget)
	s.mux.HandleFunc("PUT /api/v1/targets/items/{id}", s.handleTargetsUpdateTarget)
	s.mux.HandleFunc("DELETE /api/v1/targets/items/{id}", s.handleTargetsDeleteTarget)
	s.mux.HandleFunc("POST /api/v1/targets/validate", s.handleTargetsValidate)
	s.mux.HandleFunc("POST /api/v1/targets/discard", s.handleTargetsDiscard)
	s.mux.HandleFunc("POST /api/v1/targets/prepare", s.handleTargetsPrepare)
	s.mux.HandleFunc("POST /api/v1/targets/apply", s.handleTargetsApply)
	s.mux.HandleFunc("POST /api/v1/targets/save", s.handleTargetsSave)
	s.mux.HandleFunc("POST /api/v1/targets/commit/query", s.handleTargetsCommitQuery)
	s.mux.HandleFunc("POST /api/v1/targets/commit/cancel", s.handleTargetsCommitCancel)
	s.mux.HandleFunc("POST /api/v1/targets/preview/start", s.handleTargetsPreviewStart)
	s.mux.HandleFunc("GET /api/v1/targets/preview/status", s.handleTargetsPreviewStatus)
}

type targetPresenceView struct {
	Available  bool                     `json:"available"`
	Stale      bool                     `json:"stale"`
	Reason     string                   `json:"reason"`
	Diagnostic *presentation.Diagnostic `json:"diagnostic,omitempty"`
}

type targetCommitView struct {
	*model.CommitStatus
	CanApply  bool `json:"can_apply"`
	CanCancel bool `json:"can_cancel"`
	CanQuery  bool `json:"can_query"`
}

type targetPreviewView struct {
	SessionID string                    `json:"session_id,omitempty"`
	Active    bool                      `json:"active"`
	Unknown   bool                      `json:"unknown"`
	Pending   bool                      `json:"pending"`
	Status    *model.InputPreviewStatus `json:"status,omitempty"`
	Error     *presentation.Diagnostic  `json:"error,omitempty"`
}

type targetsStateResponse struct {
	Connected    bool                                     `json:"connected"`
	Ready        bool                                     `json:"ready"`
	Generation   model.RuntimeGeneration                  `json:"generation"`
	Revision     uint64                                   `json:"revision"`
	Dirty        bool                                     `json:"dirty"`
	CanReload    bool                                     `json:"can_reload"`
	Displays     []model.Display                          `json:"displays"`
	InputSchemes []model.InputScheme                      `json:"input_schemes"`
	Groups       []model.Group                            `json:"groups"`
	Targets      []model.Target                           `json:"targets"`
	Presence     map[model.DisplayID]targetPresenceView   `json:"presence"`
	Commit       *targetCommitView                        `json:"commit,omitempty"`
	Preview      targetPreviewView                        `json:"preview"`
}

func cloneFullConfig(cfg config.Config) (config.Config, error) {
	// 克隆完整 config.Config 而非仅拷贝分组与目标，避免保存时丢失设备身份、绑定、校准记录与输入方案。
	data, err := json.Marshal(cfg)
	if err != nil {
		return config.Config{}, err
	}
	var copied config.Config
	if err := json.Unmarshal(data, &copied); err != nil {
		return config.Config{}, err
	}
	if copied.Displays == nil {
		copied.Displays = []model.Display{}
	}
	if copied.InputSchemes == nil {
		copied.InputSchemes = []model.InputScheme{}
	}
	if copied.Groups == nil {
		copied.Groups = []model.Group{}
	}
	if copied.Targets == nil {
		copied.Targets = []model.Target{}
	}
	return copied, nil
}

func (m *targetsModule) loadLocked(ctx context.Context, reconnect bool) error {
	if m.service == nil {
		return &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"}
	}
	if reconnect || !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(ctx); err != nil {
			return err
		}
	}
	snapshot, err := m.service.ManagementSnapshot(ctx)
	if err != nil {
		return err
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		return err
	}
	draftCfg, err := cloneFullConfig(cfg)
	if err != nil {
		return err
	}
	baseCfg, err := cloneFullConfig(cfg)
	if err != nil {
		return err
	}
	m.draft = &draftCfg
	m.base = baseCfg
	m.generation = snapshot.Generation
	m.deviceGeneration = m.service.Snapshot().Generation
	m.commit = nil
	m.applySent = false
	m.revision++
	return nil
}

func (m *targetsModule) dirtyLocked() bool {
	if m.draft == nil {
		return false
	}
	if m.commit != nil && m.commit.Saved != nil && *m.commit.Saved && m.commit.Effective != nil && *m.commit.Effective {
		return false
	}
	return !reflect.DeepEqual(*m.draft, m.base)
}

func (m *targetsModule) unresolvedLocked() bool {
	if m.commit == nil {
		return false
	}
	if m.commit.Phase == model.CommitAccepted && !m.applySent {
		return false
	}
	return m.commit.Saved == nil || m.commit.Effective == nil || (m.commit.Phase != model.CommitApplied && m.commit.Phase != model.CommitFailed)
}

func (m *targetsModule) viewLocked() targetsStateResponse {
	resp := targetsStateResponse{
		Generation:   m.generation,
		Revision:     m.revision,
		Dirty:        m.dirtyLocked(),
		CanReload:    !m.unresolvedLocked(),
		Displays:     []model.Display{},
		InputSchemes: []model.InputScheme{},
		Groups:       []model.Group{},
		Targets:      []model.Target{},
		Presence:     make(map[model.DisplayID]targetPresenceView),
		Preview:      m.previewViewLocked(),
	}
	if m.service != nil {
		state := m.service.Snapshot()
		resp.Connected = state.Connected
		for _, d := range state.Displays {
			stale := !state.Connected || state.Generation != m.deviceGeneration
			resp.Presence[d.ID] = targetPresenceView{
				Available:  !stale && d.Available,
				Stale:      stale,
				Reason:     d.Reason,
				Diagnostic: d.Diagnostic,
			}
		}
	}
	if m.draft != nil {
		resp.Ready = true
		resp.Displays = append([]model.Display{}, m.draft.Displays...)
		resp.InputSchemes = append([]model.InputScheme{}, m.draft.InputSchemes...)
		resp.Groups = append([]model.Group{}, m.draft.Groups...)
		resp.Targets = append([]model.Target{}, m.draft.Targets...)
	}
	if m.commit != nil {
		commitCopy := *m.commit
		resp.Commit = &targetCommitView{
			CommitStatus: &commitCopy,
			CanApply:     !m.applySent && m.commit.Phase == model.CommitAccepted && m.commit.PreparedGeneration == m.generation,
			CanCancel:    !m.applySent && m.commit.Phase == model.CommitAccepted,
			CanQuery:     true,
		}
	}
	return resp
}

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

func (m *targetsModule) ensureDraftEditableLocked(expectedRevision *uint64) error {
	if m.draft == nil {
		return &apiError{status: http.StatusConflict, code: model.CodeDaemonUnavailable, message: "尚未读取后台配置，请先重新加载"}
	}
	if m.commit != nil {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前存在已登记的提交，请先应用、取消预备或查询结果"}
	}
	if expectedRevision != nil && *expectedRevision != m.revision {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "revision", message: "草稿版本已过期，请刷新后重试"}
	}
	return nil
}

func (s *Server) handleTargetsGet(w http.ResponseWriter, r *http.Request) {
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.service != nil && s.service.Snapshot().Connected {
		// 首次读取、已确认生效的提交落盘后，或干净草稿已落后于新运行代时自动同步后台快照，
		// 避免重连新代际后仍停留在旧 generation、stale presence 或 lockedByCommit 状态。
		appliedDone := m.commit != nil && m.commit.Phase == model.CommitApplied &&
			m.commit.Saved != nil && *m.commit.Saved &&
			m.commit.Effective != nil && *m.commit.Effective
		staleClean := m.draft != nil && !m.dirtyLocked() && m.commit == nil &&
			s.service.Snapshot().Generation != m.deviceGeneration
		if m.draft == nil || appliedDone || staleClean {
			_ = m.loadLocked(r.Context(), false)
		}
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsReload(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unresolvedLocked() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未确认结果的提交，请先查询原提交编号"})
		return
	}
	if err := m.loadLocked(r.Context(), true); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleTargetsCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision   *uint64           `json:"revision,omitempty"`
		Name       string            `json:"name"`
		DisplayIDs []model.DisplayID `json:"display_ids"`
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
	id, err := randomTargetItemID("group")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	name := req.Name
	if name == "" {
		name = s.catalog().Text("targets.new_group", nil)
	}
	ids := append([]model.DisplayID{}, req.DisplayIDs...)
	if ids == nil {
		ids = []model.DisplayID{}
	}
	m.draft.Groups = append(m.draft.Groups, model.Group{
		ID:         model.GroupID(id),
		Name:       name,
		DisplayIDs: ids,
	})
	m.revision++
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"id":    id,
		"state": m.viewLocked(),
	})
}

func (s *Server) handleTargetsUpdateGroup(w http.ResponseWriter, r *http.Request) {
	groupID := model.GroupID(r.PathValue("id"))
	var req struct {
		Revision   *uint64           `json:"revision,omitempty"`
		Name       string            `json:"name"`
		DisplayIDs []model.DisplayID `json:"display_ids"`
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
	for i := range m.draft.Groups {
		if m.draft.Groups[i].ID == groupID {
			m.draft.Groups[i].Name = req.Name
			ids := append([]model.DisplayID{}, req.DisplayIDs...)
			if ids == nil {
				ids = []model.DisplayID{}
			}
			m.draft.Groups[i].DisplayIDs = ids
			m.revision++
			s.writeJSON(w, http.StatusOK, m.viewLocked())
			return
		}
	}
	s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的屏组"})
}

func (s *Server) handleTargetsDeleteGroup(w http.ResponseWriter, r *http.Request) {
	groupID := model.GroupID(r.PathValue("id"))
	var req struct {
		Revision *uint64 `json:"revision,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDraftEditableLocked(req.Revision); err != nil {
		s.writeError(w, 0, err)
		return
	}
	for i, g := range m.draft.Groups {
		if g.ID == groupID {
			m.draft.Groups = append(m.draft.Groups[:i], m.draft.Groups[i+1:]...)
			m.revision++
			s.writeJSON(w, http.StatusOK, m.viewLocked())
			return
		}
	}
	s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的屏组"})
}

func (s *Server) handleTargetsCreateTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision *uint64             `json:"revision,omitempty"`
		Name     string              `json:"name"`
		Inputs   []model.TargetInput `json:"inputs"`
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
	id, err := randomTargetItemID("target")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	name := req.Name
	if name == "" {
		name = s.catalog().Text("targets.new_target", nil)
	}
	// 允许新建空输入映射草稿，但绝不根据品牌或顺序自动猜测端口；保存时由核心校验拒绝空目标。
	inputs := append([]model.TargetInput{}, req.Inputs...)
	if inputs == nil {
		inputs = []model.TargetInput{}
	}
	m.draft.Targets = append(m.draft.Targets, model.Target{
		ID:     model.TargetID(id),
		Name:   name,
		Inputs: inputs,
	})
	m.revision++
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"id":    id,
		"state": m.viewLocked(),
	})
}

func (s *Server) handleTargetsUpdateTarget(w http.ResponseWriter, r *http.Request) {
	targetID := model.TargetID(r.PathValue("id"))
	var req struct {
		Revision *uint64             `json:"revision,omitempty"`
		Name     string              `json:"name"`
		Inputs   []model.TargetInput `json:"inputs"`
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
	for i := range m.draft.Targets {
		if m.draft.Targets[i].ID == targetID {
			m.draft.Targets[i].Name = req.Name
			inputs := append([]model.TargetInput{}, req.Inputs...)
			if inputs == nil {
				inputs = []model.TargetInput{}
			}
			m.draft.Targets[i].Inputs = inputs
			m.revision++
			s.writeJSON(w, http.StatusOK, m.viewLocked())
			return
		}
	}
	s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的目标主机"})
}

func (s *Server) handleTargetsDeleteTarget(w http.ResponseWriter, r *http.Request) {
	targetID := model.TargetID(r.PathValue("id"))
	var req struct {
		Revision *uint64 `json:"revision,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureDraftEditableLocked(req.Revision); err != nil {
		s.writeError(w, 0, err)
		return
	}
	for i, t := range m.draft.Targets {
		if t.ID == targetID {
			m.draft.Targets = append(m.draft.Targets[:i], m.draft.Targets[i+1:]...)
			m.revision++
			s.writeJSON(w, http.StatusOK, m.viewLocked())
			return
		}
	}
	s.writeError(w, http.StatusNotFound, &apiError{status: http.StatusNotFound, code: model.CodeNotFound, field: "id", message: "未找到指定的目标主机"})
}

func (s *Server) handleTargetsValidate(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draft == nil {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeDaemonUnavailable, message: "尚未读取后台配置"})
		return
	}
	if err := m.draft.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"valid": true, "state": m.viewLocked()})
}

func (s *Server) handleTargetsDiscard(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.targets
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draft == nil {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeDaemonUnavailable, message: "尚未读取后台配置"})
		return
	}
	if m.unresolvedLocked() {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未确认提交，请先查询结果"})
		return
	}
	restored, err := cloneFullConfig(m.base)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	m.draft = &restored
	m.commit = nil
	m.applySent = false
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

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
	commitID, err := coreclient.NewCommitID(m.generation)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	// 发送 Prepare 前先登记原 CommitID，防应答丢失时重复创建第二次提交。
	m.commit = &model.CommitStatus{
		ID:                 commitID,
		Kind:               model.ManagementPrepareConfig,
		Phase:              model.CommitUnknown,
		PreparedGeneration: m.generation,
	}
	m.applySent = false
	response, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareConfig,
		ExpectedGeneration: m.generation,
		CommitID:           commitID,
		Data:               encoded.Bytes(),
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeOf(err), message: "预备提交结果未知，请查询原提交编号", cause: err})
		return
	}
	if response.Commit == nil || response.Commit.ID != commitID || response.Commit.Kind != model.ManagementPrepareConfig ||
		response.Generation != m.generation || response.Commit.PreparedGeneration != m.generation || response.Commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的 accepted 预备回执"})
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
	m.applySent = true
	m.commit = &model.CommitStatus{
		ID:                 commitID,
		Kind:               model.ManagementPrepareConfig,
		Phase:              model.CommitUnknown,
		PreparedGeneration: m.generation,
	}
	response, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: m.generation,
		CommitID:           commitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeOf(err), message: "应用结果未知，请查询原提交编号而非重试", cause: err})
		return
	}
	if response.Commit == nil || response.Commit.ID != commitID || response.Commit.Kind != model.ManagementPrepareConfig {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的提交回执"})
		return
	}
	settled, synced := settleHotReloadCommit(r.Context(), m.service, commitID, response)
	if settled.Commit != nil && settled.Commit.ID == commitID && settled.Commit.Kind == model.ManagementPrepareConfig {
		response = settled
	}
	commitCopy := *response.Commit
	m.commit = &commitCopy
	if synced {
		if newCfg, devGen, ok := m.service.ConfigSnapshot(); ok {
			if clonedDraft, err := cloneFullConfig(newCfg); err == nil {
				if clonedBase, err := cloneFullConfig(newCfg); err == nil {
					m.draft = &clonedDraft
					m.base = clonedBase
				}
			}
			if newGen := m.service.ManagementGeneration(); newGen != "" {
				m.generation = newGen
			} else if commitCopy.EffectiveGeneration != "" {
				m.generation = commitCopy.EffectiveGeneration
			}
			m.deviceGeneration = devGen
		}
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
	if !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(r.Context()); err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	response, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:   model.ManagementCommitStatus,
		CommitID: m.commit.ID,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if response.Commit == nil || response.Commit.ID != m.commit.ID || response.Commit.Kind != model.ManagementPrepareConfig {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的提交状态"})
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

func randomTargetItemID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(raw[:]), nil
}

// handleTargetsSave 一键保存目标主机、屏组与按需自动补充的输入方案（auto_schemes）：
// 内部在单次原子请求内执行 Validate -> PrepareConfig -> ApplyCommit -> settleHotReloadCommit -> HotReloadSync，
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
	commitID, err := coreclient.NewCommitID(snapshot.Generation)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	prepResp, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareConfig,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Confirmed:          true,
		Data:               encoded.Bytes(),
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if prepResp.Commit == nil || prepResp.Commit.ID != commitID || prepResp.Commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的预备提交回执"})
		return
	}
	applyResp, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if applyResp.Commit == nil || applyResp.Commit.ID != commitID {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的应用提交回执"})
		return
	}
	settled, synced := settleHotReloadCommit(r.Context(), m.service, commitID, applyResp)
	if settled.Commit != nil && settled.Commit.ID == commitID {
		applyResp = settled
	}
	if applyResp.Commit != nil && applyResp.Commit.Phase == model.CommitFailed {
		if applyResp.Commit.Error != nil {
			s.writeError(w, 0, applyResp.Commit.Error)
		} else {
			s.writeError(w, http.StatusInternalServerError, &apiError{status: http.StatusInternalServerError, code: model.CodeIO, message: "保存目标与屏组配置失败"})
		}
		return
	}
	if synced {
		if newCfg, devGen, ok := m.service.ConfigSnapshot(); ok {
			if clonedDraft, cErr := cloneFullConfig(newCfg); cErr == nil {
				if clonedBase, bErr := cloneFullConfig(newCfg); bErr == nil {
					m.draft = &clonedDraft
					m.base = clonedBase
				}
			}
			if newGen := m.service.ManagementGeneration(); newGen != "" {
				m.generation = newGen
			} else if applyResp.Commit != nil && applyResp.Commit.EffectiveGeneration != "" {
				m.generation = applyResp.Commit.EffectiveGeneration
			}
			m.deviceGeneration = devGen
		}
	} else {
		_ = m.loadLocked(r.Context(), false)
	}
	m.commit = nil
	m.applySent = false
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}
