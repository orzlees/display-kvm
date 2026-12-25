package automation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
)

func testConfig() config.Config {
	return config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "left"}, {ID: "right"}},
		InputSchemes: []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}},
		Targets: []model.Target{
			{ID: "self", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}, {DisplayID: "right", SchemeID: "hdmi"}}},
			{ID: "other", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}}},
		},
		Groups: []model.Group{{ID: "desk", DisplayIDs: []model.DisplayID{"left", "right"}}},
	}
}

func customRule(id string) Rule {
	return Rule{ID: id, Enabled: true, When: Condition{Kind: model.EventCustom, Name: "dock"}, Action: model.SwitchRequest{TargetID: "self"}}
}

func TestLoadRulesUsesStrictBoundedDecoder(t *testing.T) {
	valid := `{"version":1,"rules":[{"id":"dock","enabled":true,"when":{"kind":"custom","name":"dock","attributes":{"role":"owner"}},"action":{"target_id":"self","display_ids":["left"]}}]}`
	rules, err := LoadRules(strings.NewReader(valid))
	if err != nil || len(rules) != 1 || rules[0].When.Attributes["role"] != "owner" {
		t.Fatalf("有效规则无法加载: %v %#v", err, rules)
	}
	if err := ValidateRules(testConfig(), rules); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"unknown":       strings.Replace(valid, `"enabled":true`, `"enabled":true,"enabeld":true`, 1),
		"duplicate":     strings.Replace(valid, `"version":1`, `"version":1,"version":1`, 1),
		"trailing":      valid + `{}`,
		"null":          `null`,
		"version":       `{"version":2,"rules":[]}`,
		"missing_rules": `{"version":1}`,
		"null_rules":    `{"version":1,"rules":null}`,
		"oversize":      strings.Repeat(" ", config.MaxConfigBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadRules(strings.NewReader(text)); err == nil {
				t.Fatal("非法规则文件未拒绝")
			}
		})
	}
	if _, err := LoadRules(nil); err == nil {
		t.Fatal("空读取器未拒绝")
	}
	if rules, err := LoadRules(strings.NewReader(`{"version":1,"rules":[]}`)); err != nil || len(rules) != 0 {
		t.Fatalf("显式空规则应可表示关闭: %v", err)
	}
	failure := errors.New("read failed")
	if _, err := LoadRules(errorReader{failure}); !errors.Is(err, failure) || model.CodeOf(err) != model.CodeIO {
		t.Fatalf("读取根因丢失: %v", err)
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

var _ io.Reader = errorReader{}

func TestValidateRulesRejectsUnsafeConditionsAndReferences(t *testing.T) {
	for name, change := range map[string]func(*Rule){
		"id":                func(r *Rule) { r.ID = "bad id" },
		"duration":          func(r *Rule) { r.DebounceMillis = -1 },
		"overflow":          func(r *Rule) { r.CooldownMillis = 1<<63 - 1 },
		"action_id":         func(r *Rule) { r.Action.ID = "reused" },
		"missing_target":    func(r *Rule) { r.Action.TargetID = "missing" },
		"missing_display":   func(r *Rule) { r.Action.DisplayIDs = []model.DisplayID{"missing"} },
		"unmapped_display":  func(r *Rule) { r.Action.TargetID = "other"; r.Action.DisplayIDs = []model.DisplayID{"right"} },
		"unmapped_group":    func(r *Rule) { r.Action.TargetID = "other"; r.Action.GroupID = "desk" },
		"mixed_selection":   func(r *Rule) { r.Action.GroupID = "desk"; r.Action.DisplayIDs = []model.DisplayID{"left"} },
		"unknown_kind":      func(r *Rule) { r.When.Kind = "login" },
		"unnamed_custom":    func(r *Rule) { r.When.Name = "" },
		"mixed_state_event": func(r *Rule) { v := true; r.When.USBPresent = &v },
		"state_source": func(r *Rule) {
			v := true
			r.When = Condition{USBPresent: &v, Source: "linux", USB: &USBMatch{Path: "dock"}}
		},
		"usb_without_filter": func(r *Rule) { r.When = Condition{Kind: model.EventUSBAdded} },
		"usb_on_custom":      func(r *Rule) { r.When.USB = &USBMatch{Path: "dock"} },
		"attribute_key":      func(r *Rule) { r.When.Attributes = map[string]string{"bad key": "x"} },
	} {
		t.Run(name, func(t *testing.T) {
			rule := customRule("rule")
			change(&rule)
			if err := ValidateRules(testConfig(), []Rule{rule}); err == nil {
				t.Fatal("非法规则未拒绝")
			}
		})
	}
	if err := ValidateRules(testConfig(), []Rule{customRule("same"), customRule("same")}); err == nil {
		t.Fatal("重复规则ID未拒绝")
	}
	zero := uint16(0)
	rule := customRule("zero")
	rule.When = Condition{Kind: model.EventUSBAdded, USB: &USBMatch{VendorID: &zero}}
	if err := ValidateRules(testConfig(), []Rule{rule}); err != nil {
		t.Fatalf("显式零VID不应解释为未配置: %v", err)
	}
}

func TestMaxRulesBoundaryAndEffectiveLimit(t *testing.T) {
	if MaxRules != 256 {
		t.Fatalf("MaxRules 应为 256，实际 %d", MaxRules)
	}
	makeRules := func(n int) []Rule {
		rules := make([]Rule, n)
		for i := range rules {
			rules[i] = customRule(fmt.Sprintf("r-%d", i))
		}
		return rules
	}
	encodeRules := func(n int) string {
		var b strings.Builder
		b.WriteString(`{"version":1,"rules":[`)
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"id":"r-%d","enabled":true,"when":{"kind":"custom","name":"dock"},"action":{"target_id":"self"}}`, i)
		}
		b.WriteString(`]}`)
		return b.String()
	}

	atMax := makeRules(MaxRules)
	if err := ValidateRules(testConfig(), atMax); err != nil {
		t.Fatalf("MaxRules 边界应通过 ValidateRules: %v", err)
	}
	if _, err := LoadRules(strings.NewReader(encodeRules(MaxRules))); err != nil {
		t.Fatalf("MaxRules 边界应通过 LoadRules: %v", err)
	}
	overMax := makeRules(MaxRules + 1)
	if err := ValidateRules(testConfig(), overMax); err == nil {
		t.Fatal("超过 MaxRules 应被 ValidateRules 拒绝")
	}
	if _, err := LoadRules(strings.NewReader(encodeRules(MaxRules + 1))); err == nil {
		t.Fatal("超过 MaxRules 应被 LoadRules 拒绝")
	}

	rt := daemon.AutomationRuntime{
		Events: make(chan model.Event),
		Switch: func(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
			return model.SwitchResult{RequestID: req.ID}, nil
		},
		Rescan: func(context.Context) (daemon.Baseline, error) { return daemon.Baseline{}, nil },
	}
	if _, err := New(rt, testConfig(), makeRules(maxEffectiveRules)); err != nil {
		t.Fatalf("New 应允许 maxEffectiveRules (%d) 条合并规则: %v", maxEffectiveRules, err)
	}
	if _, err := New(rt, testConfig(), makeRules(maxEffectiveRules+1)); err == nil {
		t.Fatalf("New 应拒绝超过 maxEffectiveRules (%d) 的规则", maxEffectiveRules)
	}
}

func TestResolveActionScope(t *testing.T) {
	cfg := testConfig()
	scope, err := ResolveActionScope(cfg, model.SwitchRequest{TargetID: "self"})
	if err != nil || len(scope) != 2 || scope[0] != "left" || scope[1] != "right" {
		t.Fatalf("默认目标作用域解析错误: %v %#v", err, scope)
	}
	scope, err = ResolveActionScope(cfg, model.SwitchRequest{TargetID: "self", GroupID: "desk"})
	if err != nil || len(scope) != 2 || scope[0] != "left" || scope[1] != "right" {
		t.Fatalf("分组作用域解析错误: %v %#v", err, scope)
	}
	scope, err = ResolveActionScope(cfg, model.SwitchRequest{TargetID: "self", DisplayIDs: []model.DisplayID{"right"}})
	if err != nil || len(scope) != 1 || scope[0] != "right" {
		t.Fatalf("显式显示器作用域解析错误: %v %#v", err, scope)
	}
	for name, action := range map[string]model.SwitchRequest{
		"missing_target":   {TargetID: "missing"},
		"missing_group":    {TargetID: "self", GroupID: "missing"},
		"unmapped_display": {TargetID: "other", DisplayIDs: []model.DisplayID{"right"}},
		"unmapped_group":   {TargetID: "other", GroupID: "desk"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveActionScope(cfg, action); err == nil {
				t.Fatal("非法作用域未拒绝")
			}
		})
	}
}

func TestUSBPathCaseNormalizationAndSerialCaseSensitivity(t *testing.T) {
	match := &USBMatch{Path: `\\?\USB#VID_1234#PORT`, Serial: "AbC"}
	if !match.matches(model.USBDevice{Path: `\\?\usb#vid_1234#port`, Serial: "AbC"}) {
		t.Fatal("USB Path 应大小写不敏感匹配")
	}
	if match.matches(model.USBDevice{Path: `\\?\usb#vid_1234#port`, Serial: "abc"}) {
		t.Fatal("USB Serial 应保持大小写敏感")
	}

	var st usbState
	err := st.baseline(daemon.Baseline{
		ObservedAt: time.Unix(100, 0),
		USBKnown:   true,
		USBDevices: []model.USBDevice{{Path: `\\?\USB#A`}, {Path: `\\?\usb#a`}},
	})
	if model.CodeOf(err) != model.CodeIdentityAmbiguous {
		t.Fatalf("大小写仅不同的重复路径应报 CodeIdentityAmbiguous，实际: %v", err)
	}

	st = usbState{}
	if err := st.baseline(daemon.Baseline{ObservedAt: time.Unix(100, 0), USBKnown: true}); err != nil {
		t.Fatal(err)
	}
	add := model.Event{
		ID: "a1", Source: "win", Kind: model.EventUSBAdded, ObservedAt: time.Unix(101, 0),
		USB: &model.USBDevice{VendorID: 1, ProductID: 2, Serial: "SN-A", Path: `\\?\USB#DEV1`},
	}
	if reason, changed := st.apply(add); !changed || reason != "observed" {
		t.Fatalf("首次插入应成功: %s %v", reason, changed)
	}
	dupDiffSerial := model.Event{
		ID: "a2", Source: "win", Kind: model.EventUSBAdded, ObservedAt: time.Unix(102, 0),
		USB: &model.USBDevice{VendorID: 1, ProductID: 2, Serial: "sn-a", Path: `\\?\usb#dev1`},
	}
	if reason, changed := st.apply(dupDiffSerial); changed || reason != "rescan_required" {
		t.Fatalf("同路径大小写但 Serial 大小写不同应触发 rescan_required: %s %v", reason, changed)
	}
	rm := model.Event{
		ID: "r1", Source: "win", Kind: model.EventUSBRemoved, ObservedAt: time.Unix(103, 0),
		USB: &model.USBDevice{VendorID: 1, ProductID: 2, Serial: "SN-A", Path: `\\?\usb#dev1`},
	}
	if reason, changed := st.apply(rm); !changed || reason != "observed" {
		t.Fatalf("大小写不同的同路径移除应成功: %s %v", reason, changed)
	}
	// 同刻补扫矛盾：路径大小写不同
	err = st.baseline(daemon.Baseline{
		ObservedAt: time.Unix(103, 0),
		USBKnown:   true,
		USBDevices: []model.USBDevice{{VendorID: 1, ProductID: 2, Serial: "SN-A", Path: `\\?\USB#DEV1`}},
	})
	if model.CodeOf(err) != model.CodeBackendUnavailable {
		t.Fatalf("同刻大小写不同路径矛盾应报 CodeBackendUnavailable，实际: %v", err)
	}
	// 同刻补扫身份冲突：Serial 大小写不同
	err = st.baseline(daemon.Baseline{
		ObservedAt: time.Unix(103, 0),
		USBKnown:   true,
		USBDevices: []model.USBDevice{{VendorID: 1, ProductID: 2, Serial: "sn-a", Path: `\\?\USB#DEV1`}},
	})
	if model.CodeOf(err) != model.CodeIdentityAmbiguous {
		t.Fatalf("同刻 Serial 大小写冲突应报 CodeIdentityAmbiguous，实际: %v", err)
	}

	present := true
	rule := customRule("cv")
	rule.When = Condition{USBPresent: &present, USB: &USBMatch{Path: `\\?\USB#DEV2`}}
	st = usbState{
		known:      true,
		devices:    []model.USBDevice{{VendorID: 1, ProductID: 2, Serial: "S1", Path: `\\?\USB#DEV2`}},
		baselineAt: time.Unix(1, 0),
	}
	if !candidateValid(st, Rule{When: Condition{Kind: model.EventUSBAdded}}, &model.Event{
		Kind: model.EventUSBAdded, USB: &model.USBDevice{VendorID: 1, ProductID: 2, Serial: "S1", Path: `\\?\usb#dev2`},
	}) {
		t.Fatal("candidateValid 应对路径大小写不敏感")
	}
	if candidateValid(st, Rule{When: Condition{Kind: model.EventUSBAdded}}, &model.Event{
		Kind: model.EventUSBAdded, USB: &model.USBDevice{VendorID: 1, ProductID: 2, Serial: "s1", Path: `\\?\usb#dev2`},
	}) {
		t.Fatal("candidateValid 应对 Serial 保持大小写敏感")
	}
}

