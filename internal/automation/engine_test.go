package automation

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
)

// 可控时钟只推进本地调度时间；事件ObservedAt独立构造，防止测试把外部时间
// 错当成防抖或冷却依据。真实定时器仅作死锁保护，不参与业务断言。
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	owner   *fakeClock
	at      time.Time
	ch      chan time.Time
	stopped bool
}

func newFakeClock() *fakeClock      { return &fakeClock{now: time.Now()} }
func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) NewTimer(d time.Duration) engineTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{owner: c, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	if d <= 0 {
		timer.ch <- c.now
		timer.stopped = true
	}
	c.timers = append(c.timers, timer)
	return timer
}
func (t *fakeTimer) C() <-chan time.Time { return t.ch }
func (t *fakeTimer) Stop()               { t.owner.mu.Lock(); t.stopped = true; t.owner.mu.Unlock() }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, timer := range c.timers {
		if !timer.stopped && !timer.at.After(c.now) {
			timer.stopped = true
			timer.ch <- c.now
		}
	}
}

type scanReply struct {
	baseline daemon.Baseline
	err      error
}
type engineHarness struct {
	e      *Engine
	clock  *fakeClock
	events chan model.Event
	calls  chan model.SwitchRequest
	scans  chan chan scanReply
	finish chan error
	cancel context.CancelFunc
	result func(context.Context, model.SwitchRequest) (model.SwitchResult, error)
}

func startHarness(t *testing.T, rules []Rule, result func(context.Context, model.SwitchRequest) (model.SwitchResult, error)) *engineHarness {
	t.Helper()
	return startHarnessSignals(t, rules, nil, result)
}

func startHarnessSignals(t *testing.T, rules []Rule, signals <-chan daemon.SourceSignal, result func(context.Context, model.SwitchRequest) (model.SwitchResult, error)) *engineHarness {
	t.Helper()
	h := &engineHarness{clock: newFakeClock(), events: make(chan model.Event, 64), calls: make(chan model.SwitchRequest, 64), scans: make(chan chan scanReply, 8), finish: make(chan error, 1), result: result}
	rt := daemon.AutomationRuntime{
		Events:        h.events,
		SourceSignals: signals,
		Switch: func(ctx context.Context, request model.SwitchRequest) (model.SwitchResult, error) {
			h.calls <- request
			if h.result != nil {
				return h.result(ctx, request)
			}
			return model.SwitchResult{RequestID: request.ID, Error: model.NewError(model.CodeUnreachable, "fake unknown", nil)}, nil
		},
		Rescan: func(ctx context.Context) (daemon.Baseline, error) {
			reply := make(chan scanReply, 1)
			select {
			case h.scans <- reply:
			case <-ctx.Done():
				return daemon.Baseline{}, ctx.Err()
			}
			select {
			case value := <-reply:
				return value.baseline, value.err
			case <-ctx.Done():
				return daemon.Baseline{}, ctx.Err()
			}
		},
	}
	var err error
	h.e, err = New(rt, testConfig(), rules)
	if err != nil {
		t.Fatal(err)
	}
	h.e.clock = h.clock
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.finish <- h.e.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-h.finish:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("退出错误: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("自动化取消未回收工作")
		}
	})
	return h
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("等待测试握手超时")
		var zero T
		return zero
	}
}

func awaitRecord(t *testing.T, e *Engine, predicate func(Record) bool) Record {
	t.Helper()
	guard := time.NewTimer(3 * time.Second)
	defer guard.Stop()
	for {
		for _, record := range e.Records() {
			if predicate(record) {
				return record
			}
		}
		select {
		case <-guard.C:
			t.Fatal("等待触发记录超时")
			return Record{}
		default:
			runtime.Gosched()
		}
	}
}

func (h *engineHarness) baseline(t *testing.T, devices ...model.USBDevice) {
	t.Helper()
	receive(t, h.scans) <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(100, 0), USBKnown: true, USBDevices: devices}}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_completed" })
}

func event(id string, kind model.EventKind, at int64) model.Event {
	e := model.Event{ID: id, Source: "fake", Kind: kind, ObservedAt: time.Unix(at, 0)}
	if kind == model.EventCustom || kind == model.EventTimer {
		e.Name = "dock"
	}
	return e
}

func (h *engineHarness) emit(t *testing.T, e model.Event) {
	t.Helper()
	h.events <- e
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == e.ID })
}

func noCall(t *testing.T, h *engineHarness) {
	t.Helper()
	select {
	case request := <-h.calls:
		t.Fatalf("意外切换: %#v", request)
	default:
	}
}

