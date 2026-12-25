package cmdrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

// TestCommandFixture 仅重启本测试二进制作为可控子进程替身，
// 不依赖外部硬件工具，也不接触显示器或 I2C 设备。
func TestCommandFixture(t *testing.T) {
	marker := -1
	for i, arg := range os.Args {
		if arg == "displaykvm-cmdrun-fixture" {
			marker = i
			break
		}
	}
	if marker < 0 {
		return
	}
	args := os.Args[marker+1:]
	if len(args) == 0 {
		os.Exit(9)
	}
	switch args[0] {
	case "output":
		fmt.Fprint(os.Stdout, "stdout-line\n")
		fmt.Fprint(os.Stderr, "stderr-line\n")
		os.Exit(0)
	case "failure":
		fmt.Fprint(os.Stderr, "fixture exit failure\n")
		os.Exit(7)
	case "locale":
		fmt.Fprintf(os.Stdout, "%s:%s", os.Getenv("LC_ALL"), os.Getenv("LANG"))
		os.Exit(0)
	case "wait":
		if len(args) != 2 || os.WriteFile(args[1]+".pending", []byte(strconv.Itoa(os.Getpid())), 0600) != nil {
			os.Exit(9)
		}
		// 原子发布 PID 文件，避免父测试读到空或半写入内容。
		if os.Rename(args[1]+".pending", args[1]) != nil {
			os.Exit(9)
		}
		for {
			time.Sleep(time.Hour)
		}
	case "flood":
		chunk := strings.Repeat("x", 8192)
		for {
			fmt.Fprint(os.Stdout, chunk)
			fmt.Fprint(os.Stderr, chunk)
		}
	default:
		os.Exit(9)
	}
}

func fixtureCommand(t *testing.T, mode string, extra ...string) (string, []string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestCommandFixture$", "--", "displaykvm-cmdrun-fixture", mode}
	return executable, append(args, extra...)
}

func TestExecRunnerCapturesOutputExitAndLocaleOption(t *testing.T) {
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("LANG", "zh_CN.UTF-8")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	path, args := fixtureCommand(t, "output")
	output, err := (ExecRunner{Options: Options{ToolLabel: "fixture"}}).Run(ctx, path, args...)
	if err != nil || output.Stdout != "stdout-line\n" || output.Stderr != "stderr-line\n" {
		t.Fatalf("必须分别保留 stdout 与 stderr：%+v %v", output, err)
	}

	path, args = fixtureCommand(t, "failure")
	output, err = (ExecRunner{}).Run(ctx, path, args...)
	if err == nil || !strings.Contains(output.Stderr, "fixture exit failure") {
		t.Fatalf("必须保留非零退出及 stderr：%+v %v", output, err)
	}

	path, args = fixtureCommand(t, "locale")
	output, err = (ExecRunner{Options: Options{ForceCLocale: true}}).Run(ctx, path, args...)
	if err != nil || output.Stdout != "C:C" {
		t.Fatalf("ForceCLocale=true 须覆盖子进程 LC_ALL/LANG 为 C：%+v %v", output, err)
	}

	output, err = (ExecRunner{Options: Options{ForceCLocale: false}}).Run(ctx, path, args...)
	if err != nil || output.Stdout != "zh_CN.UTF-8:zh_CN.UTF-8" {
		t.Fatalf("ForceCLocale=false 不应覆盖子进程语言环境：%+v %v", output, err)
	}

	if got := os.Getenv("LC_ALL"); got != "zh_CN.UTF-8" {
		t.Fatalf("不得修改父进程 LC_ALL：%q", got)
	}
}

