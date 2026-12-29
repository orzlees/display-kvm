package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/model"
)

type fakeQueue struct {
	closed   atomic.Bool
	switches atomic.Int32
}

func (q *fakeQueue) Switch(_ context.Context, r model.SwitchRequest) (model.SwitchResult, error) {
	q.switches.Add(1)
	return model.SwitchResult{RequestID: r.ID, Error: model.NewError(model.CodeNotFound, "保留受理结果", nil)}, nil
}
func (*fakeQueue) Enumerate(ctx context.Context) ([]model.Device, error) {
	return nil, ctx.Err()
}
func (q *fakeQueue) Close() error {
	q.closed.Store(true)
	return nil
}

type fakeSource struct {
	ready   chan struct{}
	done    chan struct{}
	value   Baseline
	fail    error
	cleanup error
}

func (*fakeSource) Name() string { return "fake" }
func (*fakeSource) Capabilities(context.Context) ([]model.EventCapability, error) {
	return []model.EventCapability{{Kind: model.EventUSBAdded, Available: true}}, nil
}
func (s *fakeSource) Run(ctx context.Context, out chan<- model.Event) error {
	defer close(s.done)
	close(s.ready)
	<-ctx.Done()
	return errors.Join(ctx.Err(), s.cleanup)
}
func (s *fakeSource) Snapshot(ctx context.Context) (Baseline, error) {
	select {
	case <-ctx.Done():
		return Baseline{}, ctx.Err()
	case <-s.ready:
		return s.value, s.fail
	}
}

type automationFunc func(context.Context) error

func (f automationFunc) Run(ctx context.Context) error { return f(ctx) }

type pipeListener struct {
	incoming chan net.Conn
	closed   chan struct{}
	once     sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{incoming: make(chan net.Conn), closed: make(chan struct{})}
}
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (*pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345}
}

func TestRegistrationRescanUsesFreshRoundAndRunWaitsForOwnedResources(t *testing.T) {
	q := &fakeQueue{}
	d, err := New(q)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sources []*fakeSource
	factory := func() Source {
		mu.Lock()
		defer mu.Unlock()
		s := &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: time.Now(), USBKnown: true, USBDevices: []model.USBDevice{{VendorID: uint16(len(sources) + 1)}}}}
		sources = append(sources, s)
		return s
	}
	if err := d.RegisterEventSource(factory); err != nil {
		t.Fatal(err)
	}
	checked := make(chan error, 1)
	if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		return automationFunc(func(ctx context.Context) error {
			first, err := rt.Rescan(ctx)
			if err != nil {
				checked <- err
				return err
			}
			second, err := rt.Rescan(ctx)
			if err == nil && (len(first.USBDevices) != 1 || len(second.USBDevices) != 1 || first.USBDevices[0].VendorID == second.USBDevices[0].VendorID) {
				err = errors.New("重复使用旧Snapshot")
			}
			checked <- err
			<-ctx.Done()
			return ctx.Err()
		}), nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, newPipeListener(), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA") }()
	select {
	case err := <-checked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("补扫阻塞")
	}
	select {
	case <-d.Ready():
	case err := <-done:
		t.Fatalf("守护进程在就绪前提前退出: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("守护进程就绪超时")
	}
	if err := d.RegisterEventSource(factory); err == nil {
		t.Fatal("Run后仍允许注册来源")
	}
	if err := d.RegisterAutomation(func(AutomationRuntime) (Automation, error) { return nil, nil }); err == nil {
		t.Fatal("Run后仍允许注册自动化")
	}
	mu.Lock()
	snapshot := append([]*fakeSource(nil), sources...)
	mu.Unlock()
	if len(snapshot) != 3 {
		t.Fatalf("来源轮次%d", len(snapshot))
	}
	for i, source := range snapshot {
		select {
		case <-source.ready:
		case err := <-done:
			t.Fatalf("来源%d就绪前守护进程提前退出: %v", i, err)
		case <-time.After(3 * time.Second):
			t.Fatalf("来源%d未进入Run", i)
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("退出未回收")
	}
	if !q.closed.Load() {
		t.Fatal("队列未关闭")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sources) != 3 {
		t.Fatalf("来源轮次%d", len(sources))
	}
	for _, source := range sources {
		select {
		case <-source.done:
		default:
			t.Fatal("来源仍在运行")
		}
	}
}

func TestRescanFailurePreservesUnknownAndAcceptedSwitchResult(t *testing.T) {
	d, _ := New(&fakeQueue{})
	if err := d.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), fail: errors.New("扫描失败"), value: Baseline{USBKnown: true}}
	}); err != nil {
		t.Fatal(err)
	}
	baseline, err := d.rescan(context.Background())
	if err == nil || baseline.USBKnown || baseline.SessionPresent != nil {
		t.Fatalf("失败被当作已知空值: %+v %v", baseline, err)
	}
	request := model.SwitchRequest{ID: "partial", TargetID: "target"}
	response := d.handle(context.Background(), model.Request{Version: 1, ID: request.ID, Operation: model.OperationSwitch, Switch: &request})
	if response.Error != nil || response.SwitchResult == nil || response.SwitchResult.Error == nil {
		t.Fatalf("覆盖受理结果: %+v", response)
	}
}