func TestDebounceStormAndDuplicateDoNotExtendDeadline(t *testing.T) {
	rule := customRule("storm")
	rule.DebounceMillis, rule.CooldownMillis = 100, 1000
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	for i := 0; i < 30; i++ {
		h.emit(t, event(fmt.Sprintf("e%d", i), model.EventCustom, int64(200+i)))
	}
	h.clock.Advance(99 * time.Millisecond)
	duplicate := event("e29", model.EventCustom, 229)
	h.events <- duplicate
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "duplicate" })
	noCall(t, h)
	h.clock.Advance(time.Millisecond)
	first := receive(t, h.calls)
	if first.TargetID != "self" || !model.ValidID(string(first.ID)) {
		t.Fatalf("请求无效: %#v", first)
	}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
	h.emit(t, event("cooling", model.EventCustom, 50000))
	h.clock.Advance(100 * time.Millisecond)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "cooldown" })
	noCall(t, h)
	h.clock.Advance(time.Second)
	h.emit(t, event("later", model.EventCustom, 50001))
	h.clock.Advance(100 * time.Millisecond)
	if next := receive(t, h.calls); next.ID == first.ID {
		t.Fatal("实际请求复用了关联ID")
	}
}

func TestLongDebounceCannotOverflowIntoImmediateSwitch(t *testing.T) {
	rule := customRule("long-wait")
	rule.DebounceMillis = (1<<63 - 1) / int64(time.Millisecond)
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	h.emit(t, event("waiting", model.EventCustom, 200))
	h.clock.Advance(24 * time.Hour)
	later := event("later-preview", model.EventCustom, 201)
	decisions, err := h.e.Preview(later)
	if err != nil || len(decisions) != 1 || decisions[0].Reason != "pending" {
		t.Fatalf("极长防抖被错误地解释为已到期: %v %#v", err, decisions)
	}
	noCall(t, h)
}

func TestPriorityStableTieAndDisjointScopes(t *testing.T) {
	z, a, right := customRule("z"), customRule("a"), customRule("right")
	z.Action.TargetID, z.Action.DisplayIDs = "other", []model.DisplayID{"left"}
	a.Action.DisplayIDs, a.CooldownMillis = []model.DisplayID{"left"}, 1000
	right.Action.DisplayIDs = []model.DisplayID{"right"}
	h := startHarness(t, []Rule{z, right, a}, nil)
	h.baseline(t)
	h.emit(t, event("choose", model.EventCustom, 200))
	for i := 0; i < 2; i++ {
		if request := receive(t, h.calls); request.TargetID != "self" {
			t.Fatal("ID稳定裁决未选a")
		}
	}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "z" && r.Decision.Reason == "conflict" })
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "a" && r.Decision.Reason == "completed" })
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "right" && r.Decision.Reason == "completed" })
	h.emit(t, event("cooling", model.EventCustom, 201))
	if request := receive(t, h.calls); len(request.DisplayIDs) != 1 || request.DisplayIDs[0] != "right" {
		t.Fatal("冷却期间低优先级旁落")
	}
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "cooling" && r.Decision.RuleID == "z" && r.Decision.Reason == "conflict"
	})
	noCall(t, h)
}

func TestExplicitPriorityAndPendingConflictPreview(t *testing.T) {
	low, high := customRule("a-low"), customRule("z-high")
	low.When.Name, low.Action.TargetID = "low", "other"
	low.Action.DisplayIDs = []model.DisplayID{"left"}
	high.When.Name, high.Action.DisplayIDs = "high", []model.DisplayID{"left"}
	high.Priority, high.DebounceMillis = 10, 100
	h := startHarness(t, []Rule{low, high}, nil)
	h.baseline(t)
	e := event("high", model.EventCustom, 200)
	e.Name = "high"
	h.emit(t, e)
	e = event("low", model.EventCustom, 201)
	e.Name = "low"
	decisions, err := h.e.Preview(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, decision := range decisions {
		if decision.RuleID == "a-low" && decision.Reason != "conflict" {
			t.Fatalf("预览忽略已有高优先级候选: %#v", decision)
		}
	}
	h.emit(t, e)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "a-low" && r.Decision.Reason == "conflict" })
	h.clock.Advance(100 * time.Millisecond)
	if request := receive(t, h.calls); request.TargetID != "self" {
		t.Fatal("显式优先级未生效")
	}
	noCall(t, h)
}

func TestInFlightReservationConsumesEventsAndCancellationWaits(t *testing.T) {
	released := make(chan struct{})
	h := startHarness(t, []Rule{customRule("blocked")}, func(ctx context.Context, request model.SwitchRequest) (model.SwitchResult, error) {
		<-ctx.Done()
		close(released)
		return model.SwitchResult{}, ctx.Err()
	})
	h.baseline(t)
	h.emit(t, event("one", model.EventCustom, 200))
	receive(t, h.calls)
	h.emit(t, event("two", model.EventCustom, 201))
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "in_flight" })
	noCall(t, h)
	h.cancel()
	receive(t, released)
}

func TestStartupStateRuleDoesNotPretendInsertionOrLogin(t *testing.T) {
	present := true
	state := customRule("present")
	state.When = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}
	added := customRule("added")
	added.When = Condition{Kind: model.EventUSBAdded, USB: &USBMatch{Path: "dock"}}
	login := customRule("login")
	login.When = Condition{Kind: model.EventSessionStarted}
	h := startHarness(t, []Rule{state, added, login}, nil)
	h.baseline(t, model.USBDevice{Path: "dock"})
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
	for _, r := range h.e.Records() {
		if r.Decision.Reason == "submitted" && r.Decision.RuleID != "present" {
			t.Fatalf("基线伪装真实事件: %#v", r)
		}
	}
	noCall(t, h)
}

