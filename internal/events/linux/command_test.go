package linux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestUdevReadyMarkerRequiresPostRegistrationLine(t *testing.T) {
	for _, line := range []string{"monitor will print the received events for:", "KERNEL - the kernel uevent", "READY=1", "UDEV [1] add /devices/x (usb)"} {
		if udevReadyLine(line) {
			t.Fatalf("前置标题或事件被当作就绪: %q", line)
		}
	}
	if !udevReadyLine("UDEV - the event which udev sends out after rule processing") {
		t.Fatal("固定版本的监听后标记未识别")
	}
}

func TestCommandRejectsRelativePathAndClassifiesPermission(t *testing.T) {
	r := execRunner{}
	if _, err := r.run(context.Background(), "busctl", "--version"); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("允许隐式PATH查找: %v", err)
	}
	cause := errors.New("exit status 1")
	err := commandError(context.Background(), cause, "Call failed: org.freedesktop.DBus.Error.AccessDenied: denied")
	if model.CodeOf(err) != model.CodePermissionDenied || !errors.Is(err, cause) {
		t.Fatalf("权限/底层原因丢失: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := commandError(ctx, cause, "permission denied"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBoundedOutputFailsRatherThanTruncates(t *testing.T) {
	b := boundedOutput{limit: 3}
	if _, err := b.Write([]byte("four")); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超限静默成功: %v", err)
	}
}

func TestNotifyPayloadAndCredentialsMustBothMatch(t *testing.T) {
	if validNotification([]byte("READY=1\nSTATUS=ok"), 42, 42) != true {
		t.Fatal("有效就绪通知未接受")
	}
	for _, c := range []struct {
		body          string
		sender, child int
	}{{"READY=1", 43, 42}, {"READY=0", 42, 42}, {"STATUS=READY=1", 42, 42}, {"READY=1", 0, 0}} {
		if validNotification([]byte(c.body), c.sender, c.child) {
			t.Fatalf("伪造通知被接受: %+v", c)
		}
	}
}

func TestBusStdoutCannotForgeReadyAndQueueOverflowCancels(t *testing.T) {
	canceled := false
	p := &execSubscription{lines: make(chan string, 1), ready: make(chan error, 1), cancel: func() { canceled = true }}
	w := &lineOutput{p: p, mode: readyNotify}
	if _, err := w.Write([]byte("READY=1\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.ready:
		t.Fatal("busctl标准输出伪造了就绪")
	default:
	}
	if _, err := w.Write([]byte("another\n")); model.CodeOf(err) != model.CodeMessageTooLarge || !canceled {
		t.Fatalf("缓存超限没有取消订阅: %v", err)
	}
}

func TestTailBufferRetainsLastBytesWithoutFailing(t *testing.T) {
	tb := newTailBuffer(monitorStderrLimit)
	payload := append(bytes.Repeat([]byte("A"), 80<<10), []byte("TAIL-MARKER-END")...)
	n, err := tb.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("环形 stderr 缓冲不应报错: n=%d err=%v", n, err)
	}
	got := tb.Bytes()
	if len(got) != monitorStderrLimit || !bytes.HasSuffix(got, []byte("TAIL-MARKER-END")) {
		t.Fatalf("未保留最后 %d 字节: len=%d suffix=%q", monitorStderrLimit, len(got), got[len(got)-min(len(got), 20):])
	}

	// 跨回绕边界分片写入。
	small := newTailBuffer(8)
	for _, chunk := range []string{"12345", "6789", "abc"} {
		if _, err := small.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if string(small.Bytes()) != "56789abc" {
		t.Fatalf("跨边界回绕结果错误: %q", string(small.Bytes()))
	}
}

func TestCommandErrorSanitizesToSingleLine256Bytes(t *testing.T) {
	cause := errors.New("exit status 1")
	raw := "line1\nline2\t" + strings.Repeat("x", 500) + "\r\naccess denied"
	err := commandError(context.Background(), cause, raw)
	var mErr *model.Error
	if !errors.As(err, &mErr) {
		t.Fatalf("期望 *model.Error: %v", err)
	}
	if mErr.Code != model.CodePermissionDenied || !errors.Is(err, cause) {
		t.Fatalf("应依据完整诊断保留权限分类与 cause 链: %+v", mErr)
	}
	if len(mErr.Message) > maxDiagnosticBytes {
		t.Fatalf("公开错误消息超 %d 字节: len=%d", maxDiagnosticBytes, len(mErr.Message))
	}
	if strings.ContainsAny(mErr.Message, "\r\n\t") {
		t.Fatalf("公开错误消息不是单行: %q", mErr.Message)
	}
}

func TestCommandEnvFiltersSensitiveAndSystemdOverrides(t *testing.T) {
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path=/tmp/evil")
	t.Setenv("SYSTEMD_LOG_LEVEL", "debug")
	t.Setenv("SYSTEMD_LOG_TARGET", "console")
	t.Setenv("NOTIFY_SOCKET", "/tmp/other")
	for _, item := range commandEnv("") {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "DBUS_SYSTEM_BUS_ADDRESS", "SYSTEMD_LOG_LEVEL", "SYSTEMD_LOG_TARGET", "NOTIFY_SOCKET":
			t.Fatalf("commandEnv 未过滤敏感环境变量: %s", item)
		}
	}
}

func TestRunStreamMergesNonZeroExitAfterDrainingStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh 流式命令夹具仅在 Unix 运行")
	}
	r := execRunner{}
	var captured strings.Builder
	err := r.runStream(context.Background(), "/bin/sh", []string{"-c", "printf 'hello-stream'; printf 'boom' >&2; exit 3"}, func(rd io.Reader) error {
		data, err := io.ReadAll(rd)
		captured.Write(data)
		return err
	})
	if err == nil || model.CodeOf(err) != model.CodeTransport {
		t.Fatalf("runStream 必须合并非零退出错误: %v", err)
	}
	if captured.String() != "hello-stream" {
		t.Fatalf("runStream 应先由消费方读尽 stdout: %q", captured.String())
	}
}
