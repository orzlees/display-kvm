package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

func encodedFixtureConfig(t *testing.T, cfg config.Config) json.RawMessage {
	t.Helper()
	var buf bytes.Buffer
	if err := config.Encode(&buf, cfg); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func customSnapshotResponse(t *testing.T, gen model.RuntimeGeneration, cfg config.Config, rulesJSON string, engineAvailable bool) model.ManagementResponse {
	t.Helper()
	if rulesJSON == "" {
		rulesJSON = `{"version":1,"rules":[]}`
	}
	return model.ManagementResponse{
		Generation: gen,
		Snapshot: &model.ManagementSnapshot{
			Generation:      gen,
			Configuration:   encodedFixtureConfig(t, cfg),
			Rules:           json.RawMessage(rulesJSON),
			RulesWritable:   true,
			EngineAvailable: engineAvailable,
			Capabilities:    []model.EventCapability{{Kind: model.EventCustom, Available: true, FilterFields: []string{"name", "source"}}},
			Timer:           model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		},
	}
}

func TestPreviewStartAndStatus(t *testing.T) {
	cfg := fixtureConfig()
	holdUntil := fixedTime.Add(5 * time.Second)
	previewStatus := model.InputPreviewStatus{
		State:           "running",
		Phase:           "holding",
		TargetID:        "work",
		ActiveDisplayID: "left",
		StartedAt:       fixedTime,
		HoldUntil:       &holdUntil,
		Displays: []model.InputPreviewDisplayResult{
			{DisplayID: "left", TargetInput: 17, SwitchStatus: "sent", RestoreStatus: "pending"},
		},
	}
	statusRaw, err := json.Marshal(previewStatus)
	if err != nil {
		t.Fatal(err)
	}
	session := &model.CalibrationSession{
		ID:         "session-preview-1",
		Kind:       "input_preview",
		Generation: testGeneration,
		ExpiresAt:  fixedTime.Add(15 * time.Minute),
	}

	t.Run("参数非法与缺映射不发送preview_start", func(t *testing.T) {
		for _, args := range [][]string{
			{"preview"},
			{"preview", "unknown"},
			{"preview", "start"},
			{"preview", "start", "--target", "work", "--display", "left", "--group", "desk"},
			{"preview", "status", "--generation", "bad/gen"},
			{"preview", "status", "--session", "bad/session"},
		} {
			f := &fakeClient{cfg: cfg}
			got := invoke(context.Background(), f, append([]string{"--json"}, args...)...)
			if got.code != ExitUsage || got.dials != 0 {
				t.Fatalf("非法参数未在连接前拒绝: args=%v got=%+v", args, got)
			}
		}

		// 未映射显示器应在本地投影检查拦截，不发送 preview_start
		f := &fakeClient{
			cfg: cfg,
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				if req.Action == model.ManagementSnapshotAction {
					return customSnapshotResponse(t, testGeneration, cfg, "", false), nil
				}
				t.Fatalf("缺映射不应发送 %s", req.Action)
				return model.ManagementResponse{}, nil
			},
		}
		got := invoke(context.Background(), f, "--json", "preview", "start", "--target", "work", "--display", "spare")
		if got.code != ExitUsage || len(f.managementRequests) != 1 {
			t.Fatalf("未映射显示器未拒绝预览: %+v", got)
		}
	})

	t.Run("正常发起预览并查询状态与空状态", func(t *testing.T) {
		emptyStatus := false
		f := &fakeClient{
			cfg: cfg,
			managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				switch req.Action {
				case model.ManagementSnapshotAction:
					return customSnapshotResponse(t, testGeneration, cfg, "", false), nil
				case model.ManagementPreviewStart:
					var data model.ManagementPreviewStartData
					if err := model.DecodeJSON(req.Data, &data); err != nil {
						t.Fatalf("解码 preview_start 载荷失败: %v", err)
					}
					if data.Request.TargetID != "work" || data.Request.GroupID != "desk" {
						t.Fatalf("preview_start 参数被改写: %+v", data.Request)
					}
					return model.ManagementResponse{Generation: testGeneration, Session: session, Data: statusRaw}, nil
				case model.ManagementPreviewStatus:
					if emptyStatus {
						return model.ManagementResponse{Generation: testGeneration}, nil
					}
					return model.ManagementResponse{Generation: testGeneration, Session: session, Data: statusRaw}, nil
				default:
					t.Fatalf("未预期动作: %s", req.Action)
					return model.ManagementResponse{}, nil
				}
			},
		}

		startRes := invoke(context.Background(), f, "--json", "preview", "start", "--target", "work", "--group", "desk")
		if startRes.code != ExitOK {
			t.Fatalf("preview start 失败: %+v", startRes)
		}
		env := decodeEnvelope(t, startRes.out)
		var pd previewData
		if err := json.Unmarshal(env["data"], &pd); err != nil || pd.Session == nil || pd.Session.ID != "session-preview-1" || pd.Status == nil || pd.Status.Phase != "holding" {
			t.Fatalf("preview start 输出不符: %+v %v", pd, err)
		}

		statusRes := invoke(context.Background(), f, "--json", "preview", "status", "--generation", string(testGeneration), "--session", "session-preview-1")
		if statusRes.code != ExitOK {
			t.Fatalf("preview status 失败: %+v", statusRes)
		}
		env = decodeEnvelope(t, statusRes.out)
		pd = previewData{}
		if err := json.Unmarshal(env["data"], &pd); err != nil || pd.Status == nil || pd.Status.TargetID != "work" {
			t.Fatalf("preview status 输出不符: %+v %v", pd, err)
		}

		emptyStatus = true
		emptyRes := invoke(context.Background(), f, "--json", "preview", "status")
		if emptyRes.code != ExitOK {
			t.Fatalf("无活动预览会话时查询应返回成功: %+v", emptyRes)
		}
		env = decodeEnvelope(t, emptyRes.out)
		pd = previewData{}
		if err := json.Unmarshal(env["data"], &pd); err != nil || pd.Session != nil || pd.Status != nil {
			t.Fatalf("无活动预览会话应返回空 Session/Status: %+v %v", pd, err)
		}
	})
}