func TestReverseUSBStateCancelsDebounceAndStaleRemovalCannotRegress(t *testing.T) {
	present := true
	rule := customRule("usb")
	rule.When, rule.DebounceMillis = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}, 100
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	added := event("add", model.EventUSBAdded, 200)
	added.USB = &model.USBDevice{Path: "dock"}
	removed := event("remove", model.EventUSBRemoved, 201)
	removed.USB = added.USB
	h.emit(t, added)
	h.emit(t, removed)
	h.clock.Advance(100 * time.Millisecond)
	noCall(t, h)
	added.ID, added.ObservedAt = "new-add", time.Unix(300, 0)
	h.emit(t, added)
	removed.ID = "old-remove"
	h.emit(t, removed)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "old-remove" && r.Decision.Reason == "stale"
	})
	h.clock.Advance(100 * time.Millisecond)
	receive(t, h.calls)
}

func TestUnrelatedUSBChangeDoesNotRetriggerStateOrExtendDebounce(t *testing.T) {
	present := true
	rule := customRule("state-edge")
	rule.When, rule.DebounceMillis = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}, 100
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t, model.USBDevice{Path: "dock"})
	h.clock.Advance(90 * time.Millisecond)
	keyboard := event("keyboard", model.EventUSBAdded, 200)
	keyboard.USB = &model.USBDevice{Path: "keyboard"}
	h.emit(t, keyboard)
	h.clock.Advance(10 * time.Millisecond)
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
	keyboard.ID, keyboard.Kind, keyboard.ObservedAt = "keyboard-out", model.EventUSBRemoved, time.Unix(201, 0)
	h.emit(t, keyboard)
	h.clock.Advance(time.Second)
	noCall(t, h)
}

func TestSameTimeContradictionRescansAndNeverReusesBaseline(t *testing.T) {
	present := true
	rule := customRule("ambiguous")
	rule.When, rule.DebounceMillis = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}, 100
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	added := event("add", model.EventUSBAdded, 200)
	added.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, added)
	removed := added
	removed.ID, removed.Kind = "contradiction", model.EventUSBRemoved
	h.emit(t, removed)
	newScan := receive(t, h.scans)
	h.clock.Advance(time.Second)
	noCall(t, h)
	newScan <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(201, 0), USBKnown: true}}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_completed" && r.At.Equal(h.clock.Now()) })
	noCall(t, h)
}

func TestRescanCannotPublishOlderThanLastKnownUSBObservation(t *testing.T) {
	present := true
	rule := customRule("newer-state")
	rule.When, rule.DebounceMillis = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}, 100
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	added := event("new-add", model.EventUSBAdded, 300)
	added.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, added)
	h.emit(t, event("wake", model.EventResume, 400))
	receive(t, h.scans) <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(200, 0), USBKnown: true}}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_failed" })
	h.clock.Advance(time.Second)
	noCall(t, h)
}

func TestEqualTimeBaselineCannotOverrideContradictoryUSBFact(t *testing.T) {
	present := true
	rule := customRule("equal-time")
	rule.When, rule.DebounceMillis = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}, 100
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	added := event("add", model.EventUSBAdded, 300)
	added.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, added)
	h.emit(t, event("wake", model.EventResume, 400))
	receive(t, h.scans) <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(300, 0), USBKnown: true}}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_failed" })
	h.clock.Advance(time.Second)
	noCall(t, h)
}

func TestBufferedUSBEventAfterFreshBaselineIsApplied(t *testing.T) {
	rule := customRule("added")
	rule.When = Condition{Kind: model.EventUSBAdded, USB: &USBMatch{Path: "dock"}}
	h := startHarness(t, []Rule{rule}, nil)
	scan := receive(t, h.scans)
	added := event("buffered", model.EventUSBAdded, 200)
	added.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, added)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_pending" })
	scan <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(100, 0), USBKnown: true}}
	receive(t, h.calls)
}

func TestUnknownResultAndReturnedErrorRetainCooldown(t *testing.T) {
	for _, returnError := range []bool{false, true} {
		t.Run(fmt.Sprint(returnError), func(t *testing.T) {
			rule := customRule("uncertain")
			rule.Action.DisplayIDs, rule.CooldownMillis = []model.DisplayID{"left"}, 1000
			failure := errors.New("write outcome unavailable")
			h := startHarness(t, []Rule{rule}, func(ctx context.Context, request model.SwitchRequest) (model.SwitchResult, error) {
				if returnError {
					return model.SwitchResult{}, failure
				}
				return model.SwitchResult{RequestID: request.ID, Displays: []model.DisplayResult{{DisplayID: "left", State: model.StateUnknown, DesiredValue: 17, Error: model.NewError(model.CodeUnreachable, "无法判定是否发送", failure)}}}, nil
			})
			h.baseline(t)
			h.emit(t, event("first", model.EventCustom, 200))
			receive(t, h.calls)
			completed := awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
			if returnError {
				if !errors.Is(completed.Error, failure) {
					t.Fatal("动作错误根因丢失")
				}
			} else if completed.Result.Displays[0].State != model.StateUnknown || !errors.Is(completed.Result.Displays[0].Error, failure) {
				t.Fatal("unknown逐屏证据丢失")
			}
			h.emit(t, event("again", model.EventCustom, 10000))
			awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "cooldown" })
			noCall(t, h)
		})
	}
}