func TestCustomEventReachesAutomationAndSwitchUsesOwnedQueue(t *testing.T) {
	q := &fakeQueue{}
	d, _ := New(q)
	received := make(chan error, 1)
	err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		return automationFunc(func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case event := <-rt.Events:
				if event.Name != "desk" {
					received <- errors.New("事件内容丢失")
					return errors.New("事件内容丢失")
				}
				result, err := rt.Switch(ctx, model.SwitchRequest{ID: "rule-switch", TargetID: "target"})
				if err == nil && (result.RequestID != "rule-switch" || result.Error == nil) {
					err = errors.New("自动化未保留队列结果")
				}
				received <- err
			}
			<-ctx.Done()
			return ctx.Err()
		}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	listener := newPipeListener()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	go func() { done <- d.Run(ctx, listener, token) }()
	c, err := client.NewWithTransport(model.Endpoint{Version: 1, ProtocolVersion: 1, Network: "tcp4", Address: "127.0.0.1:12345", Token: token, PID: 1, StartedAt: time.Now()}, func(ctx context.Context, _, _ string) (net.Conn, error) {
		server, peer := net.Pipe()
		select {
		case listener.incoming <- server:
			return peer, nil
		case <-ctx.Done():
			server.Close()
			peer.Close()
			return nil, ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.EmitEvent(ctx, model.Event{ID: "custom", Kind: model.EventCustom, Source: "cli", Name: "desk", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-received:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("自动化未收到事件")
	}
	if q.switches.Load() != 1 {
		t.Fatalf("切换未通过唯一队列: %d", q.switches.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("自动化未退出")
	}
}

func TestRescanAndShutdownKeepCleanupFailure(t *testing.T) {
	cleanupError := errors.New("原生订阅关闭失败")
	newSource := func() *fakeSource {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: time.Now(), USBKnown: true}, cleanup: cleanupError}
	}
	d, _ := New(&fakeQueue{})
	if err := d.RegisterEventSource(func() Source { return newSource() }); err != nil {
		t.Fatal(err)
	}
	baseline, err := d.rescan(context.Background())
	if !errors.Is(err, cleanupError) || baseline.USBKnown {
		t.Fatalf("补扫掩盖清理错误: %+v %v", baseline, err)
	}
	source := newSource()
	d, _ = New(&fakeQueue{})
	if err := d.RegisterEventSource(func() Source { return source }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, newPipeListener(), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA") }()
	<-source.ready
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, cleanupError) {
			t.Fatalf("退出掩盖清理错误: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("退出阻塞")
	}
}

func TestNoAutomationDoesNotClaimCustomEventsAreConsumed(t *testing.T) {
	d, _ := New(&fakeQueue{})
	for _, capability := range d.eventCapabilities() {
		if capability.Kind == model.EventCustom && (capability.Available || capability.Reason == "") {
			t.Fatalf("未接线却声称可用: %+v", capability)
		}
	}
	if err := d.emit(context.Background(), model.Event{}); model.CodeOf(err) != model.CodeBackendUnavailable {
		t.Fatalf("没有消费者仍接受事件: %v", err)
	}
}

type scriptedSource struct {
	name       string
	caps       []model.EventCapability
	capsErr    error
	runFn      func(ctx context.Context, out chan<- model.Event) error
	snapshotFn func(ctx context.Context) (Baseline, error)
}

func (s *scriptedSource) Name() string {
	if s.name == "" {
		return "scripted"
	}
	return s.name
}

func (s *scriptedSource) Capabilities(context.Context) ([]model.EventCapability, error) {
	return cloneCapabilities(s.caps), s.capsErr
}

func (s *scriptedSource) Run(ctx context.Context, out chan<- model.Event) error {
	if s.runFn != nil {
		return s.runFn(ctx, out)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *scriptedSource) Snapshot(ctx context.Context) (Baseline, error) {
	if s.snapshotFn != nil {
		return s.snapshotFn(ctx)
	}
	return Baseline{ObservedAt: time.Now(), USBKnown: true}, nil
}

func TestRescanMultiSourceUsesMinUSBObservedAtAndDrainingGate(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Second)
	t5 := t0.Add(5 * time.Second)

	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	// Source 0: USBKnown=true @ t1; Source 1: USBKnown=false @ t5 (must NOT lift USB watermark).
	if err := d.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t1, USBKnown: true, USBDevices: []model.USBDevice{{VendorID: 1}}}}
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t5, USBKnown: false}}
	}); err != nil {
		t.Fatal(err)
	}
	got, err := d.rescan(context.Background())
	if err != nil {
		t.Fatalf("补扫失败: %v", err)
	}
	if !got.USBKnown || !got.ObservedAt.Equal(t1) {
		t.Fatalf("预期 minUSBAt=%v, 实际 usb_known=%v observed_at=%v", t1, got.USBKnown, got.ObservedAt)
	}

	// Two USBKnown sources: take earliest.
	d2, _ := New(&fakeQueue{})
	_ = d2.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t1, USBKnown: true}}
	})
	_ = d2.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t0, USBKnown: true}}
	})
	got2, err := d2.rescan(context.Background())
	if err != nil || !got2.ObservedAt.Equal(t0) {
		t.Fatalf("多 USB 源预期取最早=%v, 实际=%v err=%v", t0, got2.ObservedAt, err)
	}

	// No USBKnown sources: take maxAnyAt.
	d3, _ := New(&fakeQueue{})
	_ = d3.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t0, USBKnown: false}}
	})
	_ = d3.RegisterEventSource(func() Source {
		return &fakeSource{ready: make(chan struct{}), done: make(chan struct{}), value: Baseline{ObservedAt: t5, USBKnown: false}}
	})
	got3, err := d3.rescan(context.Background())
	if err != nil || !got3.ObservedAt.Equal(t5) || got3.USBKnown {
		t.Fatalf("无 USB 源预期取最大=%v, 实际=%+v err=%v", t5, got3, err)
	}

	// Draining gate rejects rescan with CodeBackendUnavailable.
	d.mu.Lock()
	d.life = context.Background()
	d.draining = true
	d.mu.Unlock()
	if _, err := d.rescan(context.Background()); model.CodeOf(err) != model.CodeBackendUnavailable {
		t.Fatalf("排空期间 rescan 应返 CodeBackendUnavailable, 实际: %v", err)
	}

	// Canceled life takes precedence over draining.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	d.mu.Lock()
	d.life = canceledCtx
	d.mu.Unlock()
	if _, err := d.rescan(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 life 下 rescan 应返 context.Canceled, 实际: %v", err)
	}
}

