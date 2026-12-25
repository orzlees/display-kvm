package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
)

const sampleRulesDoc = `{"version":1,"rules":[{"id":"r-custom","enabled":true,"when":{"kind":"custom","name":"ready"},"action":{"target_id":"work"}}]}`

func TestRulesListRecordsAndPreview(t *testing.T) {
	cfg := fixtureConfig()
	records := []automation.Record{
		{At: fixedTime, Trigger: "event", Decision: automation.Decision{RuleID: "r1", Reason: "matched", Request: model.SwitchRequest{TargetID: "work"}}},
		{At: fixedTime.Add(1), Trigger: "event", Decision: automation.Decision{RuleID: "r2", Reason: "cooldown", Request: model.SwitchRequest{TargetID: "work"}}},
	}
	recordsRaw, _ := json.Marshal(records)
	decisions := []automation.Decision{{RuleID: "r-custom", EventID: "cli-test", Reason: "matched", Request: model.SwitchRequest{TargetID: "work"}, DisplayIDs: []model.DisplayID{"left", "right"}}}
	decisionsRaw, _ := json.Marshal(decisions)

	var seenPreviewEvent model.Event
	f := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSnapshotAction:
				return customSnapshotResponse(t, testGeneration, cfg, sampleRulesDoc, true), nil
			case model.ManagementRuleRecords:
				return model.ManagementResponse{Generation: testGeneration, Data: recordsRaw}, nil
			case model.ManagementPreviewRules:
				var data model.ManagementPreviewRulesData
				if err := model.DecodeJSON(req.Data, &data); err != nil {
					t.Fatalf("解码 preview_rules 请求失败: %v", err)
				}
				seenPreviewEvent = data.Event
				return model.ManagementResponse{Generation: testGeneration, Data: decisionsRaw}, nil
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	// 1. rules list
	listRes := invoke(context.Background(), f, "--json", "rules", "list")
	if listRes.code != ExitOK {
		t.Fatalf("rules list 失败: %+v", listRes)
	}
	var listData struct {
		Generation      model.RuntimeGeneration `json:"generation"`
		Rules           []automation.Rule       `json:"rules"`
		Writable        bool                    `json:"writable"`
		EngineAvailable bool                    `json:"engine_available"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, listRes.out)["data"], &listData); err != nil || len(listData.Rules) != 1 || listData.Rules[0].ID != "r-custom" || !listData.Writable || !listData.EngineAvailable {
		t.Fatalf("rules list 结果不符: %+v %v", listData, err)
	}

	// 2. rules records + --limit
	recRes := invoke(context.Background(), f, "--json", "rules", "records", "--limit", "1")
	if recRes.code != ExitOK {
		t.Fatalf("rules records 失败: %+v", recRes)
	}
	var recData struct {
		Records []automation.Record `json:"records"`
	}
	if err := json.Unmarshal(decodeEnvelope(t, recRes.out)["data"], &recData); err != nil || len(recData.Records) != 1 || recData.Records[0].Decision.RuleID != "r2" {
		t.Fatalf("rules records --limit 未返回最新一条: %+v %v", recData, err)
	}

	// 3. rules preview 行内 USB 十六进制参数
	usbRes := invoke(context.Background(), f, "--json", "rules", "preview", "--kind", "usb_added", "--usb-vid", "0x04D2", "--usb-pid", "5678", "--usb-serial", "SN-1")
	if usbRes.code != ExitOK {
		t.Fatalf("rules preview usb 失败: %+v", usbRes)
	}
	if seenPreviewEvent.Kind != model.EventUSBAdded || seenPreviewEvent.USB == nil || seenPreviewEvent.USB.VendorID != 0x04D2 || seenPreviewEvent.USB.ProductID != 5678 || seenPreviewEvent.USB.Serial != "SN-1" {
		t.Fatalf("USB 预览事件解析错误: %+v", seenPreviewEvent)
	}

	// 4. rules preview 通过 --event-file 自动补齐缺失 ID/ObservedAt
	eventPath := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(eventPath, []byte(`{"kind":"timer","source":"scheduler","name":"morning"}`), 0600); err != nil {
		t.Fatal(err)
	}
	fileRes := invoke(context.Background(), f, "--json", "rules", "preview", "--event-file", eventPath)
	if fileRes.code != ExitOK {
		t.Fatalf("rules preview --event-file 失败: %+v", fileRes)
	}
	if seenPreviewEvent.Kind != model.EventTimer || seenPreviewEvent.Source != "scheduler" || seenPreviewEvent.Name != "morning" || seenPreviewEvent.ID == "" || seenPreviewEvent.ObservedAt.IsZero() {
		t.Fatalf("文件事件补齐失败: %+v", seenPreviewEvent)
	}

	// 5. 非法参数在连接前被拒绝
	for _, args := range [][]string{
		{"rules"},
		{"rules", "bad"},
		{"rules", "records", "--limit", "-1"},
		{"rules", "preview"},
		{"rules", "preview", "--event-file", eventPath, "--kind", "custom"},
		{"rules", "preview", "--kind", "custom", "--name", "ok", "--usb-vid", "1"},
		{"rules", "preview", "--kind", "unknown"},
	} {
		noop := &fakeClient{cfg: cfg}
		got := invoke(context.Background(), noop, append([]string{"--json"}, args...)...)
		if got.code != ExitUsage || got.dials != 0 {
			t.Fatalf("非法规则参数未被拒绝: args=%v got=%+v", args, got)
		}
	}
}

func TestRulesPrepareApplyAndQueryLifecycle(t *testing.T) {
	cfg := fixtureConfig()
	dir := t.TempDir()
	validFile := filepath.Join(dir, "rules.json")
	if err := os.WriteFile(validFile, []byte(sampleRulesDoc), 0600); err != nil {
		t.Fatal(err)
	}
	badRefFile := filepath.Join(dir, "bad-ref.json")
	if err := os.WriteFile(badRefFile, []byte(`{"version":1,"rules":[{"id":"r-bad","enabled":true,"when":{"kind":"custom","name":"ready"},"action":{"target_id":"missing"}}]}`), 0600); err != nil {
		t.Fatal(err)
	}

	// 本地配置交叉验证拒绝指向不存在目标的规则，不发送 prepare_rules
	fBad := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action == model.ManagementSnapshotAction {
				return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
			}
			t.Fatalf("非法引用规则不应发送 %s", req.Action)
			return model.ManagementResponse{}, nil
		},
	}
	if got := invoke(context.Background(), fBad, "--json", "rules", "prepare", "--file", badRefFile); got.code != ExitUsage {
		t.Fatalf("非法目标引用未被 prepare 拦截: %+v", got)
	}

	// 完整 prepare -> apply -> query 流程（含 apply 必须 --confirm 及类型隔离）
	rulesCommit := func(phase model.CommitPhase) model.ManagementResponse {
		c := &model.CommitStatus{ID: testCommitID, Kind: model.ManagementPrepareRules, Phase: phase, PreparedGeneration: testGeneration}
		if phase == model.CommitAccepted {
			c.Saved, c.Effective = boolValue(false), boolValue(false)
		}
		if phase == model.CommitApplied {
			c.Saved, c.Effective = boolValue(true), boolValue(true)
			c.EffectiveGeneration = "run-next"
		}
		return model.ManagementResponse{Generation: testGeneration, Commit: c}
	}

	applyCalls := 0
	statusAfterApply := 0
	f := &fakeClient{
		cfg: cfg,
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSnapshotAction:
				return customSnapshotResponse(t, testGeneration, cfg, "", true), nil
			case model.ManagementPrepareRules:
				return rulesCommit(model.CommitAccepted), nil
			case model.ManagementCommitStatus:
				if applyCalls == 0 {
					return rulesCommit(model.CommitAccepted), nil
				}
				statusAfterApply++
				if statusAfterApply < 3 {
					return rulesCommit(model.CommitApplying), nil
				}
				return rulesCommit(model.CommitApplied), nil
			case model.ManagementApplyCommit:
				applyCalls++
				return rulesCommit(model.CommitApplying), nil
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	prepRes := invoke(context.Background(), f, "--json", "rules", "prepare", "--file", validFile)
	if prepRes.code != ExitOK || !strings.Contains(prepRes.out, string(testCommitID)) {
		t.Fatalf("rules prepare 失败: %+v", prepRes)
	}

	// apply 缺少 --confirm 直接返回 ExitUsage
	noConfirm := invoke(context.Background(), f, "--json", "rules", "apply", "--generation", string(testGeneration), "--commit", string(testCommitID))
	if noConfirm.code != ExitUsage || noConfirm.dials != 0 {
		t.Fatalf("rules apply 未强制 --confirm: %+v", noConfirm)
	}

	applyRes := invoke(context.Background(), f, "--json", "rules", "apply", "--generation", string(testGeneration), "--commit", string(testCommitID), "--confirm")
	if applyRes.code != ExitOK || applyCalls != 1 || statusAfterApply != 3 || string(decodeEnvelope(t, applyRes.out)["ok"]) != "true" {
		t.Fatalf("rules apply 异步收敛失败: code=%d apply=%d polls=%d out=%s", applyRes.code, applyCalls, statusAfterApply, applyRes.out)
	}

	// 用 schedules apply 去提交 prepare_rules 类型必须被拒绝
	wrongDomain := invoke(context.Background(), f, "--json", "schedules", "apply", "--generation", string(testGeneration), "--commit", string(testCommitID), "--confirm")
	if wrongDomain.code == ExitOK {
		t.Fatalf("跨类型 apply 未被拒绝: %+v", wrongDomain)
	}

	// rules query 查询已生效提交
	fQuery := &fakeClient{managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
		return rulesCommit(model.CommitApplied), nil
	}}
	queryRes := invoke(context.Background(), fQuery, "--json", "rules", "query", "--commit", string(testCommitID))
	if queryRes.code != ExitOK {
		t.Fatalf("rules query 失败: %+v", queryRes)
	}
}
