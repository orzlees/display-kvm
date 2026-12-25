package darwin

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type fakeSubscription struct {
	devices     []nativeDevice
	initial     []notification
	scanErr     error
	scanStarted chan struct{}
	scanGate    <-chan struct{}
	pollStarted chan struct{}
	pollOnce    sync.Once
	changes     chan []notification
	failures    chan error
	closed      chan struct{}
	closeOnce   sync.Once
	closeCount  atomic.Int32
	usb         bool
	resume      bool
}

func newFakeSubscription() *fakeSubscription {
	return &fakeSubscription{
		usb: true, resume: true,
		scanStarted: make(chan struct{}),
		pollStarted: make(chan struct{}),
		changes:     make(chan []notification, 8), failures: make(chan error, 1),
		closed: make(chan struct{}),
	}
}

func (f *fakeSubscription) capabilities() []model.EventCapability {
	return eventCapabilities(f.usb, f.resume, "模拟USB来源不可用", "模拟电源来源不可用")
}

func (f *fakeSubscription) scan(ctx context.Context) ([]nativeDevice, error) {
	close(f.scanStarted)
	if f.scanGate != nil {
		select {
		case <-f.scanGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return append([]nativeDevice(nil), f.devices...), f.scanErr
}

func (f *fakeSubscription) poll(ctx context.Context, wait time.Duration) ([]notification, error) {
	if wait == 0 {
		initial := f.initial
		f.initial = nil
		return initial, nil
	}
	f.pollOnce.Do(func() { close(f.pollStarted) })
	select {
	case changes := <-f.changes:
		return changes, nil
	case err := <-f.failures:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeSubscription) close() error {
	f.closeCount.Add(1)
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func fakeSource(f *fakeSubscription) *Source {
	s := New()
	s.open = func(context.Context) (subscription, error) { return f, nil }
	return s
}

func startRun(t *testing.T, s *Source, out chan<- model.Event) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	result := make(chan error, 1)
	go func() { result <- s.Run(ctx, out) }()
	return cancel, result
}

func runResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("Run未在取消或失败后结束")
		return nil
	}
}

func getSnapshot(t *testing.T, s *Source) Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot失败: %v", err)
	}
	return snapshot
}

func awaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("模拟来源未进入预期阶段")
	}
}

func getEvent(t *testing.T, out <-chan model.Event) model.Event {
	t.Helper()
	select {
	case event := <-out:
		if err := event.Validate(); err != nil {
			t.Fatalf("输出不符合共享事件契约: %v", err)
		}
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("未收到真实增量事件")
		return model.Event{}
	}
}

func usbDevice(id uint64, serial string) nativeDevice {
	return nativeDevice{ID: id, USB: model.USBDevice{VendorID: 1, ProductID: 2, Serial: serial, Path: "usb-path"}}
}

func change(kind model.EventKind, device nativeDevice) notification {
	return notification{Kind: kind, Device: device, ObservedAt: time.Now().UTC()}
}

func TestSnapshotReconcilesStartupAndReturnsFixedDeepCopy(t *testing.T) {
	f := newFakeSubscription()
	f.devices = []nativeDevice{usbDevice(1, "same"), usbDevice(2, "same"), usbDevice(3, "")}
	f.initial = []notification{
		change(model.EventUSBAdded, usbDevice(1, "same")),
		change(model.EventUSBRemoved, nativeDevice{ID: 3}),
		change(model.EventUSBAdded, usbDevice(4, "")),
	}
	s := fakeSource(f)
	out := make(chan model.Event, 8)
	cancel, result := startRun(t, s, out)
	baseline := getSnapshot(t, s)
	if !baseline.USBKnown || baseline.ObservedAt.IsZero() || baseline.SessionPresent != nil || len(baseline.USBDevices) != 3 {
		t.Fatalf("启动基线错误: %+v", baseline)
	}
	if baseline.USBDevices[0].Serial != "same" || baseline.USBDevices[1].Serial != "same" || baseline.USBDevices[2].Serial != "" {
		t.Fatalf("重复或空序列号被错误合并: %+v", baseline.USBDevices)
	}
	select {
	case event := <-out:
		t.Fatalf("启动设备被伪装成增量: %+v", event)
	default:
	}
	baseline.USBDevices[0].Path = "mutated"
	f.changes <- []notification{change(model.EventUSBAdded, usbDevice(5, "later"))}
	if event := getEvent(t, out); event.Kind != model.EventUSBAdded || event.USB.Serial != "later" {
		t.Fatalf("真实新增事件错误: %+v", event)
	}
	second := getSnapshot(t, s)
	if !second.ObservedAt.Equal(baseline.ObservedAt) || len(second.USBDevices) != 3 || second.USBDevices[0].Path != "usb-path" {
		t.Fatalf("快照被外部修改或真实增量改写: %+v", second)
	}
	cancel()
	if err := runResult(t, result); !errors.Is(err, context.Canceled) || f.closeCount.Load() != 1 {
		t.Fatalf("取消未保留根因或未释放唯一订阅: %v, %d", err, f.closeCount.Load())
	}
	if _, err := s.Snapshot(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run结束后仍返回旧基线: %v", err)
	}
}

