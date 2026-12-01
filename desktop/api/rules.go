package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/automation"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type rulesModule struct {
	service *app.Service
}

func newRulesModule(service *app.Service) *rulesModule {
	return &rulesModule{service: service}
}

func (s *Server) registerRuleRoutes() {
	s.mux.HandleFunc("GET /api/v1/rules", s.handleRulesGet)
	s.mux.HandleFunc("GET /api/v1/rules/records", s.handleRulesRecords)
	s.mux.HandleFunc("POST /api/v1/rules/validate", s.handleRulesValidate)
	s.mux.HandleFunc("POST /api/v1/rules/preview", s.handleRulesPreview)
	s.mux.HandleFunc("POST /api/v1/rules/prepare", s.handleRulesPrepare)
	s.mux.HandleFunc("POST /api/v1/rules/apply", s.handleRulesApply)
	s.mux.HandleFunc("POST /api/v1/rules/save", s.handleRulesSave)
	s.mux.HandleFunc("POST /api/v1/rules/commit/query", s.handleRulesCommitQuery)
	s.mux.HandleFunc("POST /api/v1/rules/{id}/toggle", s.handleRulesToggle)
	s.mux.HandleFunc("DELETE /api/v1/rules/{id}", s.handleRulesDelete)
}

type ruleOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type rulesStateResponse struct {
	Connected            bool                    `json:"connected"`
	Generation           model.RuntimeGeneration `json:"generation"`
	Writable             bool                    `json:"writable"`
	EngineAvailable      bool                    `json:"engine_available"`
	Rules                []automation.Rule       `json:"rules"`
	Capabilities         []model.EventCapability `json:"capabilities"`
	USBStateAvailable    bool                    `json:"usb_state_available"`
	USBStateReason       string                  `json:"usb_state_reason,omitempty"`
	USBStateFilterFields []string                `json:"usb_state_filter_fields"`
	Targets              []ruleOption            `json:"targets"`
	Groups               []ruleOption            `json:"groups"`
	Displays             []ruleOption            `json:"displays"`
	Records              []automation.Record     `json:"records"`
	RecordsError         string                  `json:"records_error,omitempty"`
}

func (m *rulesModule) loadSnapshot(ctx context.Context) (model.ManagementSnapshot, config.Config, []automation.Rule, error) {
	if m.service == nil {
		return model.ManagementSnapshot{}, config.Config{}, nil, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeDaemonUnavailable,
			message: "共享后台服务不可用",
		}
	}
	snapshot, err := m.service.ManagementSnapshot(ctx)
	if err != nil {
		return model.ManagementSnapshot{}, config.Config{}, nil, err
	}
	if err := (model.ManagementResponse{Generation: snapshot.Generation, Snapshot: &snapshot}).Validate(); err != nil {
		return snapshot, config.Config{}, nil, err
	}
	cfg, err := config.Load(bytes.NewReader(snapshot.Configuration))
	if err != nil {
		return snapshot, cfg, nil, err
	}
	rules, err := automation.LoadRules(bytes.NewReader(snapshot.Rules))
	if err == nil {
		err = automation.ValidateRules(cfg, rules)
	}
	return snapshot, cfg, rules, err
}

func (m *rulesModule) readManagementData(ctx context.Context, req model.ManagementRequest, dst any) error {
	response, err := m.service.Management(ctx, req)
	if err != nil {
		return err
	}
	if err := response.Validate(); err != nil {
		return err
	}
	if req.ExpectedGeneration != "" && response.Generation != req.ExpectedGeneration {
		return &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变更，请刷新后再读取"}
	}
	if len(response.Data) == 0 {
		return &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台响应缺少数据负载"}
	}
	return json.Unmarshal(response.Data, dst)
}

// usbStateCapability 判定 USB 状态规则（usb_present=true/false）是否可用：
// 状态规则同时依赖插入与移除事件维持准确基线，因此必须同时具备 EventUSBAdded 与 EventUSBRemoved 能力，
// 且仅允许使用二者 FilterFields 的交集字段，避免在单侧不支持的字段上构造无法收敛的状态条件。
func usbStateCapability(capabilities []model.EventCapability) (available bool, reason string, fields []string) {
	var added, removed *model.EventCapability
	for i := range capabilities {
		switch capabilities[i].Kind {
		case model.EventUSBAdded:
			added = &capabilities[i]
		case model.EventUSBRemoved:
			removed = &capabilities[i]
		}
	}
	if added == nil || removed == nil {
		return false, "当前平台未同时上报 usb_added 与 usb_removed 事件能力", []string{}
	}
	if !added.Available {
		return false, added.Reason, []string{}
	}
	if !removed.Available {
		return false, removed.Reason, []string{}
	}
	addedSet := make(map[string]bool, len(added.FilterFields))
	for _, f := range added.FilterFields {
		addedSet[f] = true
	}
	intersection := []string{}
	for _, f := range removed.FilterFields {
		if addedSet[f] {
			intersection = append(intersection, f)
		}
	}
	sort.Strings(intersection)
	return true, "", intersection
}

