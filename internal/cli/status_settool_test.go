package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestStatusEnhancedFieldsAndGracefulDegradation(t *testing.T) {
	cfg := fixtureConfig()
	val17 := uint16(17)
	recordsRaw, _ := json.Marshal([]automation.Record{
		{At: fixedTime, Trigger: "event", Decision: automation.Decision{RuleID: "r1", Reason: "matched", Request: model.SwitchRequest{TargetID: "work"}}},
	})

	t.Run("新版后台填充 generation/timer/last_record 并支持 --probe 探测观测", func(t *testing.T) {
		var probedSchemes map[model.DisplayID]model.SchemeID = make(map[model.DisplayID]model.SchemeID)
		f := &fakeClient{
			cfg: cfg,
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				switch req.Action {
				case model.ManagementSnapshotAction:
					return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
				case model.ManagementRuleRecords:
					return model.ManagementResponse{Generation: testGeneration, Data: recordsRaw}, nil
				case model.ManagementDiagnose:
					var data model.ManagementDiagnoseData
					if err := model.DecodeJSON(req.Data, &data); err != nil {
						t.Fatal(err)
					}
					probedSchemes[data.DisplayID] = data.SchemeID
					diag := diagnostics.Diagnostic{
						Display: model.Display{ID: data.DisplayID},
					}
					if data.SchemeID != "" {
						diag.Observation = &model.InputObservation{Value: &val17, ObservedAt: fixedTime}
					}
					raw, _ := json.Marshal(diag)
					return model.ManagementResponse{Generation: testGeneration, Data: raw}, nil
				default:
					t.Fatalf("未预期动作: %s", req.Action)
					return model.ManagementResponse{}, nil
				}
			},
		}

		got := invoke(context.Background(), f, "--json", "status", "--probe")
		if got.code != ExitOK {
			t.Fatalf("status --probe 失败: %+v", got)
		}
		var data statusData
		if err := json.Unmarshal(decodeEnvelope(t, got.out)["data"], &data); err != nil {
			t.Fatal(err)
		}
		if data.Daemon != "reachable" || data.CurrentInput != "unknown" || data.LastSwitch != "unknown" {
			t.Fatalf("原有基础字段被破坏: %+v", data)
		}
		if data.Generation != testGeneration || data.Timer == nil || !data.Timer.Running || data.LastRecord == nil || data.LastRecord.Decision.RuleID != "r1" {
			t.Fatalf("增强字段未正确填充: %+v", data)
		}
		if len(data.Observations) != 3 || data.Observations[0].Observation == nil || *data.Observations[0].Observation.Value != 17 {
			t.Fatalf("实时探测观测缺失: %+v", data.Observations)
		}
		if probedSchemes["left"] != "hdmi" || probedSchemes["right"] != "hdmi" || probedSchemes["spare"] != "" {
			t.Fatalf("探测方案选择不符预期（未映射屏不应猜测方案）: %+v", probedSchemes)
		}
	})

	t.Run("旧版后台不支持管理接口时 status --probe 平滑降级", func(t *testing.T) {
		f := &fakeClient{cfg: cfg} // 默认 Management 返回 CodeUnsupportedOperation
		got := invoke(context.Background(), f, "--json", "status", "--probe")
		if got.code != ExitOK {
			t.Fatalf("旧后台 status --probe 应降级返回 ExitOK: %+v", got)
		}
		var data statusData
		if err := json.Unmarshal(decodeEnvelope(t, got.out)["data"], &data); err != nil {
			t.Fatal(err)
		}
		if data.Daemon != "reachable" || data.Generation != "" || data.Timer != nil || len(data.Observations) != 0 || !strings.Contains(data.Note, "降级") {
			t.Fatalf("旧后台降级结果不符: %+v", data)
		}
	})

	t.Run("snapshot 非 unsupported 错误透传退出码并保留基础 data", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code model.ErrorCode
			want int
		}{
			{"timeout", model.CodeTimeout, ExitTimeout},
			{"backend_unavailable", model.CodeBackendUnavailable, ExitFailure},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := &fakeClient{
					cfg: cfg,
					managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
						return model.ManagementResponse{}, model.NewError(tc.code, "快照失败", nil)
					},
				}
				got := invoke(context.Background(), f, "--json", "status")
				if got.code != tc.want {
					t.Fatalf("status 错误退出码失真: got=%d want=%d out=%s", got.code, tc.want, got.out)
				}
				var data statusData
				if err := json.Unmarshal(decodeEnvelope(t, got.out)["data"], &data); err != nil {
					t.Fatal(err)
				}
				if data.Daemon != "reachable" || data.Configuration == nil {
					t.Fatalf("错误响应未保留基础 status data: %+v", data)
				}
			})
		}
	})

	t.Run("rule_records 遇超时或取消及非降级错误透传并保留基础 data，遇 unsupported/unavailable/expected_generation 降级", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			cancelCtx bool
			err       error
			want      int
		}{
			{"timeout", false, model.NewError(model.CodeTimeout, "记录查询超时", nil), ExitTimeout},
			{"canceled", true, context.Canceled, ExitCanceled},
			{"unsupported", false, model.NewError(model.CodeUnsupportedOperation, "不支持记录", nil), ExitOK},
			{"unavailable", false, model.NewError(model.CodeBackendUnavailable, "引擎暂不可用", nil), ExitOK},
			{"stale_generation", false, &model.Error{Code: model.CodeInvalidRequest, Field: "expected_generation", Message: "草稿运行代已过期"}, ExitOK},
			{"stale_generation_canceled", true, &model.Error{Code: model.CodeInvalidRequest, Field: "expected_generation", Message: "草稿运行代已过期"}, ExitUsage},
			{"other_invalid_request", false, &model.Error{Code: model.CodeInvalidRequest, Field: "limit", Message: "参数无效"}, ExitUsage},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				f := &fakeClient{
					cfg: cfg,
					managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
						if req.Action == model.ManagementSnapshotAction {
							return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
						}
						if tc.cancelCtx {
							cancel()
						}
						return model.ManagementResponse{}, tc.err
					},
				}
				got := invoke(ctx, f, "--json", "status")
				if got.code != tc.want {
					t.Fatalf("status rule_records 退出码失真: got=%d want=%d out=%s", got.code, tc.want, got.out)
				}
				var data statusData
				if err := json.Unmarshal(decodeEnvelope(t, got.out)["data"], &data); err != nil {
					t.Fatal(err)
				}
				if data.Daemon != "reachable" || data.Generation != testGeneration || data.LastRecord != nil {
					t.Fatalf("基础 data 未保留或记录异常: %+v", data)
				}
			})
		}
	})
}