func TestDuplicateNotificationsUseRegistryInstanceAndRemovalCache(t *testing.T) {
	f := newFakeSubscription()
	s := fakeSource(f)
	out := make(chan model.Event, 8)
	cancel, result := startRun(t, s, out)
	baseline := getSnapshot(t, s)
	if !baseline.USBKnown || len(baseline.USBDevices) != 0 {
		t.Fatalf("成功的空枚举没有表示已知无USB: %+v", baseline)
	}
	device := usbDevice(7, "cached")
	f.changes <- []notification{
		change(model.EventUSBAdded, device), change(model.EventUSBAdded, device),
		change(model.EventUSBRemoved, nativeDevice{ID: 7}), change(model.EventUSBRemoved, nativeDevice{ID: 7}),
		change(model.EventResume, nativeDevice{}),
	}
	added, removed, resumed := getEvent(t, out), getEvent(t, out), getEvent(t, out)
	if added.Kind != model.EventUSBAdded || removed.Kind != model.EventUSBRemoved || removed.USB == nil || *removed.USB != device.USB || resumed.Kind != model.EventResume || resumed.USB != nil {
		t.Fatalf("增删去重、移除缓存或唤醒错误: %+v %+v %+v", added, removed, resumed)
	}
	if added.ID == removed.ID || removed.ID == resumed.ID {
		t.Fatal("不同事实复用了事件ID")
	}
	cancel()
	if err := runResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSnapshotWaitCancellationAndRunFailureWakeWaiters(t *testing.T) {
	s := fakeSource(newFakeSubscription())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("未运行时Snapshot不能取消: %v", err)
	}
	f := newFakeSubscription()
	gate := make(chan struct{})
	f.scanGate = gate
	f.scanErr = errors.New("初扫失败")
	s = fakeSource(f)
	_, result := startRun(t, s, make(chan model.Event))
	awaitSignal(t, f.scanStarted)
	waiter := make(chan error, 1)
	go func() { _, err := s.Snapshot(context.Background()); waiter <- err }()
	close(gate)
	if err := runResult(t, result); !errors.Is(err, f.scanErr) || f.closeCount.Load() != 1 {
		t.Fatalf("初扫失败未使Run失败清理: %v", err)
	}
	if err := runResult(t, waiter); !errors.Is(err, f.scanErr) {
		t.Fatalf("等待者没有收到初扫根因: %v", err)
	}
}

func TestCancellationUnblocksConsumerAndEndsCallbacks(t *testing.T) {
	f := newFakeSubscription()
	s := fakeSource(f)
	out := make(chan model.Event)
	cancel, result := startRun(t, s, out)
	getSnapshot(t, s)
	f.changes <- []notification{change(model.EventUSBAdded, usbDevice(1, "blocked"))}
	cancel()
	if err := runResult(t, result); !errors.Is(err, context.Canceled) || f.closeCount.Load() != 1 {
		t.Fatalf("阻塞消费者阻止取消或清理: %v", err)
	}
	f.changes <- []notification{change(model.EventUSBAdded, usbDevice(2, "late"))}
	select {
	case event := <-out:
		t.Fatalf("Run返回后继续发送: %+v", event)
	default:
	}
	select {
	case _, ok := <-out:
		if !ok {
			t.Fatal("来源关闭了调用者通道")
		}
	default:
	}
}

