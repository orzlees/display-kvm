package client

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestClientLoggingState(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "displaykvm")
	defaultDir := filepath.Join(t.TempDir(), "displaykvm-default", "logs")
	want := model.ManagementLoggingState{
		Config: model.ManagementLoggingConfig{
			Dir:           logDir,
			Level:         "info",
			MaxSizeMB:     20,
			AutoClean:     true,
			RetentionDays: 14,
		},
		EffectiveDir: logDir,
		ActivePath:   filepath.Join(logDir, "displaykvmd.log"),
		DefaultDir:   defaultDir,
	}
	t.Run("success", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
			if req.Action != model.ManagementLoggingGet || req.Data != nil {
				t.Errorf("非预期请求: %+v", req)
			}
			raw, _ := json.Marshal(want)
			return model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: raw}}
		})
		got, err := cli.LoggingState(context.Background())
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("LoggingState 返回异常: got=%+v err=%v", got, err)
		}
	})
	for _, tc := range []struct {
		name string
		resp model.Response
		want model.ErrorCode
	}{
		{
			name: "missing-data",
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1"}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "non-object-json",
			// 经真实 IPC 编码须使用合法 JSON；非对象字符串会命中客户端 model.DecodeJSON 拒绝分支。
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: json.RawMessage(`"bad"`)}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "invalid-dto",
			resp: model.Response{Management: &model.ManagementResponse{
				Generation: "run-1",
				Data:       json.RawMessage(`{"config":{"level":"info","max_size_mb":10,"retention_days":7},"effective_dir":""}`),
			}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "server-error",
			resp: model.Response{Error: model.NewError(model.CodePermissionDenied, "无权限读取日志状态", nil)},
			want: model.CodePermissionDenied,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
				return tc.resp
			})
			if _, err := cli.LoggingState(context.Background()); model.CodeOf(err) != tc.want {
				t.Fatalf("期望错误码 %s，实际: %v", tc.want, err)
			}
		})
	}
}

func TestClientLoggingUpdate(t *testing.T) {
	validDir := filepath.Join(t.TempDir(), "displaykvm")
	defaultDir := filepath.Join(t.TempDir(), "displaykvm-default", "logs")
	validCfg := model.ManagementLoggingConfig{
		Dir:           validDir,
		Level:         "debug",
		MaxSizeMB:     32,
		AutoClean:     true,
		RetentionDays: 30,
	}
	wantState := model.ManagementLoggingState{
		Config:       validCfg,
		EffectiveDir: validCfg.Dir,
		ActivePath:   filepath.Join(validDir, "displaykvmd.log"),
		DefaultDir:   defaultDir,
	}
	t.Run("success", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
			if req.Action != model.ManagementLoggingSet {
				t.Errorf("非预期动作: %s", req.Action)
			}
			var gotCfg model.ManagementLoggingConfig
			if err := model.DecodeJSON(req.Data, &gotCfg); err != nil {
				t.Errorf("解码请求负载失败: %v", err)
			}
			if gotCfg != validCfg {
				t.Errorf("请求负载不一致: got=%+v want=%+v", gotCfg, validCfg)
			}
			raw, _ := json.Marshal(wantState)
			return model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: raw}}
		})
		got, err := cli.UpdateLogging(context.Background(), validCfg)
		if err != nil || !reflect.DeepEqual(got, wantState) {
			t.Fatalf("UpdateLogging 返回异常: got=%+v err=%v", got, err)
		}
	})
	t.Run("client-validation-no-rpc", func(t *testing.T) {
		var calls atomic.Int32
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			calls.Add(1)
			return model.Response{}
		})
		for _, bad := range []model.ManagementLoggingConfig{
			{Dir: "relative/logs", Level: "info", MaxSizeMB: 10, RetentionDays: 7},
			{Level: "trace", MaxSizeMB: 10, RetentionDays: 7},
			{Level: "info", MaxSizeMB: 0, RetentionDays: 7},
			{Level: "info", MaxSizeMB: 10, RetentionDays: -1},
		} {
			if _, err := cli.UpdateLogging(context.Background(), bad); model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("非法配置应被客户端拒绝: %+v err=%v", bad, err)
			}
		}
		if calls.Load() != 0 {
			t.Fatalf("客户端校验失败不得发起 RPC，实际calls=%d", calls.Load())
		}
	})
	for _, tc := range []struct {
		name string
		resp model.Response
		want model.ErrorCode
	}{
		{
			name: "missing-data",
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1"}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "corrupt-json",
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: json.RawMessage(`[]`)}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "invalid-dto",
			resp: model.Response{Management: &model.ManagementResponse{
				Generation: "run-1",
				// 使用 strconv.Quote 确保 Windows 反斜杠在 JSON 中合法转义，使 max_size_mb: 501 成为唯一失败原因。
				Data:       json.RawMessage(`{"config":{"level":"info","max_size_mb":501,"retention_days":7},"effective_dir":` + strconv.Quote(validDir) + `}`),
			}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "server-error",
			resp: model.Response{Error: model.NewError(model.CodeIO, "写入日志配置失败", nil)},
			want: model.CodeIO,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
				return tc.resp
			})
			if _, err := cli.UpdateLogging(context.Background(), validCfg); model.CodeOf(err) != tc.want {
				t.Fatalf("期望错误码 %s，实际: %v", tc.want, err)
			}
		})
	}
}

