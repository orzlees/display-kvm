package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const sampleDirectSchedulesDoc = `{"version":1,"schedules":[{"id":"morning-work","enabled":true,"time":"09:00","timezone":"UTC","action":{"target_id":"work"}}]}`

func TestSchedulesListPrepareApplyAndQuery(t *testing.T) {
	cfg := fixtureConfig()
	nextTrigger := fixedTime.Add(3600)
	statusesRaw, _ := json.Marshal(struct {
		Items []scheduler.ScheduleStatus `json:"items"`
	}{
		Items: []scheduler.ScheduleStatus{
			{
				Schedule:     scheduler.Schedule{ID: "morning-work", Enabled: true, Time: "09:00", Timezone: "UTC", Action: &model.SwitchRequest{TargetID: "work"}},
				MissedPolicy: "skip",
				NextTrigger:  &nextTrigger,
			},
		},
	})
	schedDataRaw, _ := json.Marshal(model.ManagementSchedulesData{
		Document: json.RawMessage(sampleDirectSchedulesDoc),
		Writable: true,
		Statuses: statusesRaw,
		Timer:    model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
	})

	schedCommit := func(phase model.CommitPhase) model.ManagementResponse {
		c := &model.CommitStatus{ID: testCommitID, Kind: model.ManagementPrepareSchedules, Phase: phase, PreparedGeneration: testGeneration}
		if phase == model.CommitAccepted {
			c.Saved, c.Effective = boolValue(false), boolValue(false)
		}
		if phase == model.CommitApplied {
			c.Saved, c.Effective = boolValue(true), boolValue(true)
			c.EffectiveGeneration = "run-next"
		}
		return model.ManagementResponse{Generation: testGeneration, Commit: c}
	}

	dir := t.TempDir()
	validFile := filepath.Join(dir, "schedules.json")
	if err := os.WriteFile(validFile, []byte(sampleDirectSchedulesDoc), 0600); err != nil {
		t.Fatal(err)
	}
	badActionFile := filepath.Join(dir, "bad-action.json")
	if err := os.WriteFile(badActionFile, []byte(`{"version":1,"schedules":[{"id":"bad-direct","enabled":true,"time":"09:00","timezone":"UTC","action":{"target_id":"missing"}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	badSyntaxFile := filepath.Join(dir, "bad-syntax.json")
	if err := os.WriteFile(badSyntaxFile, []byte(`{"version":1,"schedules":[{"id":"bad-tz","enabled":true,"time":"09:00","timezone":"Local"}]}`), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. schedules list 返回直连动作、状态与 timer
	applyCalls := 0
	statusAfterApply := 0
	f := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSnapshotAction:
				return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
			case model.ManagementSchedulesState:
				return model.ManagementResponse{Generation: testGeneration, Data: schedDataRaw}, nil
			case model.ManagementPrepareSchedules:
				return schedCommit(model.CommitAccepted), nil
			case model.ManagementCommitStatus:
				if applyCalls == 0 {
					return schedCommit(model.CommitAccepted), nil
				}
				statusAfterApply++
				if statusAfterApply < 3 {
					return schedCommit(model.CommitApplying), nil
				}
				return schedCommit(model.CommitApplied), nil
			case model.ManagementApplyCommit:
				applyCalls++
				return schedCommit(model.CommitApplying), nil
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	listRes := invoke(context.Background(), f, "--json", "schedules", "list")
	if listRes.code != ExitOK {
		t.Fatalf("schedules list 失败: %+v", listRes)
	}
	var listData struct {
		Schedules []scheduler.Schedule       `json:"schedules"`
		Statuses  []scheduler.ScheduleStatus `json:"statuses"`
		Writable  bool                       `json:"writable"`
		Timer     model.TimerRuntimeState    `json:"timer"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, listRes.out)["data"], &listData); err != nil || len(listData.Schedules) != 1 || listData.Schedules[0].Action == nil || listData.Schedules[0].Action.TargetID != "work" || len(listData.Statuses) != 1 || !listData.Writable || !listData.Timer.Running {
		t.Fatalf("schedules list 结果不符: %+v %v", listData, err)
	}

	// 2. 语法非法文件在连接前被拦截
	fNoDial := &fakeClient{cfg: cfg}
	if got := invoke(context.Background(), fNoDial, "--json", "schedules", "prepare", "--file", badSyntaxFile); got.code != ExitUsage || got.dials != 0 {
		t.Fatalf("非法时区日程未在连接前拒绝: %+v", got)
	}

	// 3. 直连动作引用不存在的目标在本地 ValidateSchedulesWithConfig 拦截，不发 prepare_schedules
	fBadRef := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action == model.ManagementSnapshotAction {
				return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
			}
			t.Fatalf("非法直连动作不应发送 %s", req.Action)
			return model.ManagementResponse{}, nil
		},
	}
	if got := invoke(context.Background(), fBadRef, "--json", "schedules", "prepare", "--file", badActionFile); got.code != ExitUsage {
		t.Fatalf("非法直连动作未被 prepare 拦截: %+v", got)
	}

	// 4. 正常 prepare -> apply（异步轮询收敛） -> query
	prepRes := invoke(context.Background(), f, "--json", "schedules", "prepare", "--file", validFile)
	if prepRes.code != ExitOK || !strings.Contains(prepRes.out, string(testCommitID)) {
		t.Fatalf("schedules prepare 失败: %+v", prepRes)
	}
	applyRes := invoke(context.Background(), f, "--json", "schedules", "apply", "--generation", string(testGeneration), "--commit", string(testCommitID), "--confirm")
	if applyRes.code != ExitOK || applyCalls != 1 || statusAfterApply != 3 || string(decodeEnvelope(t, applyRes.out)["ok"]) != "true" {
		t.Fatalf("schedules apply 异步收敛失败: code=%d apply=%d polls=%d out=%s", applyRes.code, applyCalls, statusAfterApply, applyRes.out)
	}
	fQuery := &fakeClient{managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
		return schedCommit(model.CommitApplied), nil
	}}
	queryRes := invoke(context.Background(), fQuery, "--json", "schedules", "query", "--commit", string(testCommitID))
	if queryRes.code != ExitOK {
		t.Fatalf("schedules query 失败: %+v", queryRes)
	}

	// 5. Prepare 断连后仅按原 CommitID 只读查询，不重发第二次 Prepare
	prepareCalls := 0
	fDisconnect := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSnapshotAction:
				return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
			case model.ManagementPrepareSchedules:
				prepareCalls++
				return model.ManagementResponse{}, model.NewError(model.CodeTransport, "应答丢失", nil)
			case model.ManagementCommitStatus:
				if req.CommitID != testCommitID {
					t.Fatalf("查询改用了不同 CommitID: %s", req.CommitID)
				}
				return schedCommit(model.CommitAccepted), nil
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}
	recovered := invoke(context.Background(), fDisconnect, "--json", "schedules", "prepare", "--file", validFile)
	if recovered.code != ExitOK || prepareCalls != 1 {
		t.Fatalf("Prepare 断连恢复失败或重发: code=%d prepareCalls=%d out=%s", recovered.code, prepareCalls, recovered.out)
	}
}
