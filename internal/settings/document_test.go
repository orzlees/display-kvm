package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func TestUnifiedSettingsDefaultsAndStrictDocument(t *testing.T) {
	doc := NewDocument()
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	if doc.Kind != Kind || doc.Version != Version || doc.Configuration.Version != config.CurrentVersion || doc.Rules == nil || doc.Schedules == nil {
		t.Fatalf("默认文档缺少明确版本或空列表: %+v", doc)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, doc); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(bytes.NewReader(encoded.Bytes()))
	if err != nil || !reflect.DeepEqual(loaded, doc) {
		t.Fatalf("默认文档往返失败: %+v %v", loaded, err)
	}
	const valid = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`
	invalidCases := []struct {
		name string
		raw  string
		code model.ErrorCode
	}{
		{"未知根字段", strings.Replace(valid, `"version":1`, `"version":1,"future":true`, 1), model.CodeInvalidConfig},
		{"未知嵌套字段", strings.Replace(valid, `"tool_path":""`, `"tool_path":"","future":true`, 1), model.CodeInvalidConfig},
		{"未知业务字段", strings.Replace(valid, `"groups":[]`, `"groups":[],"future":true`, 1), model.CodeInvalidConfig},
		{"键名大小写别名", strings.Replace(valid, `"kind":`, `"Kind":`, 1), model.CodeInvalidConfig},
		{"重复根字段", strings.Replace(valid, `"version":1`, `"version":1,"version":1`, 1), model.CodeInvalidConfig},
		{"重复嵌套字段", strings.Replace(valid, `"tool_path":""`, `"tool_path":"","tool_path":""`, 1), model.CodeInvalidConfig},
		{"错误种类", strings.Replace(valid, Kind, "other", 1), model.CodeInvalidConfig},
		{"未来版本", strings.Replace(valid, `"version":1`, `"version":2`, 1), model.CodeUnsupportedVersion},
		{"配置版本不得隐式迁移", strings.Replace(valid, `"version":3`, `"version":2`, 1), model.CodeUnsupportedVersion},
		{"缺少配置", strings.Replace(valid, `"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},`, "", 1), model.CodeInvalidConfig},
		{"空配置", strings.Replace(valid, `{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`, "null", 1), model.CodeInvalidConfig},
		{"配置为数组", strings.Replace(valid, `{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`, "[]", 1), model.CodeInvalidConfig},
		{"配置为字符串", strings.Replace(valid, `{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`, `"v3"`, 1), model.CodeInvalidConfig},
		{"配置缺失version", strings.Replace(valid, `"version":3,`, "", 1), model.CodeInvalidConfig},
		{"配置version为null", strings.Replace(valid, `"version":3`, `"version":null`, 1), model.CodeInvalidConfig},
		{"配置version为字符串", strings.Replace(valid, `"version":3`, `"version":"2"`, 1), model.CodeInvalidConfig},
		{"配置version为浮点", strings.Replace(valid, `"version":3`, `"version":2.5`, 1), model.CodeInvalidConfig},
		{"配置version溢出", strings.Replace(valid, `"version":3`, `"version":99999999999999999999999`, 1), model.CodeInvalidConfig},
		{"配置version大小写别名", strings.Replace(valid, `"version":3`, `"Version":2`, 1), model.CodeInvalidConfig},
		{"缺少规则", strings.Replace(valid, `"rules":[],`, "", 1), model.CodeInvalidConfig},
		{"空规则", strings.Replace(valid, `"rules":[]`, `"rules":null`, 1), model.CodeInvalidConfig},
		{"缺少日程", strings.Replace(valid, `"schedules":[],`, "", 1), model.CodeInvalidConfig},
		{"空日程", strings.Replace(valid, `"schedules":[]`, `"schedules":null`, 1), model.CodeInvalidConfig},
		{"空运行配置", strings.Replace(valid, `{"tool_path":""}`, "null", 1), model.CodeInvalidConfig},
		{"缺少运行配置", strings.Replace(valid, `,"runtime":{"tool_path":""}`, "", 1), model.CodeInvalidConfig},
		{"缺少工具字段", strings.Replace(valid, `"tool_path":""`, "", 1), model.CodeInvalidConfig},
		{"空工具字段", strings.Replace(valid, `"tool_path":""`, `"tool_path":null`, 1), model.CodeInvalidConfig},
		{"额外对象", valid + `{}`, model.CodeInvalidConfig},
		{"非对象", `null`, model.CodeInvalidConfig},
		{"超限", strings.Repeat(" ", MaxBytes+1), model.CodeMessageTooLarge},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(tc.raw))
			if err == nil {
				t.Fatal("非法完整文档未被拒绝")
			}
			if got := model.CodeOf(err); got != tc.code {
				t.Fatalf("错误码不匹配: got=%s want=%s err=%v", got, tc.code, err)
			}
			if tc.name == "配置版本不得隐式迁移" && strings.Contains(err.Error(), "Load迁移") {
				t.Fatalf("内嵌配置版本错误文案不应误导为需通过Load迁移: %v", err)
			}
		})
	}
	if _, err := Load(strings.NewReader(valid)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(nil); err == nil {
		t.Fatal("空读取器未被拒绝")
	}
	if _, err := Load(strings.NewReader(valid + strings.Repeat(" ", MaxBytes-len(valid)))); err != nil {
		t.Fatalf("恰好1MiB应可读取: %v", err)
	}
}

