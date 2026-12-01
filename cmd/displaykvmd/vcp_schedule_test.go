package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

type vcpManagementBackend struct {
	*managementBackend
	vcpValues map[uint8]uint16
	vcpMax    map[uint8]*uint16
	supported map[uint8]bool
}

func (b *vcpManagementBackend) GetVCP(_ context.Context, _ model.Device, code uint8) (model.VCPObservation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.supported[code] {
		return model.VCPObservation{}, model.NewError(model.CodeUnsupportedOperation, "显示器不支持该VCP特性码", nil)
	}
	var maxCopy *uint16
	if maxVal := b.vcpMax[code]; maxVal != nil {
		v := *maxVal
		maxCopy = &v
	}
	return model.VCPObservation{
		Code:       code,
		Value:      b.vcpValues[code],
		MaxValue:   maxCopy,
		ObservedAt: time.Now(),
	}, nil
}

func (b *vcpManagementBackend) SetVCP(_ context.Context, _ model.Device, code uint8, value uint16) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.supported[code] {
		return model.NewError(model.CodeUnsupportedOperation, "显示器不支持该VCP特性码", nil)
	}
	b.vcpValues[code] = value
	return nil
}

func TestManagementVCPGetAndSet(t *testing.T) {
	max100 := uint16(100)
	t.Run("支持VCPController的后端读写含零值与错误门禁", func(t *testing.T) {
		m, cfg, rules, root, base := managementFixture(t)
		vcpBackend := &vcpManagementBackend{
			managementBackend: base,
			vcpValues:         map[uint8]uint16{model.VCPBrightness: 75, model.VCPMute: 1},
			vcpMax:            map[uint8]*uint16{model.VCPBrightness: &max100},
			supported:         map[uint8]bool{model.VCPBrightness: true, model.VCPMute: true},
		}
		m.selected = vcpBackend
		connection, snapshot := managementStart(t, m, cfg, rules, root)

		// 1. 正常读取亮度（含最大值）
		getReq, err := json.Marshal(model.VCPReadRequest{DisplayID: "left", Code: model.VCPBrightness})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: snapshot.Generation,
			Data:               getReq,
		})
		if err != nil {
			t.Fatalf("vcp_get 亮度失败: %v", err)
		}
		var got model.VCPResult
		if err := model.DecodeJSON(resp.Data, &got); err != nil {
			t.Fatalf("解码 vcp_get 响应失败: %v", err)
		}
		if got.DisplayID != "left" || got.Code != model.VCPBrightness || got.Observation == nil ||
			got.Observation.Value != 75 || got.Observation.MaxValue == nil || *got.Observation.MaxValue != 100 {
			t.Fatalf("vcp_get 结果不符: %+v", got)
		}

		// 2. 写入 value == 0（允许合法零值）并读回验证
		setZeroReq := json.RawMessage(`{"display_id":"left","code":16,"value":0}`)
		setResp, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPSet,
			ExpectedGeneration: snapshot.Generation,
			Data:               setZeroReq,
		})
		if err != nil {
			t.Fatalf("vcp_set value=0 失败: %v", err)
		}
		var setResult model.VCPResult
		if err := model.DecodeJSON(setResp.Data, &setResult); err != nil {
			t.Fatalf("解码 vcp_set 响应失败: %v", err)
		}
		if setResult.Value == nil || *setResult.Value != 0 || setResult.SentAt == nil || setResult.SentAt.IsZero() {
			t.Fatalf("vcp_set 零值结果不符: %+v", setResult)
		}
		afterResp, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: snapshot.Generation,
			Data:               getReq,
		})
		if err != nil {
			t.Fatalf("写入零值后读回失败: %v", err)
		}
		var after model.VCPResult
		if err := model.DecodeJSON(afterResp.Data, &after); err != nil || after.Observation == nil || after.Observation.Value != 0 {
			t.Fatalf("写入零值后读回值不是 0: %+v %v", after, err)
		}

		// 3. 缺省 value 字段必须拒绝，不能静默按 0 写入
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPSet,
			ExpectedGeneration: snapshot.Generation,
			Data:               json.RawMessage(`{"display_id":"left","code":16}`),
		}); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("vcp_set 缺省 value 未被拒绝: %v", err)
		}

		// 4. 不支持的 VCP 特性码返回 unsupported_operation
		unsupportedReq, _ := json.Marshal(model.VCPReadRequest{DisplayID: "left", Code: model.VCPVolume})
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: snapshot.Generation,
			Data:               unsupportedReq,
		}); model.CodeOf(err) != model.CodeUnsupportedOperation {
			t.Fatalf("不支持的特性码未返回 unsupported_operation: %v", err)
		}
		unsupportedWrite, _ := json.Marshal(model.VCPWriteRequest{DisplayID: "left", Code: model.VCPVolume, Value: 20})
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPSet,
			ExpectedGeneration: snapshot.Generation,
			Data:               unsupportedWrite,
		}); model.CodeOf(err) != model.CodeUnsupportedOperation {
			t.Fatalf("不支持的特性码写入未返回 unsupported_operation: %v", err)
		}

		// 5. 运行代不匹配必须拒绝
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: "run-stale",
			Data:               getReq,
		}); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("跨代 vcp_get 未被拒绝: %v", err)
		}
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPSet,
			ExpectedGeneration: "run-stale",
			Data:               setZeroReq,
		}); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("跨代 vcp_set 未被拒绝: %v", err)
		}

		// 6. 未知显示器返回 not_found
		missingReq, _ := json.Marshal(model.VCPReadRequest{DisplayID: "missing", Code: model.VCPBrightness})
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: snapshot.Generation,
			Data:               missingReq,
		}); model.CodeOf(err) != model.CodeNotFound {
			t.Fatalf("未知显示器 vcp_get 未返回 not_found: %v", err)
		}
	})

	t.Run("未实现VCPController的后端返回unsupported_operation", func(t *testing.T) {
		m, cfg, rules, root, _ := managementFixture(t)
		connection, snapshot := managementStart(t, m, cfg, rules, root)
		req, _ := json.Marshal(model.VCPReadRequest{DisplayID: "left", Code: model.VCPBrightness})
		if _, err := connection.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementVCPGet,
			ExpectedGeneration: snapshot.Generation,
			Data:               req,
		}); model.CodeOf(err) != model.CodeUnsupportedOperation {
			t.Fatalf("普通后端未返回 unsupported_operation: %v", err)
		}
	})
}

