package linux

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
	"github.com/orzlee/displayKvm/internal/model"
)

type capturedLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []capturedLogRecord
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := make(map[string]string)
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedLogRecord{level: record.Level, msg: record.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) snapshot() []capturedLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]capturedLogRecord, len(h.records))
	copy(out, h.records)
	return out
}

func installCaptureLogger(t *testing.T) *captureLogHandler {
	t.Helper()
	prev := slog.Default()
	handler := &captureLogHandler{}
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return handler
}

func TestLoggingCommandFailureIncludesTruncatedCauseAndRedactsPaths(t *testing.T) {
	handler := installCaptureLogger(t)
	sentinel := errors.New("boom")
	secretToolPath := filepath.Join(t.TempDir(), "secret-user", "bin", "ddcutil")
	bigTail := strings.Repeat("Z", cmdrun.MaxDiagBytes*2)
	stderr := "failed running " + secretToolPath + " in /home/secret-user on /dev/i2c-7 with /var/private/log.txt " + bigTail

	runner := &fakeRunner{run: func(_ context.Context, _ string, args ...string) (CommandOutput, error) {
		if containsArg(args, "--version") {
			return CommandOutput{Stdout: "2.2.7\n"}, nil
		}
		if containsArg(args, "detect") {
			return CommandOutput{Stdout: displayFixture}, nil
		}
		return CommandOutput{Stderr: stderr}, sentinel
	}}
	b := New(secretToolPath, runner)
	b.goos = "linux"

	_, err := b.ReadInput(context.Background(), fixtureDevice(), fixtureScheme())
	if model.CodeOf(err) != model.CodeTransport || !errors.Is(err, sentinel) {
		t.Fatalf("应返回CodeTransport并保留错误链：err=%v", err)
	}
	pubMsg := err.Error()
	for _, secret := range []string{secretToolPath, "secret-user", "/home/secret-user", "/dev/i2c-7", "/var/private/log.txt"} {
		if strings.Contains(pubMsg, secret) {
			t.Fatalf("公共错误消息不得泄露路径 %q：%q", secret, pubMsg)
		}
	}
	if !strings.Contains(pubMsg, "[路径]") {
		t.Fatalf("公共错误消息应含脱敏占位符：%q", pubMsg)
	}

	foundWarn := false
	for _, rec := range handler.snapshot() {
		if rec.level != slog.LevelWarn || rec.msg != "ddcutil读取显示器输入失败" {
			continue
		}
		foundWarn = true
		cause, ok := rec.attrs["cause"]
		if !ok || cause == "" {
			t.Fatalf("slog.Warn必须包含非空cause字段：%+v", rec.attrs)
		}
		if len(cause) > cmdrun.MaxDiagBytes {
			t.Fatalf("slog.Warn cause超过4096B上限：len=%d", len(cause))
		}
		if !strings.Contains(cause, "[已截断]") {
			t.Fatalf("超长输出日志cause应含截断标记：%q", cause)
		}
	}
	if !foundWarn {
		t.Fatalf("未捕获预期slog.Warn记录：%+v", handler.snapshot())
	}
}

func TestLoggingInvalidOutputEmitsWarnWithCause(t *testing.T) {
	handler := installCaptureLogger(t)
	runner := &fakeRunner{run: func(_ context.Context, _ string, args ...string) (CommandOutput, error) {
		if containsArg(args, "--version") {
			return CommandOutput{Stdout: "2.2.7\n"}, nil
		}
		if containsArg(args, "detect") {
			return CommandOutput{Stdout: displayFixture}, nil
		}
		return CommandOutput{Stdout: "unexpected write stdout"}, nil
	}}
	if err := newTestBackend(t, runner).SetVCP(context.Background(), fixtureDevice(), model.VCPBrightness, 42); model.CodeOf(err) != model.CodeTransport {
		t.Fatalf("SetVCP非空stdout应返回CodeTransport：%v", err)
	}
	found := false
	for _, rec := range handler.snapshot() {
		if rec.level == slog.LevelWarn && rec.msg == "ddcutil输出解析无效" {
			found = true
			if rec.attrs["cause"] == "" || rec.attrs["stage"] == "" || rec.attrs["code"] != string(model.CodeTransport) {
				t.Fatalf("invalidOutput日志字段不完整：%+v", rec.attrs)
			}
		}
	}
	if !found {
		t.Fatalf("invalidOutput出口未记录slog.Warn：%+v", handler.snapshot())
	}
}
