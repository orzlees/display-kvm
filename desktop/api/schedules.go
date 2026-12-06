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
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

type schedulesModule struct {
	mu         sync.Mutex
	service    *app.Service
	commits    *commitPipeline
	generation model.RuntimeGeneration
	commit     *model.CommitStatus
	applySent  bool
}

func newSchedulesModule(service *app.Service, commits *commitPipeline) *schedulesModule {
	return &schedulesModule{service: service, commits: commits}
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