func TestResultSnapshotPreservesAndCopiesNestedEvidence(t *testing.T) {
	rule := customRule("evidence")
	rule.Action.DisplayIDs = []model.DisplayID{"left"}
	at := time.Unix(500, 0)
	value := uint16(17)
	h := startHarness(t, []Rule{rule}, func(ctx context.Context, request model.SwitchRequest) (model.SwitchResult, error) {
		return model.SwitchResult{RequestID: request.ID, Displays: []model.DisplayResult{{
			DisplayID: "left", State: model.StateConfirmed, DesiredValue: 17,
			SentAt: &at, Observation: &model.InputObservation{Value: &value, ObservedAt: at},
		}}}, nil
	})
	h.baseline(t)
	h.emit(t, event("send", model.EventCustom, 200))
	receive(t, h.calls)
	copy := awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
	if copy.Error != nil || copy.Result.Displays[0].State != model.StateConfirmed {
		t.Fatalf("有效逐屏证据被改写: %#v", copy)
	}
	*copy.Result.Displays[0].SentAt = time.Time{}
	*copy.Result.Displays[0].Observation.Value = 42
	for _, record := range h.e.Records() {
		if record.Decision.Reason == "completed" && (record.Result.Displays[0].SentAt.IsZero() || *record.Result.Displays[0].Observation.Value != 17) {
			t.Fatal("返回结果泄漏嵌套观测指针")
		}
	}
}

func TestResumeUsesFreshRescanAndUnknownIsNotAbsence(t *testing.T) {
	absent := false
	rule := customRule("absent")
	rule.When = Condition{USBPresent: &absent, USB: &USBMatch{Path: "dock"}}
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t, model.USBDevice{Path: "dock"})
	h.emit(t, event("wake", model.EventResume, 200))
	failure := errors.New("fresh scan failed")
	receive(t, h.scans) <- scanReply{err: failure}
	r := awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_failed" })
	if !errors.Is(r.Error, failure) {
		t.Fatal("补扫错误根因丢失")
	}
	noCall(t, h)
	h.emit(t, event("wake-again", model.EventResume, 300))
	receive(t, h.scans) <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(301, 0), USBKnown: true}}
	receive(t, h.calls)
}

func TestCustomMatchingPreviewAndSnapshotsAreReadOnly(t *testing.T) {
	rule := customRule("strict")
	rule.When.Attributes = map[string]string{"role": "owner"}
	rule.Action.DisplayIDs = []model.DisplayID{"left"}
	h := startHarness(t, []Rule{rule}, nil)
	// 构造后调用者更改原规则，不能改变已注册自动化的不可变规则快照。
	rule.When.Attributes["role"], rule.Action.DisplayIDs[0] = "guest", "right"
	h.baseline(t)
	e := event("preview", model.EventCustom, 200)
	e.Attributes = map[string]string{"role": "owner"}
	before := len(h.e.Records())
	for i := 0; i < 2; i++ {
		decisions, err := h.e.Preview(e)
		if err != nil || len(decisions) != 1 || decisions[0].Reason != "ready" {
			t.Fatalf("预览错误: %v %#v", err, decisions)
		}
		decisions[0].Request.DisplayIDs[0] = "right"
	}
	if len(h.e.Records()) != before {
		t.Fatal("预览写入记录")
	}
	noCall(t, h)
	select {
	case <-h.scans:
		t.Fatal("预览触发补扫")
	default:
	}
	h.emit(t, e)
	request := receive(t, h.calls)
	if request.DisplayIDs[0] != "left" {
		t.Fatal("规则或预览返回值泄漏可变切片")
	}
	r := awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })
	if r.Event == nil {
		t.Fatal("结果没有触发事件证据")
	}
	for _, copy := range h.e.Records() {
		if copy.Event != nil {
			copy.Event.Attributes["role"] = "mutated"
		}
		if len(copy.Decision.Request.DisplayIDs) > 0 {
			copy.Decision.Request.DisplayIDs[0] = "right"
		}
	}
	for _, copy := range h.e.Records() {
		if copy.Event != nil && copy.Event.ID == e.ID && copy.Event.Attributes["role"] != "owner" {
			t.Fatal("Records泄漏内部映射")
		}
	}
	wrong := event("wrong", model.EventCustom, 201)
	wrong.Attributes = map[string]string{"role": "guest"}
	h.emit(t, wrong)
	noCall(t, h)
}

