package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestLoadSchedulesStrictExplicitDocument(t *testing.T) {
	valid := `{"version":1,"schedules":[{"id":"work","enabled":true,"time":"09:00","timezone":"Asia/Shanghai"}]}`
	schedules, err := LoadSchedules(strings.NewReader(valid))
	if err != nil || len(schedules) != 1 || schedules[0].Timezone != "Asia/Shanghai" {
		t.Fatalf("有效日程加载失败: %v %#v", err, schedules)
	}
	for name, text := range map[string]string{
		"unknown":        strings.Replace(valid, `"enabled":true`, `"enabled":true,"enabeld":true`, 1),
		"duplicate_key":  strings.Replace(valid, `"version":1`, `"version":1,"version":1`, 1),
		"trailing":       valid + `{}`,
		"null":           `null`,
		"version":        `{"version":2,"schedules":[]}`,
		"missing":        `{"version":1}`,
		"null_list":      `{"version":1,"schedules":null}`,
		"unknown_policy": strings.Replace(valid, `"enabled":true`, `"enabled":true,"missed_policy":"catch_up"`, 1),
		"duplicate_id":   `{"version":1,"schedules":[{"id":"work","time":"09:00","timezone":"UTC"},{"id":"work","time":"10:00","timezone":"UTC"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadSchedules(strings.NewReader(text)); err == nil {
				t.Fatal("非法日程未被拒绝")
			}
		})
	}
	if schedules, err := LoadSchedules(strings.NewReader(`{"version":1,"schedules":[]}`)); err != nil || schedules == nil || len(schedules) != 0 {
		t.Fatalf("显式空列表应关闭日程: %v %#v", err, schedules)
	}
	if _, err := LoadSchedules(nil); err == nil {
		t.Fatal("nil读取器未被拒绝")
	}
	if _, err := LoadSchedules(strings.NewReader(strings.Repeat(" ", config.MaxConfigBytes+1))); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超限文档错误不正确: %v", err)
	}
	readErr := errors.New("日程读取失败")
	if _, err := LoadSchedules(failingReader{err: readErr}); model.CodeOf(err) != model.CodeIO || !errors.Is(err, readErr) {
		t.Fatalf("读取根因未保留: %v", err)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

var _ io.Reader = failingReader{}

func TestValidateScheduleBoundaries(t *testing.T) {
	for _, wall := range []string{"00:00", "09:05", "23:59"} {
		if err := ValidateSchedules([]Schedule{{ID: "work", Time: wall, Timezone: "UTC"}}); err != nil {
			t.Fatalf("合法墙钟被拒绝: %s %v", wall, err)
		}
	}
	for _, wall := range []string{"", "9:00", "24:00", "12:60", "-1:00", "09:00:00", "09:0a", " 9:00", "０９:00"} {
		if err := ValidateSchedules([]Schedule{{ID: "work", Time: wall, Timezone: "UTC"}}); err == nil {
			t.Fatalf("非法墙钟被接受: %q", wall)
		}
	}
	for _, zone := range []string{"", "Local", "Mars/Phobos"} {
		if err := ValidateSchedules([]Schedule{{ID: "work", Time: "09:00", Timezone: zone}}); err == nil {
			t.Fatalf("非法或隐式时区被接受: %q", zone)
		}
	}
	for _, id := range []string{"", "含中文", "with space", strings.Repeat("x", 129)} {
		if err := ValidateSchedules([]Schedule{{ID: id, Time: "09:00", Timezone: "UTC"}}); err == nil {
			t.Fatalf("非法身份被接受: %q", id)
		}
	}
}

func TestLoadSchedulesDirectActionAndBackwardCompatibility(t *testing.T) {
	withAction := `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"Asia/Shanghai","action":{"target_id":"work","display_ids":["left"],"timeout_ms":5000}},{"id":"legacy","enabled":true,"time":"18:00","timezone":"UTC"}]}`
	schedules, err := LoadSchedules(strings.NewReader(withAction))
	if err != nil {
		t.Fatalf("带直连动作的日程加载失败: %v", err)
	}
	if len(schedules) != 2 || schedules[0].Action == nil || schedules[0].Action.TargetID != "work" || len(schedules[0].Action.DisplayIDs) != 1 || schedules[0].Action.DisplayIDs[0] != "left" || schedules[0].Action.TimeoutMillis != 5000 {
		t.Fatalf("直连动作未完整解码: %#v", schedules)
	}
	if schedules[1].Action != nil {
		t.Fatalf("旧格式无action日程应保持nil: %#v", schedules[1].Action)
	}

	for name, raw := range map[string]string{
		"preset_action_id":    `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC","action":{"id":"req-1","target_id":"work"}}]}`,
		"missing_target_id":   `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC","action":{}}]}`,
		"group_and_displays":  `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC","action":{"target_id":"work","group_id":"all","display_ids":["left"]}}]}`,
		"timeout_out_of_band": `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC","action":{"target_id":"work","timeout_ms":30001}}]}`,
		"unknown_action_key":  `{"version":1,"schedules":[{"id":"morning","enabled":true,"time":"09:00","timezone":"UTC","action":{"target_id":"work","extra":true}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadSchedules(strings.NewReader(raw))
			var validation *model.Error
			if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("非法日程动作未被拒绝: %v", err)
			}
			if name == "preset_action_id" && validation.Field != "schedules[0].action.id" {
				t.Fatalf("预置动作ID字段定位错误: %q", validation.Field)
			}
		})
	}
}

func TestValidateSchedulesWithConfig(t *testing.T) {
	cfg := config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{ID: "left"},
			{ID: "right"},
		},
		InputSchemes: []model.InputScheme{
			{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
		},
		Targets: []model.Target{
			{ID: "work", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}}},
		},
		Groups: []model.Group{
			{ID: "only-left", DisplayIDs: []model.DisplayID{"left"}},
			{ID: "both", DisplayIDs: []model.DisplayID{"left", "right"}},
		},
	}

	validCases := []Schedule{
		{ID: "legacy", Enabled: true, Time: "08:00", Timezone: "UTC"},
		{ID: "target-only", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work"}},
		{ID: "by-group", Enabled: true, Time: "10:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", GroupID: "only-left"}},
		{ID: "by-display", Enabled: false, Time: "11:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"left"}}},
	}
	if err := ValidateSchedulesWithConfig(cfg, validCases); err != nil {
		t.Fatalf("合法日程配置被拒绝: %v", err)
	}

	for name, schedule := range map[string]Schedule{
		"missing_target":         {ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "missing"}},
		"missing_group":          {ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", GroupID: "missing"}},
		"group_unmapped_display": {ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", GroupID: "both"}},
		"unmapped_display":       {ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"right"}}},
		"disabled_bad_target":    {ID: "s1", Enabled: false, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "missing"}},
		"preset_request_id":      {ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{ID: "req-1", TargetID: "work"}},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateSchedulesWithConfig(cfg, []Schedule{schedule})
			var validation *model.Error
			if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig {
				t.Fatalf("非法日程动作引用未被拒绝: %v", err)
			}
		})
	}

	badCfg := cfg
	badCfg.Version = 99
	if err := ValidateSchedulesWithConfig(badCfg, validCases); err == nil {
		t.Fatal("非法配置快照未被ValidateSchedulesWithConfig拒绝")
	}
}

func TestMaxSchedulesBoundaryAndCachedTimezones(t *testing.T) {
	if MaxSchedules != 256 {
		t.Fatalf("MaxSchedules 应为 256，实际 %d", MaxSchedules)
	}
	makeSchedules := func(count int) []Schedule {
		list := make([]Schedule, count)
		for i := range list {
			list[i] = Schedule{
				ID:       fmt.Sprintf("sched-%03d", i),
				Enabled:  true,
				Time:     "09:00",
				Timezone: "Asia/Shanghai",
			}
		}
		return list
	}
	encode := func(list []Schedule) string {
		data, err := json.Marshal(struct {
			Version   int        `json:"version"`
			Schedules []Schedule `json:"schedules"`
		}{Version: 1, Schedules: list})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	atMax := makeSchedules(MaxSchedules)
	if err := ValidateSchedules(atMax); err != nil {
		t.Fatalf("MaxSchedules 边界应通过 ValidateSchedules: %v", err)
	}
	if _, err := LoadSchedules(strings.NewReader(encode(atMax))); err != nil {
		t.Fatalf("MaxSchedules 边界应通过 LoadSchedules: %v", err)
	}

	overMax := makeSchedules(MaxSchedules + 1)
	err := ValidateSchedules(overMax)
	var validation *model.Error
	if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig || validation.Field != "schedules" {
		t.Fatalf("超过 MaxSchedules 应被 ValidateSchedules 拒绝并标记 schedules 字段: %v", err)
	}
	err = nil
	_, err = LoadSchedules(strings.NewReader(encode(overMax)))
	if !errors.As(err, &validation) || validation.Code != model.CodeInvalidConfig || validation.Field != "schedules" {
		t.Fatalf("超过 MaxSchedules 应被 LoadSchedules 拒绝并标记 schedules 字段: %v", err)
	}
}

func TestValidateSchedulesWithConfigWrapsActionScopeField(t *testing.T) {
	cfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "left"}, {ID: "right"}},
		InputSchemes: []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}},
		Targets:      []model.Target{{ID: "work", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}}}},
		Groups:       []model.Group{{ID: "both", DisplayIDs: []model.DisplayID{"left", "right"}}},
	}
	valid := Schedule{ID: "ok", Enabled: true, Time: "08:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work"}}
	for name, bad := range map[string]Schedule{
		"missing_target":         {ID: "bad", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "missing"}},
		"missing_group":          {ID: "bad", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", GroupID: "missing"}},
		"group_unmapped_display": {ID: "bad", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", GroupID: "both"}},
		"unmapped_display":       {ID: "bad", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work", DisplayIDs: []model.DisplayID{"right"}}},
	} {
		t.Run(name, func(t *testing.T) {
			err := ValidateSchedulesWithConfig(cfg, []Schedule{valid, bad})
			var outer *model.Error
			if !errors.As(err, &outer) || outer.Code != model.CodeInvalidConfig || outer.Field != "schedules[1].action" {
				t.Fatalf("预期外层包装 schedules[1].action，实际: %v", err)
			}
			var inner *model.Error
			if !errors.As(errors.Unwrap(outer), &inner) || inner.Code != model.CodeInvalidConfig {
				t.Fatalf("预期保留 ResolveActionScope 错误链，实际: %v", errors.Unwrap(outer))
			}
		})
	}
}
