package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/cli"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func TestMainSIGTERMExitsCanceled(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Windows 不支持向子进程发送 POSIX SIGTERM，保留交叉编译覆盖。
		t.Skip("Windows 不支持 POSIX SIGTERM 发送")
	}

	binPath := filepath.Join(t.TempDir(), "displaykvm")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 cmd/displaykvm 失败: %v\n%s", err, out)
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(strings.NewReader(`{"version":2,"displays":[],"input_schemes":[],"targets":[],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := ipc.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := instance.Close(); closeErr != nil {
			t.Errorf("关闭测试IPC实例失败: %v", closeErr)
		}
	}()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := instance.PublishRuntime(ln.Addr().String(), cfg)
	if err != nil {
		_ = ln.Close()
		t.Fatal(err)
	}

	serverCtx, serverCancel := context.WithCancel(context.Background())
	reqStarted := make(chan struct{})
	var startOnce sync.Once
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ipc.Serve(serverCtx, ln, endpoint.Token, func(ctx context.Context, _ model.Request) model.Response {
			startOnce.Do(func() { close(reqStarted) })
			<-ctx.Done()
			return model.Response{Error: model.NewError(model.CodeCanceled, "canceled", ctx.Err())}
		})
	}()
	defer func() {
		serverCancel()
		select {
		case serveErr := <-serveDone:
			if serveErr != nil && !errors.Is(serveErr, context.Canceled) {
				t.Errorf("假IPC服务异常退出: %v", serveErr)
			}
		case <-time.After(5 * time.Second):
			t.Error("等待假IPC服务停止超时")
		}
	}()

	cmdCtx, cmdCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cmdCancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(cmdCtx, binPath, "--json", "--config-dir", dir, "list")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动子进程失败: %v", err)
	}
	// 仅在尚未退出时兜底清理，防止测试提前失败遗留挂起子进程。
	exited := false
	defer func() {
		if !exited && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	select {
	case <-reqStarted:
	case <-time.After(10 * time.Second):
		t.Fatalf("等待子进程发起IPC请求超时: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("发送 SIGTERM 失败: %v", err)
	}

	waitErr := cmd.Wait()
	exited = true
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != cli.ExitCanceled {
		t.Fatalf("期望退出码 %d，实际 err=%v stdout=%q stderr=%q", cli.ExitCanceled, waitErr, stdout.String(), stderr.String())
	}

	var envelope cli.Envelope
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("解析CLI JSON外壳失败: %v; stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if envelope.OK || envelope.Command != "list" || envelope.Error == nil || envelope.Error.Code != model.CodeCanceled {
		t.Fatalf("CLI取消外壳不符合预期: %+v; stdout=%q stderr=%q", envelope, stdout.String(), stderr.String())
	}
}
