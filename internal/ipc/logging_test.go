package ipc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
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
	if !strings.Contains(debugOut, `"has_error":false`) || !strings.Contains(debugOut, `"error_code":""`) {
		t.Fatalf("expected safe empty error_code in completion DEBUG log, got: %s", debugOut)
	}
	if strings.Contains(debugOut, serverToken) {
		t.Fatalf("plaintext token leaked into DEBUG log: %s", debugOut)
	}

	// 验证 handler 返回非空 Error 时完成 DEBUG 日志正确记录 error_code。
	errBuf := installIPCLogCapture(t, slog.LevelDebug)
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ServeConn(context.Background(), serverConn, serverToken, func(_ context.Context, req model.Request) model.Response {
			return model.Response{
				Version:   model.ProtocolVersion,
				ID:        req.ID,
				Operation: req.Operation,
				Error:     model.NewError(model.CodeUnreachable, "设备不可达", errors.New("i2c timeout")),
			}
		})
	}()
	payload, _ := json.Marshal(model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-err-debug",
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
	if !strings.Contains(errBuf.String(), `"has_error":true`) || !strings.Contains(errBuf.String(), `"error_code":"unreachable"`) {
		t.Fatalf("expected error_code=unreachable in completion DEBUG log, got: %s", errBuf.String())
	}
	if strings.Contains(errBuf.String(), serverToken) {
		t.Fatalf("plaintext token leaked into error DEBUG log: %s", errBuf.String())
	}
}

type readSignalConn struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *readSignalConn) Read(p []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Read(p)
}

func TestServeConnLocalLogsPreserveCauseAndWireStaysPublic(t *testing.T) {
	serverToken := makeValidTestToken(0x61)

	// 1. 首帧 EOF：本地 DEBUG 日志保留 code 与底层 cause。
	t.Run("read_frame_eof", func(t *testing.T) {
		buf := installIPCLogCapture(t, slog.LevelDebug)
		serverConn, clientConn := net.Pipe()
		readStarted := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			ServeConn(context.Background(), &readSignalConn{Conn: serverConn, started: readStarted}, serverToken, func(_ context.Context, req model.Request) model.Response {
				return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
			})
		}()
		// 等 SetReadDeadline 通过并真正进入 ReadFrame 后再关对端，避开 net.Pipe
		// 在远端提前关闭时 SetReadDeadline 直接返回 ErrClosedPipe 的调度竞态。
		<-readStarted
		_ = clientConn.Close()
		<-done

		var entry map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &entry); err != nil {
			t.Fatalf("expected JSON debug log, got %q: %v", buf.String(), err)
		}
		if entry["code"] != string(model.CodeTransport) || entry["cause"] == nil || entry["cause"] == "" {
			t.Fatalf("expected transport code and underlying cause, got %+v", entry)
		}
	})

	// 2. JSON 解码失败：本地 WARN 日志保留底层原因链，不降级成 PublicError("后台操作失败")。
	t.Run("decode_json_cause", func(t *testing.T) {
		buf := installIPCLogCapture(t, slog.LevelWarn)
		serverConn, clientConn := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			ServeConn(context.Background(), serverConn, serverToken, func(_ context.Context, req model.Request) model.Response {
				return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
			})
		}()
		if err := WriteFrame(clientConn, []byte(`{"unknown_field":1}`)); err != nil {
			t.Fatal(err)
		}
		_ = clientConn.Close()
		<-done

		raw := buf.String()
		if strings.Contains(raw, "后台操作失败") {
			t.Fatalf("local WARN log unexpectedly used PublicError redaction: %s", raw)
		}
		if !strings.Contains(raw, "unknown_field") || !strings.Contains(raw, `"code":"internal"`) {
			t.Fatalf("expected underlying JSON decode error in local WARN log, got: %s", raw)
		}
	})

	// 3. 请求校验失败：线缆响应保持 PublicError 脱敏，本地 WARN 日志含 code 与 error，零明文 token。
	t.Run("validate_wire_public_and_local_log", func(t *testing.T) {
		buf := installIPCLogCapture(t, slog.LevelWarn)
		serverConn, clientConn := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			ServeConn(context.Background(), serverConn, serverToken, func(_ context.Context, req model.Request) model.Response {
				return model.Response{Version: model.ProtocolVersion, ID: req.ID, Operation: req.Operation}
			})
		}()
		payload, _ := json.Marshal(model.Request{
			Version:   99,
			ID:        "req-bad-ver",
			Operation: model.OperationEnumerate,
			Token:     serverToken,
		})
		if err := WriteFrame(clientConn, payload); err != nil {
			t.Fatal(err)
		}
		respBytes, err := ReadFrame(clientConn)
		if err != nil {
			t.Fatal(err)
		}
		_ = clientConn.Close()
		<-done

		resp, err := model.DecodeResponse(respBytes)
		if err != nil || resp.Error == nil || resp.Error.Code != model.CodeUnsupportedVersion {
			t.Fatalf("unexpected wire response: %+v %v", resp, err)
		}
		if strings.Contains(buf.String(), serverToken) {
			t.Fatalf("plaintext token leaked into WARN log: %s", buf.String())
		}
		var entry map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &entry); err != nil {
			t.Fatalf("expected JSON warn log, got %q: %v", buf.String(), err)
		}
		if entry["code"] != string(model.CodeUnsupportedVersion) {
			t.Fatalf("expected code=%s, got %+v", model.CodeUnsupportedVersion, entry)
		}
		if _, ok := entry["cause"]; !ok {
			t.Fatalf("expected cause key in local WARN log, got %+v", entry)
		}
	})
}

func TestAcquireLockFailureLogsCauseChain(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	buf := installIPCLogCapture(t, slog.LevelWarn)
	second, err := Acquire(root)
	if err == nil {
		second.Close()
		t.Fatal("expected second Acquire to fail with lock contention")
	}
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &entry); err != nil {
		t.Fatalf("expected structured JSON warn log, got %q: %v", buf.String(), err)
	}
	if entry["code"] != string(model.CodeDaemonUnavailable) {
		t.Fatalf("expected code=%s, got %+v", model.CodeDaemonUnavailable, entry)
	}
	if entry["cause"] == nil || entry["cause"] == "" {
		t.Fatalf("expected non-empty underlying lock cause, got %+v", entry)
	}
}
