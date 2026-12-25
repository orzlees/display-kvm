package linux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	monitorStderrLimit = 16 << 10
	maxDiagnosticBytes = 256
	commandErrPrefix   = "Linux事件命令失败: "
)

type readyMode uint8

const (
	readyUdev readyMode = iota
	readyNotify
)

type subscription interface {
	Lines() <-chan string
	Ready() <-chan error
	Done() <-chan struct{}
	Err() error
	Close() error
}

type commandRunner interface {
	run(context.Context, string, ...string) ([]byte, error)
	runStream(context.Context, string, []string, func(io.Reader) error) error
	start(context.Context, string, []string, readyMode) (subscription, error)
}

type execRunner struct{}

func sanitizeDiagnostic(raw string, limit int) string {
	if limit <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(raw), limit))
	pendingSpace := false
	for _, r := range strings.TrimSpace(raw) {
		if r == '\r' || r == '\n' || r == '\t' || r < 0x20 || r == 0x7f || r == ' ' {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			if b.Len()+1 > limit {
				break
			}
			b.WriteByte(' ')
			pendingSpace = false
		}
		size := utf8.RuneLen(r)
		if size < 0 {
			size = 1
		}
		if b.Len()+size > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func commandError(ctx context.Context, cause error, diagnostic string) error {
	if ctx.Err() != nil {
		return model.NewError(model.CodeCanceled, "Linux事件命令已取消或超时", errors.Join(ctx.Err(), cause))
	}
	if cause == nil {
		return nil
	}
	code := model.CodeOf(cause)
	if code != model.CodeInternal {
		return model.NewError(code, "Linux事件命令失败", cause)
	}
	text := strings.ToLower(diagnostic)
	switch {
	case errors.Is(cause, os.ErrPermission), strings.Contains(text, "accessdenied"), strings.Contains(text, "permission denied"), strings.Contains(text, "access denied"), strings.Contains(text, "operation not permitted"):
		code = model.CodePermissionDenied
	case errors.Is(cause, os.ErrNotExist), strings.Contains(text, "serviceunknown"), strings.Contains(text, "namehasnoowner"), strings.Contains(text, "no such file"), strings.Contains(text, "not provided by any"):
		code = model.CodeBackendUnavailable
	case strings.Contains(text, "nosuchsession"), strings.Contains(text, "no session"):
		code = model.CodeNotFound
	default:
		code = model.CodeTransport
	}
	summary := sanitizeDiagnostic(diagnostic, maxDiagnosticBytes-len(commandErrPrefix))
	msg := "Linux事件命令失败"
	if summary != "" {
		msg = commandErrPrefix + summary
	}
	// 公开消息仅保留单行有界摘要；原始诊断仅用于内部分类，完整原因链留在 cause 中。
	return model.NewError(code, msg, cause)
}

func commandEnv(socket string) []string {
	env := make([]string, 0, len(os.Environ())+3)
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "NOTIFY_SOCKET", "LC_ALL", "SYSTEMD_COLORS", "SYSTEMD_PAGER",
			"DBUS_SYSTEM_BUS_ADDRESS", "SYSTEMD_LOG_LEVEL", "SYSTEMD_LOG_TARGET":
			continue
		}
		env = append(env, item)
	}
	env = append(env, "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=cat")
	if socket != "" {
		env = append(env, "NOTIFY_SOCKET="+socket)
	}
	return env
}

func validCommandPath(path string) error {
	if !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
		return model.NewError(model.CodeInvalidConfig, "事件工具必须配置用户自备的绝对路径", nil)
	}
	return nil
}

type boundedOutput struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	overflow error
	cancel   context.CancelFunc
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len()+len(p) > b.limit {
		b.overflow = model.NewError(model.CodeMessageTooLarge, "事件命令输出超过容量限制", nil)
		if b.cancel != nil {
			b.cancel()
		}
		return 0, b.overflow
	}
	return b.buf.Write(p)
}
func (b *boundedOutput) result() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes()), b.overflow
}

// tailBuffer 保存常驻订阅进程 stderr 的最后 limit 字节，超限仅滚动覆盖而不取消订阅。
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
	write int
	full  bool
}

func newTailBuffer(limit int) *tailBuffer {
	return &tailBuffer{limit: limit}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 || len(p) == 0 {
		return len(p), nil
	}
	if len(b.buf) != b.limit {
		b.buf = make([]byte, b.limit)
	}
	if len(p) >= b.limit {
		copy(b.buf, p[len(p)-b.limit:])
		b.write = 0
		b.full = true
		return len(p), nil
	}
	first := min(len(p), b.limit-b.write)
	copy(b.buf[b.write:], p[:first])
	if first < len(p) {
		b.full = true
		copy(b.buf, p[first:])
		b.write = len(p) - first
	} else {
		b.write += first
		if b.write == b.limit {
			b.write = 0
			b.full = true
		}
	}
	return len(p), nil
}

func (b *tailBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.full {
		return bytes.Clone(b.buf[:b.write])
	}
	out := make([]byte, b.limit)
	n := copy(out, b.buf[b.write:])
	copy(out[n:], b.buf[:b.write])
	return out
}