func unifiedFixture(t *testing.T) Document {
	t.Helper()
	doc := NewDocument()
	doc.Configuration.Displays = []model.Display{{ID: "left"}}
	doc.Configuration.InputSchemes = []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}}
	doc.Configuration.Targets = []model.Target{{ID: "work", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}}}}
	doc.Rules = []automation.Rule{{ID: "dock", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "dock"}, Action: model.SwitchRequest{TargetID: "work"}}}
	doc.Schedules = []scheduler.Schedule{{ID: "morning", Enabled: true, Time: "09:00", Timezone: "UTC"}}
	if err := doc.Validate(); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestUnifiedSettingsCalibrationRemainsInsideConfiguration(t *testing.T) {
	doc := unifiedFixture(t)
	confirmed := time.Unix(1000, 0).UTC()
	doc.Configuration.Calibrations = []config.CalibrationMetadata{{
		DisplayID: "left", TargetID: "work", PortName: "HDMI 1",
		Scheme: doc.Configuration.InputSchemes[0], Basis: "manual", ConfirmedAt: &confirmed,
	}}
	var data bytes.Buffer
	if err := Encode(&data, doc); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(&data)
	if err != nil || !reflect.DeepEqual(doc, loaded) {
		t.Fatalf("完整配置往返不得丢失v3校准依据: %+v %v", loaded, err)
	}
}

