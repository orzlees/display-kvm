package cmdrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

// MaxOutputBytes 复用共享消息大小预算，stdout 与 stderr 合计最多 1 MiB。
// 外部工具输出不可无界存入内存；超限后终止本次进程，不能截断后假装解析成功。
const MaxOutputBytes = model.MaxMessageBytes

// WaitDelay 限制直接子进程退出或取消后的管道清理等待时间。
// 若异常程序将 stdout/stderr 管道继承给后代，超时后关闭管道并等待复制协程结束，
// 防止 Run 无限阻塞而不启动后台 Wait 协程。
const WaitDelay = 250 * time.Millisecond

// Output 保存单次受限命令分别捕获的 stdout 与 stderr。
type Output struct {
	Stdout string
	Stderr string
}

// Options 控制 ExecRunner 的诊断标签与子进程语言环境。
type Options struct {
	// ToolLabel 用于错误提示中的工具名称（如 "m1ddc"、"ddcutil"）；留空时默认使用"外部命令"。
	ToolLabel string
	// ForceCLocale 为 true 时仅在本次子进程环境中移除已有 LC_ALL/LANG 并追加 LC_ALL=C、LANG=C，
	// 避免宿主语言改变工具诊断文本而影响错误分类；不修改父进程环境。
	ForceCLocale bool
}

// ExecRunner 不调用 shell，也不解析 PATH，只执行调用方显式提供的绝对路径。
type ExecRunner struct {
	Options Options
}

func (r ExecRunner) toolLabel() string {
	if label := strings.TrimSpace(r.Options.ToolLabel); label != "" {
		return label
	}
	return "外部命令"
}

// Run 执行显式绝对路径命令，并发共享 MaxOutputBytes 输出预算。
// Run 必须响应 ctx，并在进程退出、Wait 及管道处理全部完成后返回；
// 返回错误不证明底层硬件写操作未发送，调用方不得盲目重试或互退协议。
func (r ExecRunner) Run(ctx context.Context, executable string, args ...string) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	label := r.toolLabel()
	if !filepath.IsAbs(executable) || strings.IndexByte(executable, 0) >= 0 {
		return Output{}, model.NewError(model.CodeBackendUnavailable, label+"执行器要求显式可执行文件绝对路径", nil)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	capture := &commandCapture{cancel: cancel}
	cmd := exec.CommandContext(runCtx, executable, args...)
	cmd.Stdout = captureWriter{capture: capture}
	cmd.Stderr = captureWriter{capture: capture, stderr: true}
	if r.Options.ForceCLocale {
		cmd.Env = forceCLocaleEnv(os.Environ())
	}
	cmd.WaitDelay = WaitDelay
	err := cmd.Run()
	output, exceeded := capture.result()
	return classifyRunResult(ctx, output, exceeded, err, label)
}

func forceCLocaleEnv(environ []string) []string {
	env := make([]string, 0, len(environ)+2)
	for _, entry := range environ {
		if !strings.HasPrefix(entry, "LC_ALL=") && !strings.HasPrefix(entry, "LANG=") {
			env = append(env, entry)
		}
	}
	return append(env, "LC_ALL=C", "LANG=C")
}

// classifyRunResult 保证调用方 ctx.Err() 严格优先于输出超限错误，
// 防止外部取消/超时与缓冲写满同时发生时丢失取消根因。
func classifyRunResult(ctx context.Context, output Output, exceeded bool, err error, label string) (Output, error) {
	if ctx.Err() != nil {
		return output, errors.Join(ctx.Err(), err)
	}
	if exceeded {
		return output, model.NewError(model.CodeMessageTooLarge, label+"命令输出超过合计1MiB上限，已终止并回收进程", err)
	}
	return output, err
}

type commandCapture struct {
	mu       sync.Mutex
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	exceeded bool
	cancel   context.CancelFunc
}

type captureWriter struct {
	capture *commandCapture
	stderr  bool
}

func (w captureWriter) Write(data []byte) (int, error) {
	c := w.capture
	c.mu.Lock()
	defer c.mu.Unlock()
	remaining := MaxOutputBytes - c.stdout.Len() - c.stderr.Len()
	kept := len(data)
	if kept > remaining {
		kept = remaining
	}
	if w.stderr {
		c.stderr.Write(data[:kept])
	} else {
		c.stdout.Write(data[:kept])
	}
	if kept < len(data) && !c.exceeded {
		c.exceeded = true
		c.cancel()
	}
	// stdout/stderr 由不同协程并发写入，必须共享锁与总预算。超量部分不再保留，
	// 仍返回已消费长度让复制循环继续排空，由 Run 统一终止、Wait 并回收管道资源。
	return len(data), nil
}

func (c *commandCapture) result() (Output, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Output{Stdout: c.stdout.String(), Stderr: c.stderr.String()}, c.exceeded
}