// validateRuleCapabilities 核验新增或修改后的事件规则与 USB 状态规则均具备真实平台能力：
// 1. 未改动的旧规则允许保留或停用，防止能力临时缺失时无法停用历史规则；
// 2. 正式开放 usb_present（含 true/false 即 usb_present 与 usb_absent）状态规则，
//    要求 EventUSBAdded 和 EventUSBRemoved 均可用且所有 USB 筛选字段落在二者 FilterFields 交集中。
func validateRuleCapabilities(capabilities []model.EventCapability, existing, rules []automation.Rule) error {
	usbAvail, usbReason, usbFields := usbStateCapability(capabilities)
	usbFieldSet := make(map[string]bool, len(usbFields))
	for _, f := range usbFields {
		usbFieldSet[f] = true
	}
	for _, rule := range rules {
		unchanged := false
		for _, old := range existing {
			if old.ID == rule.ID && reflect.DeepEqual(old.When, rule.When) && (!rule.Enabled || old.Enabled) {
				unchanged = true
				break
			}
		}
		if unchanged {
			continue
		}
		if rule.When.USBPresent != nil {
			if !usbAvail {
				return &apiError{
					status:  http.StatusBadRequest,
					code:    model.CodeUnsupportedOperation,
					field:   "when.usb_present",
					message: "当前平台不支持 USB 状态规则：" + usbReason,
				}
			}
			used := usbUsedFields(rule.When.USB)
			for field := range used {
				if !usbFieldSet[field] {
					return &apiError{
						status:  http.StatusBadRequest,
						code:    model.CodeInvalidConfig,
						field:   "when." + field,
						message: "规则 " + rule.ID + " 使用了 USB 插拔能力交集不支持的筛选字段：" + field,
					}
				}
			}
			continue
		}
		var capItem *model.EventCapability
		for i := range capabilities {
			if capabilities[i].Kind == rule.When.Kind {
				capItem = &capabilities[i]
				break
			}
		}
		if capItem == nil {
			return &apiError{
				status:  http.StatusBadRequest,
				code:    model.CodeUnsupportedOperation,
				field:   "when.kind",
				message: "规则 " + rule.ID + " 引用了当前后台未上报的事件能力",
			}
		}
		if !capItem.Available {
			return &apiError{
				status:  http.StatusBadRequest,
				code:    model.CodeUnsupportedOperation,
				field:   "when.kind",
				message: "规则 " + rule.ID + " 所依赖的事件能力当前不可用：" + capItem.Reason,
			}
		}
		allowed := make(map[string]bool, len(capItem.FilterFields))
		for _, f := range capItem.FilterFields {
			allowed[f] = true
		}
		used := map[string]bool{
			"source": rule.When.Source != "",
			"name":   rule.When.Name != "",
		}
		for field := range usbUsedFields(rule.When.USB) {
			used[field] = true
		}
		for key := range rule.When.Attributes {
			used["attributes."+key] = true
		}
		for field, present := range used {
			if present && !allowed[field] {
				return &apiError{
					status:  http.StatusBadRequest,
					code:    model.CodeInvalidConfig,
					field:   "when." + field,
					message: "规则 " + rule.ID + " 使用了事件能力不支持的筛选字段：" + field,
				}
			}
		}
	}
	return nil
}

func usbUsedFields(usb *automation.USBMatch) map[string]bool {
	used := make(map[string]bool, 4)
	if usb == nil {
		return used
	}
	if usb.VendorID != nil {
		used["usb.vendor_id"] = true
	}
	if usb.ProductID != nil {
		used["usb.product_id"] = true
	}
	if usb.Serial != "" {
		used["usb.serial"] = true
	}
	if usb.Path != "" {
		used["usb.path"] = true
	}
	return used
}

func encodeRulesDocument(rules []automation.Rule) ([]byte, error) {
	if rules == nil {
		rules = []automation.Rule{}
	}
	return json.Marshal(struct {
		Version int               `json:"version"`
		Rules   []automation.Rule `json:"rules"`
	}{Version: 1, Rules: rules})
}