func TestUnifiedSettingsReusesBusinessValidationAndServiceReadiness(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Document)
	}{
		{"业务引用", func(d *Document) { d.Configuration.Targets[0].Inputs[0].SchemeID = "missing" }},
		{"规则引用", func(d *Document) { d.Rules[0].Action.TargetID = "missing" }},
		{"规则条件", func(d *Document) { d.Rules[0].When.Kind = "future" }},
		{"日程时间", func(d *Document) { d.Schedules[0].Time = "24:00" }},
		{"日程时区", func(d *Document) { d.Schedules[0].Timezone = "Local" }},
		{"相对工具", func(d *Document) { d.Runtime.ToolPath = "tool" }},
		{"相对辅助工具", func(d *Document) { d.Runtime.BusctlPath = "busctl" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := unifiedFixture(t)
			tc.change(&doc)
			if err := doc.Validate(); err == nil {
				t.Fatal("现有校验规则未被复用")
			}
			resolved, err := doc.ValidateForService(controltools.Resolver{GOOS: "windows"})
			if err == nil || resolved != (controltools.Paths{}) {
				t.Fatalf("不依赖外部工具的平台仍须先拒绝业务和路径错误: %+v %v", resolved, err)
			}
		})
	}
	doc := unifiedFixture(t)
	if runtime.GOOS == "windows" {
		// Windows不提供POSIX执行位，也不依赖外部控制工具；不能强制Linux解析器
		// 检查本机假程序。业务拒绝用例在分支前执行，非Windows继续覆盖原Linux模拟夹具。
		resolved, err := doc.ValidateForService(controltools.Resolver{GOOS: "windows"})
		if err != nil || resolved != (controltools.Paths{}) || doc.Runtime != (controltools.Paths{}) {
			t.Fatalf("Windows空覆盖路径应无需外部工具即可就绪且不回写路径: %+v %v", resolved, err)
		}
		return
	}
	resolver, want := settingsProductTools(t)
	if resolved, err := doc.ValidateForService(resolver); err != nil || resolved != want {
		t.Fatalf("空覆盖路径应解析为随包工具: got=%+v want=%+v %v", resolved, want, err)
	}
	tool := filepath.Join(filepath.Dir(resolver.Executable), "tool")
	doc.Runtime.ToolPath = tool
	if err := doc.Validate(); err != nil {
		t.Fatalf("尚不存在的绝对工具位置仍可保存: %v", err)
	}
	if _, err := doc.ValidateForService(resolver); err == nil {
		t.Fatal("不存在的工具未被拒绝")
	}
	if err := os.WriteFile(tool, []byte("fake executable, never run"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.ValidateForService(resolver); err == nil {
		t.Fatal("不可执行工具未被拒绝")
	}
	if err := os.Chmod(tool, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.ValidateForService(resolver); err != nil {
		t.Fatal(err)
	}
	doc.Runtime.UdevadmPath = filepath.Dir(tool)
	if _, err := doc.ValidateForService(resolver); err == nil {
		t.Fatal("目录不能作为工具")
	}
}

type unifiedShortWriter struct{}

func (unifiedShortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestUnifiedSettingsEncodeValidatesBeforeOutput(t *testing.T) {
	doc := NewDocument()
	doc.Configuration.Version = 99
	var output bytes.Buffer
	if err := Encode(&output, doc); err == nil || output.Len() != 0 {
		t.Fatalf("无效草稿不应产生半份输出: %v %q", err, output.Bytes())
	}
	if err := Encode(unifiedShortWriter{}, NewDocument()); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("短写错误丢失: %v", err)
	}
}

func TestUnifiedSettingsEmbeddedEmptyConfigurationAndNilListsUseExistingSemantics(t *testing.T) {
	const prefix = `{"kind":"displaykvm-settings","version":1,"configuration":`
	const suffix = `,"rules":[],"schedules":[],"runtime":{"tool_path":""}}`
	emptyCases := []struct {
		name          string
		configuration string
	}{
		{"缺省空列表", `{"version":3}`},
		{"null空列表", `{"version":3,"displays":null,"input_schemes":null,"targets":null,"groups":null}`},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{Version: config.CurrentVersion}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("原业务校验器应接受该空配置: %v", err)
			}
			doc, err := Load(strings.NewReader(prefix + tc.configuration + suffix))
			if err != nil || !reflect.DeepEqual(doc.Configuration, cfg) {
				t.Fatalf("聚合文档不得加严既有空配置语义: %+v %v", doc, err)
			}
		})
	}
	doc := NewDocument()
	doc.Configuration = config.Config{Version: config.CurrentVersion}
	doc.Rules, doc.Schedules = nil, nil
	if err := doc.Validate(); err != nil {
		t.Fatalf("Prepare/Clone得到的合法nil空列表应可保存: %v", err)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, doc); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(&encoded)
	if err != nil || loaded.Rules == nil || loaded.Schedules == nil || len(loaded.Rules) != 0 || len(loaded.Schedules) != 0 {
		t.Fatalf("编码边界应统一把nil规则和日程规范为[]: %+v %v", loaded, err)
	}
	if !reflect.DeepEqual(doc.Configuration, loaded.Configuration) || doc.Rules != nil || doc.Schedules != nil {
		t.Fatal("编码不应修改业务配置语义或调用者持有的草稿")
	}
}