func TestCloneConfigDeepCopiesCalibrations(t *testing.T) {
	val := uint16(17)
	obsAt := time.Unix(500, 0)
	confirmedAt := time.Unix(600, 0)
	orig := testConfig()
	orig.Calibrations = []config.CalibrationMetadata{{
		DisplayID:        "left",
		TargetID:         "self",
		PortName:         "HDMI 1",
		Scheme:           orig.InputSchemes[0],
		Basis:            "manual",
		Observation:      &model.InputObservation{Value: &val, ObservedAt: obsAt},
		ObservationIssue: model.NewError(model.CodeUnreachable, "orig issue", nil),
		ConfirmedAt:      &confirmedAt,
	}}
	cloned := cloneConfig(orig)
	*orig.Calibrations[0].Observation.Value = 99
	orig.Calibrations[0].Observation.ObservedAt = time.Unix(999, 0)
	orig.Calibrations[0].ObservationIssue.Message = "mutated"
	*orig.Calibrations[0].ConfirmedAt = time.Unix(1, 0)

	got := cloned.Calibrations[0]
	if *got.Observation.Value != 17 || !got.Observation.ObservedAt.Equal(time.Unix(500, 0)) {
		t.Fatalf("cloneConfig 未深拷贝 Calibrations.Observation: %#v", got.Observation)
	}
	if got.ObservationIssue.Message != "orig issue" {
		t.Fatalf("cloneConfig 未深拷贝 Calibrations.ObservationIssue: %#v", got.ObservationIssue)
	}
	if !got.ConfirmedAt.Equal(time.Unix(600, 0)) {
		t.Fatalf("cloneConfig 未深拷贝 Calibrations.ConfirmedAt: %#v", got.ConfirmedAt)
	}
}
