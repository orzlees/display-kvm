package client

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func newMockManagementClient(t *testing.T, handler func(context.Context, model.ManagementRequest) model.Response) *Client {
	t.Helper()
	endpoint := testEndpoint()
	serverCtx, stopServer := context.WithCancel(context.Background())
	t.Cleanup(stopServer)
	cli, err := NewWithTransport(endpoint, func(_ context.Context, _, _ string) (net.Conn, error) {
		server, peer := net.Pipe()
		go ipc.ServeConn(serverCtx, server, endpoint.Token, func(ctx context.Context, req model.Request) model.Response {
			resp := model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
			if req.Operation == model.OperationManagementCapabilities {
				resp.Accepted = true
				return resp
			}
			if req.Operation != model.OperationManagement || req.Management == nil {
				resp.Error = model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
				return resp
			}
			out := handler(ctx, *req.Management)
			out.Version = model.ProtocolVersion
			out.ID = req.ID
			out.Operation = req.Operation
			return out
		})
		return peer, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return cli
}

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

func testHistoryActionPayload(action model.ManagementAction, commitID model.RequestID) json.RawMessage {
	raw, _ := json.Marshal(model.ManagementHistoryActionResult{
		Action:     action,
		Changed:    true,
		MaxSteps:   10,
		Generation: "run-1",
		CommitID:   commitID,
	})
	return raw
}

func TestClientHistoryListNormalizesNilItems(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
	}{
		{name: "null-items", raw: json.RawMessage(`{"max_steps":10,"enabled":true,"items":null}`)},
		{name: "omitted-items", raw: json.RawMessage(`{"max_steps":10,"enabled":true}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
				return model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: tc.raw}}
			})
			list, err := cli.HistoryList(context.Background())
			if err != nil {
				t.Fatalf("HistoryList 失败: %v", err)
			}
			if list.Items == nil || len(list.Items) != 0 {
				t.Fatalf("Items 应归一化为非 nil 空切片: %#v", list.Items)
			}
		})
	}
}

func TestClientHistoryCommitUnknownTerminal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		polled    bool
		commitErr *model.Error
		wantCode  model.ErrorCode
		wantPolls int32
	}{
		{
			name:      "initial-unknown-with-error",
			commitErr: model.NewError(model.CodeBackendUnavailable, "状态证据不足", nil),
			wantCode:  model.CodeBackendUnavailable,
			wantPolls: 0,
		},
		{
			name:      "initial-unknown-without-error",
			wantCode:  model.CodeIO,
			wantPolls: 0,
		},
		{
			name:      "polled-unknown-with-error",
			polled:    true,
			commitErr: model.NewError(model.CodeBackendUnavailable, "热重载结果未知", nil),
			wantCode:  model.CodeBackendUnavailable,
			wantPolls: 1,
		},
		{
			name:      "polled-unknown-without-error",
			polled:    true,
			wantCode:  model.CodeIO,
			wantPolls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var polls atomic.Int32
			cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
				switch req.Action {
				case model.ManagementHistoryUndo:
					phase := model.CommitUnknown
					var cErr *model.Error
					if tc.polled {
						phase = model.CommitApplying
					} else {
						cErr = tc.commitErr
					}
					return model.Response{Management: &model.ManagementResponse{
						Generation: "run-1",
						Commit: &model.CommitStatus{
							ID:    "history-unknown-1",
							Kind:  model.ManagementHistoryUndo,
							Phase: phase,
							Error: cErr,
						},
						Data: testHistoryActionPayload(model.ManagementHistoryUndo, "history-unknown-1"),
					}}
				case model.ManagementCommitStatus:
					polls.Add(1)
					return model.Response{Management: &model.ManagementResponse{
						Generation: "run-1",
						Commit: &model.CommitStatus{
							ID:    req.CommitID,
							Kind:  model.ManagementHistoryUndo,
							Phase: model.CommitUnknown,
							Error: tc.commitErr,
						},
					}}
				default:
					return model.Response{Error: model.NewError(model.CodeUnsupportedOperation, "unexpected", nil)}
				}
			})
			_, err := cli.HistoryUndo(context.Background())
			if model.CodeOf(err) != tc.wantCode {
				t.Fatalf("期望错误码 %s，实际: %v", tc.wantCode, err)
			}
			if polls.Load() != tc.wantPolls {
				t.Fatalf("CommitUnknown 应立即视为终态停止轮询: gotPolls=%d want=%d", polls.Load(), tc.wantPolls)
			}
		})
	}
}

func TestClientHistoryCommitAppliedWithNonFatalError(t *testing.T) {
	cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
		return model.Response{Management: &model.ManagementResponse{
			Generation: "run-1",
			Commit: &model.CommitStatus{
				ID:                  "history-applied-diag",
				Kind:                model.ManagementHistoryUndo,
				Phase:               model.CommitApplied,
				EffectiveGeneration: "run-9",
				Error:               model.NewError(model.CodeIO, "目录同步告警", nil),
			},
			Data: testHistoryActionPayload(model.ManagementHistoryUndo, "history-applied-diag"),
		}}
	})
	res, err := cli.HistoryUndo(context.Background())
	if err != nil {
		t.Fatalf("CommitApplied 附带非致命诊断仍应返回成功: %v", err)
	}
	if res.Generation != "run-9" {
		t.Fatalf("未更新 EffectiveGeneration: got=%s want=run-9", res.Generation)
	}
}

func TestClientHistorySettleFailedWithoutErrorWrapsCodeIO(t *testing.T) {
	cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
		return model.Response{}
	})
	resp := model.ManagementResponse{
		Generation: "run-1",
		Commit: &model.CommitStatus{
			ID:    "history-failed-nil-err",
			Kind:  model.ManagementHistoryUndo,
			Phase: model.CommitFailed,
		},
	}
	_, err := cli.settleHistoryAction(context.Background(), resp, model.ManagementHistoryActionResult{
		Action: model.ManagementHistoryUndo,
	})
	if model.CodeOf(err) != model.CodeIO {
		t.Fatalf("CommitFailed 缺少 Error 时应兜底包装为 CodeIO: %v", err)
	}
}

func TestClientHistoryPollTimeoutAndCancel(t *testing.T) {
	newApplyingClient := func(t *testing.T, polls *atomic.Int32) *Client {
		t.Helper()
		return newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
			switch req.Action {
			case model.ManagementHistoryUndo:
				return model.Response{Management: &model.ManagementResponse{
					Generation: "run-1",
					Commit: &model.CommitStatus{
						ID:    "history-stuck-1",
						Kind:  model.ManagementHistoryUndo,
						Phase: model.CommitApplying,
					},
					Data: testHistoryActionPayload(model.ManagementHistoryUndo, "history-stuck-1"),
				}}
			case model.ManagementCommitStatus:
				polls.Add(1)
				return model.Response{Management: &model.ManagementResponse{
					Generation: "run-1",
					Commit: &model.CommitStatus{
						ID:    req.CommitID,
						Kind:  model.ManagementHistoryUndo,
						Phase: model.CommitApplying,
					},
				}}
			default:
				return model.Response{Error: model.NewError(model.CodeUnsupportedOperation, "unexpected", nil)}
			}
		})
	}

	t.Run("explicit-deadline-timeout", func(t *testing.T) {
		var polls atomic.Int32
		cli := newApplyingClient(t, &polls)
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
		defer cancel()
		if _, err := cli.HistoryUndo(ctx); model.CodeOf(err) != model.CodeTimeout {
			t.Fatalf("轮询超时应返回 CodeTimeout: %v", err)
		}
		if polls.Load() < 2 {
			t.Fatalf("超时前应执行退避轮询: polls=%d", polls.Load())
		}
	})

	t.Run("no-deadline-fallback-timeout", func(t *testing.T) {
		orig := historyPollTimeout
		historyPollTimeout = 90 * time.Millisecond
		t.Cleanup(func() { historyPollTimeout = orig })

		var polls atomic.Int32
		cli := newApplyingClient(t, &polls)
		if _, err := cli.HistoryUndo(context.Background()); model.CodeOf(err) != model.CodeTimeout {
			t.Fatalf("无 deadline ctx 应兜底超时返回 CodeTimeout: %v", err)
		}
		if polls.Load() < 2 {
			t.Fatalf("兜底超时前应执行退避轮询: polls=%d", polls.Load())
		}
	})

	t.Run("non-terminal-exhausts-schedule", func(t *testing.T) {
		orig := historyPollTimeout
		// 长于旧实现 7 步总退避（970ms），验证不会在退避耗尽后返回假成功。
		historyPollTimeout = 1150 * time.Millisecond
		t.Cleanup(func() { historyPollTimeout = orig })

		var polls atomic.Int32
		cli := newApplyingClient(t, &polls)
		if _, err := cli.HistoryUndo(context.Background()); model.CodeOf(err) != model.CodeTimeout {
			t.Fatalf("持续非终态耗尽退避后不得假成功，应返回 CodeTimeout: %v", err)
		}
		if polls.Load() < 7 {
			t.Fatalf("应覆盖全部退避阶段后继续等待至超时: polls=%d", polls.Load())
		}
	})

	t.Run("external-cancel", func(t *testing.T) {
		var polls atomic.Int32
		cli := newApplyingClient(t, &polls)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(40 * time.Millisecond)
			cancel()
		}()
		if _, err := cli.HistoryUndo(ctx); model.CodeOf(err) != model.CodeCanceled {
			t.Fatalf("外部取消应返回 CodeCanceled: %v", err)
		}
	})

	t.Run("pre-canceled-non-terminal", func(t *testing.T) {
		var polls atomic.Int32
		cli := newApplyingClient(t, &polls)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		resp := model.ManagementResponse{
			Generation: "run-1",
			Commit: &model.CommitStatus{
				ID:    "history-stuck-2",
				Kind:  model.ManagementHistoryUndo,
				Phase: model.CommitApplying,
			},
		}
		_, err := cli.settleHistoryAction(ctx, resp, model.ManagementHistoryActionResult{Action: model.ManagementHistoryUndo})
		if model.CodeOf(err) != model.CodeCanceled {
			t.Fatalf("预取消非终态应返回 CodeCanceled: %v", err)
		}
		if polls.Load() != 0 {
			t.Fatalf("预取消不得发出轮询 RPC: polls=%d", polls.Load())
		}
	})

	t.Run("pre-canceled-already-terminal", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			return model.Response{}
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		resp := model.ManagementResponse{
			Generation: "run-1",
			Commit: &model.CommitStatus{
				ID:                  "history-done-1",
				Kind:                model.ManagementHistoryUndo,
				Phase:               model.CommitApplied,
				EffectiveGeneration: "run-4",
			},
		}
		res, err := cli.settleHistoryAction(ctx, resp, model.ManagementHistoryActionResult{Action: model.ManagementHistoryUndo})
		if err != nil || res.Generation != "run-4" {
			t.Fatalf("已终态结果不得被预取消覆盖: res=%+v err=%v", res, err)
		}
	})
}

func TestClientHistoryInvalidDataAndMarshalWrap(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "history-list-corrupt-json",
			call: func(c *Client) error {
				_, err := c.HistoryList(context.Background())
				return err
			},
		},
		{
			name: "history-undo-corrupt-json",
			call: func(c *Client) error {
				_, err := c.HistoryUndo(context.Background())
				return err
			},
		},
		{
			name: "history-restore-corrupt-json",
			call: func(c *Client) error {
				_, err := c.HistoryRestore(context.Background(), "snap-100-abcd")
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
				return model.Response{Management: &model.ManagementResponse{
					Generation: "run-1",
					// 经真实 IPC 编码须使用合法 JSON；非对象数组会命中客户端 model.DecodeJSON 拒绝分支。
					Data: json.RawMessage(`[]`),
				}}
			})
			if err := tc.call(cli); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("脏 resp.Data 应返回 CodeInvalidRequest: %v", err)
			}
		})
	}

	t.Run("history-list-invalid-dto", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			return model.Response{Management: &model.ManagementResponse{
				Generation: "run-1",
				Data:       json.RawMessage(`{"max_steps":99,"enabled":true}`),
			}}
		})
		if _, err := cli.HistoryList(context.Background()); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法列表 DTO 应返回 CodeInvalidRequest: %v", err)
		}
	})

	t.Run("history-undo-invalid-dto", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			return model.Response{Management: &model.ManagementResponse{
				Generation: "run-1",
				Data:       json.RawMessage(`{"action":"wrong","max_steps":10}`),
			}}
		})
		if _, err := cli.HistoryUndo(context.Background()); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法历史动作 DTO 应返回 CodeInvalidRequest: %v", err)
		}
	})

	t.Run("marshal-error-wrapped-as-invalid-request", func(t *testing.T) {
		var calls atomic.Int32
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			calls.Add(1)
			return model.Response{}
		})
		_, _, err := callManagementJSON[model.ManagementHistoryConfig](
			context.Background(), cli, model.ManagementHistorySetConfig, make(chan int), "invalid",
		)
		if model.CodeOf(err) != model.CodeInvalidRequest || !strings.Contains(err.Error(), "序列化") {
			t.Fatalf("json.Marshal 失败应包装为 CodeInvalidRequest，而非裸返标准库错误: %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("序列化失败不得发起 RPC: calls=%d", calls.Load())
		}
	})
}

func TestClientHistoryPollRejectsMissingOrMismatchedCommitID(t *testing.T) {
	for _, tc := range []struct {
		name   string
		commit *model.CommitStatus
	}{
		{name: "nil-commit", commit: nil},
		{
			name: "mismatched-commit-id",
			commit: &model.CommitStatus{
				ID:    "history-other-id",
				Kind:  model.ManagementHistoryUndo,
				Phase: model.CommitApplying,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var polls atomic.Int32
			cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
				switch req.Action {
				case model.ManagementHistoryUndo:
					return model.Response{Management: &model.ManagementResponse{
						Generation: "run-1",
						Commit: &model.CommitStatus{
							ID:    "history-expected-1",
							Kind:  model.ManagementHistoryUndo,
							Phase: model.CommitApplying,
						},
						Data: testHistoryActionPayload(model.ManagementHistoryUndo, "history-expected-1"),
					}}
				case model.ManagementCommitStatus:
					polls.Add(1)
					return model.Response{Management: &model.ManagementResponse{
						Generation: "run-1",
						Commit:     tc.commit,
					}}
				default:
					return model.Response{Error: model.NewError(model.CodeUnsupportedOperation, "unexpected", nil)}
				}
			})

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := cli.HistoryUndo(ctx); model.CodeOf(err) != model.CodeTransport {
				t.Fatalf("缺失或错配 CommitID 应立即返回 CodeTransport: %v", err)
			}
			if polls.Load() != 1 {
				t.Fatalf("缺失或错配 CommitID 应立即失败且不继续轮询: polls=%d", polls.Load())
			}
		})
	}
}