func TestUnifiedSettingsRejectsStandaloneConfigurationAndPartitions(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"configuration-v1", `{"version":1,"displays":[],"targets":[],"groups":[]}`},
		{"configuration-v2", `{"version":2,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`},
		{"configuration-v3", `{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`},
		{"rules-only", `{"version":1,"rules":[]}`},
		{"schedules-only", `{"version":1,"schedules":[]}`},
		{"missing-kind", `{"version":1,"configuration":{"version":3},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(tc.raw))
			var validation *model.Error
			if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("独立业务配置和分区文件必须统一报完整文档校验错误: %v", err)
			}
		})
	}
}

func TestDesktopSettingsThemeHotkeysAndScheduleActionRoundTrip(t *testing.T) {
	// 旧格式仅含desktop.language且无theme/hotkeys/schedule.action，必须100%兼容。
	const legacy = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[{"id":"left","name":"","identity":{}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[]},"rules":[],"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC"}],"runtime":{"tool_path":""},"desktop":{"language":"zh-CN"}}`
	legacyDoc, err := Load(strings.NewReader(legacy))
	if err != nil {
		t.Fatalf("旧格式桌面文档加载失败: %v", err)
	}
	if legacyDoc.Desktop.Language != "zh-CN" || legacyDoc.Desktop.Theme != "" || legacyDoc.Desktop.Hotkeys != nil || legacyDoc.Schedules[0].Action != nil {
		t.Fatalf("旧格式缺省字段语义异常: %+v", legacyDoc.Desktop)
	}

	for _, theme := range []string{"", "system", "light", "dark"} {
		t.Run("theme_"+theme, func(t *testing.T) {
			doc := unifiedFixture(t)
			doc.Configuration.Groups = []model.Group{{ID: "g1", DisplayIDs: []model.DisplayID{"left"}}}
			doc.Schedules[0].Action = &model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"left"}}
			doc.Desktop.Theme = theme
			doc.Desktop.Hotkeys = []HotkeyBinding{
				{
					ID:          "hk-work",
					Enabled:     true,
					Accelerator: "Ctrl+Alt+1",
					Action:      model.SwitchRequest{TargetID: "work"},
				},
				{
					ID:          "hk-group",
					Enabled:     false,
					Accelerator: "CmdOrCtrl+Shift+2",
					Action:      model.SwitchRequest{TargetID: "work", GroupID: "g1"},
				},
			}
			var buf bytes.Buffer
			if err := Encode(&buf, doc); err != nil {
				t.Fatalf("编码失败: %v", err)
			}
			loaded, err := Load(&buf)
			if err != nil || !reflect.DeepEqual(doc, loaded) {
				t.Fatalf("主题/快捷键/日程直连动作往返不一致: got=%+v want=%+v err=%v", loaded, doc, err)
			}
		})
	}
}

