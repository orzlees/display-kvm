package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type targetsModule struct {
	mu                sync.Mutex // 仅保护内存字段，严禁持锁执行 IPC / Reconnect / HotReloadSync
	opMu              sync.Mutex // 串行化草稿写、IPC 写与 preview/start；与 previewMu 严禁嵌套
	previewMu         sync.Mutex // 串行化 pollPreviewStatus；与 opMu 严禁嵌套
	service           *app.Service
	commits           *commitPipeline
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
	previewSeq        uint64
}

func newTargetsModule(service *app.Service, commits *commitPipeline) *targetsModule {
	return &targetsModule{service: service, commits: commits}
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
	Connected    bool                                   `json:"connected"`
	Ready        bool                                   `json:"ready"`
	Generation   model.RuntimeGeneration                `json:"generation"`
	Revision     uint64                                 `json:"revision"`
	Dirty        bool                                   `json:"dirty"`
	CanReload    bool                                   `json:"can_reload"`
	Displays     []model.Display                        `json:"displays"`
	InputSchemes []model.InputScheme                    `json:"input_schemes"`
	Groups       []model.Group                          `json:"groups"`
	Targets      []model.Target                         `json:"targets"`
	Presence     map[model.DisplayID]targetPresenceView `json:"presence"`
	Commit       *targetCommitView                      `json:"commit,omitempty"`
	Preview      targetPreviewView                      `json:"preview"`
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

type targetsSnapshotData struct {
	draft            config.Config
	base             config.Config
	generation       model.RuntimeGeneration
	deviceGeneration uint64
}

func (m *targetsModule) loadSnapshotData(ctx context.Context, reconnect bool) (targetsSnapshotData, error) {
	if m.service == nil {
		return targetsSnapshotData{}, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"}
	}
	if reconnect || !m.service.Snapshot().Connected {
		if err := m.service.Reconnect(ctx); err != nil {
			return targetsSnapshotData{}, err
		}
	}
	snapshot, err := m.service.ManagementSnapshot(ctx)
	if err != nil {
		return targetsSnapshotData{}, err
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		return targetsSnapshotData{}, err
	}
	draftCfg, err := cloneFullConfig(cfg)
	if err != nil {
		return targetsSnapshotData{}, err
	}
	baseCfg, err := cloneFullConfig(cfg)
	if err != nil {
		return targetsSnapshotData{}, err
	}
	return targetsSnapshotData{
		draft:            draftCfg,
		base:             baseCfg,
		generation:       snapshot.Generation,
		deviceGeneration: m.service.Snapshot().Generation,
	}, nil
}

func (m *targetsModule) resetPreviewLocked() {
	m.previewSeq++
	m.previewID = ""
	m.previewGeneration = ""
	m.preview = nil
	m.previewPending = false
	m.previewUnknown = false
	m.previewChecked = false
	m.previewError = nil
}

func (m *targetsModule) applySnapshotLocked(data targetsSnapshotData) {
	if (m.generation != "" && data.generation != "" && m.generation != data.generation) ||
		(m.previewGeneration != "" && data.generation != "" && m.previewGeneration != data.generation) {
		m.resetPreviewLocked()
	}
	draftCfg := data.draft
	m.draft = &draftCfg
	m.base = data.base
	m.generation = data.generation
	m.deviceGeneration = data.deviceGeneration
	m.commit = nil
	m.applySent = false
	m.revision++
}

func (s *Server) tryLockTargetsOp(w http.ResponseWriter) bool {
	if !s.targets.opMu.TryLock() {
		s.writeError(w, http.StatusConflict, &apiError{
			status:    http.StatusConflict,
			code:      model.CodeBackendUnavailable,
			retryable: true,
			message:   "目标配置正在处理其他操作，请稍后重试",
		})
		return false
	}
	return true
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
	shouldLoad := false
	var startDraftNil, appliedDone, staleClean bool
	var startRev uint64
	var startCommitID model.RequestID
	if s.service != nil {
		state := s.service.Snapshot()
		if state.Connected && !state.Busy {
			m.mu.Lock()
			// 首次读取、已确认生效的提交落盘后，或干净草稿已落后于新运行代时自动同步后台快照，
			// 避免重连新代际后仍停留在旧 generation、stale presence 或 lockedByCommit 状态。
			startDraftNil = m.draft == nil
			appliedDone = m.commit != nil && m.commit.Phase == model.CommitApplied &&
				m.commit.Saved != nil && *m.commit.Saved &&
				m.commit.Effective != nil && *m.commit.Effective
			if appliedDone {
				startCommitID = m.commit.ID
			}
			staleClean = m.draft != nil && !m.dirtyLocked() && m.commit == nil &&
				state.Generation != m.deviceGeneration
			startRev = m.revision
			shouldLoad = startDraftNil || appliedDone || staleClean
			m.mu.Unlock()
		}
	}
	if shouldLoad {
		data, err := m.loadSnapshotData(r.Context(), false)
		if err != nil {
			slog.Debug("刷新目标与屏组快照失败，返回已有视图", "error", err)
		} else {
			m.mu.Lock()
			// 写回前复核版本号与前置条件，防止慢首次加载覆盖并发 Reload、提交或草稿编辑。
			canApply := false
			switch {
			case startDraftNil:
				canApply = m.draft == nil && m.revision == startRev
			case appliedDone:
				canApply = m.commit != nil && m.commit.ID == startCommitID &&
					m.commit.Phase == model.CommitApplied && m.revision == startRev
			case staleClean:
				canApply = m.draft != nil && !m.dirtyLocked() && m.commit == nil && m.revision == startRev
			}
			if canApply {
				m.applySnapshotLocked(data)
			}
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	view := m.viewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleTargetsReload(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.targets
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
	m.mu.Lock()
	unresolved := m.unresolvedLocked()
	m.mu.Unlock()
	if unresolved {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "存在未确认结果的提交，请先查询原提交编号"})
		return
	}
	data, err := m.loadSnapshotData(r.Context(), true)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	m.mu.Lock()
	m.applySnapshotLocked(data)
	view := m.viewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, view)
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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
	if !s.tryLockTargetsOp(w) {
		return
	}
	defer m.opMu.Unlock()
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

func randomTargetItemID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(raw[:]), nil
}