func TestProvidedCapsMergePreservesStaticUnsupportedAndFaultReason(t *testing.T) {
	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	d.caps = make([][]model.EventCapability, 2)
	d.provided = make([]map[model.EventKind]bool, 2)
	d.sourceErrs = make([]error, 2)

	// Source 0 returns err==nil with USBAdded unavailable (has FilterFields) + SessionStarted static unsupported (no FilterFields).
	caps0 := []model.EventCapability{
		{Kind: model.EventUSBAdded, Available: false, Reason: "udev权限不足", FilterFields: []string{"source"}},
		{Kind: model.EventSessionStarted, Available: false, Reason: "macOS不支持会话事件"},
	}
	d.caps[0] = cloneCapabilities(caps0)
	d.provided[0] = providedFromCaps(caps0, nil)
	if !d.provided[0][model.EventUSBAdded] || d.provided[0][model.EventSessionStarted] {
		t.Fatalf("providedFromCaps 识别错误: %+v", d.provided[0])
	}

	// Source 0 later hits runtime failure: only USBAdded should be rewritten; static SessionStarted stays untouched.
	d.sourceFailed(0, errors.New("订阅中断"))
	if d.caps[0][1].Reason != "macOS不支持会话事件" {
		t.Fatalf("静态不支持说明被覆写: %q", d.caps[0][1].Reason)
	}
	if d.caps[0][0].Reason == "udev权限不足" || d.caps[0][0].Available {
		t.Fatalf("提供能力的故障项未更新: %+v", d.caps[0][0])
	}

	// Source 1 statically does not provide USBAdded (empty FilterFields): must NOT overwrite source 0 fault reason.
	caps1 := []model.EventCapability{
		{Kind: model.EventUSBAdded, Available: false, Reason: "静态不支持USB"},
	}
	d.caps[1] = cloneCapabilities(caps1)
	d.provided[1] = providedFromCaps(caps1, nil)
	merged := d.eventCapabilities()
	var usbCap model.EventCapability
	for _, c := range merged {
		if c.Kind == model.EventUSBAdded {
			usbCap = c
		}
	}
	if usbCap.Reason == "静态不支持USB" || usbCap.Available {
		t.Fatalf("后序静态不支持覆写了前序真实故障根因: %+v", usbCap)
	}

	// Empty caps fallback includes all 4 default platform event kinds (excludes custom/timer).
	fallback := providedFromCaps(nil, errors.New("probe failed"))
	for _, kind := range []model.EventKind{model.EventUSBAdded, model.EventUSBRemoved, model.EventSessionStarted, model.EventResume} {
		if !fallback[kind] {
			t.Fatalf("空 caps 兜底缺少 %s: %+v", kind, fallback)
		}
	}
	if fallback[model.EventCustom] || fallback[model.EventTimer] {
		t.Fatalf("providedFromCaps 不应包含 custom/timer: %+v", fallback)
	}

	// Probe returning err==nil with invalid capability must NOT overwrite existing d.caps / d.provided.
	dVal, _ := New(&fakeQueue{})
	dVal.sourceBackoff = func(int) time.Duration { return time.Hour }
	var calls atomic.Int32
	_ = dVal.RegisterEventSource(func() Source {
		n := calls.Add(1)
		if n == 1 {
			return &scriptedSource{
				name: "bad-cap",
				caps: []model.EventCapability{{Kind: model.EventUSBAdded, Available: false, Reason: ""}}, // fails Validate
			}
		}
		return &scriptedSource{name: "bad-cap"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- dVal.RunEmbedded(ctx) }()
	select {
	case <-dVal.Ready():
	case <-time.After(time.Second):
		t.Fatal("Ready 超时")
	}
	dVal.mu.Lock()
	gotCap := dVal.caps[0]
	gotProvided := dVal.provided[0]
	dVal.mu.Unlock()
	if len(gotCap) != 4 || !gotProvided[model.EventUSBAdded] || gotCap[0].Reason == "" {
		t.Fatalf("非法 capability 探测结果应走 sourceFailed 兜底而非写入脏数据: caps=%+v provided=%+v", gotCap, gotProvided)
	}
	cancel()
	<-done
}

func TestSendLatestSignalDoesNotDropRecoveredEdge(t *testing.T) {
	ch := make(chan SourceSignal, 1)
	sendLatestSignal(ch, SourceDegraded)
	sendLatestSignal(ch, SourceRecovered)
	select {
	case got := <-ch:
		if got != SourceRecovered {
			t.Fatalf("期望最新边沿 SourceRecovered, 实际=%v", got)
		}
	default:
		t.Fatal("信号通道意外为空")
	}
}

func TestSourceSupervisionMalformedIsolationAndReconnectOrdering(t *testing.T) {
	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	d.sourceBackoff = func(int) time.Duration { return 5 * time.Millisecond }

	var attempt0 atomic.Int32
	round1RunStarted := make(chan struct{})
	round1Recovered := make(chan struct{})
	var closeOnce sync.Once
	_ = d.RegisterEventSource(func() Source {
		n := attempt0.Add(1)
		return &scriptedSource{
			name: "flaky",
			caps: []model.EventCapability{
				{Kind: model.EventUSBAdded, Available: n >= 2, Reason: "初始故障", FilterFields: []string{"source"}},
				{Kind: model.EventSessionStarted, Available: false, Reason: "静态不支持会话"},
			},
			runFn: func(ctx context.Context, out chan<- model.Event) error {
				if n == 1 {
					// Emit malformed event on round 0; must isolate only this source.
					out <- model.Event{Kind: model.EventUSBAdded, Source: "flaky", ObservedAt: time.Now()}
					<-ctx.Done()
					return ctx.Err()
				}
				closeOnce.Do(func() { close(round1RunStarted) })
				// After reconnect snapshot unblocks, emit a valid event.
				select {
				case <-ctx.Done():
					return ctx.Err()
				case out <- model.Event{ID: "valid-usb", Kind: model.EventUSBAdded, Source: "flaky", ObservedAt: time.Now(), USB: &model.USBDevice{VendorID: 1, ProductID: 2}}:
				}
				<-ctx.Done()
				return ctx.Err()
			},
			snapshotFn: func(ctx context.Context) (Baseline, error) {
				if n >= 2 {
					// Proves Run is started concurrently BEFORE Snapshot probe on reconnect.
					select {
					case <-round1RunStarted:
					case <-ctx.Done():
						return Baseline{}, ctx.Err()
					}
					select {
					case <-round1Recovered:
					default:
						close(round1Recovered)
					}
				}
				return Baseline{ObservedAt: time.Now(), USBKnown: true}, nil
			},
		}
	})

	// Healthy companion source must keep delivering events while source 0 is isolated.
	_ = d.RegisterEventSource(func() Source {
		return &scriptedSource{
			name: "healthy",
			caps: []model.EventCapability{{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}}},
			runFn: func(ctx context.Context, out chan<- model.Event) error {
				select {
				case out <- model.Event{ID: "wake-1", Kind: model.EventResume, Source: "healthy", ObservedAt: time.Now()}:
				case <-ctx.Done():
					return ctx.Err()
				}
				<-ctx.Done()
				return ctx.Err()
			},
		}
	})

	gotSignals := make([]SourceSignal, 0, 2)
	var sigMu sync.Mutex
	gotWake := make(chan struct{}, 1)
	gotValidUSB := make(chan struct{}, 1)
	var capturedSigCh <-chan SourceSignal
	if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		capturedSigCh = rt.SourceSignals
		return automationFunc(func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case sig, ok := <-rt.SourceSignals:
					if !ok {
						return nil
					}
					sigMu.Lock()
					gotSignals = append(gotSignals, sig)
					sigMu.Unlock()
				case ev := <-rt.Events:
					if ev.ID == "wake-1" {
						select {
						case gotWake <- struct{}{}:
						default:
						}
					}
					if ev.ID == "valid-usb" {
						select {
						case gotValidUSB <- struct{}{}:
						default:
						}
					}
				}
			}
		}), nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.RunEmbedded(ctx) }()

	select {
	case <-gotWake:
	case <-time.After(2 * time.Second):
		t.Fatal("单源畸形事件拖垮了健康源")
	}
	select {
	case <-gotValidUSB:
	case <-time.After(2 * time.Second):
		t.Fatal("畸形源未能重连恢复并投递有效事件")
	}
	// Verify SourceDegraded & SourceRecovered signals arrived before asserting recovered capabilities,
	// because valid-usb may be delivered before sourceRecovered updates d.caps/d.provided.
	deadline := time.After(time.Second)
	for {
		sigMu.Lock()
		n := len(gotSignals)
		sigMu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			sigMu.Lock()
			t.Fatalf("未收到完整降级/恢复信号序列: %v", gotSignals)
			sigMu.Unlock()
		case <-time.After(time.Millisecond):
		}
	}
	// Verify static unsupported reason remained intact and USBAdded recovered to Available:true.
	var usbCap, sessCap model.EventCapability
	for _, c := range d.eventCapabilities() {
		if c.Kind == model.EventUSBAdded {
			usbCap = c
		}
		if c.Kind == model.EventSessionStarted {
			sessCap = c
		}
	}
	if !usbCap.Available {
		t.Fatalf("重连成功后 USBAdded 应恢复 Available=true: %+v", usbCap)
	}
	if sessCap.Reason != "静态不支持会话" {
		t.Fatalf("重连后静态不支持说明被破坏: %q", sessCap.Reason)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("退出错误异常: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("后台未退出")
	}
	// Verify SourceSignals is closed strictly after workers.Wait() completes.
	select {
	case _, ok := <-capturedSigCh:
		if ok {
			t.Fatal("退出后信号通道未关闭")
		}
	default:
		t.Fatal("退出后信号通道未关闭")
	}
	sigMu.Lock()
	if gotSignals[0] != SourceDegraded || gotSignals[len(gotSignals)-1] != SourceRecovered {
		t.Fatalf("信号顺序异常: %v", gotSignals)
	}
	sigMu.Unlock()
}

