package client

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestClientHistoryManagementMethodsAndCommitSettlement(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 30, 0, 0, time.UTC)
	entry := model.ManagementHistoryEntry{
		ID:        "snap-100-abcd",
		CreatedAt: now,
		Source:    "config",
		Summary:   "修改显示器与端口",
		Revision:  "rev-old",
	}
	var (
		mu         sync.Mutex
		statusPoll int
		maxSteps   = 10
	)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	token := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = ipc.Serve(ctx, listener, token, func(_ context.Context, req model.Request) model.Response {
			resp := model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
			if req.Operation == model.OperationManagementCapabilities {
				resp.Accepted = true
				return resp
			}
			if req.Operation != model.OperationManagement || req.Management == nil {
				resp.Error = model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
				return resp
			}
			mu.Lock()
			defer mu.Unlock()
			mResp := &model.ManagementResponse{Generation: "run-1"}
			switch req.Management.Action {
			case model.ManagementHistoryList:
				data, _ := json.Marshal(model.ManagementHistoryListResponse{
					MaxSteps: maxSteps,
					Enabled:  maxSteps > 0,
					Items:    []model.ManagementHistoryEntry{entry},
				})
				mResp.Data = data
			case model.ManagementHistorySetConfig:
				var cfg model.ManagementHistoryConfig
				_ = model.DecodeJSON(req.Management.Data, &cfg)
				maxSteps = cfg.MaxSteps
				data, _ := json.Marshal(cfg)
				mResp.Data = data
			case model.ManagementHistoryUndo:
				statusPoll = 0
				mResp.Commit = &model.CommitStatus{
					ID:                 "history-commit-1",
					Kind:               model.ManagementHistoryUndo,
					Phase:              model.CommitApplying,
					PreparedGeneration: "run-1",
				}
				data, _ := json.Marshal(model.ManagementHistoryActionResult{
					Action:           model.ManagementHistoryUndo,
					Changed:          true,
					RestoredSnapshot: &entry,
					MaxSteps:         maxSteps,
					Generation:       "run-1",
					CommitID:         "history-commit-1",
				})
				mResp.Data = data
			case model.ManagementHistoryRestore:
				var rReq model.ManagementHistoryRestoreRequest
				_ = model.DecodeJSON(req.Management.Data, &rReq)
				if rReq.SnapshotID == "fail-snap" {
					mResp.Commit = &model.CommitStatus{
						ID:    "history-commit-fail",
						Kind:  model.ManagementHistoryRestore,
						Phase: model.CommitFailed,
						Error: model.NewError(model.CodeIO, "磁盘写入失败", nil),
					}
				} else {
					mResp.Commit = &model.CommitStatus{
						ID:                  "history-commit-2",
						Kind:                model.ManagementHistoryRestore,
						Phase:               model.CommitApplied,
						EffectiveGeneration: "run-3",
					}
				}
				data, _ := json.Marshal(model.ManagementHistoryActionResult{
					Action:           model.ManagementHistoryRestore,
					Changed:          true,
					RestoredSnapshot: &entry,
					MaxSteps:         maxSteps,
					Generation:       "run-1",
					CommitID:         mResp.Commit.ID,
				})
				mResp.Data = data
			case model.ManagementCommitStatus:
				statusPoll++
				phase := model.CommitApplying
				effGen := model.RuntimeGeneration("")
				if statusPoll >= 2 {
					phase = model.CommitApplied
					effGen = "run-2"
					mResp.Generation = "run-2"
				}
				mResp.Commit = &model.CommitStatus{
					ID:                  req.Management.CommitID,
					Kind:                model.ManagementHistoryUndo,
					Phase:               phase,
					EffectiveGeneration: effGen,
				}
			default:
				resp.Error = model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
				return resp
			}
			resp.Management = mResp
			return resp
		})
	}()

	cli, err := New(model.Endpoint{
		Version:         model.EndpointVersion,
		ProtocolVersion: model.ProtocolVersion,
		Network:         "tcp4",
		Address:         listener.Addr().String(),
		Token:           token,
		PID:             1234,
		StartedAt:       now,
	})
	if err != nil {
		t.Fatal(err)
	}

	list, err := cli.HistoryList(context.Background())
	if err != nil || list.MaxSteps != 10 || len(list.Items) != 1 || list.Items[0].ID != entry.ID {
		t.Fatalf("HistoryList 失败: %+v %v", list, err)
	}

	cfg, err := cli.HistorySetConfig(context.Background(), 25)
	if err != nil || cfg.MaxSteps != 25 {
		t.Fatalf("HistorySetConfig 失败: %+v %v", cfg, err)
	}
	if _, err := cli.HistorySetConfig(context.Background(), 51); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("超限步数应在客户端被拒绝: %v", err)
	}

	undoRes, err := cli.HistoryUndo(context.Background())
	if err != nil || !undoRes.Changed || undoRes.Generation != "run-2" {
		t.Fatalf("HistoryUndo 未正确等待热重载终态: %+v %v", undoRes, err)
	}

	restoreRes, err := cli.HistoryRestore(context.Background(), entry.ID)
	if err != nil || !restoreRes.Changed || restoreRes.Generation != "run-3" {
		t.Fatalf("HistoryRestore 失败: %+v %v", restoreRes, err)
	}

	if _, err := cli.HistoryRestore(context.Background(), "fail-snap"); model.CodeOf(err) != model.CodeIO {
		t.Fatalf("HistoryRestore 失败终态应透传错误: %v", err)
	}
}
