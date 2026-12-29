package config

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestConfigCloneFieldCountSentinels(t *testing.T) {
	// 结构体字段数哨兵：新增字段（特别是切片、map、指针）时强制复核 Config.Clone() 深拷贝覆盖率。
	checks := []struct {
		name string
		got  int
		want int
	}{
		{"Config", reflect.TypeFor[Config]().NumField(), 6},
		{"CalibrationMetadata", reflect.TypeFor[CalibrationMetadata]().NumField(), 8},
		{"model.Display", reflect.TypeFor[model.Display]().NumField(), 4},
		{"model.Binding", reflect.TypeFor[model.Binding]().NumField(), 1},
		{"model.InputScheme", reflect.TypeFor[model.InputScheme]().NumField(), 4},
		{"model.Target", reflect.TypeFor[model.Target]().NumField(), 3},
		{"model.Group", reflect.TypeFor[model.Group]().NumField(), 3},
		{"model.InputObservation", reflect.TypeFor[model.InputObservation]().NumField(), 2},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Fatalf("%s 字段数由 %d 变为 %d，请复核 Config.Clone() 深拷贝逻辑并更新哨兵", tc.name, tc.want, tc.got)
		}
	}
}

func TestConfigCloneNilAndEmptySlices(t *testing.T) {
	zero := Config{Version: CurrentVersion}
	clonedZero := zero.Clone()
	if !reflect.DeepEqual(zero, clonedZero) {
		t.Fatalf("零值配置 Clone 应保持完全一致：got=%#v want=%#v", clonedZero, zero)
	}
	if clonedZero.Displays != nil || clonedZero.InputSchemes != nil || clonedZero.Targets != nil || clonedZero.Groups != nil || clonedZero.Calibrations != nil {
		t.Fatalf("nil 切片 Clone 后应保持 nil：%#v", clonedZero)
	}

	empty := Config{
		Version:      CurrentVersion,
		Displays:     []model.Display{},
		InputSchemes: []model.InputScheme{},
		Targets:      []model.Target{},
		Groups:       []model.Group{},
		Calibrations: []CalibrationMetadata{},
	}
	clonedEmpty := empty.Clone()
	if !reflect.DeepEqual(empty, clonedEmpty) {
		t.Fatalf("非 nil 空切片 Clone 应保持非 nil 一致：got=%#v want=%#v", clonedEmpty, empty)
	}
}

func makeLargeTestConfig(displayCount int, baseTime time.Time) Config {
	cfg := Config{Version: CurrentVersion}
	for i := 0; i < displayCount; i++ {
		dID := model.DisplayID(fmt.Sprintf("disp-%02d", i))
		sID := model.SchemeID(fmt.Sprintf("scheme-%02d", i))
		tID := model.TargetID(fmt.Sprintf("target-%02d", i))
		gID := model.GroupID(fmt.Sprintf("group-%02d", i))
		obsVal := uint16(15 + i)
		confirmed := baseTime.Add(time.Duration(i) * time.Minute)
		issueCause := fmt.Errorf("issue-cause-%d", i)
		issue := model.NewError(model.CodeUnreachable, fmt.Sprintf("readback failed %d", i), issueCause)
		issue.Field = "observation"
		issue.Retryable = true

		cfg.Displays = append(cfg.Displays, model.Display{
			ID:      dID,
			Name:    fmt.Sprintf("Display %d", i),
			Binding: &model.Binding{Path: fmt.Sprintf("/dev/i2c-%d", i)},
		})
		cfg.InputSchemes = append(cfg.InputSchemes, model.InputScheme{
			ID:       sID,
			Protocol: model.ProtocolVCP,
			VCPCode:  0x60,
			Value:    obsVal,
		})
		cfg.Targets = append(cfg.Targets, model.Target{
			ID:     tID,
			Name:   fmt.Sprintf("Target %d", i),
			Inputs: []model.TargetInput{{DisplayID: dID, SchemeID: sID}},
		})
		cfg.Groups = append(cfg.Groups, model.Group{
			ID:         gID,
			Name:       fmt.Sprintf("Group %d", i),
			DisplayIDs: []model.DisplayID{dID},
		})
		cfg.Calibrations = append(cfg.Calibrations, CalibrationMetadata{
			DisplayID: dID,
			TargetID:  tID,
			PortName:  "HDMI-1",
			Scheme:    cfg.InputSchemes[i],
			Basis:     "readback",
			Observation: &model.InputObservation{
				Value:      &obsVal,
				ObservedAt: baseTime,
			},
			ObservationIssue: issue,
			ConfirmedAt:      &confirmed,
		})
	}
	return cfg
}

func TestConfigCloneDeepIsolationAtScale(t *testing.T) {
	const displayCount = 50
	baseTime := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	orig := makeLargeTestConfig(displayCount, baseTime)

	snapshot := orig.Clone()
	if !reflect.DeepEqual(orig, snapshot) {
		t.Fatal("Clone 初始结果应与原配置完全一致")
	}

	// 逐层篡改 Clone 中的全部切片元素与嵌套指针，断言原配置零受影响。
	cloned := orig.Clone()
	for i := 0; i < displayCount; i++ {
		cloned.Displays[i].Name = "MUTATED"
		cloned.Displays[i].Binding.Path = "/mutated"
		cloned.InputSchemes[i].Value = 999
		cloned.Targets[i].Inputs[0].DisplayID = "mutated-disp"
		cloned.Groups[i].DisplayIDs[0] = "mutated-disp"
		*cloned.Calibrations[i].Observation.Value = 888
		cloned.Calibrations[i].Observation.ObservedAt = baseTime.Add(24 * time.Hour)
		cloned.Calibrations[i].ObservationIssue.Message = "MUTATED"
		cloned.Calibrations[i].ObservationIssue.Retryable = false
		*cloned.Calibrations[i].ConfirmedAt = baseTime.Add(48 * time.Hour)
	}

	if !reflect.DeepEqual(orig, snapshot) {
		t.Fatal("修改 Clone 切片或嵌套指针污染了原始 Config")
	}
	for i := 0; i < displayCount; i++ {
		if orig.Displays[i].Binding == cloned.Displays[i].Binding {
			t.Fatalf("Displays[%d].Binding 共享指针", i)
		}
		if orig.Calibrations[i].Observation == cloned.Calibrations[i].Observation ||
			orig.Calibrations[i].Observation.Value == cloned.Calibrations[i].Observation.Value {
			t.Fatalf("Calibrations[%d].Observation 或 Value 共享指针", i)
		}
		if orig.Calibrations[i].ObservationIssue == cloned.Calibrations[i].ObservationIssue {
			t.Fatalf("Calibrations[%d].ObservationIssue 共享指针", i)
		}
		if orig.Calibrations[i].ConfirmedAt == cloned.Calibrations[i].ConfirmedAt {
			t.Fatalf("Calibrations[%d].ConfirmedAt 共享指针", i)
		}
		// 保留未导出 cause 链。
		if !errors.Is(cloned.Calibrations[i].ObservationIssue, orig.Calibrations[i].ObservationIssue.Unwrap()) {
			t.Fatalf("Calibrations[%d].ObservationIssue 丢失底层 cause 链", i)
		}
	}
}