func TestInitialFailureSupervisesAndRecoveredOnlyWhenAllSourcesHealthy(t *testing.T) {
	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	d.sourceBackoff = func(int) time.Duration { return 5 * time.Millisecond }

	releaseSrc1 := make(chan struct{})
	var a0, a1 atomic.Int32
	_ = d.RegisterEventSource(func() Source {
		n := a0.Add(1)
		return &scriptedSource{
			name: "src0",
			caps: []model.EventCapability{{Kind: model.EventUSBAdded, Available: true, FilterFields: []string{"source"}}},
			capsErr: func() error {
				if n == 1 {
					return errors.New("src0 init fail")
				}
				return nil
			}(),
		}
	})
	_ = d.RegisterEventSource(func() Source {
		n := a1.Add(1)
		return &scriptedSource{
			name: "src1",
			caps: []model.EventCapability{{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}}},
			capsErr: func() error {
				if n == 1 {
					return errors.New("src1 init fail")
				}
				<-releaseSrc1
				return nil
			}(),
		}
	})

	signals := make(chan SourceSignal, 4)
	if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		return automationFunc(func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case sig, ok := <-rt.SourceSignals:
					if !ok {
						return nil
					}
					signals <- sig
				}
			}
		}), nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.RunEmbedded(ctx) }()

	// Wait until Ready closes (must not hang on Snapshot or backoff).
	select {
	case <-d.Ready():
	case <-time.After(time.Second):
		t.Fatal("首轮失败阻塞了 Ready")
	}

	// Wait for src0 to recover while src1 is still blocked failing.
	deadline := time.After(2 * time.Second)
	for {
		errs := d.SourceErrors()
		if len(errs) == 2 && errs[0] == nil && errs[1] != nil {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("src0 未先行恢复或 src1 误恢复: %+v", errs)
		case <-time.After(time.Millisecond):
		}
	}
	// Drain initial SourceDegraded and confirm NO SourceRecovered has arrived yet.
	sawDegraded := false
	for {
		select {
		case sig := <-signals:
			if sig == SourceRecovered {
				t.Fatal("仍有源故障时误广播了 SourceRecovered")
			}
			if sig == SourceDegraded {
				sawDegraded = true
			}
		default:
			goto checkedPartial
		}
	}