func TestDisabledRulesAndBoundedRecords(t *testing.T) {
	rule := customRule("off")
	rule.Enabled = false
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	for i := 0; i < recordLimit+20; i++ {
		h.emit(t, event(fmt.Sprintf("off-%d", i), model.EventCustom, int64(200+i)))
	}
	if len(h.e.Records()) != recordLimit {
		t.Fatal("触发记录没有有界保留")
	}
	noCall(t, h)
}

func TestRemoveRuleDuringInFlightSwitchReleasesBusyAndNoPanic(t *testing.T) {
	gate := make(chan struct{})
	rule := customRule("r1")
	rule.Action.DisplayIDs = []model.DisplayID{"left"}
	h := startHarness(t, []Rule{rule}, func(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
		<-gate
		return model.SwitchResult{RequestID: req.ID}, nil
	})
	h.baseline(t)
	h.emit(t, event("ev1", model.EventCustom, 200))
	receive(t, h.calls)

	h.e.RemoveRule("r1")
	decisions, err := h.e.Preview(event("ev2", model.EventCustom, 201))
	if err != nil || len(decisions) != 0 {
		t.Fatalf("RemoveRule 后 Preview 应不含已移除规则: %v %#v", err, decisions)
	}
	h.e.mu.Lock()
	stillInFlight := h.e.inFlight["r1"]
	stillBusy := h.e.busy["left"]
	h.e.mu.Unlock()
	if !stillInFlight || !stillBusy {
		t.Fatalf("RemoveRule 不应清除在途占位: inFlight=%v busy=%v", stillInFlight, stillBusy)
	}

	close(gate)
	rec := awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "r1" && r.Decision.Reason == "completed" })
	if len(rec.Decision.DisplayIDs) != 1 || rec.Decision.DisplayIDs[0] != "left" {
		t.Fatalf("在途完成记录应保留原 scope 副本: %#v", rec.Decision)
	}
	h.e.mu.Lock()
	afterInFlight := h.e.inFlight["r1"]
	afterBusy := h.e.busy["left"]
	h.e.mu.Unlock()
	if afterInFlight || afterBusy {
		t.Fatalf("switchOne 结束后应完整释放在途占位: inFlight=%v busy=%v", afterInFlight, afterBusy)
	}
}

func TestRemoveRuleDuringDebouncePreviewNoBoundsPanicAndNoOrphan(t *testing.T) {
	a := customRule("a")
	a.Priority, a.DebounceMillis, a.Action.DisplayIDs = 10, 100, []model.DisplayID{"left"}
	b := customRule("b")
	b.Priority, b.DebounceMillis, b.Action.DisplayIDs = 5, 100, []model.DisplayID{"right"}
	h := startHarness(t, []Rule{a, b}, nil)
	h.baseline(t)
	h.emit(t, event("ev1", model.EventCustom, 200))
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "a" && r.Decision.Reason == "pending" })
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "b" && r.Decision.Reason == "pending" })

	h.e.RemoveRule("a")
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "a" && r.Decision.Reason == "canceled" })
	decisions, err := h.e.Preview(event("ev2", model.EventCustom, 201))
	if err != nil || len(decisions) != 1 || decisions[0].RuleID != "b" || decisions[0].Reason != "pending" {
		t.Fatalf("删规则后 Preview 结果异常: %v %#v", err, decisions)
	}
	h.clock.Advance(100 * time.Millisecond)
	req := receive(t, h.calls)
	if len(req.DisplayIDs) != 1 || req.DisplayIDs[0] != "right" {
		t.Fatalf("仅规则 b 应触发，实际: %#v", req)
	}
	noCall(t, h)
}

func TestRemoveAndUpsertRulePreservesCooldown(t *testing.T) {
	rule := customRule("sched-1")
	rule.Action.DisplayIDs, rule.CooldownMillis = []model.DisplayID{"left"}, 1000
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)
	h.emit(t, event("ev1", model.EventCustom, 200))
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "sched-1" && r.Decision.Reason == "completed" })

	h.e.RemoveRule("sched-1")
	if err := h.e.UpsertRule(rule); err != nil {
		t.Fatal(err)
	}
	h.emit(t, event("ev2", model.EventCustom, 201))
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "ev2" && r.Decision.RuleID == "sched-1" && r.Decision.Reason == "cooldown"
	})
	noCall(t, h)

	h.clock.Advance(1000 * time.Millisecond)
	h.emit(t, event("ev3", model.EventCustom, 202))
	receive(t, h.calls)
}

