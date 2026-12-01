package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

type schedulesModule struct {
	mu         sync.Mutex
	service    *app.Service
	generation model.RuntimeGeneration
	commit     *model.CommitStatus
	applySent  bool
}

func newSchedulesModule(service *app.Service) *schedulesModule {
	return &schedulesModule{service: service}
}

func (s *Server) registerScheduleRoutes() {
	s.mux.HandleFunc("GET /api/v1/schedules", s.handleSchedulesGet)
	s.mux.HandleFunc("POST /api/v1/schedules/validate", s.handleSchedulesValidate)
	s.mux.HandleFunc("POST /api/v1/schedules/preview", s.handleSchedulesPreview)
	s.mux.HandleFunc("POST /api/v1/schedules/prepare", s.handleSchedulesPrepare)
	s.mux.HandleFunc("POST /api/v1/schedules/apply", s.handleSchedulesApply)
	s.mux.HandleFunc("POST /api/v1/schedules/save", s.handleSchedulesSave)
	s.mux.HandleFunc("POST /api/v1/schedules/commit/query", s.handleSchedulesCommitQuery)
	s.mux.HandleFunc("POST /api/v1/schedules/{id}/toggle", s.handleSchedulesToggle)
	s.mux.HandleFunc("DELETE /api/v1/schedules/{id}", s.handleSchedulesDelete)
}

type schedulesStateResponse struct {
	Connected     bool                       `json:"connected"`
	Generation    model.RuntimeGeneration    `json:"generation"`
	Writable      bool                       `json:"writable"`
	Schedules     []scheduler.Schedule       `json:"schedules"`
	Statuses      []scheduler.ScheduleStatus `json:"statuses"`
	Timer         model.TimerRuntimeState    `json:"timer"`
	Targets       []ruleOption               `json:"targets"`
	Groups        []ruleOption               `json:"groups"`
	Displays      []ruleOption               `json:"displays"`
	LocalTimezone string                     `json:"local_timezone"`
	Commit        *model.CommitStatus        `json:"commit,omitempty"`
}

func (m *schedulesModule) loadState(ctx context.Context) (model.ManagementSnapshot, config.Config, []scheduler.Schedule, []scheduler.ScheduleStatus, model.TimerRuntimeState, bool, error) {
	if m.service == nil {
		return model.ManagementSnapshot{}, config.Config{}, nil, nil, model.TimerRuntimeState{}, false, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		}
	}
	snapshot, err := m.service.ManagementSnapshot(ctx)
	if err != nil {
		return model.ManagementSnapshot{}, config.Config{}, nil, nil, model.TimerRuntimeState{}, false, err
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, err
	}
	response, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementSchedulesState,
		ExpectedGeneration: snapshot.Generation,
	})
	if err != nil {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, err
	}
	if response.Generation != snapshot.Generation {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "generation",
			message: "后台运行代已变化，请刷新日程",
		}
	}
	var data model.ManagementSchedulesData
	if err := model.DecodeJSON(response.Data, &data); err != nil {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, err
	}
	items, err := scheduler.LoadSchedules(bytes.NewReader(data.Document))
	if err != nil {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, err
	}
	var statusDoc struct {
		Items []scheduler.ScheduleStatus `json:"items"`
	}
	if err := model.DecodeJSON(data.Statuses, &statusDoc); err != nil || statusDoc.Items == nil {
		return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, &apiError{
			status:  http.StatusBadGateway,
			code:    model.CodeInvalidRequest,
			message: "后台日程运行状态缺少有效 items 列表",
		}
	}
	seen := make(map[string]bool, len(statusDoc.Items))
	for _, st := range statusDoc.Items {
		found := false
		for _, item := range items {
			// Schedule 含 Action *model.SwitchRequest 指针，必须使用 reflect.DeepEqual 核验同一日程文档，
			// 不能直接用 == 比较结构体指针地址。
			if reflect.DeepEqual(st.Schedule, item) {
				found = true
				break
			}
		}
		if !found || seen[st.Schedule.ID] || st.MissedPolicy == "" ||
			(st.NextTrigger != nil && (!st.Schedule.Enabled || st.NextTrigger.IsZero())) {
			return snapshot, cfg, nil, nil, model.TimerRuntimeState{}, false, &apiError{
				status:  http.StatusBadGateway,
				code:    model.CodeInvalidRequest,
				message: "后台日程运行状态与当前日程文档不一致",
			}
		}
		seen[st.Schedule.ID] = true
	}
	m.mu.Lock()
	if m.generation != snapshot.Generation {
		m.generation = snapshot.Generation
	}
	if m.commit != nil && m.commit.Phase == model.CommitApplied &&
		m.commit.PreparedGeneration != "" && m.commit.PreparedGeneration != snapshot.Generation {
		// 原日程提交已在新运行代确认生效，清空旧代际提交缓存。
		m.commit = nil
		m.applySent = false
	}
	m.mu.Unlock()
	return snapshot, cfg, items, statusDoc.Items, data.Timer, data.Writable, nil
}

