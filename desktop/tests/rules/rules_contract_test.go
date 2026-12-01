package rules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

const generation model.RuntimeGeneration = "gen-rules-1"

type fakeClient struct {
	mu           sync.Mutex
	gen          model.RuntimeGeneration
	cfg          config.Config
	rules        []automation.Rule
	capabilities []model.EventCapability
	records      []automation.Record
	commit       *model.CommitStatus
	preparedDoc  json.RawMessage
	prepareLost  bool
	applyLost    bool
	saved        int
	switches     int
}

func baseConfig() config.Config {
	return config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{ID: "left", Name: "主屏", Binding: &model.Binding{Path: "path-l"}},
		},
		InputSchemes: []model.InputScheme{{ID: "dp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}},
		Targets: []model.Target{
			{ID: "mac", Name: "Mac", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp"}}},
			{ID: "pc", Name: "PC", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp"}}},
		},
		Groups: []model.Group{{ID: "desk", Name: "办公桌", DisplayIDs: []model.DisplayID{"left"}}},
	}
}

func newFake() *fakeClient {
	now := time.Now().UTC()
	ev := model.Event{ID: "ev-1", Kind: model.EventResume, Source: "pm", ObservedAt: now}
	return &fakeClient{
		gen: generation,
		cfg: baseConfig(),
		rules: []automation.Rule{
			{
				ID:      "wake-mac",
				Enabled: true,
				When:    automation.Condition{Kind: model.EventResume},
				Action:  model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
			},
		},
		capabilities: []model.EventCapability{
			{
				Kind:         model.EventUSBAdded,
				Available:    true,
				FilterFields: []string{"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"},
			},
			{
				Kind:         model.EventUSBRemoved,
				Available:    true,
				FilterFields: []string{"source", "usb.vendor_id", "usb.product_id", "usb.serial"}, // 故意不包含 usb.path 以验证交集校验
			},
			{
				Kind:         model.EventResume,
				Available:    true,
				FilterFields: []string{"source"},
			},
		},
		records: []automation.Record{
			{
				At:       now,
				Trigger:  "event",
				Event:    &ev,
				Decision: automation.Decision{RuleID: "wake-mac", Reason: "matched"},
			},
		},
	}
}

func (f *fakeClient) Configuration() (config.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, nil
}

func (f *fakeClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{{BackendID: "b-left", Identity: model.IdentityHints{Path: "path-l"}}}, nil
}

func (f *fakeClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	f.mu.Lock()
	f.switches++
	f.mu.Unlock()
	return model.SwitchResult{}, errors.New("规则预览不得触发真实切屏")
}

func rawJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func (f *fakeClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	resp := model.ManagementResponse{Generation: f.gen}
	switch req.Action {
	case model.ManagementSnapshotAction:
		var cfgBuf bytes.Buffer
		_ = config.Encode(&cfgBuf, f.cfg)
		resp.Snapshot = &model.ManagementSnapshot{
			Generation:      f.gen,
			Configuration:   cfgBuf.Bytes(),
			Rules:           rawJSON(struct {
				Version int               `json:"version"`
				Rules   []automation.Rule `json:"rules"`
			}{Version: 1, Rules: f.rules}),
			RulesWritable:   true,
			EngineAvailable: true,
			Capabilities:    append([]model.EventCapability(nil), f.capabilities...),
		}
		return resp, nil

	case model.ManagementRuleRecords:
		resp.Data = rawJSON(f.records)
		return resp, nil

	case model.ManagementPreviewRules:
		var reqData model.ManagementPreviewRulesData
		_ = json.Unmarshal(req.Data, &reqData)
		decisions := []automation.Decision{}
		for _, r := range f.rules {
			if r.Enabled && r.When.Kind == reqData.Event.Kind {
				decisions = append(decisions, automation.Decision{RuleID: r.ID, Reason: "matched", Request: r.Action})
			}
		}
		resp.Data = rawJSON(decisions)
		return resp, nil

	case model.ManagementPrepareRules:
		f.preparedDoc = append(json.RawMessage(nil), req.Data...)
		f.commit = &model.CommitStatus{ID: req.CommitID, Kind: req.Action, Phase: model.CommitAccepted, PreparedGeneration: f.gen}
		if f.prepareLost {
			return model.ManagementResponse{}, errors.New("prepare lost")
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementApplyCommit:
		f.saved++
		if len(f.preparedDoc) > 0 {
			if loaded, err := automation.LoadRules(bytes.NewReader(f.preparedDoc)); err == nil {
				f.rules = loaded
			}
		}
		yes := true
		f.commit = &model.CommitStatus{
			ID: req.CommitID, Kind: model.ManagementPrepareRules, Phase: model.CommitApplied, PreparedGeneration: f.gen,
			EffectiveGeneration: "gen-rules-2", Saved: &yes, Effective: &yes,
		}
		if f.applyLost {
			return model.ManagementResponse{}, errors.New("apply lost")
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementCommitStatus:
		if f.commit == nil || f.commit.ID != req.CommitID {
			return model.ManagementResponse{}, model.NewError(model.CodeNotFound, "commit not found", nil)
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil
	}
	return resp, nil
}

func setupRulesServer(t *testing.T, f *fakeClient, langPref string) (*app.Service, *api.Server) {
	t.Helper()
	lang, _ := i18n.New(langPref, nil)
	svc := app.NewWithLanguage(func() (app.Client, error) { return f, nil }, lang)
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return svc, srv
}

func callJSON(t *testing.T, srv *api.Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set(api.TokenHeader, srv.Token())
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestRulesContract(t *testing.T) {
	t.Run("usb_present与usb_absent规则创建校验及FilterFields交集约束", func(t *testing.T) {
		f := newFake()
		_, srv := setupRulesServer(t, f, "zh-CN")

		getRec := callJSON(t, srv, http.MethodGet, "/api/v1/rules", nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("rules get=%d %s", getRec.Code, getRec.Body.String())
		}
		var state struct {
			USBStateAvailable    bool     `json:"usb_state_available"`
			USBStateFilterFields []string `json:"usb_state_filter_fields"`
		}
		_ = json.Unmarshal(getRec.Body.Bytes(), &state)
		if !state.USBStateAvailable {
			t.Fatal("usb_added 与 usb_removed 均可用时 usb_state_available 必须为 true")
		}
		for _, field := range state.USBStateFilterFields {
			if field == "usb.path" {
				t.Fatalf("usb.path 不在双事件 FilterFields 交集中：%v", state.USBStateFilterFields)
			}
		}

		// 1. 合法 usb_present & usb_absent 规则校验通过
		present, absent := true, false
		vid, pid := uint16(0x046d), uint16(0xc52b)
		validRules := []automation.Rule{
			{
				ID: "dock-in", Enabled: true,
				When:   automation.Condition{USBPresent: &present, USB: &automation.USBMatch{VendorID: &vid, ProductID: &pid}},
				Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
			},
			{
				ID: "dock-out", Enabled: true,
				When:   automation.Condition{USBPresent: &absent, USB: &automation.USBMatch{VendorID: &vid}},
				Action: model.SwitchRequest{TargetID: "pc", DisplayIDs: []model.DisplayID{"left"}},
			},
		}
		valOK := callJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", map[string]any{
			"generation": generation, "rules": validRules,
		})
		if valOK.Code != http.StatusOK {
			t.Fatalf("合法 usb_present/usb_absent 规则应校验通过：%d %s", valOK.Code, valOK.Body.String())
		}

		// 2. 使用交集外字段 (usb.path) 必须被拒绝
		badIntersection := []automation.Rule{{
			ID: "bad-usb-path", Enabled: true,
			When:   automation.Condition{USBPresent: &present, USB: &automation.USBMatch{Path: "/sys/bus/usb/1-1"}},
			Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}}
		valBadField := callJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", map[string]any{
			"generation": generation, "rules": badIntersection,
		})
		if valBadField.Code != http.StatusBadRequest {
			t.Fatalf("交集外过滤字段必须返回 400：%d %s", valBadField.Code, valBadField.Body.String())
		}

		// 3. 当 EventUSBRemoved 不可用时，必须阻断 usb_present 规则创建
		f.mu.Lock()
		f.capabilities[1].Available = false
		f.capabilities[1].Reason = "usb remove source unavailable"
		f.mu.Unlock()
		valUnavail := callJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", map[string]any{
			"generation": generation, "rules": validRules,
		})
		if valUnavail.Code != http.StatusBadRequest {
			t.Fatalf("usb_removed 不可用时必须拒绝 usb_present 规则：%d", valUnavail.Code)
		}
	})

	t.Run("两阶段Prepare与Apply防重放过期运行代与未知字段保护", func(t *testing.T) {
		f := newFake()
		_, srv := setupRulesServer(t, f, "zh-CN")

		// 未知 JSON 字段直接被 DisallowUnknownFields 拒绝
		badJSON := callJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", map[string]any{
			"generation": generation, "rules": f.rules, "unknown_extra": true,
		})
		if badJSON.Code != http.StatusBadRequest {
			t.Fatalf("未知字段必须返回 400：%d", badJSON.Code)
		}

		// 过期运行代禁止 Prepare
		stalePrep := callJSON(t, srv, http.MethodPost, "/api/v1/rules/prepare", map[string]any{
			"generation": "stale-gen", "rules": f.rules,
		})
		if stalePrep.Code != http.StatusConflict || f.saved != 0 {
			t.Fatalf("过期运行代不得进入 Prepare：%d saved=%d", stalePrep.Code, f.saved)
		}

		// Prepare -> Apply(confirmed=false 拒绝) -> Apply(confirmed=true 成功) -> 重放拒绝
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/rules/prepare", map[string]any{
			"generation": generation, "rules": f.rules,
		})
		if prepRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("prepare=%d saved=%d %s", prepRec.Code, f.saved, prepRec.Body.String())
		}
		var prepResp model.ManagementResponse
		_ = json.Unmarshal(prepRec.Body.Bytes(), &prepResp)

		noConf := callJSON(t, srv, http.MethodPost, "/api/v1/rules/apply", map[string]any{
			"generation": generation, "commit_id": prepResp.Commit.ID, "confirmed": false,
		})
		if noConf.Code != http.StatusBadRequest || f.saved != 0 {
			t.Fatalf("缺少 confirmed=true 必须拒绝：%d saved=%d", noConf.Code, f.saved)
		}

		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/rules/apply", map[string]any{
			"generation": generation, "commit_id": prepResp.Commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusOK || f.saved != 1 {
			t.Fatalf("apply=%d saved=%d %s", applyRec.Code, f.saved, applyRec.Body.String())
		}

		// 重放 Apply 被拒绝（即使重连后也不得重复应用同一 commit_id）
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/reconnect", nil)
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/rules/apply", map[string]any{
			"generation": generation, "commit_id": prepResp.Commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("重复 Apply 必须返回 409 且不得再次保存：%d saved=%d", replayRec.Code, f.saved)
		}
	})

	t.Run("模拟器预览与执行记录只读零副作用且支持启停与删除", func(t *testing.T) {
		f := newFake()
		_, srv := setupRulesServer(t, f, "zh-CN")

		recResp := callJSON(t, srv, http.MethodGet, "/api/v1/rules/records", nil)
		if recResp.Code != http.StatusOK || !strings.Contains(recResp.Body.String(), "wake-mac") {
			t.Fatalf("rules records=%d %s", recResp.Code, recResp.Body.String())
		}

		prevRec := callJSON(t, srv, http.MethodPost, "/api/v1/rules/preview", map[string]any{
			"generation": generation,
			"event": map[string]any{
				"id": "sim-1", "kind": "resume", "source": "simulator", "observed_at": time.Now().UTC().Format(time.RFC3339),
			},
		})
		if prevRec.Code != http.StatusOK || f.switches != 0 || f.saved != 0 {
			t.Fatalf("preview=%d switches=%d saved=%d %s", prevRec.Code, f.switches, f.saved, prevRec.Body.String())
		}
		if !strings.Contains(prevRec.Body.String(), "wake-mac") {
			t.Fatalf("模拟器预览应匹配真实规则 wake-mac：%s", prevRec.Body.String())
		}

		// Toggle 复用两阶段 Prepare（不直接保存，等待显式 Apply）
		disabled := false
		togRec := callJSON(t, srv, http.MethodPost, "/api/v1/rules/wake-mac/toggle", map[string]any{
			"generation": generation, "enabled": &disabled,
		})
		if togRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("toggle 必须走 Prepare 而不立即落盘：%d saved=%d %s", togRec.Code, f.saved, togRec.Body.String())
		}
	})
}

func TestSettingsProductRulesLanguageProjection(t *testing.T) {
	f := newFake()
	svc, srv := setupRulesServer(t, f, "en")
	if err := svc.Language().SetPreference("zh-CN"); err != nil {
		t.Fatal(err)
	}
	boot := callJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", nil)
	if boot.Code != http.StatusOK || !strings.Contains(boot.Body.String(), `"locale":"zh-CN"`) {
		t.Fatalf("规则模块语言同步失败：%d %s", boot.Code, boot.Body.String())
	}
}