func TestUpsertRuleDeepCopyPriorityReorderAndLimit(t *testing.T) {
	low := customRule("low")
	low.Priority, low.Action.TargetID, low.Action.DisplayIDs = 1, "other", []model.DisplayID{"left"}
	h := startHarness(t, []Rule{low}, nil)
	h.baseline(t)

	high := customRule("high")
	high.Priority, high.DebounceMillis = 10, 100
	high.Action.TargetID, high.Action.DisplayIDs = "self", []model.DisplayID{"left"}
	high.When.Attributes = map[string]string{"role": "owner"}
	if err := h.e.UpsertRule(high); err != nil {
		t.Fatal(err)
	}
	// 调用后修改入参，验证深拷贝隔离。
	high.Action.DisplayIDs[0] = "right"
	high.When.Attributes["role"] = "guest"

	ev := event("ev1", model.EventCustom, 200)
	ev.Attributes = map[string]string{"role": "owner"}
	decisions, err := h.e.Preview(ev)
	if err != nil || len(decisions) != 2 || decisions[0].RuleID != "high" || decisions[1].RuleID != "low" {
		t.Fatalf("UpsertRule 未按优先级重排: %v %#v", err, decisions)
	}
	if len(decisions[0].Request.DisplayIDs) != 1 || decisions[0].Request.DisplayIDs[0] != "left" {
		t.Fatalf("UpsertRule 未深拷贝 DisplayIDs: %#v", decisions[0].Request)
	}

	h.emit(t, ev)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "high" && r.Decision.Reason == "pending" })
	// 覆盖同 ID 时应先记录旧 pending 为 canceled。
	updatedHigh := customRule("high")
	updatedHigh.Priority = 20
	updatedHigh.Action.TargetID, updatedHigh.Action.DisplayIDs = "self", []model.DisplayID{"left"}
	if err := h.e.UpsertRule(updatedHigh); err != nil {
		t.Fatal(err)
	}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "high" && r.Decision.Reason == "canceled" })

	bad := customRule("bad")
	bad.Action.TargetID = "other"
	bad.Action.DisplayIDs = []model.DisplayID{"right"}
	if err := h.e.UpsertRule(bad); err == nil {
		t.Fatal("UpsertRule 应拒绝未映射显示器")
	}

	// 验证 maxEffectiveRules (512) 上限：已存在 2 条（low, high），再增 510 条后第 513 条被拒，覆盖已有 ID 仍成功。
	for i := 0; i < maxEffectiveRules-2; i++ {
		if err := h.e.UpsertRule(customRule(fmt.Sprintf("extra-%d", i))); err != nil {
			t.Fatalf("第 %d 条 UpsertRule 失败: %v", i, err)
		}
	}
	if err := h.e.UpsertRule(customRule("overflow")); err == nil {
		t.Fatal("超过 maxEffectiveRules 的 UpsertRule 应被拒绝")
	}
	if err := h.e.UpsertRule(updatedHigh); err != nil {
		t.Fatalf("满额时更新既有规则 ID 应成功: %v", err)
	}
}

func TestEventCustomExemptFromNamedAtWatermarkButStillDeduplicated(t *testing.T) {
	rule := customRule("custom")
	timer := customRule("timer")
	timer.When = Condition{Kind: model.EventTimer, Name: "tick"}
	h := startHarness(t, []Rule{rule, timer}, nil)
	h.baseline(t)

	h.emit(t, event("c1", model.EventCustom, 500))
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "c1" && r.Decision.Reason == "completed" })

	// 回拨与同秒不同 ID 不应被误丢。
	h.emit(t, event("c2", model.EventCustom, 400))
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "c2" && r.Decision.Reason == "completed" })

	h.emit(t, event("c3", model.EventCustom, 400))
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "c3" && r.Decision.Reason == "completed" })

	// 重复 (Source, ID) 仍被拦截为 duplicate。
	h.events <- event("c3", model.EventCustom, 400)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "c3" && r.Decision.Reason == "duplicate" })
	noCall(t, h)

	decisions, err := h.e.Preview(event("c4", model.EventCustom, 300))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range decisions {
		if d.RuleID == "custom" && d.Reason != "ready" {
			t.Fatalf("回拨 EventCustom 预览应为 ready，实际: %#v", d)
		}
	}

	// EventTimer 仍受 namedAt 水位保护。
	t1 := event("t1", model.EventTimer, 500)
	t1.Name = "tick"
	h.emit(t, t1)
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "t1" && r.Decision.Reason == "completed" })
	t2 := event("t2", model.EventTimer, 400)
	t2.Name = "tick"
	h.emit(t, t2)
	awaitRecord(t, h.e, func(r Record) bool { return r.Event != nil && r.Event.ID == "t2" && r.Decision.Reason == "stale" })
	noCall(t, h)
}