func TestDesktopSettingsRejectsInvalidThemeHotkeysAndScheduleAction(t *testing.T) {
	// JSON层严格拒绝desktop未知键、大小写别名和null扩展字段。
	const base = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[{"id":"left","name":"","identity":{}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},"desktop":`
	jsonCases := []struct {
		name        string
		desktopJSON string
	}{
		{"null_theme", `{"language":"system","theme":null}`},
		{"null_hotkeys", `{"language":"system","hotkeys":null}`},
		{"theme_alias", `{"language":"system","Theme":"dark"}`},
		{"hotkeys_alias", `{"language":"system","Hotkeys":[]}`},
		{"unknown_field", `{"language":"system","theme":"dark","extra":1}`},
		{"bad_theme_str", `{"language":"system","theme":"sepia"}`},
		{"theme_case", `{"language":"system","theme":"DARK"}`},
		{"bad_hk_key", `{"language":"system","hotkeys":[{"id":"h1","enabled":true,"accelerator":"Ctrl+Alt+1","action":{"target_id":"work"},"extra":true}]}`},
	}
	for _, tc := range jsonCases {
		t.Run("json_"+tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(base + tc.desktopJSON + `}`))
			var validation *model.Error
			if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("非法desktop JSON未被拒绝: %v", err)
			}
		})
	}

	// Validate层校验主题枚举、热键合法性/规范化去重/动作引用、以及日程直连动作引用。
	validateCases := []struct {
		name   string
		mutate func(*Document)
	}{
		{"非法主题", func(d *Document) { d.Desktop.Theme = "auto" }},
		{"空热键ID", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"重复热键ID", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{
				{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "work"}},
				{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+2", Action: model.SwitchRequest{TargetID: "work"}},
			}
		}},
		{"空快捷键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "   ", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"控制字符快捷键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1\n", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"尾部加号快捷键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"仅修饰键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Shift", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"重复修饰键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Control+1", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"多主键", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+A+B", Action: model.SwitchRequest{TargetID: "work"}}}
		}},
		{"规范化重复_顺序与别名", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{
				{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "work"}},
				{ID: "hk2", Enabled: true, Accelerator: "Option + Control + 1", Action: model.SwitchRequest{TargetID: "work"}},
			}
		}},
		{"规范化重复_含停用项", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{
				{ID: "hk1", Enabled: true, Accelerator: "CommandOrControl+Shift+Esc", Action: model.SwitchRequest{TargetID: "work"}},
				{ID: "hk2", Enabled: false, Accelerator: "shift+cmdorctrl+escape", Action: model.SwitchRequest{TargetID: "work"}},
			}
		}},
		{"热键动作预置ID", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{ID: "req-1", TargetID: "work"}}}
		}},
		{"热键动作目标不存在", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "missing"}}}
		}},
		{"热键动作分组不存在", func(d *Document) {
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "work", GroupID: "missing"}}}
		}},
		{"热键动作显示器未映射", func(d *Document) {
			d.Configuration.Displays = append(d.Configuration.Displays, model.Display{ID: "right"})
			d.Desktop.Hotkeys = []HotkeyBinding{{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"right"}}}}
		}},
		{"日程直连动作目标不存在", func(d *Document) {
			d.Schedules[0].Action = &model.SwitchRequest{TargetID: "missing"}
		}},
		{"日程直连动作预置ID", func(d *Document) {
			d.Schedules[0].Action = &model.SwitchRequest{ID: "req-1", TargetID: "work"}
		}},
		{"停用日程直连动作显示器未映射", func(d *Document) {
			d.Configuration.Displays = append(d.Configuration.Displays, model.Display{ID: "right"})
			d.Schedules[0].Enabled = false
			d.Schedules[0].Action = &model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"right"}}
		}},
	}
	for _, tc := range validateCases {
		t.Run("validate_"+tc.name, func(t *testing.T) {
			doc := unifiedFixture(t)
			tc.mutate(&doc)
			var validation *model.Error
			if err := doc.Validate(); !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("非法配置未被Document.Validate拒绝: %v", err)
			}
		})
	}
}

func TestUnifiedSettingsHistoryConstantsAndTwoPhaseVersionPriority(t *testing.T) {
	if DefaultHistoryMaxSteps != model.HistoryDefaultMaxSteps ||
		MinHistoryMaxSteps != model.HistoryMinMaxSteps ||
		MaxHistoryMaxSteps != model.HistoryMaxMaxSteps {
		t.Fatalf("settings历史步数常量必须复用model唯一真源: got=(%d,%d,%d) want=(%d,%d,%d)",
			MinHistoryMaxSteps, DefaultHistoryMaxSteps, MaxHistoryMaxSteps,
			model.HistoryMinMaxSteps, model.HistoryDefaultMaxSteps, model.HistoryMaxMaxSteps)
	}

	cases := []struct {
		name string
		raw  string
		code model.ErrorCode
	}{
		{
			name: "v2含废弃字段优先报UnsupportedVersion",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":2,"legacy_field":true,"displays":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeUnsupportedVersion,
		},
		{
			name: "v4含未来字段优先报UnsupportedVersion",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":4,"future_field":{"nested":1}},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeUnsupportedVersion,
		},
		{
			name: "v3含未知字段仍报InvalidConfig",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"future_field":true},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeInvalidConfig,
		},
		{
			name: "configuration为null报InvalidConfig",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":null,"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeInvalidConfig,
		},
		{
			name: "configuration.version为null报InvalidConfig",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":null},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeInvalidConfig,
		},
		{
			name: "v2且外层其他分区含未知字段仍报InvalidConfig",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":2,"legacy_field":true},"rules":[],"schedules":[],"runtime":{"tool_path":"","extra":1}}`,
			code: model.CodeInvalidConfig,
		},
		{
			name: "大小写并存_version3与Version2必返InvalidConfig",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"Version":2},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeInvalidConfig,
		},
		{
			name: "大小写并存_version2与Version3优先返UnsupportedVersion",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":2,"Version":3},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeUnsupportedVersion,
		},
		{
			name: "大小写并存_version2与VersionNull优先返UnsupportedVersion",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":2,"Version":null},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeUnsupportedVersion,
		},
		{
			name: "大小写并存_version2与VERSIONBad优先返UnsupportedVersion",
			raw:  `{"kind":"displaykvm-settings","version":1,"configuration":{"version":2,"VERSION":"bad"},"rules":[],"schedules":[],"runtime":{"tool_path":""}}`,
			code: model.CodeUnsupportedVersion,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(tc.raw))
			if err == nil {
				t.Fatal("预期返回错误")
			}
			if got := model.CodeOf(err); got != tc.code {
				t.Fatalf("错误码不匹配: got=%s want=%s err=%v", got, tc.code, err)
			}
			if tc.code == model.CodeUnsupportedVersion && strings.Contains(err.Error(), "Load迁移") {
				t.Fatalf("错误文案不应误导需通过Load迁移: %v", err)
			}
		})
	}

	// 直接调用 Document.Validate() 校验内存构造的非 v3 配置同样返回定制文案。
	doc := NewDocument()
	doc.Configuration.Version = 2
	err := doc.Validate()
	if model.CodeOf(err) != model.CodeUnsupportedVersion || strings.Contains(err.Error(), "Load迁移") {
		t.Fatalf("Document.Validate() 非v3应返回CodeUnsupportedVersion且不误导需通过Load迁移: %v", err)
	}
}