checkedPartial:
	if !sawDegraded {
		t.Fatal("首轮失败未广播 SourceDegraded")
	}

	// Release src1; now both sources become healthy and SourceRecovered must arrive.
	close(releaseSrc1)
	select {
	case sig := <-signals:
		if sig != SourceRecovered {
			t.Fatalf("全部源恢复后预期 SourceRecovered, 实际=%v", sig)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("全部源恢复后未广播 SourceRecovered")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("后台未退出")
	}
}

func TestReadyDoesNotWaitForSnapshot(t *testing.T) {
	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	_ = d.RegisterEventSource(func() Source {
		return &scriptedSource{
			name: "slow-snap",
			caps: []model.EventCapability{{Kind: model.EventUSBAdded, Available: true, FilterFields: []string{"source"}}},
			snapshotFn: func(ctx context.Context) (Baseline, error) {
				<-ctx.Done()
				return Baseline{}, ctx.Err()
			},
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.RunEmbedded(ctx) }()
	select {
	case <-d.Ready():
	case <-time.After(time.Second):
		t.Fatal("Ready 被 Snapshot 阻塞")
	}
	cancel()
	<-done
}

func TestScanRoundBacksOffOnUnavailable(t *testing.T) {
	var calls atomic.Int32
	var timestamps []time.Time
	var mu sync.Mutex
	src := &scriptedSource{
		name: "warming",
		snapshotFn: func(context.Context) (Baseline, error) {
			mu.Lock()
			timestamps = append(timestamps, time.Now())
			mu.Unlock()
			if calls.Add(1) < 5 {
				return Baseline{}, model.NewError(model.CodeBackendUnavailable, "尚未就绪", nil)
			}
			return Baseline{ObservedAt: time.Now(), USBKnown: true}, nil
		},
	}
	got, err := scanRound(context.Background(), src)
	if err != nil || !got.USBKnown {
		t.Fatalf("scanRound 退避后应成功: %+v %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 5 {
		t.Fatalf("预期调用 5 次, 实际=%d", len(timestamps))
	}
	// Exponential backoff: 1ms + 2ms + 4ms + 8ms = 15ms minimum (allow generous scheduler slack >= 10ms).
	total := timestamps[len(timestamps)-1].Sub(timestamps[0])
	if total < 10*time.Millisecond {
		t.Fatalf("scanRound 退避总耗时过短(%v)，疑似仍为固定1ms自旋", total)
	}
}

func TestEmitEventConcurrentNonDrainingShutdownNoPanic(t *testing.T) {
	for round := 0; round < 30; round++ {
		d, err := New(&fakeQueue{})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
			return automationFunc(func(ctx context.Context) error {
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case _, ok := <-rt.Events:
						if !ok {
							return nil
						}
					}
				}
			}), nil
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- d.RunEmbedded(ctx) }()
		<-d.Ready()

		var wg sync.WaitGroup
		stop := make(chan struct{})
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				seq := 0
				for {
					select {
					case <-stop:
						return
					default:
					}
					seq++
					ev := model.Event{
						ID:         "emit-race",
						Kind:       model.EventCustom,
						Source:     "cli",
						Name:       "burst",
						ObservedAt: time.Now(),
					}
					_ = d.handle(context.Background(), model.Request{
						Version:   model.ProtocolVersion,
						ID:        model.RequestID("req"),
						Operation: model.OperationEmitEvent,
						Event:     &ev,
					})
					if seq%16 == 0 {
						runtime := time.Millisecond / 10
						time.Sleep(runtime)
					}
				}
			}(g)
		}
		time.Sleep(time.Millisecond)
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			close(stop)
			wg.Wait()
			t.Fatalf("round %d RunEmbedded 未在取消后退出", round)
		}
		close(stop)
		wg.Wait()
	}
}