func TestSourceDegradedDiscardsInFlightRescanAndRecoveredRescans(t *testing.T) {
	present := true
	stateRule := customRule("dock-present")
	stateRule.When = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}
	custom := customRule("custom-ok")
	signals := make(chan daemon.SourceSignal)
	h := startHarnessSignals(t, []Rule{stateRule, custom}, signals, nil)
	h.baseline(t)

	// 发起第 2 轮补扫并挂起。
	h.emit(t, event("wake-1", model.EventResume, 200))
	scan2 := receive(t, h.scans)
	// 补扫期间入队一个 USB 事件缓冲。
	bufferedAdd := event("buf-add", model.EventUSBAdded, 201)
	bufferedAdd.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, bufferedAdd)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "buf-add" && r.Decision.Reason == "rescan_pending"
	})

	// 使用无缓冲通道配合后续事件握手，确保 SourceDegraded 已被主循环处理完毕再返回 scan2。
	signals <- daemon.SourceDegraded
	h.emit(t, event("wake-degraded", model.EventResume, 202))
	select {
	case <-h.scans:
		t.Fatal("降级期间不应启动中间 startScan()")
	default:
	}

	// 降级前在途补扫返回有效基线：必须被丢弃且严禁覆写 state.known=true 或重播缓冲。
	scan2 <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(205, 0), USBKnown: true, USBDevices: []model.USBDevice{{Path: "dock"}}}}
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "rescan_superseded" })
	h.e.mu.Lock()
	known := h.e.state.known
	bufLen := len(h.e.buffered)
	h.e.mu.Unlock()
	if known || bufLen != 0 {
		t.Fatalf("过期补扫结果未被正确丢弃: known=%v bufLen=%d", known, bufLen)
	}
	noCall(t, h)

	// 恢复信号触发新一轮补扫并正常收敛。
	signals <- daemon.SourceRecovered
	scan3 := receive(t, h.scans)
	scan3 <- scanReply{baseline: daemon.Baseline{ObservedAt: time.Unix(210, 0), USBKnown: true, USBDevices: []model.USBDevice{{Path: "dock"}}}}
	req := receive(t, h.calls)
	if req.TargetID != "self" {
		t.Fatalf("恢复补扫后状态规则未触发: %#v", req)
	}

	// 关闭 SourceSignals 后引擎不得空转或退出，仍能正常响应新事件。
	close(signals)
	h.emit(t, event("after-close", model.EventCustom, 220))
	receive(t, h.calls)
}

func TestUSBPresentRetainedDuringInFlightAndCooldownWithMaxAndNoSpam(t *testing.T) {
	gate := make(chan struct{})
	leftBlock := customRule("left-block")
	leftBlock.When.Name = "left"
	leftBlock.Action.DisplayIDs = []model.DisplayID{"left"}
	leftBlock.CooldownMillis = 1000

	rightBlock := customRule("right-block")
	rightBlock.When.Name = "right"
	rightBlock.Action.DisplayIDs = []model.DisplayID{"right"}
	rightBlock.CooldownMillis = 400

	present := true
	stateRule := customRule("state-both")
	stateRule.When = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}
	stateRule.Action.DisplayIDs = []model.DisplayID{"left", "right"}

	h := startHarness(t, []Rule{leftBlock, rightBlock, stateRule}, func(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
		if len(req.DisplayIDs) == 1 && req.DisplayIDs[0] == "left" {
			<-gate
		}
		return model.SwitchResult{RequestID: req.ID}, nil
	})
	h.baseline(t)

	// 先让 right 冷却 400ms，再让 left 处于 in_flight（之后冷却 1000ms）。
	evR := event("ev-r", model.EventCustom, 200)
	evR.Name = "right"
	h.emit(t, evR)
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "right-block" && r.Decision.Reason == "completed" })

	evL := event("ev-l", model.EventCustom, 201)
	evL.Name = "left"
	h.emit(t, evL)
	receive(t, h.calls)

	// 插入 dock：state-both 应被保留为 in_flight，不设 0ms 定时。
	add := event("dock-in", model.EventUSBAdded, 202)
	add.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, add)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "state-both" && r.Decision.Reason == "in_flight" })
	h.clock.mu.Lock()
	for _, tm := range h.clock.timers {
		if tm.at.Sub(h.clock.now) <= 0 {
			h.clock.mu.Unlock()
			t.Fatalf("in_flight 等待期不应设置 0ms 定时器: %#v", tm)
		}
	}
	h.clock.mu.Unlock()

	// 再投递无关事件不应刷出重复 in_flight 记录。
	unrelated := event("other-1", model.EventCustom, 203)
	unrelated.Name = "unrelated"
	h.emit(t, unrelated)

	inFlightCount := 0
	for _, r := range h.e.Records() {
		if r.Decision.RuleID == "state-both" && r.Decision.Reason == "in_flight" {
			inFlightCount++
		}
	}
	if inFlightCount != 1 {
		t.Fatalf("in_flight 记录应仅写 1 次，实际 %d", inFlightCount)
	}

	// 释放 left：state-both 转为 cooldown，剩余取 max(left=1000ms, right=400ms)=1000ms。
	close(gate)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "left-block" && r.Decision.Reason == "completed" })
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.RuleID == "state-both" && r.Decision.Reason == "cooldown" })

	unrelated2 := event("other-2", model.EventCustom, 204)
	unrelated2.Name = "unrelated"
	h.emit(t, unrelated2)
	cooldownCount := 0
	for _, r := range h.e.Records() {
		if r.Decision.RuleID == "state-both" && r.Decision.Reason == "cooldown" {
			cooldownCount++
		}
	}
	if cooldownCount != 1 {
		t.Fatalf("cooldown 记录应仅写 1 次，实际 %d", cooldownCount)
	}

	// 推进 400ms（right 已过但 left 未过）：不得提前触发。
	h.clock.Advance(400 * time.Millisecond)
	noCall(t, h)
	// 再推进 600ms（达到 max=1000ms）：自动收敛触发。
	h.clock.Advance(600 * time.Millisecond)
	req := receive(t, h.calls)
	if len(req.DisplayIDs) != 2 {
		t.Fatalf("冷却到期后 state-both 应自动触发: %#v", req)
	}
}