func TestUnifiedSettingsHotkeysLimitAndRuntimePathSanitization(t *testing.T) {
	makeHotkeys := func(n int) []HotkeyBinding {
		items := make([]HotkeyBinding, 0, n)
		for i := 0; i < n; i++ {
			items = append(items, HotkeyBinding{
				ID:          fmt.Sprintf("hk-%03d", i),
				Enabled:     true,
				Accelerator: fmt.Sprintf("Ctrl+Alt+K%03d", i),
				Action:      model.SwitchRequest{TargetID: "work"},
			})
		}
		return items
	}
	doc := unifiedFixture(t)
	doc.Desktop.Hotkeys = makeHotkeys(maxHotkeys)
	if err := doc.Validate(); err != nil {
		t.Fatalf("恰好%d个热键应允许通过: %v", maxHotkeys, err)
	}
	doc.Desktop.Hotkeys = makeHotkeys(maxHotkeys + 1)
	if err := doc.Validate(); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("超过%d个热键必须被拒绝: %v", maxHotkeys, err)
	}

	absTool := filepath.Join(t.TempDir(), "tool")
	runtimeCases := []struct {
		name   string
		mutate func(*Document)
	}{
		{"tool_path前导空白", func(d *Document) { d.Runtime.ToolPath = " " + absTool }},
		{"tool_path尾随空白", func(d *Document) { d.Runtime.ToolPath = absTool + " " }},
		{"tool_path含换行", func(d *Document) { d.Runtime.ToolPath = absTool + "\n" }},
		{"tool_path含回车", func(d *Document) { d.Runtime.ToolPath = absTool + "\r" }},
		{"tool_path含NUL", func(d *Document) { d.Runtime.ToolPath = absTool + "\x00" }},
		{"busctl_path尾随空白", func(d *Document) { d.Runtime.BusctlPath = absTool + "\t" }},
		{"busctl_path含换行", func(d *Document) { d.Runtime.BusctlPath = absTool + "\n" }},
		{"udevadm_path前导空白", func(d *Document) { d.Runtime.UdevadmPath = " " + absTool }},
		{"udevadm_path含回车", func(d *Document) { d.Runtime.UdevadmPath = absTool + "\r" }},
		{"udevadm_path含NUL", func(d *Document) { d.Runtime.UdevadmPath = absTool + "\x00" }},
	}
	for _, tc := range runtimeCases {
		t.Run(tc.name, func(t *testing.T) {
			d := unifiedFixture(t)
			tc.mutate(&d)
			var validation *model.Error
			if err := d.Validate(); !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("非法runtime路径未被拒绝: %v", err)
			}
			if !strings.HasPrefix(validation.Field, "runtime.") {
				t.Fatalf("错误字段应为runtime.*: got=%q", validation.Field)
			}
		})
	}
}