func encodeSchedulesDocument(items []scheduler.Schedule) ([]byte, error) {
	if items == nil {
		items = []scheduler.Schedule{}
	}
	return json.Marshal(struct {
		Version   int                  `json:"version"`
		Schedules []scheduler.Schedule `json:"schedules"`
	}{Version: 1, Schedules: items})
}

func (s *Server) buildSchedulesState(ctx context.Context) (schedulesStateResponse, error) {
	snapshot, cfg, items, statuses, timer, writable, err := s.schedules.loadState(ctx)
	if err != nil {
		return schedulesStateResponse{}, err
	}
	s.schedules.mu.Lock()
	var commitCopy *model.CommitStatus
	if s.schedules.commit != nil {
		c := *s.schedules.commit
		commitCopy = &c
	}
	s.schedules.mu.Unlock()

	resp := schedulesStateResponse{
		Connected:     true,
		Generation:    snapshot.Generation,
		Writable:      writable,
		Schedules:     append([]scheduler.Schedule{}, items...),
		Statuses:      append([]scheduler.ScheduleStatus{}, statuses...),
		Timer:         timer,
		Targets:       []ruleOption{},
		Groups:        []ruleOption{},
		Displays:      []ruleOption{},
		LocalTimezone: localIANATimezone(),
		Commit:        commitCopy,
	}
	for _, t := range cfg.Targets {
		resp.Targets = append(resp.Targets, ruleOption{ID: string(t.ID), Name: t.Name})
	}
	for _, g := range cfg.Groups {
		resp.Groups = append(resp.Groups, ruleOption{ID: string(g.ID), Name: g.Name})
	}
	for _, d := range cfg.Displays {
		resp.Displays = append(resp.Displays, ruleOption{ID: string(d.ID), Name: d.Name})
	}
	return resp, nil
}

func (s *Server) handleSchedulesGet(w http.ResponseWriter, r *http.Request) {
	resp, err := s.buildSchedulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

// handleSchedulesSave 一键校验、保存并热重载定时日程列表，返回刷新后的 SchedulesView。
func (s *Server) handleSchedulesSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Schedules  []scheduler.Schedule    `json:"schedules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	snapshot, _, _, _, _, _, err := s.schedules.loadState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	gen := req.Generation
	if gen == "" {
		gen = snapshot.Generation
	}
	prepResp, err := s.schedules.prepare(r.Context(), gen, "", req.Schedules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if prepResp.Commit == nil || prepResp.Commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的日程预备回执"})
		return
	}
	commitID := prepResp.Commit.ID
	m := s.schedules
	m.mu.Lock()
	m.applySent = true
	m.mu.Unlock()

	applyResp, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: gen,
		CommitID:           commitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if err := verifyScheduleCommit(applyResp, commitID, gen); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	settled, _ := settleHotReloadCommit(r.Context(), m.service, commitID, applyResp)
	if err := verifyScheduleCommit(settled, commitID, gen); err == nil {
		applyResp = settled
	}
	if applyResp.Commit != nil && applyResp.Commit.Phase == model.CommitFailed {
		if applyResp.Commit.Error != nil {
			s.writeError(w, 0, applyResp.Commit.Error)
		} else {
			s.writeError(w, http.StatusInternalServerError, &apiError{status: http.StatusInternalServerError, code: model.CodeIO, message: "保存定时日程失败"})
		}
		return
	}
	m.mu.Lock()
	m.commit = nil
	m.applySent = false
	m.mu.Unlock()

	state, err := s.buildSchedulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleSchedulesValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Schedules  []scheduler.Schedule    `json:"schedules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	if _, _, err := s.schedules.validateDraft(r.Context(), req.Generation, req.Schedules); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
}