func TestAdjudicateChecksPendingWaitBeforeBlocked(t *testing.T) {
	rule := customRule("debounced-cool")
	rule.DebounceMillis, rule.CooldownMillis = 200, 1000
	h := startHarness(t, []Rule{rule}, nil)
	h.baseline(t)

	h.emit(t, event("ev1", model.EventCustom, 200))
	h.clock.Advance(200 * time.Millisecond)
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool { return r.Decision.Reason == "completed" })

	// 冷却期新事件尚在防抖内，必须先返回 pending 而非 cooldown。
	decisions, err := h.e.Preview(event("ev2-preview", model.EventCustom, 201))
	if err != nil || len(decisions) != 1 || decisions[0].Reason != "pending" {
		t.Fatalf("防抖未结束时应先判 pending，实际: %v %#v", err, decisions)
	}
	h.emit(t, event("ev2", model.EventCustom, 202))
	h.clock.Advance(199 * time.Millisecond)
	noCall(t, h)
	h.clock.Advance(time.Millisecond)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "ev2" && r.Decision.Reason == "cooldown"
	})
}

func TestOperationErrorPreservesValidModelErrorMessageOnly(t *testing.T) {
	root := errors.New("secret:/var/run/token")
	valid := model.NewError(model.CodeUnreachable, "显示器无响应", root)
	valid.Retryable = true
	got := operationError(valid, "自动化动作失败")
	if got.Code != model.CodeUnreachable || got.Retryable {
		t.Fatalf("Code/Retryable 异常: %#v", got)
	}
	if !errors.Is(got, root) {
		t.Fatal("错误链丢失")
	}
	if got.Message != "自动化动作失败: 显示器无响应" {
		t.Fatalf("未拼接合法公开 Message: %q", got.Message)
	}

	invalid := &model.Error{Code: "bogus", Message: "should not appear"}
	if got := operationError(invalid, "固定文案"); got.Message != "固定文案" || got.Retryable {
		t.Fatalf("非法 *model.Error 不应拼接 Message: %#v", got)
	}
	plain := operationError(root, "固定文案")
	if plain.Message != "固定文案" || !errors.Is(plain, root) || plain.Retryable {
		t.Fatalf("普通错误应仅输出固定文案并保链: %#v", plain)
	}
}

func TestUpsertRuleRuntimeUSBPresentEvaluatesAndWakes(t *testing.T) {
	present := true
	absent := false
	h := startHarness(t, nil, nil)
	h.baseline(t)

	// 先插入已存在的 USB 设备建立 known=true 的状态基线。
	add := event("dock-in", model.EventUSBAdded, 200)
	add.USB = &model.USBDevice{Path: "dock"}
	h.emit(t, add)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Event != nil && r.Event.ID == "dock-in" && r.Decision.Reason == "observed"
	})

	// 运行期动态插入匹配的 USBPresent=true 规则，应即时重评并唤醒主循环触发切换。
	matchRule := customRule("dyn-present")
	matchRule.When = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}
	if err := h.e.UpsertRule(matchRule); err != nil {
		t.Fatal(err)
	}
	req := receive(t, h.calls)
	if req.TargetID != "self" {
		t.Fatalf("动态插入匹配 USBPresent 规则应触发切屏: %#v", req)
	}
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Decision.RuleID == "dyn-present" && r.Trigger == "upsert" && r.Decision.Reason == "pending"
	})

	// 插入当前不匹配的 USBPresent=false 规则不应触发切换。
	unmatched := customRule("dyn-absent")
	unmatched.When = Condition{USBPresent: &absent, USB: &USBMatch{Path: "dock"}}
	if err := h.e.UpsertRule(unmatched); err != nil {
		t.Fatal(err)
	}
	noCall(t, h)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Decision.RuleID == "dyn-absent" && r.Trigger == "upsert" && r.Decision.Reason == "no_match"
	})

	// 插入禁用状态的匹配规则不应触发切换。
	disabledRule := customRule("dyn-disabled")
	disabledRule.Enabled = false
	disabledRule.When = Condition{USBPresent: &present, USB: &USBMatch{Path: "dock"}}
	if err := h.e.UpsertRule(disabledRule); err != nil {
		t.Fatal(err)
	}
	noCall(t, h)

	// 启用该规则应即时重评并触发切换。
	disabledRule.Enabled = true
	if err := h.e.UpsertRule(disabledRule); err != nil {
		t.Fatal(err)
	}
	receive(t, h.calls)
	awaitRecord(t, h.e, func(r Record) bool {
		return r.Decision.RuleID == "dyn-disabled" && r.Trigger == "upsert" && r.Decision.Reason == "pending"
	})
}