func TestQueueOverflowFailsInsteadOfBlockingOrDroppingSilently(t *testing.T) {
	f := newFakeSubscription()
	s := fakeSource(f)
	_, result := startRun(t, s, make(chan model.Event))
	getSnapshot(t, s)
	batch := make([]notification, deliveryCapacity+2)
	for i := range batch {
		batch[i] = change(model.EventUSBAdded, usbDevice(uint64(i+1), ""))
	}
	f.changes <- batch
	if err := runResult(t, result); model.CodeOf(err) != model.CodeTransport || f.closeCount.Load() != 1 {
		t.Fatalf("队列溢出没有终止并释放来源: %v", err)
	}
}

func TestRestartReplacesBaselineAndUnsupportedSessionStaysUnknown(t *testing.T) {
	first, second := newFakeSubscription(), newFakeSubscription()
	first.devices = []nativeDevice{usbDevice(1, "old")}
	second.usb = false
	s := New()
	var opens atomic.Int32
	s.open = func(context.Context) (subscription, error) {
		if opens.Add(1) == 1 {
			return first, nil
		}
		return second, nil
	}
	cancel, result := startRun(t, s, make(chan model.Event))
	getSnapshot(t, s)
	cancel()
	runResult(t, result)
	cancel, result = startRun(t, s, make(chan model.Event))
	// 第二轮已进入原生轮询后再读取；不能误把前一轮结束状态当作新基线。
	awaitSignal(t, second.pollStarted)
	baseline := getSnapshot(t, s)
	if baseline.USBKnown || len(baseline.USBDevices) != 0 || baseline.SessionPresent != nil {
		t.Fatalf("不可用来源使用了旧轮缓存或把未知当不存在: %+v", baseline)
	}
	cancel()
	runResult(t, result)
}

func TestCapabilitiesExplainUnavailableKindsAndReleaseProbe(t *testing.T) {
	f := newFakeSubscription()
	f.usb = false
	s := fakeSource(f)
	caps, err := s.Capabilities(context.Background())
	if err != nil || len(caps) != 6 || f.closeCount.Load() != 1 {
		t.Fatalf("能力探测或资源释放错误: %+v %v", caps, err)
	}
	for _, capability := range caps {
		if err := capability.Validate(); err != nil {
			t.Fatal(err)
		}
		if capability.Kind == model.EventSessionStarted && (capability.Available || capability.Reason == "") {
			t.Fatal("不能把控制台切入或解锁当作新登录")
		}
		if capability.Kind == model.EventUSBAdded && (capability.Available || capability.Reason == "") {
			t.Fatal("USB不可用没有保留原因")
		}
	}
}

func TestSnapshotOwnDeadlineDoesNotCancelRun(t *testing.T) {
	f := newFakeSubscription()
	gate := make(chan struct{})
	f.scanGate = gate
	s := fakeSource(f)
	cancel, result := startRun(t, s, make(chan model.Event))
	awaitSignal(t, f.scanStarted)
	ctx, stopWaiting := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stopWaiting()
	if _, err := s.Snapshot(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("快照等待没有响应独立截止时间: %v", err)
	}
	close(gate)
	// 编译时同时检查匿名结构体别名，供三个平台的调用方直接使用同形返回值。
	var baseline struct {
		ObservedAt     time.Time
		USBDevices     []model.USBDevice
		USBKnown       bool
		SessionPresent *bool
	} = getSnapshot(t, s)
	if !baseline.USBKnown {
		t.Fatal("快照等待超时错误地结束了Run")
	}
	cancel()
	runResult(t, result)
}

func TestInitializationCancellationAndPermissionFailureWakeSnapshot(t *testing.T) {
	f := newFakeSubscription()
	f.scanGate = make(chan struct{})
	s := fakeSource(f)
	cancel, result := startRun(t, s, make(chan model.Event))
	awaitSignal(t, f.scanStarted)
	cancel()
	if err := runResult(t, result); !errors.Is(err, context.Canceled) || f.closeCount.Load() != 1 {
		t.Fatalf("初始化取消没有清理: %v", err)
	}
	s = New()
	denied := model.NewError(model.CodePermissionDenied, "模拟注册权限不足", nil)
	s.open = func(context.Context) (subscription, error) { return nil, denied }
	_, result = startRun(t, s, make(chan model.Event))
	if err := runResult(t, result); !errors.Is(err, denied) {
		t.Fatalf("原生注册错误被吞掉: %v", err)
	}
	if _, err := s.Snapshot(context.Background()); !errors.Is(err, denied) {
		t.Fatalf("快照没有保留本轮初始化错误: %v", err)
	}
}

