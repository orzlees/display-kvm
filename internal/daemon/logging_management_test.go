package daemon

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestManagementLoggingActionsOverIPC(t *testing.T) {
	queue := &fakeQueue{}
	service, err := New(queue)
	if err != nil {
		t.Fatal(err)
	}

	logDir := filepath.Join(t.TempDir(), "logs")
	current := model.ManagementLoggingState{
		Config: model.ManagementLoggingConfig{
			Dir:           "",
			Level:         "warn",
			MaxSizeMB:     10,
			AutoClean:     true,
			RetentionDays: 7,
		},
		EffectiveDir: logDir,
		ActivePath:   filepath.Join(logDir, "displaykvmd.log"),
		DefaultDir:   logDir,
	}

	if err := service.RegisterManagement(func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
		resp := model.ManagementResponse{Generation: "run-log-ipc"}
		switch req.Action {
		case model.ManagementLoggingGet:
			data, err := json.Marshal(current)
			resp.Data = data
			return resp, err
		case model.ManagementLoggingSet:
			var next model.ManagementLoggingConfig
			if err := model.DecodeJSON(req.Data, &next); err != nil {
				return resp, err
			}
			if err := next.Validate(); err != nil {
				return resp, err
			}
			current.Config = next
			if next.Dir != "" {
				current.EffectiveDir = next.Dir
				current.ActivePath = filepath.Join(next.Dir, "displaykvmd.log")
			}
			data, err := json.Marshal(current)
			resp.Data = data
			return resp, err
		case model.ManagementLoggingClean:
			var cleanReq model.ManagementLoggingCleanRequest
			if len(req.Data) > 0 {
				if err := model.DecodeJSON(req.Data, &cleanReq); err != nil {
					return resp, err
				}
			}
			data, err := json.Marshal(model.ManagementLoggingCleanResult{
				Dir:          current.EffectiveDir,
				RemovedFiles: 2,
				FreedBytes:   4096,
			})
			resp.Data = data
			return resp, err
		default:
			return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
		}
	}, nil); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("A", 43)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- service.Run(ctx, ln, token)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	select {
	case <-service.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("daemon 未就绪")
	}

	c, err := client.New(model.Endpoint{
		Version:         model.EndpointVersion,
		ProtocolVersion: model.ProtocolVersion,
		Network:         "tcp4",
		Address:         ln.Addr().String(),
		Token:           token,
		PID:             1,
		StartedAt:       time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = ipc.PublicError(nil)

	gotState, err := c.LoggingState(context.Background())
	if err != nil || gotState.Config.Level != "warn" || gotState.EffectiveDir != logDir {
		t.Fatalf("LoggingState 失败: %+v %v", gotState, err)
	}

	nextDir := filepath.Join(t.TempDir(), "next-logs")
	updated, err := c.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Dir:           nextDir,
		Level:         "debug",
		MaxSizeMB:     32,
		AutoClean:     false,
		RetentionDays: 3,
	})
	if err != nil || updated.Config.Level != "debug" || updated.EffectiveDir != nextDir {
		t.Fatalf("UpdateLogging 失败: %+v %v", updated, err)
	}

	zero := 0
	cleanRes, err := c.CleanLogs(context.Background(), &zero)
	if err != nil || cleanRes.RemovedFiles != 2 || cleanRes.FreedBytes != 4096 || cleanRes.Dir != nextDir {
		t.Fatalf("CleanLogs 失败: %+v %v", cleanRes, err)
	}

	if _, err := c.UpdateLogging(context.Background(), model.ManagementLoggingConfig{
		Level:     "invalid",
		MaxSizeMB: 10,
	}); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("非法日志等级应在客户端校验阶段被拒绝: %v", err)
	}
}