func TestClientLoggingClean(t *testing.T) {
	want := model.ManagementLoggingCleanResult{
		Dir:          filepath.Join(t.TempDir(), "displaykvm"),
		RemovedFiles: 3,
		FreedBytes:   4096,
	}
	t.Run("nil-retention-keeps-data-nil", func(t *testing.T) {
		cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
			if req.Action != model.ManagementLoggingClean {
				t.Errorf("非预期动作: %s", req.Action)
			}
			// 线缆兼容护栏：CleanLogs(ctx, nil) 必须维持 Data == nil。
			if req.Data != nil {
				t.Errorf("CleanLogs(ctx, nil) 必须保持 Data == nil，实际: %s", string(req.Data))
			}
			raw, _ := json.Marshal(want)
			return model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: raw}}
		})
		got, err := cli.CleanLogs(context.Background(), nil)
		if err != nil || got != want {
			t.Fatalf("CleanLogs(nil) 返回异常: got=%+v err=%v", got, err)
		}
	})
	for _, tc := range []struct {
		name string
		days int
	}{
		{name: "explicit-retention-zero", days: 0},
		{name: "explicit-retention-seven", days: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.days
			cli := newMockManagementClient(t, func(_ context.Context, req model.ManagementRequest) model.Response {
				var cleanReq model.ManagementLoggingCleanRequest
				if err := model.DecodeJSON(req.Data, &cleanReq); err != nil {
					t.Errorf("解码清理请求失败: %v", err)
				}
				if cleanReq.RetentionDays == nil || *cleanReq.RetentionDays != d {
					t.Errorf("清理天数不一致: got=%+v want=%d", cleanReq.RetentionDays, d)
				}
				raw, _ := json.Marshal(want)
				return model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: raw}}
			})
			got, err := cli.CleanLogs(context.Background(), &d)
			if err != nil || got != want {
				t.Fatalf("CleanLogs(%d) 返回异常: got=%+v err=%v", d, got, err)
			}
		})
	}
	t.Run("client-validation-no-rpc", func(t *testing.T) {
		var calls atomic.Int32
		cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
			calls.Add(1)
			return model.Response{}
		})
		neg := -1
		if _, err := cli.CleanLogs(context.Background(), &neg); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("负数保留天数应被客户端拒绝: %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("客户端校验失败不得发起 RPC，实际calls=%d", calls.Load())
		}
	})
	for _, tc := range []struct {
		name string
		resp model.Response
		want model.ErrorCode
	}{
		{
			name: "missing-data",
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1"}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "non-object-json",
			resp: model.Response{Management: &model.ManagementResponse{Generation: "run-1", Data: json.RawMessage(`123`)}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "invalid-dto",
			resp: model.Response{Management: &model.ManagementResponse{
				Generation: "run-1",
				Data:       json.RawMessage(`{"dir":"","removed_files":-1,"freed_bytes":0}`),
			}},
			want: model.CodeInvalidRequest,
		},
		{
			name: "server-error",
			resp: model.Response{Error: model.NewError(model.CodeBackendUnavailable, "日志清理繁忙", nil)},
			want: model.CodeBackendUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newMockManagementClient(t, func(_ context.Context, _ model.ManagementRequest) model.Response {
				return tc.resp
			})
			if _, err := cli.CleanLogs(context.Background(), nil); model.CodeOf(err) != tc.want {
				t.Fatalf("期望错误码 %s，实际: %v", tc.want, err)
			}
		})
	}
}