func TestStartupResumeRemainsRealEventAndConcurrentRunIsRejected(t *testing.T) {
	f := newFakeSubscription()
	resumed := change(model.EventResume, nativeDevice{})
	f.initial = []notification{resumed}
	s := fakeSource(f)
	out := make(chan model.Event, 1)
	cancel, result := startRun(t, s, out)
	getSnapshot(t, s)
	event := getEvent(t, out)
	if event.Kind != model.EventResume || !event.ObservedAt.Equal(resumed.ObservedAt) {
		t.Fatalf("启动对账丢失或伪造了实际唤醒事实: %+v", event)
	}
	if err := s.Run(context.Background(), out); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("并发Run没有被拒绝: %v", err)
	}
	cancel()
	runResult(t, result)
}

func TestUnavailableSourcesFailAndWakeSnapshotWithoutBaseline(t *testing.T) {
	f := newFakeSubscription()
	f.usb, f.resume = false, false
	s := fakeSource(f)
	_, result := startRun(t, s, make(chan model.Event))
	if err := runResult(t, result); model.CodeOf(err) != model.CodeBackendUnavailable || f.closeCount.Load() != 1 {
		t.Fatalf("完全不可用时没有明确失败清理: %v", err)
	}
	if snapshot, err := s.Snapshot(context.Background()); err == nil || snapshot.USBKnown {
		t.Fatalf("没有可用来源却生成了已知基线: %+v %v", snapshot, err)
	}
}

func TestNativePollFailureInvalidatesCurrentSnapshot(t *testing.T) {
	f := newFakeSubscription()
	s := fakeSource(f)
	_, result := startRun(t, s, make(chan model.Event))
	getSnapshot(t, s)
	failure := model.NewError(model.CodeTransport, "模拟原生队列溢出", nil)
	f.failures <- failure
	if err := runResult(t, result); !errors.Is(err, failure) || f.closeCount.Load() != 1 {
		t.Fatalf("原生故障未保留或释放: %v", err)
	}
	if _, err := s.Snapshot(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("原生故障后仍泄漏旧基线: %v", err)
	}
}

func withProcessClock(t *testing.T, wallFn, monoFn func() time.Time) {
	t.Helper()
	processClock.mu.Lock()
	savedInit := processClock.init
	savedWall := processClock.lastWall
	savedMono := processClock.lastMono
	savedWallFn := processClock.wallNow
	savedMonoFn := processClock.monoNow
	processClock.init = false
	processClock.lastWall = time.Time{}
	processClock.lastMono = time.Time{}
	processClock.wallNow = wallFn
	processClock.monoNow = monoFn
	processClock.mu.Unlock()
	t.Cleanup(func() {
		processClock.mu.Lock()
		processClock.init = savedInit
		processClock.lastWall = savedWall
		processClock.lastMono = savedMono
		processClock.wallNow = savedWallFn
		processClock.monoNow = savedMonoFn
		processClock.mu.Unlock()
	})
}

