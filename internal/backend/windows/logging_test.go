package windows

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"syscall"
	"testing"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

func installBackendLogCapture(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	handler := logging.NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestWindowsBackendStructuredLoggingLevels(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)

	// Default WARN level: normal Enumerate, ReadInput, SetInput, GetVCP, SetVCP emit zero noise.
	warnBuf := installBackendLogCapture(t, slog.LevelWarn)
	devices, err := backend.Enumerate(context.Background())
	if err != nil || len(devices) != 1 {
		t.Fatalf("enumerate failed: %v %+v", err, devices)
	}
	if _, err := backend.ReadInput(context.Background(), devices[0], standardScheme()); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.SetInput(context.Background(), devices[0], standardScheme()); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.GetVCP(context.Background(), devices[0], model.VCPBrightness); err != nil {
		t.Fatal(err)
	}
	if err := backend.SetVCP(context.Background(), devices[0], model.VCPBrightness, 50); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(warnBuf.String()) != "" {
		t.Fatalf("expected zero WARN noise on healthy Windows backend operations, got: %s", warnBuf.String())
	}

	// DEBUG level: Enumerate/VCP emit DEBUG and SetInput emits INFO.
	debugBuf := installBackendLogCapture(t, slog.LevelDebug)
	devices, err = backend.Enumerate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.SetInput(context.Background(), devices[0], standardScheme()); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.GetVCP(context.Background(), devices[0], model.VCPBrightness); err != nil {
		t.Fatal(err)
	}
	out := debugBuf.String()
	if !strings.Contains(out, `"level":"DEBUG"`) || !strings.Contains(out, `"vcp_code":"0x10"`) {
		t.Fatalf("expected DEBUG VCP log with vcp_code=0x10, got: %s", out)
	}
	if !strings.Contains(out, `"level":"INFO"`) || !strings.Contains(out, `"backend":"windows"`) {
		t.Fatalf("expected INFO SetInput log with backend=windows, got: %s", out)
	}

	// Write failure must emit WARN.
	transport.writeErr = errors.New("ddc write failed")
	failBuf := installBackendLogCapture(t, slog.LevelWarn)
	if _, err := backend.SetInput(context.Background(), devices[0], standardScheme()); err == nil {
		t.Fatal("expected SetInput error")
	}
	if !strings.Contains(failBuf.String(), `"level":"WARN"`) || !strings.Contains(failBuf.String(), `"backend":"windows"`) {
		t.Fatalf("expected WARN log on SetInput failure, got: %s", failBuf.String())
	}

	// Capabilities failure must emit WARN with redacted path and return non-empty UnavailableReason.
	transport.writeErr = nil
	transport.openErrors["logical-a"] = nativeError("加载Windows显示器API", errors.Join(errors.New(`load C:\Windows\System32\dxva2.dll failed`), syscall.Errno(126)))
	capFailBuf := installBackendLogCapture(t, slog.LevelWarn)
	caps, err := backend.Capabilities(context.Background(), devices[0])
	if err == nil || caps.UnavailableReason == "" {
		t.Fatalf("expected Capabilities failure with non-empty UnavailableReason, got caps=%+v err=%v", caps, err)
	}
	capLog := capFailBuf.String()
	if !strings.Contains(capLog, `"level":"WARN"`) || !strings.Contains(capLog, `"backend":"windows"`) {
		t.Fatalf("expected WARN log on Capabilities failure, got: %s", capLog)
	}
	if strings.Contains(capLog, `C:\\Windows\\System32\\dxva2.dll`) || strings.Contains(caps.UnavailableReason, `C:\Windows\System32\dxva2.dll`) {
		t.Fatalf("Capabilities failure leaked Windows system path: reason=%q log=%s", caps.UnavailableReason, capLog)
	}
}
