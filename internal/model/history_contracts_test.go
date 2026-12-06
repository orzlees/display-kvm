package model

import (
	"testing"
	"time"
)

func TestManagementHistoryProtocolContracts(t *testing.T) {
	// 4 个历史管理动作无需 ExpectedGeneration 即可通过请求校验。
	for _, action := range []ManagementAction{
		ManagementHistoryList,
		ManagementHistoryUndo,
		ManagementHistoryRestore,
		ManagementHistorySetConfig,
	} {
		req := ManagementRequest{Action: action}
		if err := req.Validate(); err != nil {
			t.Fatalf("历史管理动作 %s 应通过校验: %v", action, err)
		}
	}

	// 步数配置边界校验。
	for _, okSteps := range []int{0, 1, 10, 50} {
		if err := (ManagementHistoryConfig{MaxSteps: okSteps}).Validate(); err != nil {
			t.Fatalf("合法步数 %d 应通过校验: %v", okSteps, err)
		}
	}
	for _, badSteps := range []int{-1, 51} {
		if err := (ManagementHistoryConfig{MaxSteps: badSteps}).Validate(); CodeOf(err) != CodeInvalidRequest {
			t.Fatalf("非法步数 %d 应被拒绝: %v", badSteps, err)
		}
	}

	// Restore 请求与条目校验。
	if err := (ManagementHistoryRestoreRequest{SnapshotID: "snap-1-abc"}).Validate(); err != nil {
		t.Fatalf("合法快照 ID 应通过校验: %v", err)
	}
	if err := (ManagementHistoryRestoreRequest{SnapshotID: "../bad"}).Validate(); CodeOf(err) != CodeInvalidRequest {
		t.Fatalf("非法快照 ID 应被拒绝: %v", err)
	}

	entry := ManagementHistoryEntry{
		ID:        "snap-1-abc",
		CreatedAt: time.Now().UTC(),
		Source:    "rules",
		Summary:   "更新 2 条事件规则",
		Revision:  "rev-1",
	}
	if err := entry.Validate(); err != nil {
		t.Fatalf("合法历史条目应通过校验: %v", err)
	}
	listResp := ManagementHistoryListResponse{
		MaxSteps: 10,
		Enabled:  true,
		Items:    []ManagementHistoryEntry{entry},
	}
	if err := listResp.Validate(); err != nil {
		t.Fatalf("合法列表响应应通过校验: %v", err)
	}
	actionRes := ManagementHistoryActionResult{
		Action:           ManagementHistoryUndo,
		Changed:          true,
		RestoredSnapshot: &entry,
		MaxSteps:         10,
		Generation:       "run-2",
		CommitID:         "history-123",
	}
	if err := actionRes.Validate(); err != nil {
		t.Fatalf("合法回退响应应通过校验: %v", err)
	}
}