func (s *Server) handleSchedulesPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Time     string `json:"time"`
		Timezone string `json:"timezone"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	next, err := previewNextScheduleFire(req.Time, req.Timezone, time.Now())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"valid":        true,
		"time":         req.Time,
		"timezone":     req.Timezone,
		"next_trigger": next,
	})
}

func previewNextScheduleFire(hhmm, tz string, now time.Time) (time.Time, error) {
	candidate := scheduler.Schedule{ID: "preview", Enabled: true, Time: hhmm, Timezone: tz}
	if err := scheduler.ValidateSchedules([]scheduler.Schedule{candidate}); err != nil {
		return time.Time{}, err
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Time{}, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "timezone", message: "时区不可加载", cause: err}
	}
	hour, _ := strconv.Atoi(hhmm[:2])
	minute, _ := strconv.Atoi(hhmm[3:])
	localNow := now.In(loc)
	next := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)
	if !next.After(localNow) {
		next = time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, hour, minute, 0, 0, loc)
	}
	return next, nil
}

func localIANATimezone() string {
	name := time.Now().Location().String()
	if name == "" || name == "Local" {
		return "UTC"
	}
	if _, err := time.LoadLocation(name); err != nil {
		return "UTC"
	}
	return name
}

func (m *schedulesModule) validateDraft(ctx context.Context, generation model.RuntimeGeneration, schedules []scheduler.Schedule) ([]byte, model.ManagementSnapshot, error) {
	snapshot, cfg, _, _, _, writable, err := m.loadState(ctx)
	if err != nil {
		return nil, model.ManagementSnapshot{}, err
	}
	if generation != snapshot.Generation {
		return nil, snapshot, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化，请刷新日程后重试"}
	}
	if !writable {
		return nil, snapshot, &apiError{status: http.StatusConflict, code: model.CodeUnsupportedOperation, message: "当前后台日程配置为只读模式"}
	}
	doc, err := encodeSchedulesDocument(schedules)
	if err != nil {
		return nil, snapshot, err
	}
	parsed, err := scheduler.LoadSchedules(bytes.NewReader(doc))
	if err != nil {
		return nil, snapshot, err
	}
	// 同时核验直连切屏动作（Action != nil）引用的目标、屏组与逐屏映射合法性，无 Action 的事件模式保持兼容。
	if err := scheduler.ValidateSchedulesWithConfig(cfg, parsed); err != nil {
		return nil, snapshot, err
	}
	return doc, snapshot, nil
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
	if commitID == "" {
		commitID, err = coreclient.NewCommitID(snapshot.Generation)
		if err != nil {
			return model.ManagementResponse{}, err
		}
	}
	m.mu.Lock()
	m.generation = snapshot.Generation
	m.commit = &model.CommitStatus{
		ID:                 commitID,
		Kind:               model.ManagementPrepareSchedules,
		Phase:              model.CommitUnknown,
		PreparedGeneration: snapshot.Generation,
	}
	m.applySent = false
	m.mu.Unlock()

	response, err := m.service.Management(ctx, model.ManagementRequest{
		Action:             model.ManagementPrepareSchedules,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Data:               json.RawMessage(doc),
	})
	if err != nil {
		return model.ManagementResponse{}, err
	}
	if err := verifyScheduleCommit(response, commitID, snapshot.Generation); err != nil {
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
	if m.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
		return
	}
	// Apply 前先核验提交归属日程且仍处于 accepted，防止重复应用或跨页误用提交编号。
	prior, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:   model.ManagementCommitStatus,
		CommitID: req.CommitID,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if err := verifyScheduleCommit(prior, req.CommitID, req.Generation); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	if prior.Generation != req.Generation || prior.Commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "预备提交已失效或已被应用，请刷新后核对"})
		return
	}
	m.mu.Lock()
	m.applySent = true
	m.commit = &model.CommitStatus{
		ID:                 req.CommitID,
		Kind:               model.ManagementPrepareSchedules,
		Phase:              model.CommitUnknown,
		PreparedGeneration: req.Generation,
	}
	m.mu.Unlock()

	response, err := m.service.Management(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: req.Generation,
		CommitID:           req.CommitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if err := verifyScheduleCommit(response, req.CommitID, req.Generation); err != nil {
		s.writeError(w, http.StatusBadGateway, err)
		return
	}
	settled, synced := settleHotReloadCommit(r.Context(), m.service, req.CommitID, response)
	if err := verifyScheduleCommit(settled, req.CommitID, req.Generation); err == nil {
		response = settled
	}
	if synced {
		if gen := m.service.ManagementGeneration(); gen != "" {
			response.Generation = gen
		}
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
	if m.service == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"})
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
		CommitID: req.CommitID,
	})
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if response.Commit == nil || response.Commit.ID != req.CommitID || response.Commit.Kind != model.ManagementPrepareSchedules {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的日程提交回执"})
		return
	}
	m.mu.Lock()
	copyCommit := *response.Commit
	m.commit = &copyCommit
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
	if c == nil || c.ID != id || (c.Kind != "" && c.Kind != model.ManagementPrepareSchedules) ||
		(expectedGen != "" && c.PreparedGeneration != "" && c.PreparedGeneration != expectedGen) {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回匹配的日程提交回执"}
	}
	if c.Phase != model.CommitUnknown && c.Kind != model.ManagementPrepareSchedules {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "日程提交类型回执不匹配"}
	}
	return nil
}