func TestMonotonicClampingOnWallClockRollback(t *testing.T) {
	baseWall := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	withProcessClock(t, func() time.Time { return baseWall }, nil)

	f := newFakeSubscription()
	initialResumeAt := baseWall.Add(-5 * time.Second)
	f.initial = []notification{{Kind: model.EventResume, ObservedAt: initialResumeAt}}
	s := fakeSource(f)
	out := make(chan model.Event, 8)
	cancel, result := startRun(t, s, out)
	baseline := getSnapshot(t, s)

	// 初扫首条唤醒保留原观测时间。
	firstResume := getEvent(t, out)
	if firstResume.Kind != model.EventResume || !firstResume.ObservedAt.Equal(initialResumeAt) {
		t.Fatalf("初扫首条唤醒未保留原观测时间: got=%v want=%v", firstResume.ObservedAt, initialResumeAt)
	}

	// 同路径回拨与连续回拨：USB事件严格>baseline.ObservedAt且递增；后续EventResume严格递增。
	dev := usbDevice(42, "rollback-sn")
	f.changes <- []notification{
		{Kind: model.EventResume, ObservedAt: initialResumeAt.Add(-time.Second)},
		{Kind: model.EventResume, ObservedAt: initialResumeAt},
		{Kind: model.EventUSBAdded, Device: dev, ObservedAt: baseline.ObservedAt.Add(-2 * time.Second)},
		{Kind: model.EventUSBRemoved, Device: nativeDevice{ID: 42}, ObservedAt: baseline.ObservedAt},
		{Kind: model.EventUSBAdded, Device: dev, ObservedAt: baseline.ObservedAt.Add(-time.Millisecond)},
	}
	r2, r3 := getEvent(t, out), getEvent(t, out)
	if !r2.ObservedAt.After(firstResume.ObservedAt) || !r3.ObservedAt.After(r2.ObservedAt) {
		t.Fatalf("连续回拨EventResume未严格递增: r1=%v r2=%v r3=%v", firstResume.ObservedAt, r2.ObservedAt, r3.ObservedAt)
	}
	u1, u2, u3 := getEvent(t, out), getEvent(t, out), getEvent(t, out)
	if !u1.ObservedAt.After(baseline.ObservedAt) || !u2.ObservedAt.After(u1.ObservedAt) || !u3.ObservedAt.After(u2.ObservedAt) {
		t.Fatalf("连续回拨USB事件未严格大于基线且递增: baseline=%v u1=%v u2=%v u3=%v",
			baseline.ObservedAt, u1.ObservedAt, u2.ObservedAt, u3.ObservedAt)
	}
	cancel()
	runResult(t, result)
}

func TestWallClockRollbackAcrossSourcesAndForwardJump(t *testing.T) {
	baseWall := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	baseMono := time.Now()
	var currentWall atomic.Int64
	var currentMono atomic.Int64
	currentWall.Store(baseWall.UnixNano())
	currentMono.Store(0)
	withProcessClock(t,
		func() time.Time { return time.Unix(0, currentWall.Load()).UTC() },
		func() time.Time { return baseMono.Add(time.Duration(currentMono.Load())) },
	)

	s1 := fakeSource(newFakeSubscription())
	c1, r1 := startRun(t, s1, make(chan model.Event, 4))
	prevBaseline := getSnapshot(t, s1)
	c1()
	runResult(t, r1)

	// 模拟NTP回拨10秒后重建第二个Source（模拟Rescan）。
	currentWall.Store(baseWall.Add(-10 * time.Second).UnixNano())
	currentMono.Store(int64(5 * time.Millisecond))
	s2 := fakeSource(newFakeSubscription())
	c2, r2 := startRun(t, s2, make(chan model.Event, 4))
	nextBaseline := getSnapshot(t, s2)
	if !nextBaseline.ObservedAt.After(prevBaseline.ObservedAt) {
		t.Fatalf("墙钟回拨后新Source基线倒退: prev=%v next=%v", prevBaseline.ObservedAt, nextBaseline.ObservedAt)
	}
	c2()
	runResult(t, r2)

	// 正向校时1小时应当跟进。
	forwardWall := baseWall.Add(time.Hour)
	currentWall.Store(forwardWall.UnixNano())
	currentMono.Store(int64(10 * time.Millisecond))
	s3 := fakeSource(newFakeSubscription())
	c3, r3 := startRun(t, s3, make(chan model.Event, 4))
	forwardBaseline := getSnapshot(t, s3)
	if !forwardBaseline.ObservedAt.Equal(forwardWall) {
		t.Fatalf("正向校时未跟进: got=%v want=%v", forwardBaseline.ObservedAt, forwardWall)
	}
	c3()
	runResult(t, r3)
}