func TestConfigSetToolPartialUpdatesPreserveOmittedFlagsAndDesktopSettings(t *testing.T) {
	store, root := unifiedCLIStore(t)
	path := filepath.Join(root, "settings.json")
	if code, res := unifiedCLI(t, store, "config", "new", "--file", path); code != ExitOK || !res.OK {
		t.Fatalf("新建配置失败: %d %+v", code, res)
	}
	// 预先写入 Desktop.Theme、Desktop.Hotkeys 和完整配置，确保 set-tool 局部修改不丢失它们。
	snap, err := store.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := snap.Document
	doc.Configuration = fixtureConfig()
	doc.Desktop = settings.DesktopSettings{
		Language: "zh-CN",
		Theme:    "dark",
		Hotkeys: []settings.HotkeyBinding{
			{ID: "hk1", Enabled: true, Accelerator: "CmdOrCtrl+Alt+1", Action: model.SwitchRequest{TargetID: "work"}},
		},
	}
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Save(context.Background(), doc, snap.Revision); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	toolPath := filepath.Join(root, "ddcutil")
	busctlPath := filepath.Join(root, "busctl")
	udevadmPath := filepath.Join(root, "udevadm")

	// 1. 仅设置 --tool
	if code, _ := unifiedCLI(t, store, "config", "set-tool", "--file", path, "--tool", toolPath); code != ExitOK {
		t.Fatal("设置 --tool 失败")
	}
	// 2. 仅设置 --busctl，--tool 必须保留
	if code, _ := unifiedCLI(t, store, "config", "set-tool", "--file", path, "--busctl", busctlPath); code != ExitOK {
		t.Fatal("设置 --busctl 失败")
	}
	// 3. 仅设置 --udevadm，--tool 和 --busctl 必须保留
	if code, _ := unifiedCLI(t, store, "config", "set-tool", "--file", path, "--udevadm", udevadmPath); code != ExitOK {
		t.Fatal("设置 --udevadm 失败")
	}
	after, err := store.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Document.Runtime.ToolPath != toolPath || after.Document.Runtime.BusctlPath != busctlPath || after.Document.Runtime.UdevadmPath != udevadmPath {
		t.Fatalf("局部更新未保留未传入工具路径: %+v", after.Document.Runtime)
	}
	if !reflect.DeepEqual(after.Document.Desktop, doc.Desktop) {
		t.Fatalf("set-tool 丢失或改写了 DesktopSettings: got=%+v want=%+v", after.Document.Desktop, doc.Desktop)
	}

	// 4. 仅清空 --busctl ""，--tool 和 --udevadm 必须保留
	if code, _ := unifiedCLI(t, store, "config", "set-tool", "--file", path, "--busctl", ""); code != ExitOK {
		t.Fatal("清空 --busctl 失败")
	}
	afterClear, err := store.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if afterClear.Document.Runtime.ToolPath != toolPath || afterClear.Document.Runtime.BusctlPath != "" || afterClear.Document.Runtime.UdevadmPath != udevadmPath {
		t.Fatalf("清空 --busctl 时误改其它工具路径: %+v", afterClear.Document.Runtime)
	}

	// 5. 不传任何工具参数必须返回 ExitUsage
	if code, _ := unifiedCLI(t, store, "config", "set-tool", "--file", path); code != ExitUsage {
		t.Fatalf("未传任何工具参数应返回 ExitUsage，得到 %d", code)
	}
}