func TestExecRunnerRejectsInvalidExecutableAndPreCanceledContext(t *testing.T) {
	runner := ExecRunner{Options: Options{ToolLabel: "m1ddc"}}
	for _, path := range []string{"", "m1ddc", "./m1ddc", "/usr/bin/m1ddc\x00"} {
		_, err := runner.Run(context.Background(), path)
		if model.CodeOf(err) != model.CodeBackendUnavailable {
			t.Fatalf("非法路径必须拒绝：%q %v", path, err)
		}
		if !strings.Contains(err.Error(), "m1ddc") {
			t.Fatalf("错误提示应携带 ToolLabel：%v", err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runner.Run(ctx, "/never-executed"); !errors.Is(err, context.Canceled) {
		t.Fatalf("启动前取消必须原样保留：%v", err)
	}
}

func TestForceCLocaleEnvReplacesExistingEntriesOnly(t *testing.T) {
	got := forceCLocaleEnv([]string{
		"PATH=/usr/bin",
		"LC_ALL=fr_FR.UTF-8",
		"LANG=de_DE.UTF-8",
		"LC_MESSAGES=es_ES.UTF-8",
		"HOME=/tmp/home",
	})
	want := []string{
		"PATH=/usr/bin",
		"LC_MESSAGES=es_ES.UTF-8",
		"HOME=/tmp/home",
		"LC_ALL=C",
		"LANG=C",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("forceCLocaleEnv 结果不符：got=%v want=%v", got, want)
	}
}

func TestClassifyRunResultPrioritizesContextErrorOverExceeded(t *testing.T) {
	cause := errors.New("killed")
	out := Output{Stdout: "partial"}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := classifyRunResult(canceledCtx, out, true, cause, "ddcutil")
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || model.CodeOf(err) == model.CodeMessageTooLarge {
		t.Fatalf("ctx.Err() 必须优先于 exceeded：%v", err)
	}

	_, err = classifyRunResult(context.Background(), out, true, cause, "ddcutil")
	if model.CodeOf(err) != model.CodeMessageTooLarge || !errors.Is(err, cause) || !strings.Contains(err.Error(), "ddcutil") {
		t.Fatalf("非取消的超限结果必须返回 CodeMessageTooLarge 并保留根因：%v", err)
	}
}

func TestExecRunnerCancellationAndDeadlineReapProcess(t *testing.T) {
	for _, useDeadline := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline=%t", useDeadline), func(t *testing.T) {
			limit := 5 * time.Second
			if useDeadline {
				limit = 2 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			readyPath := filepath.Join(t.TempDir(), "ready")
			path, args := fixtureCommand(t, "wait", readyPath)
			done := make(chan error, 1)
			go func() {
				_, err := (ExecRunner{}).Run(ctx, path, args...)
				done <- err
			}()
			var pid int
			readyDeadline := time.Now().Add(time.Second)
			for pid == 0 {
				data, err := os.ReadFile(readyPath)
				if err == nil {
					pid, err = strconv.Atoi(string(data))
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if time.Now().After(readyDeadline) {
					t.Fatal("测试子进程未报告启动")
				}
				if pid == 0 {
					time.Sleep(5 * time.Millisecond)
				}
			}
			want := context.DeadlineExceeded
			if !useDeadline {
				want = context.Canceled
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("必须保留取消/超时根因：%v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("执行器未在取消后完成资源回收")
			}
			// 信号 0 仅探测本测试替身是否已被 Wait 回收，不控制其他程序或硬件。
			if runtime.GOOS != "windows" {
				process, err := os.FindProcess(pid)
				if err == nil {
					defer process.Release()
					err = process.Signal(syscall.Signal(0))
				}
				if !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) {
					t.Fatalf("返回前必须 Wait 回收替身，pid=%d err=%v", pid, err)
				}
			}
		})
	}
}

func TestExecRunnerBoundsCombinedOutputAndStopsFlood(t *testing.T) {
	path, args := fixtureCommand(t, "flood")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := (ExecRunner{Options: Options{ToolLabel: "m1ddc"}}).Run(ctx, path, args...)
	if model.CodeOf(err) != model.CodeMessageTooLarge || len(output.Stdout)+len(output.Stderr) > MaxOutputBytes || ctx.Err() != nil {
		t.Fatalf("须在外层超时前按共享预算终止并回收进程：bytes=%d err=%v ctx=%v", len(output.Stdout)+len(output.Stderr), err, ctx.Err())
	}
}

func TestCommandCaptureSharesExactBudgetAcrossConcurrentStreams(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	capture := &commandCapture{cancel: cancel}
	writers := []captureWriter{{capture: capture}, {capture: capture, stderr: true}}
	var wg sync.WaitGroup
	for _, writer := range writers {
		wg.Add(1)
		go func(w captureWriter) {
			defer wg.Done()
			_, _ = w.Write([]byte(strings.Repeat("x", MaxOutputBytes/2)))
		}(writer)
	}
	wg.Wait()
	output, exceeded := capture.result()
	if exceeded || ctx.Err() != nil || len(output.Stdout)+len(output.Stderr) != MaxOutputBytes {
		t.Fatal("恰好达到合计预算时不应截断或取消")
	}
	_, _ = writers[1].Write([]byte("y"))
	output, exceeded = capture.result()
	if !exceeded || ctx.Err() == nil || len(output.Stdout)+len(output.Stderr) != MaxOutputBytes {
		t.Fatal("多一字节即须取消，且不得继续增长内存")
	}
}