func (execRunner) run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if err := validCommandPath(path); err != nil {
		return nil, err
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(childCtx, path, args...)
	cmd.Env, cmd.WaitDelay = commandEnv(""), 250*time.Millisecond
	out := &boundedOutput{limit: 1 << 20, cancel: cancel}
	diagnostic := &boundedOutput{limit: 64 << 10, cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, diagnostic
	err := cmd.Run()
	data, over := out.result()
	diag, diagOver := diagnostic.result()
	if over != nil || diagOver != nil {
		return nil, commandError(ctx, errors.Join(over, diagOver, err), string(diag))
	}
	if err != nil {
		return nil, commandError(ctx, err, string(diag))
	}
	return data, nil
}

func (execRunner) runStream(ctx context.Context, path string, args []string, consume func(io.Reader) error) error {
	if err := validCommandPath(path); err != nil {
		return err
	}
	if consume == nil {
		return model.NewError(model.CodeInvalidRequest, "流式命令消费回调不能为空", nil)
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(childCtx, path, args...)
	cmd.Env, cmd.WaitDelay = commandEnv(""), 250*time.Millisecond
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return commandError(ctx, err, "创建事件命令输出管道失败")
	}
	diagnostic := &boundedOutput{limit: 64 << 10, cancel: cancel}
	cmd.Stderr = diagnostic
	if err := cmd.Start(); err != nil {
		return commandError(ctx, err, "启动流式事件命令失败")
	}
	// 必须先由消费方读尽 StdoutPipe 再调 cmd.Wait，防止提前 Wait 关闭管道造成截断丢数据。
	consumeErr := consume(stdout)
	if consumeErr != nil {
		// 消费方提前出错时取消子进程，避免写端阻塞导致 Wait 悬挂。
		cancel()
	}
	waitErr := cmd.Wait()
	diag, diagOver := diagnostic.result()
	if consumeErr != nil || waitErr != nil || diagOver != nil {
		return commandError(ctx, errors.Join(consumeErr, diagOver, waitErr), string(diag))
	}
	return nil
}

type execSubscription struct {
	lines      chan string
	ready      chan error
	done       chan struct{}
	cancel     context.CancelFunc
	once       sync.Once
	mu         sync.Mutex
	err        error
	cleanupErr error
}

func (p *execSubscription) Lines() <-chan string  { return p.lines }
func (p *execSubscription) Ready() <-chan error   { return p.ready }
func (p *execSubscription) Done() <-chan struct{} { return p.done }
func (p *execSubscription) Err() error            { p.mu.Lock(); defer p.mu.Unlock(); return p.err }
func (p *execSubscription) Close() error {
	p.cancel()
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cleanupErr
}
func (p *execSubscription) signalReady(err error) { p.once.Do(func() { p.ready <- err }) }

type lineOutput struct {
	p       *execSubscription
	mode    readyMode
	pending []byte
	err     error
}

func (w *lineOutput) Write(data []byte) (int, error) {
	w.pending = append(w.pending, data...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		if i > 64<<10 {
			return w.fail()
		}
		line := string(bytes.TrimSuffix(w.pending[:i], []byte{'\r'}))
		w.pending = w.pending[i+1:]
		if w.mode == readyUdev {
			if udevReadyLine(line) {
				w.p.signalReady(nil)
				continue
			}
			if line == "monitor will print the received events for:" {
				continue
			}
		}
		select {
		case w.p.lines <- line:
		default:
			return w.fail()
		}
	}
	if len(w.pending) > 64<<10 {
		return w.fail()
	}
	return len(data), nil
}
func (w *lineOutput) fail() (int, error) {
	w.err = model.NewError(model.CodeMessageTooLarge, "事件行或待处理通知超过有界容量", nil)
	w.p.cancel()
	return 0, w.err
}

func (execRunner) start(ctx context.Context, path string, args []string, mode readyMode) (subscription, error) {
	if err := validCommandPath(path); err != nil {
		return nil, err
	}
	childCtx, cancel := context.WithCancel(ctx)
	p := &execSubscription{lines: make(chan string, 256), ready: make(chan error, 1), done: make(chan struct{}), cancel: cancel}
	var listener *notifyListener
	var socket string
	if mode == readyNotify {
		var err error
		listener, err = newNotifyListener()
		if err != nil {
			cancel()
			return nil, err
		}
		socket = listener.path
	}
	cmd := exec.CommandContext(childCtx, path, args...)
	cmd.Env, cmd.WaitDelay = commandEnv(socket), 250*time.Millisecond
	stdout := &lineOutput{p: p, mode: mode}
	stderr := newTailBuffer(monitorStderrLimit)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		cancel()
		if listener != nil {
			err = errors.Join(err, listener.close())
		}
		return nil, commandError(ctx, err, "启动订阅失败")
	}
	notifyDone := make(chan struct{})
	if listener != nil {
		go func() { defer close(notifyDone); p.signalReady(listener.wait(childCtx, cmd.Process.Pid)) }()
	} else {
		close(notifyDone)
	}
	go func() {
		// WaitDelay限制子进程退出后仍被后代持有的输出管道。返回前还需停止通知读取，
		// 否则重连可能遗留旧socket的READY，错误地激活下一轮快照。
		err := cmd.Wait()
		cancel()
		var cleanupErr error
		if listener != nil {
			cleanupErr = listener.close()
		}
		<-notifyDone
		diagnostic := stderr.Bytes()
		err = commandError(ctx, errors.Join(err, stdout.err, cleanupErr), string(diagnostic))
		if err == nil {
			err = model.NewError(model.CodeTransport, "真实事件订阅意外退出", nil)
		}
		p.mu.Lock()
		p.err = err
		p.cleanupErr = cleanupErr
		p.mu.Unlock()
		p.signalReady(err)
		close(p.lines)
		close(p.done)
	}()
	return p, nil
}

func udevReadyLine(line string) bool {
	// systemd v257/v258的udevadm-monitor.c在setup_monitor成功后才输出此行，
	// 前面的通用标题早于监听注册，不能用于握手；服务基础设施还需独立核查。
	return line == "UDEV - the event which udev sends out after rule processing"
}

func validNotification(body []byte, sender, child int) bool {
	if sender <= 0 || sender != child {
		return false
	}
	for _, line := range strings.Split(string(body), "\n") {
		if line == "READY=1" {
			return true
		}
	}
	return false
}