func TestSuperviseSourceIsolatesRepeatedInvalidEventsWithoutKillingDaemon(t *testing.T) {
	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	var backoffCalls atomic.Int32
	d.sourceBackoff = func(round int) time.Duration {
		backoffCalls.Add(1)
		return 5 * time.Millisecond
	}

	var runs atomic.Int32
	if err := d.RegisterEventSource(func() Source {
		return &scriptedSource{
			name: "bad-source",
			caps: []model.EventCapability{{Kind: model.EventUSBAdded, Available: true, FilterFields: []string{"source"}}},
			runFn: func(ctx context.Context, out chan<- model.Event) error {
				runs.Add(1)
				// 持续发出缺少 ID/ObservedAt 的非法事件，验证单源隔离退避而不杀主进程。
				select {
				case out <- model.Event{Kind: model.EventUSBAdded, Source: "bad-source"}:
				case <-ctx.Done():
					return ctx.Err()
				}
				<-ctx.Done()
				return ctx.Err()
			},
			snapshotFn: func(context.Context) (Baseline, error) {
				return Baseline{ObservedAt: time.Now(), USBKnown: true}, nil
			},
		}
	}); err != nil {
		t.Fatal(err)
	}

	received := make(chan model.Event, 4)
	if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		return automationFunc(func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case ev, ok := <-rt.Events:
					if !ok {
						return nil
					}
					received <- ev
				}
			}
		}), nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.RunEmbedded(ctx) }()
	<-d.Ready()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runs.Load() >= 3 && backoffCalls.Load() >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if runs.Load() < 3 || backoffCalls.Load() < 2 {
		t.Fatalf("单源持续发非法事件应触发多次退避隔离重连，runs=%d backoff=%d", runs.Load(), backoffCalls.Load())
	}

	// 确认守护进程主 life 仍存活且能正常处理自定义合法事件。
	select {
	case runErr := <-done:
		t.Fatalf("单源非法事件不应杀停主进程，实际提前退出：%v", runErr)
	default:
	}
	validEv := model.Event{
		ID:         "custom-ok-1",
		Kind:       model.EventCustom,
		Source:     "cli",
		Name:       "still-alive",
		ObservedAt: time.Now(),
	}
	resp := d.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-alive",
		Operation: model.OperationEmitEvent,
		Event:     &validEv,
	})
	if resp.Error != nil || !resp.Accepted {
		t.Fatalf("单源隔离期间守护进程应持续受理合法事件：resp=%+v", resp)
	}
	select {
	case got := <-received:
		if got.ID != validEv.ID {
			t.Fatalf("收到非预期事件：%#v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("守护进程未将后续合法事件转发给自动化")
	}

	cancel()
	select {
	case runErr := <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("正常取消退出不应夹带单源非法事件致命错误：%v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("守护进程取消后未退出")
	}
}

type syncedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestForwarderDropsOutOfBoundsInvalidEventsWithRateLimitAndKeepsDaemonAlive(t *testing.T) {
	logBuf := &syncedLogBuffer{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	d, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan model.Event, 4)
	if err := d.RegisterAutomation(func(rt AutomationRuntime) (Automation, error) {
		return automationFunc(func(ctx context.Context) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case ev, ok := <-rt.Events:
					if !ok {
						return nil
					}
					received <- ev
				}
			}
		}), nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.RunEmbedded(ctx) }()
	<-d.Ready()

	// 绕过前置校验直接向 d.input 注入 10 条越界畸形事件，验证 forwardDone 防御性丢弃、限频且不杀主进程。
	const burstCount = 10
	for i := 0; i < burstCount; i++ {
		d.input <- model.Event{Kind: model.EventCustom, Source: "injected-bad"}
	}

	// 随后注入 1 条合法事件，确认转发器继续存活并完整投递。
	validEv := model.Event{
		ID:         "valid-after-bad",
		Kind:       model.EventCustom,
		Source:     "cli",
		Name:       "after-malformed",
		ObservedAt: time.Now(),
	}
	resp := d.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "req-after-bad",
		Operation: model.OperationEmitEvent,
		Event:     &validEv,
	})
	if resp.Error != nil || !resp.Accepted {
		t.Fatalf("注入越界畸形事件后守护进程应持续存活受理请求：%#v", resp)
	}
	select {
	case got := <-received:
		if got.ID != validEv.ID {
			t.Fatalf("转发器投递了非预期事件：%#v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("转发器未投递后续合法事件，疑似因越界事件退出")
	}

	select {
	case runErr := <-done:
		t.Fatalf("越界畸形事件不应导致守护进程退出：%v", runErr)
	default:
	}

	cancel()
	select {
	case runErr := <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("取消退出返回非预期错误：%v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("守护进程取消后未退出")
	}

	logs := logBuf.String()
	detailedCount := strings.Count(logs, "事件转发防线拦截并丢弃非法越界事件")
	if detailedCount != invalidEventLogBurst {
		t.Fatalf("限频日志应仅详细记录前 %d 条，实际=%d\n日志:\n%s", invalidEventLogBurst, detailedCount, logs)
	}
	if !strings.Contains(logs, `"suppressed":7`) || !strings.Contains(logs, `"dropped_total":10`) {
		t.Fatalf("退出前汇总日志应记录 suppressed=7 与 dropped_total=10，实际日志:\n%s", logs)
	}
}