func (m *rulesModule) validateDraft(ctx context.Context, generation model.RuntimeGeneration, rules []automation.Rule) ([]byte, model.ManagementSnapshot, error) {
	snapshot, cfg, existing, err := m.loadSnapshot(ctx)
	if err != nil {
		return nil, model.ManagementSnapshot{}, err
	}
	if generation != snapshot.Generation {
		return nil, snapshot, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变化，请刷新规则列表后重试"}
	}
	if !snapshot.RulesWritable {
		return nil, snapshot, &apiError{status: http.StatusConflict, code: model.CodeUnsupportedOperation, message: "当前后台规则配置为只读模式"}
	}
	doc, err := encodeRulesDocument(rules)
	if err != nil {
		return nil, snapshot, err
	}
	parsed, err := automation.LoadRules(bytes.NewReader(doc))
	if err != nil {
		return nil, snapshot, err
	}
	if err := automation.ValidateRules(cfg, parsed); err != nil {
		return nil, snapshot, err
	}
	if err := validateRuleCapabilities(snapshot.Capabilities, existing, parsed); err != nil {
		return nil, snapshot, err
	}
	return doc, snapshot, nil
}

func (s *Server) buildRulesState(ctx context.Context) (rulesStateResponse, error) {
	snapshot, cfg, rules, err := s.rules.loadSnapshot(ctx)
	if err != nil {
		return rulesStateResponse{}, err
	}
	usbAvail, usbReason, usbFields := usbStateCapability(snapshot.Capabilities)
	resp := rulesStateResponse{
		Connected:            true,
		Generation:           snapshot.Generation,
		Writable:             snapshot.RulesWritable,
		EngineAvailable:      snapshot.EngineAvailable,
		Rules:                append([]automation.Rule{}, rules...),
		Capabilities:         append([]model.EventCapability{}, snapshot.Capabilities...),
		USBStateAvailable:    usbAvail,
		USBStateReason:       usbReason,
		USBStateFilterFields: usbFields,
		Targets:              []ruleOption{},
		Groups:               []ruleOption{},
		Displays:             []ruleOption{},
		Records:              []automation.Record{},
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
	if snapshot.EngineAvailable {
		if err := s.rules.readManagementData(ctx, model.ManagementRequest{
			Action:             model.ManagementRuleRecords,
			ExpectedGeneration: snapshot.Generation,
		}, &resp.Records); err != nil {
			resp.RecordsError = err.Error()
		}
	}
	return resp, nil
}

func (s *Server) handleRulesGet(w http.ResponseWriter, r *http.Request) {
	resp, err := s.buildRulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

// handleRulesSave 一键校验、保存并热重载自动化规则列表，返回刷新后的 RulesView。
func (s *Server) handleRulesSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation,omitempty"`
		Rules      []automation.Rule       `json:"rules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	snapshot, _, _, err := s.rules.loadSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	gen := req.Generation
	if gen == "" {
		gen = snapshot.Generation
	}
	doc, _, err := s.rules.validateDraft(r.Context(), gen, req.Rules)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	commitID, err := coreclient.NewCommitID(gen)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err)
		return
	}
	prepResp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareRules,
		ExpectedGeneration: gen,
		CommitID:           commitID,
		Data:               doc,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if prepResp.Commit == nil || prepResp.Commit.Phase != model.CommitAccepted {
		s.writeError(w, http.StatusBadGateway, &apiError{status: http.StatusBadGateway, code: model.CodeInvalidRequest, message: "后台未返回有效的规则预备回执"})
		return
	}
	applyResp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: gen,
		CommitID:           commitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	settled, _ := settleHotReloadCommit(r.Context(), s.service, commitID, applyResp)
	if err := verifyRuleCommit(settled, commitID); err == nil {
		applyResp = settled
	}
	if applyResp.Commit != nil && applyResp.Commit.Phase == model.CommitFailed {
		if applyResp.Commit.Error != nil {
			s.writeError(w, 0, applyResp.Commit.Error)
		} else {
			s.writeError(w, http.StatusInternalServerError, &apiError{status: http.StatusInternalServerError, code: model.CodeIO, message: "保存自动化规则失败"})
		}
		return
	}
	state, err := s.buildRulesState(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleRulesRecords(w http.ResponseWriter, r *http.Request) {
	snapshot, _, _, err := s.rules.loadSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if !snapshot.EngineAvailable {
		s.writeJSON(w, http.StatusOK, map[string]any{
			"generation":       snapshot.Generation,
			"engine_available": false,
			"records":          []automation.Record{},
		})
		return
	}
	records := []automation.Record{}
	if err := s.rules.readManagementData(r.Context(), model.ManagementRequest{
		Action:             model.ManagementRuleRecords,
		ExpectedGeneration: snapshot.Generation,
	}, &records); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation":       snapshot.Generation,
		"engine_available": true,
		"records":          records,
	})
}

func (s *Server) handleRulesValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Rules      []automation.Rule       `json:"rules"`
	}
	if !s.decodeJSON(w, r, documentJSONMaxBytes, &req) {
		return
	}
	if _, _, err := s.rules.validateDraft(r.Context(), req.Generation, req.Rules); err != nil {
		s.writeError(w, 0, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
}

func (s *Server) handleRulesPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Event      model.Event             `json:"event"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if err := req.Event.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	snapshot, _, _, err := s.rules.loadSnapshot(r.Context())
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if req.Generation != snapshot.Generation {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "generation", message: "后台运行代已变更，请刷新后再模拟"})
		return
	}
	if !snapshot.EngineAvailable {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeBackendUnavailable, message: "自动化规则引擎当前未运行"})
		return
	}
	available := false
	for _, capItem := range snapshot.Capabilities {
		if capItem.Kind == req.Event.Kind {
			available = capItem.Available
			break
		}
	}
	if !available {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeUnsupportedOperation, field: "event.kind", message: "当前平台未启用该事件能力，无法模拟"})
		return
	}
	data, err := json.Marshal(model.ManagementPreviewRulesData{Event: req.Event})
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	decisions := []automation.Decision{}
	if err := s.rules.readManagementData(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPreviewRules,
		ExpectedGeneration: req.Generation,
		Data:               data,
	}, &decisions); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"generation": snapshot.Generation,
		"decisions":  decisions,
	})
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
	commitID := req.CommitID
	if commitID == "" {
		commitID, err = coreclient.NewCommitID(req.Generation)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	resp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareRules,
		ExpectedGeneration: req.Generation,
		CommitID:           commitID,
		Data:               doc,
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
	resp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementApplyCommit,
		ExpectedGeneration: req.Generation,
		CommitID:           req.CommitID,
		Confirmed:          true,
	})
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	settled, synced := settleHotReloadCommit(r.Context(), s.service, req.CommitID, resp)
	if err := verifyRuleCommit(settled, req.CommitID); err == nil {
		resp = settled
	}
	if synced && s.service != nil {
		if gen := s.service.ManagementGeneration(); gen != "" {
			resp.Generation = gen
		}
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
	if s.service != nil && !s.service.Snapshot().Connected {
		if err := s.service.Reconnect(r.Context()); err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	resp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:   model.ManagementCommitStatus,
		CommitID: req.CommitID,
	})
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
	commitID := req.CommitID
	if commitID == "" {
		commitID, err = coreclient.NewCommitID(snapshot.Generation)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	resp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareRules,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Data:               doc,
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
	commitID := req.CommitID
	if commitID == "" {
		commitID, err = coreclient.NewCommitID(snapshot.Generation)
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	resp, err := s.rules.manageCommit(r.Context(), model.ManagementRequest{
		Action:             model.ManagementPrepareRules,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           commitID,
		Data:               doc,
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

func (m *rulesModule) manageCommit(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	if m.service == nil {
		return model.ManagementResponse{}, &apiError{status: http.StatusServiceUnavailable, code: model.CodeDaemonUnavailable, message: "共享后台服务不可用"}
	}
	if req.Action == model.ManagementApplyCommit {
		// Apply 共用于配置、规则、校准与日程；先核实原 Commit 归属规则模块且处于 accepted，防止跨页误应用。
		prior, err := m.service.Management(ctx, model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: req.CommitID,
		})
		if err != nil {
			return model.ManagementResponse{}, err
		}
		if err := verifyRuleCommit(prior, req.CommitID); err != nil {
			return model.ManagementResponse{}, err
		}
		if prior.Generation != req.ExpectedGeneration || prior.Commit.PreparedGeneration != req.ExpectedGeneration || prior.Commit.Phase != model.CommitAccepted {
			return model.ManagementResponse{}, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "规则提交状态或运行代已变化，不能重复应用"}
		}
	}
	response, err := m.service.Management(ctx, req)
	if err != nil {
		return model.ManagementResponse{}, err
	}
	if err := verifyRuleCommit(response, req.CommitID); err != nil {
		return model.ManagementResponse{}, err
	}
	return response, nil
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