func TestMonotonicClockObservePreservesBatchIntervalsAndLiftsRollback(t *testing.T) {
	var c monotonicClock
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	monoBase := time.Now()
	offset := int64(0)
	c.monoNow = func() time.Time { return monoBase.Add(time.Duration(offset)) }

	// 零值原样返回，保留缺时间戳校验。
	if !c.observe(time.Time{}).IsZero() {
		t.Fatal("零时间戳不应被伪造")
	}

	// 50ms批内递增事件必须原样保留时间间隔，不得压缩至poll返回时刻。
	t1 := base
	t2 := base.Add(20 * time.Millisecond)
	t3 := base.Add(45 * time.Millisecond)
	offset = int64(50 * time.Millisecond)
	if got := c.observe(t1); !got.Equal(t1) {
		t.Fatalf("批内首条被偏移: got=%v want=%v", got, t1)
	}
	if got := c.observe(t2); !got.Equal(t2) {
		t.Fatalf("批内第二条被压缩: got=%v want=%v", got, t2)
	}
	if got := c.observe(t3); !got.Equal(t3) {
		t.Fatalf("批内第三条被压缩: got=%v want=%v", got, t3)
	}

	// 跨源回拨（tc < lastWall）应当抬升并严格递增。
	offset = int64(60 * time.Millisecond)
	lifted1 := c.observe(base.Add(-time.Second))
	if !lifted1.After(t3) {
		t.Fatalf("跨源回拨未抬升: got=%v last=%v", lifted1, t3)
	}
	offset = int64(60 * time.Millisecond) // 相同mono时刻仍须至少+1ns
	lifted2 := c.observe(base.Add(-2 * time.Second))
	if !lifted2.After(lifted1) {
		t.Fatalf("连续跨源回拨未严格递增: lifted1=%v lifted2=%v", lifted1, lifted2)
	}
}

func TestMonotonicClockStripsMonotonicReadingOnRollbackAndForwardJump(t *testing.T) {
	// 生产默认路径返回与内部lastWall均必须剥离Go单调读数，防止NTP回拨时Before比较单调读数。
	var prod monotonicClock
	p1 := prod.now()
	if strings.Contains(p1.String(), " m=") || strings.Contains(prod.lastWall.String(), " m=") {
		t.Fatalf("生产now()未剥离单调读数: got=%q lastWall=%q", p1.String(), prod.lastWall.String())
	}

	// 注入携带真实单调读数的时间，验证回拨抬升、同mono正向跳变与observe均剥离单调读数。
	base := time.Now()
	if !strings.Contains(base.String(), " m=") {
		t.Fatal("前置条件失败：time.Now()未携带单调读数")
	}
	wall := base
	mono := base
	c := monotonicClock{
		wallNow: func() time.Time { return wall },
		monoNow: func() time.Time { return mono },
	}
	t1 := c.now()
	if strings.Contains(t1.String(), " m=") || strings.Contains(c.lastWall.String(), " m=") {
		t.Fatalf("注入now()未剥离单调读数: got=%q lastWall=%q", t1.String(), c.lastWall.String())
	}

	// 回拨10s且mono前进5ms：即使wall携带单调读数，仍必须抬升至t1+5ms。
	wall = base.Add(-10 * time.Second)
	mono = base.Add(5 * time.Millisecond)
	t2 := c.now()
	wantT2 := t1.Add(5 * time.Millisecond)
	if !t2.Equal(wantT2) || strings.Contains(t2.String(), " m=") {
		t.Fatalf("带单调读数回拨未正确抬升或未剥离: got=%q want=%v", t2.String(), wantT2)
	}
	// 与无单调读数的time.Unix(...).UTC()比较（模拟automation/state.go跨源比较）不应倒退。
	if t2.Before(time.Unix(0, t1.UnixNano()).UTC()) {
		t.Fatalf("回拨结果早于剥离后的前值: t1=%v t2=%v", t1, t2)
	}

	// 同mono正向跳变1小时：应当跟进正向墙钟并剥离单调读数。
	wall = base.Add(time.Hour)
	mono = base.Add(5 * time.Millisecond)
	t3 := c.now()
	wantT3 := base.UTC().Round(0).Add(time.Hour)
	if !t3.Equal(wantT3) || strings.Contains(t3.String(), " m=") {
		t.Fatalf("同mono正向跳变未跟进或未剥离: got=%q want=%v", t3.String(), wantT3)
	}

	// observe收到携带单调读数的回拨时间也必须抬升并剥离。
	obs := c.observe(base.Add(-time.Second))
	if !obs.After(t3) || strings.Contains(obs.String(), " m=") {
		t.Fatalf("带单调读数observe回拨未抬升或未剥离: got=%q last=%v", obs.String(), t3)
	}
}

