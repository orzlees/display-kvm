package ipc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

func installIPCLogCapture(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	handler := logging.NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func makeValidTestToken(fill byte) string {
	raw := bytes.Repeat([]byte{fill}, 32)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestServeConnAuthFailureLogsWarnWithoutPlaintextToken(t *testing.T) {
	buf := installIPCLogCapture(t, slog.LevelWarn)

	serverToken := makeValidTestToken(0x41)
	attackerToken := makeValidTestToken(0x7a)

	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeConn(context.Background(), serverConn, serverToken, func(_ context.Context, req model.Request) model.Response {
			return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
		})
	}()

	req := model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-auth-fail",
		Operation: model.OperationEnumerate,
		Token:     attackerToken,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(clientConn, payload); err != nil {
		t.Fatal(err)
	}
	respBytes, err := ReadFrame(clientConn)
	if err != nil {
		t.Fatal(err)
	}
	_ = clientConn.Close()
	<-done

	var resp model.Response
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != model.CodeAuthenticationFailed {
		t.Fatalf("expected auth failed response, got %+v", resp.Error)
	}

	raw := buf.String()
	if strings.Contains(raw, serverToken) || strings.Contains(raw, attackerToken) {
		t.Fatalf("plaintext token leaked into IPC log: %s", raw)
	}

	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &entry); err != nil {
		t.Fatalf("expected structured JSON warn log, got %q: %v", raw, err)
	}
	if entry["level"] != "WARN" {
		t.Fatalf("expected WARN level, got %v", entry["level"])
	}
	if entry["request_id"] != "req-auth-fail" || entry["operation"] != string(model.OperationEnumerate) {
		t.Fatalf("missing structured auth failure fields: %+v", entry)
	}
	if entry["provided"] != true || entry["supplied_len"] != float64(len(attackerToken)) {
		t.Fatalf("expected provided=true & supplied_len=%d, got %+v", len(attackerToken), entry)
	}
}

func TestServeConnValidRequestSilentAtWarnAndEmitsDebug(t *testing.T) {
	serverToken := makeValidTestToken(0x55)

	runOne := func(level slog.Level, reqID model.RequestID) string {
		buf := installIPCLogCapture(t, level)
		serverConn, clientConn := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			ServeConn(context.Background(), serverConn, serverToken, func(_ context.Context, req model.Request) model.Response {
				return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation, Devices: []model.Device{}}
			})
		}()
		payload, _ := json.Marshal(model.Request{
			Version:   model.ProtocolVersion,
			ID:        reqID,
			Operation: model.OperationEnumerate,
			Token:     serverToken,
		})
		if err := WriteFrame(clientConn, payload); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFrame(clientConn); err != nil {
			t.Fatal(err)
		}
		_ = clientConn.Close()
		<-done
		return buf.String()
	}

	if warnOut := strings.TrimSpace(runOne(slog.LevelWarn, "req-silent-warn")); warnOut != "" {
		t.Fatalf("expected zero routine noise at WARN level, got: %s", warnOut)
	}
	debugOut := runOne(slog.LevelDebug, "req-detail-debug")
	if !strings.Contains(debugOut, `"level":"DEBUG"`) || !strings.Contains(debugOut, `"request_id":"req-detail-debug"`) {
		t.Fatalf("expected structured DEBUG log for normal IPC request, got: %s", debugOut)
	}
	if strings.Contains(debugOut, serverToken) {
		t.Fatalf("plaintext token leaked into DEBUG log: %s", debugOut)
	}
}
