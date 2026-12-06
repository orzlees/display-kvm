package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

type stubSwitchQueue struct {
	result model.SwitchResult
	err    error
}

func (q *stubSwitchQueue) Switch(_ context.Context, _ model.SwitchRequest) (model.SwitchResult, error) {
	return q.result, q.err
}
func (*stubSwitchQueue) Enumerate(context.Context) ([]model.Device, error) { return []model.Device{}, nil }
func (*stubSwitchQueue) Close() error                                      { return nil }

func installDaemonLogCapture(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	handler := logging.NewRedactHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func parseJSONLogLines(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var item map[string]any
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			t.Fatalf("invalid json log line %q: %v", line, err)
		}
		records = append(records, item)
	}
	return records
}

func TestDaemonHandleSwitchLoggingLevelsAndFields(t *testing.T) {
	confirmedQueue := &stubSwitchQueue{
		result: model.SwitchResult{
			RequestID: "req-ok-1",
			Displays: []model.DisplayResult{
				{DisplayID: "disp-1", State: model.StateConfirmed},
			},
		},
	}
	d, err := New(confirmedQueue)
	if err != nil {
		t.Fatal(err)
	}

	// Default WARN level: successful switch must emit zero noise.
	warnBuf := installDaemonLogCapture(t, slog.LevelWarn)
	resp := d.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-ok-1",
		Operation: model.OperationSwitch,
		Switch:    &model.SwitchRequest{ID: "req-ok-1", TargetID: "macbook"},
	})
	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
	if strings.TrimSpace(warnBuf.String()) != "" {
		t.Fatalf("expected zero logs at WARN for successful switch, got: %s", warnBuf.String())
	}

	// INFO level: successful switch must emit INFO with target_id and confirmed=1.
	infoBuf := installDaemonLogCapture(t, slog.LevelInfo)
	d.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-ok-1",
		Operation: model.OperationSwitch,
		Switch:    &model.SwitchRequest{ID: "req-ok-1", TargetID: "macbook"},
	})
	entries := parseJSONLogLines(t, infoBuf.String())
	if len(entries) != 1 || entries[0]["level"] != "INFO" || entries[0]["target_id"] != "macbook" || entries[0]["confirmed"] != float64(1) {
		t.Fatalf("expected INFO switch log with target_id and confirmed=1, got: %+v", entries)
	}

	// Partial failure must emit WARN even at default WARN level.
	failedQueue := &stubSwitchQueue{
		result: model.SwitchResult{
			RequestID: "req-fail-1",
			Displays: []model.DisplayResult{
				{DisplayID: "disp-1", State: model.StateFailed, Error: model.NewError(model.CodeTransport, "i2c error", errors.New("boom"))},
			},
		},
	}
	dFail, err := New(failedQueue)
	if err != nil {
		t.Fatal(err)
	}
	failBuf := installDaemonLogCapture(t, slog.LevelWarn)
	dFail.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-fail-1",
		Operation: model.OperationSwitch,
		Switch:    &model.SwitchRequest{ID: "req-fail-1", TargetID: "pc"},
	})
	failEntries := parseJSONLogLines(t, failBuf.String())
	if len(failEntries) != 1 || failEntries[0]["level"] != "WARN" || failEntries[0]["failed"] != float64(1) {
		t.Fatalf("expected WARN log for failed switch display, got: %+v", failEntries)
	}
}
