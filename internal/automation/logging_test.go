package automation

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func installAutomationLogCapture(t *testing.T, level slog.Level) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	handler := logging.NewRedactHandler(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestEngineTriggerLoggingLevels(t *testing.T) {
	cfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "d1", Name: "D1"}},
		InputSchemes: []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}},
		Targets:      []model.Target{{ID: "pc", Name: "PC", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "hdmi"}}}},
	}
	rules := []Rule{{
		ID:      "on-custom",
		Enabled: true,
		When:    Condition{Kind: model.EventCustom, Source: "cli", Name: "go-pc"},
		Action:  model.SwitchRequest{TargetID: "pc"},
	}}

	runScenario := func(level slog.Level) string {
		buf := installAutomationLogCapture(t, level)
		events := make(chan model.Event, 4)
		switched := make(chan struct{}, 1)
		rt := daemon.AutomationRuntime{
			Events: events,
			Rescan: func(context.Context) (daemon.Baseline, error) {
				return daemon.Baseline{ObservedAt: time.Now(), USBKnown: true}, nil
			},
			Switch: func(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
				select {
				case switched <- struct{}{}:
				default:
				}
				now := time.Now()
				val := uint16(17)
				return model.SwitchResult{
					RequestID: req.ID,
					Displays: []model.DisplayResult{{
						DisplayID:    "d1",
						State:        model.StateConfirmed,
						DesiredValue: val,
						SentAt:       &now,
						Observation:  &model.InputObservation{Value: &val, ObservedAt: now},
					}},
				}, nil
			},
		}
		engine, err := New(rt, cfg, rules)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- engine.Run(ctx) }()

		events <- model.Event{
			ID:         "evt-1",
			Kind:       model.EventCustom,
			Source:     "cli",
			Name:       "go-pc",
			ObservedAt: time.Now(),
		}
		select {
		case <-switched:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for rule switch")
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			found := false
			for _, rec := range engine.Records() {
				if rec.Decision.Reason == "completed" {
					found = true
					break
				}
			}
			if found {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done
		return buf.String()
	}

	if warnOut := strings.TrimSpace(runScenario(slog.LevelWarn)); warnOut != "" {
		t.Fatalf("expected zero WARN noise on healthy automation trigger, got: %s", warnOut)
	}
	infoOut := runScenario(slog.LevelInfo)
	if !strings.Contains(infoOut, `"rule_id":"on-custom"`) || !strings.Contains(infoOut, `"target_id":"pc"`) {
		t.Fatalf("expected structured INFO log for rule trigger/completion, got: %s", infoOut)
	}
}