func TestDirectActionScheduleValidationExecutionAndDesktopSettingsRoundTrip(t *testing.T) {
	m, cfg, rules, root, _ := managementFixture(t)
	// 预先在完整文档中写入 Theme 与 Hotkeys，验证跨提交轮换时完整保留。
	initialDoc := m.settingsSnapshot.Document
	initialDoc.Desktop = settings.DesktopSettings{
		Language: "zh-CN",
		Theme:    "dark",
		Hotkeys: []settings.HotkeyBinding{
			{
				ID:          "hk-work",
				Enabled:     true,
				Accelerator: "CmdOrCtrl+Alt+1",
				Action:      model.SwitchRequest{TargetID: "work"},
			},
		},
	}
	managementSetDocument(t, m, initialDoc)
	connection, snapshot := managementStart(t, m, cfg, rules, root)

	// 1. 日程直连动作引用不存在的目标必须在 Prepare 阶段被 ValidateSchedulesWithConfig 拒绝
	badID, err := client.NewCommitID(snapshot.Generation)
	if err != nil {
		t.Fatal(err)
	}
	badSchedule := []byte(`{"version":1,"schedules":[{"id":"bad-direct","enabled":true,"time":"23:55","timezone":"UTC","action":{"target_id":"nonexistent"}}]}`)
	if _, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementPrepareSchedules,
		ExpectedGeneration: snapshot.Generation,
		CommitID:           badID,
		Data:               badSchedule,
	}); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("非法直连日程未被拒绝: %v", err)
	}

	// 2. 合法直连日程通过 Prepare + Apply，持久化且内存中隐式规则生效但不污染 rules
	clock := time.Now().UTC().Add(6 * time.Hour).Format("15:04")
	directSchedules := []scheduler.Schedule{
		{
			ID:       "direct-work",
			Enabled:  true,
			Time:     clock,
			Timezone: "UTC",
			Action:   &model.SwitchRequest{TargetID: "work"},
		},
	}
	encodedSchedules, err := encodeSchedules(directSchedules)
	if err != nil {
		t.Fatal(err)
	}
	connection, status, generation := unifiedApply(t, connection, root, snapshot.Generation, model.ManagementRequest{
		Action: model.ManagementPrepareSchedules,
		Data:   encodedSchedules,
	})
	if status.Phase != model.CommitApplied || status.Saved == nil || !*status.Saved || status.Effective == nil || !*status.Effective {
		t.Fatalf("直连日程提交未生效: %+v", status)
	}

	// 验证磁盘完整文档保留了 DesktopSettings(Theme/Hotkeys) 与新的直连日程
	afterDoc, err := m.settingsWriter.Read()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterDoc.Document.Desktop, initialDoc.Desktop) {
		t.Fatalf("日程提交破坏了 DesktopSettings: got=%+v want=%+v", afterDoc.Document.Desktop, initialDoc.Desktop)
	}
	if !reflect.DeepEqual(afterDoc.Document.Schedules, directSchedules) {
		t.Fatalf("直连日程未持久化: got=%+v want=%+v", afterDoc.Document.Schedules, directSchedules)
	}

	// 验证快照中的持久化 rules 未被隐式合成规则污染
	snapResp, err := connection.Management(context.Background(), model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil || snapResp.Snapshot == nil {
		t.Fatalf("读取新运行代快照失败: %v", err)
	}
	persistedRules, err := automation.LoadRules(bytes.NewReader(snapResp.Snapshot.Rules))
	if err != nil || !reflect.DeepEqual(persistedRules, rules) {
		t.Fatalf("持久化规则被隐式日程规则污染: %+v %v", persistedRules, err)
	}

	// 验证内存引擎已合成直连日程规则，Preview 模拟 timer 事件能命中并规划切屏动作
	previewPayload, err := json.Marshal(model.ManagementPreviewRulesData{
		Event: model.Event{
			ID:         "evt-direct-timer",
			Kind:       model.EventTimer,
			Source:     "scheduler",
			Name:       "direct-work",
			ObservedAt: time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	previewResp, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementPreviewRules,
		ExpectedGeneration: generation,
		Data:               previewPayload,
	})
	if err != nil {
		t.Fatalf("模拟直连日程事件预览失败: %v", err)
	}
	var decisions []automation.Decision
	if err := json.Unmarshal(previewResp.Data, &decisions); err != nil {
		t.Fatalf("解码预览裁决失败: %v", err)
	}
	matchedDirect := false
	for _, d := range decisions {
		if d.RuleID == "schedule:direct-work" && d.Request.TargetID == "work" {
			matchedDirect = true
		}
	}
	if !matchedDirect {
		t.Fatalf("直连日程隐式规则未在后台引擎中生效: %+v", decisions)
	}

	// 3. 删除仍被直连日程/热键引用的目标必须在 PrepareConfig 阶段被拒绝
	emptyCfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     cfg.Displays,
		InputSchemes: cfg.InputSchemes,
		Targets:      []model.Target{},
		Groups:       []model.Group{},
	}
	badCfgBytes, err := encodeManagedConfig(emptyCfg)
	if err != nil {
		t.Fatal(err)
	}
	// 先清空 rules 以便隔离验证 schedule/hotkey 引用校验
	emptyRulesBytes, err := encodeRules(cfg, []automation.Rule{})
	if err != nil {
		t.Fatal(err)
	}
	connection, _, generation = unifiedApply(t, connection, root, generation, model.ManagementRequest{
		Action: model.ManagementPrepareRules,
		Data:   emptyRulesBytes,
	})
	badCfgCommitID, _ := client.NewCommitID(generation)
	if _, err := connection.Management(context.Background(), model.ManagementRequest{
		Action:             model.ManagementPrepareConfig,
		ExpectedGeneration: generation,
		CommitID:           badCfgCommitID,
		Data:               badCfgBytes,
	}); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("删除被直连日程和热键引用的目标未被 PrepareConfig 拒绝: %v", err)
	}

	// 验证经历多轮提交后，reloadUnifiedSettings 依然完整保留 Theme 和 Hotkeys
	if _, _, reloadedSchedules, err := m.reloadUnifiedSettings(); err != nil {
		t.Fatalf("reloadUnifiedSettings 失败: %v", err)
	} else if !reflect.DeepEqual(reloadedSchedules, directSchedules) {
		t.Fatalf("重载后直连日程丢失: %+v", reloadedSchedules)
	}
	if !reflect.DeepEqual(m.settingsSnapshot.Document.Desktop, initialDoc.Desktop) {
		t.Fatalf("重载后 DesktopSettings 丢失: %+v", m.settingsSnapshot.Document.Desktop)
	}
}