func TestCapabilitiesFilterFieldsAlignWithRuleValidation(t *testing.T) {
	caps := eventCapabilities(true, true, "", "")
	byKind := make(map[model.EventKind]model.EventCapability, len(caps))
	for _, c := range caps {
		if err := c.Validate(); err != nil {
			t.Fatalf("能力声明违反公共契约: %+v %v", c, err)
		}
		byKind[c.Kind] = c
	}
	wantFields := map[model.EventKind][]string{
		model.EventUSBAdded:   {"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"},
		model.EventUSBRemoved: {"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"},
		model.EventResume:     {"source"},
	}
	for kind, want := range wantFields {
		got, ok := byKind[kind]
		if !ok || !got.Available || !reflect.DeepEqual(got.FilterFields, want) {
			t.Fatalf("事件 %s 筛选字段与跨包契约不一致: got=%+v want=%v", kind, got, want)
		}
	}
	if session := byKind[model.EventSessionStarted]; session.Available || session.Reason == "" {
		t.Fatalf("SessionStarted能力声明异常: %+v", session)
	}
	// 确认返回的FilterFields为独立拷贝（使用单独调用，不污染byKind）。
	mutated := eventCapabilities(true, true, "", "")
	mutated[0].FilterFields[0] = "mutated"
	again := eventCapabilities(true, true, "", "")
	if again[0].FilterFields[0] != "source" {
		t.Fatalf("FilterFields切片被共享修改: %v", again[0].FilterFields)
	}

	cfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "main", Name: "主屏"}},
		InputSchemes: []model.InputScheme{{ID: "dp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}},
		Targets:      []model.Target{{ID: "pc", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "dp"}}}},
	}
	vid, pid := uint16(0x1234), uint16(0x5678)
	rules := []automation.Rule{
		{
			ID: "usb-add", Enabled: true,
			When: automation.Condition{
				Kind:   model.EventUSBAdded,
				Source: "darwin",
				USB:    &automation.USBMatch{VendorID: &vid, ProductID: &pid, Serial: "SN1", Path: "IOService:/AppleUSB"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
		{
			ID: "usb-rm", Enabled: true,
			When: automation.Condition{
				Kind:   model.EventUSBRemoved,
				Source: "darwin",
				USB:    &automation.USBMatch{VendorID: &vid, ProductID: &pid, Serial: "SN1", Path: "IOService:/AppleUSB"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
		{
			ID: "resume", Enabled: true,
			When: automation.Condition{
				Kind:   model.EventResume,
				Source: "darwin",
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
	}
	if err := automation.ValidateRules(cfg, rules); err != nil {
		t.Fatalf("按Darwin FilterFields构造的规则未通过automation.ValidateRules: %v", err)
	}
	for _, rule := range rules {
		cap := byKind[rule.When.Kind]
		allowed := make(map[string]bool, len(cap.FilterFields))
		for _, field := range cap.FilterFields {
			allowed[field] = true
		}
		used := make([]string, 0, len(cap.FilterFields))
		if rule.When.Source != "" {
			used = append(used, "source")
		}
		if rule.When.Name != "" {
			used = append(used, "name")
		}
		if usb := rule.When.USB; usb != nil {
			if usb.VendorID != nil {
				used = append(used, "usb.vendor_id")
			}
			if usb.ProductID != nil {
				used = append(used, "usb.product_id")
			}
			if usb.Serial != "" {
				used = append(used, "usb.serial")
			}
			if usb.Path != "" {
				used = append(used, "usb.path")
			}
		}
		for _, field := range used {
			if !allowed[field] {
				t.Fatalf("规则 %s 使用字段 %s 未包含在能力 FilterFields=%v 中", rule.ID, field, cap.FilterFields)
			}
		}
		if len(used) != len(cap.FilterFields) {
			t.Fatalf("规则 %s 未覆盖全部 FilterFields: used=%v cap=%v", rule.ID, used, cap.FilterFields)
		}
	}
}
