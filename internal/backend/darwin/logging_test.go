package darwin

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
	"github.com/orzlee/displayKvm/internal/model"
)

type capturedLog struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type logRecorder struct {
	mu      sync.Mutex
	records []capturedLog
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *logRecorder) Handle(_ context.Context, rec slog.Record) error {
	attrs := make(map[string]any)
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	r.mu.Lock()
	r.records = append(r.records, capturedLog{level: rec.Level, msg: rec.Message, attrs: attrs})
	r.mu.Unlock()
	return nil
}

func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *logRecorder) WithGroup(string) slog.Handler      { return r }

func (r *logRecorder) snapshot() []capturedLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]capturedLog, len(r.records))
	copy(out, r.records)
	return out
}

func (r *logRecorder) reset() {
	r.mu.Lock()
	r.records = nil
	r.mu.Unlock()
}

func installLogRecorder(t *testing.T) *logRecorder {
	t.Helper()
	rec := &logRecorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return rec
}

func requireWarnWithCause(t *testing.T, records []capturedLog) capturedLog {
	t.Helper()
	for _, rec := range records {
		if rec.level != slog.LevelWarn {
			continue
		}
		cause, ok := rec.attrs["cause"]
		if !ok {
			t.Fatalf("slog.Warn缺少cause字段：msg=%q attrs=%+v", rec.msg, rec.attrs)
		}
		causeStr, _ := cause.(string)
		if causeStr == "" {
			t.Fatalf("slog.Warn的cause字段为空：msg=%q attrs=%+v", rec.msg, rec.attrs)
		}
		return rec
	}
	t.Fatalf("未记录预期的slog.Warn：records=%+v", records)
	return capturedLog{}
}

func TestLoggingCommandFailureIncludesTruncatedCause(t *testing.T) {
	rec := installLogRecorder(t)
	sentinel := errors.New("exit status 1")
	bigStdout := strings.Repeat("a", 8192)
	b := testBackend(runnerFunc(func(context.Context, string, ...string) (CommandOutput, error) {
		return CommandOutput{Stdout: bigStdout}, sentinel
	}))

	_, err := b.Enumerate(context.Background())
	if !errors.Is(err, sentinel) {
		t.Fatalf("截断日志cause不应破坏返回错误链：%v", err)
	}
	warn := requireWarnWithCause(t, rec.snapshot())
	causeStr := warn.attrs["cause"].(string)
	if len(causeStr) > cmdrun.MaxDiagBytes {
		t.Fatalf("slog.Warn cause超过%d字节：%d", cmdrun.MaxDiagBytes, len(causeStr))
	}
	if !strings.Contains(causeStr, "...[已截断]") {
		t.Fatalf("超长输出应在cause中包含截断标记：%q", causeStr)
	}
}

func TestLoggingInvalidOutputExitsEmitWarnWithCause(t *testing.T) {
	rec := installLogRecorder(t)

	cases := []struct {
		name string
		run  func(*Backend) error
		out  string
	}{
		{
			name: "Enumerate malformed",
			out:  "bad format\n",
			run: func(b *Backend) error {
				_, err := b.Enumerate(context.Background())
				return err
			},
		},
		{
			name: "ReadInput invalid",
			out:  "0\n",
			run: func(b *Backend) error {
				_, err := b.ReadInput(context.Background(), testDevice(), testScheme(model.ProtocolVCP, 17))
				return err
			},
		},
		{
			name: "SetInput receipt mismatch",
			out:  "Writing 18\n",
			run: func(b *Backend) error {
				_, err := b.SetInput(context.Background(), testDevice(), testScheme(model.ProtocolVCP, 17))
				return err
			},
		},
		{
			name: "GetVCP reserved zero",
			out:  "0\n",
			run: func(b *Backend) error {
				_, err := b.GetVCP(context.Background(), testDevice(), model.VCPMute)
				return err
			},
		},
		{
			name: "GetVCP continuous 0/0",
			out:  "0\n",
			run: func(b *Backend) error {
				_, err := b.GetVCP(context.Background(), testDevice(), model.VCPBrightness)
				return err
			},
		},
		{
			name: "SetVCP receipt mismatch",
			out:  "Writing 49\n",
			run: func(b *Backend) error {
				return b.SetVCP(context.Background(), testDevice(), model.VCPBrightness, 50)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec.reset()
			b := testBackend(runnerFunc(func(_ context.Context, _ string, args ...string) (CommandOutput, error) {
				if tc.name != "Enumerate malformed" && reflect.DeepEqual(args, []string{"display", "list"}) {
					return CommandOutput{Stdout: firstList}, nil
				}
				return CommandOutput{Stdout: tc.out}, nil
			}))
			err := tc.run(b)
			if model.CodeOf(err) != model.CodeTransport {
				t.Fatalf("期望CodeTransport，得到%v", err)
			}
			requireWarnWithCause(t, rec.snapshot())
		})
	}
}

func TestLoggingPublicMessageRedactsPathsWhileKeepingCause(t *testing.T) {
	rec := installLogRecorder(t)
	sentinel := errors.New("exit status 1")
	secretPath := "/Users/alice/private/m1ddc"
	b := testBackend(runnerFunc(func(_ context.Context, _ string, args ...string) (CommandOutput, error) {
		if reflect.DeepEqual(args, []string{"display", "list"}) {
			return CommandOutput{Stdout: firstList}, nil
		}
		return CommandOutput{Stdout: "Writing 17\n", Stderr: "error at " + secretPath + " and \\\\server\\share\\file\n"}, sentinel
	}))

	_, err := b.SetInput(context.Background(), testDevice(), testScheme(model.ProtocolVCP, 17))
	var classified *model.Error
	if !errors.As(err, &classified) {
		t.Fatalf("期望*model.Error，得到%v", err)
	}
	if strings.Contains(classified.Message, secretPath) || strings.Contains(classified.Message, `\\server\share`) {
		t.Fatalf("公共错误消息未脱敏本地或UNC路径：%q", classified.Message)
	}
	if !strings.Contains(classified.Message, "[路径]") {
		t.Fatalf("公共错误消息应包含脱敏占位符：%q", classified.Message)
	}
	requireWarnWithCause(t, rec.snapshot())
}
