package scheduler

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

func installSchedulerLogCapture(t *testing.T, level slog.Level) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	handler := logging.NewRedactHandler(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestSchedulerTriggerAndResumeLogging(t *testing.T) {
	cfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "d1", Name: "D1"}},
		InputSchemes: []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}},
		Targets:      []model.Target{{ID: "work", Name: "Work", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "hdmi"}}}},
	}
	schedules := []Schedule{{
		ID:       "morning-work",
		Enabled:  true,
		Time:     "09:00",
		Timezone: "UTC",
		Action:   &model.SwitchRequest{TargetID: "work"},
	}}

	runOnce := func(level slog.Level) string {
		buf := installSchedulerLogCapture(t, level)
		start := time.Date(2026, 12, 7, 8, 59, 0, 0, time.UTC)
		gate := &timerGate{entered: make(chan struct{}), release: make(chan struct{})}
		clock := &fakeClock{now: start, gate: gate}
		events := make(chan model.Event, 4)
		switched := make(chan struct{}, 1)
		rt := daemon.AutomationRuntime{
			Events: events,
			Rescan: func(context.Context) (daemon.Baseline, error) {
				return daemon.Baseline{ObservedAt: start, USBKnown: true}, nil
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
		sched, err := New(rt, cfg, nil, schedules, Options{Clock: clock})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- sched.Run(ctx) }()
		defer gate.open()

		select {
		case <-gate.entered:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for schedule timer registration")
		}
		clock.mu.Lock()
		clock.now = clock.now.Add(time.Minute)
		for _, timer := range clock.timers {
			if !timer.stopped && !timer.at.After(clock.now) {
				timer.stopped = true
				timer.ch <- clock.now
			}
		}
		clock.mu.Unlock()
		gate.open()

		select {
		case <-switched:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("timed out waiting for schedule trigger")
		}
		if err := sched.Resume(ctx); err != nil {
			cancel()
			t.Fatalf("Resume failed: %v", err)
		}
		cancel()
		<-done
		return buf.String()
	}

	if warnOut := strings.TrimSpace(runOnce(slog.LevelWarn)); warnOut != "" {
		t.Fatalf("expected zero WARN noise during healthy schedule trigger, got: %s", warnOut)
	}
	infoOut := runOnce(slog.LevelInfo)
	if !strings.Contains(infoOut, `"schedule_id":"morning-work"`) || !strings.Contains(infoOut, `"timezone":"UTC"`) {
		t.Fatalf("expected INFO schedule trigger log with schedule_id and timezone, got: %s", infoOut)
	}
}
