package linux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
)

type fakeSubscription struct {
	lines chan string
	ready chan error
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	err   error
}

func newFakeSubscription() *fakeSubscription {
	f := &fakeSubscription{lines: make(chan string, 32), ready: make(chan error, 1), done: make(chan struct{})}
	f.ready <- nil
	return f
}
func (f *fakeSubscription) Lines() <-chan string  { return f.lines }
func (f *fakeSubscription) Ready() <-chan error   { return f.ready }
func (f *fakeSubscription) Done() <-chan struct{} { return f.done }
func (f *fakeSubscription) Err() error            { f.mu.Lock(); defer f.mu.Unlock(); return f.err }
func (f *fakeSubscription) Close() error          { f.once.Do(func() { close(f.done) }); return nil }

type fakeRunner struct {
	runFn       func(context.Context, string, ...string) ([]byte, error)
	runStreamFn func(context.Context, string, []string, func(io.Reader) error) error
	startFn     func(context.Context, string, []string, readyMode) (subscription, error)
}

func (f fakeRunner) run(c context.Context, p string, a ...string) ([]byte, error) {
	return f.runFn(c, p, a...)
}
func (f fakeRunner) runStream(c context.Context, p string, a []string, consume func(io.Reader) error) error {
	if f.runStreamFn != nil {
		return f.runStreamFn(c, p, a, consume)
	}
	data, err := f.runFn(c, p, a...)
	if err != nil {
		return err
	}
	return consume(bytes.NewReader(data))
}
func (f fakeRunner) start(c context.Context, p string, a []string, m readyMode) (subscription, error) {
	return f.startFn(c, p, a, m)
}

func testSource(t *testing.T, r commandRunner) *Source {
	t.Helper()
	// 模拟Linux不改变宿主路径规则，合法工具夹具须通过真实绝对路径校验才能进入替身回调。
	s := NewSource(Config{UdevadmPath: filepath.Join(t.TempDir(), "udevadm")})
	s.runner, s.platform = r, "linux"
	s.infrastructure = func() error { return nil }
	s.pause = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
}

func usbRunner(f *fakeSubscription, scan func(context.Context) ([]byte, error)) fakeRunner {
	return fakeRunner{
		runFn: func(ctx context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("258\n"), nil
			}
			return scan(ctx)
		},
		startFn: func(context.Context, string, []string, readyMode) (subscription, error) { return f, nil },
	}
}

const usbDatabase = "P: /devices/usb1/1-2\nE: DEVPATH=/devices/usb1/1-2\nE: SUBSYSTEM=usb\nE: DEVTYPE=usb_device\nE: PRODUCT=1234/5678/100\nE: ID_SERIAL_SHORT=original\n\n"

func awaitSnapshot(t *testing.T, s *Source) Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var snap Snapshot
	for {
		var err error
		snap, err = s.Snapshot(ctx)
		if err == nil {
			return snap
		}
		if model.CodeOf(err) != model.CodeBackendUnavailable {
			t.Fatalf("快照失败: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("等待启动超时")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestCapabilitiesMissingPermissionAndUnsupported(t *testing.T) {
	denied := model.NewError(model.CodePermissionDenied, "监控权限不足", nil)
	f := newFakeSubscription()
	r := usbRunner(f, func(context.Context) ([]byte, error) { return nil, nil })
	r.startFn = func(context.Context, string, []string, readyMode) (subscription, error) { return nil, denied }
	s := testSource(t, r)
	caps, err := s.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range caps {
		if c.Available || c.Reason == "" {
			t.Fatalf("不可用能力没有明确原因: %+v", c)
		}
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		if c.Kind == model.EventUSBAdded && !strings.Contains(c.Reason, "permission_denied") {
			t.Fatal(c.Reason)
		}
	}
	s.infrastructure = func() error { return model.NewError(model.CodeDaemonUnavailable, "udev服务缺席", nil) }
	caps, _ = s.Capabilities(context.Background())
	if caps[0].Available || !strings.Contains(caps[0].Reason, "udev服务缺席") {
		t.Fatal(caps)
	}
}

func TestCapabilitiesFilterFieldsAlignWithRuleValidation(t *testing.T) {
	caps := capabilitySet(nil, nil)
	byKind := make(map[model.EventKind]model.EventCapability, len(caps))
	for _, c := range caps {
		if err := c.Validate(); err != nil {
			t.Fatalf("能力声明违反公共契约: %+v %v", c, err)
		}
		byKind[c.Kind] = c
	}
	wantFields := map[model.EventKind][]string{
		model.EventUSBAdded:       {"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"},
		model.EventUSBRemoved:     {"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"},
		model.EventSessionStarted: {"source", "attributes.session_id"},
		model.EventResume:         {"source"},
	}
	for kind, want := range wantFields {
		got, ok := byKind[kind]
		if !ok || !got.Available || !reflect.DeepEqual(got.FilterFields, want) {
			t.Fatalf("事件 %s 筛选字段与跨包契约不一致: got=%+v want=%v", kind, got, want)
		}
	}

	// 跨包校验：把每个声明的 FilterFields 构造成真实 automation.Rule，
	// 确保既能通过 automation.ValidateRules，也完全落在能力声明的字段集合内。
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
				Source: "linux",
				USB:    &automation.USBMatch{VendorID: &vid, ProductID: &pid, Serial: "SN1", Path: "/devices/usb1/1-2"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
		{
			ID: "usb-rm", Enabled: true,
			When: automation.Condition{
				Kind:   model.EventUSBRemoved,
				Source: "linux",
				USB:    &automation.USBMatch{VendorID: &vid, ProductID: &pid, Serial: "SN1", Path: "/devices/usb1/1-2"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
		{
			ID: "session-start", Enabled: true,
			When: automation.Condition{
				Kind:       model.EventSessionStarted,
				Source:     "linux",
				Attributes: map[string]string{"session_id": "c1"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
		{
			ID: "resume", Enabled: true,
			When: automation.Condition{
				Kind:   model.EventResume,
				Source: "linux",
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
	}
	if err := automation.ValidateRules(cfg, rules); err != nil {
		t.Fatalf("按 Linux FilterFields 构造的规则未通过校验: %v", err)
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
		for key := range rule.When.Attributes {
			used = append(used, "attributes."+key)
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

func TestSnapshotFixedBaselineAndCancellation(t *testing.T) {
	f := newFakeSubscription()
	s := testSource(t, usbRunner(f, func(context.Context) ([]byte, error) { return []byte(usbDatabase), nil }))
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan model.Event, 2)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	snap := awaitSnapshot(t, s)
	if !snap.USBKnown || len(snap.USBDevices) != 1 || snap.SessionPresent != nil {
		t.Fatalf("初始状态错误: %+v", snap)
	}
	select {
	case e := <-out:
		t.Fatalf("伪造初始事件: %+v", e)
	default:
	}
	snap.USBDevices[0].Serial = "changed"
	f.lines <- "UDEV  [12.3] remove /devices/usb1/1-2 (usb)"
	f.lines <- "ACTION=remove"
	f.lines <- "DEVPATH=/devices/usb1/1-2"
	f.lines <- "SUBSYSTEM=usb"
	f.lines <- "DEVTYPE=usb_device"
	f.lines <- ""
	select {
	case e := <-out:
		if e.Kind != model.EventUSBRemoved || e.USB.Serial != "original" {
			t.Fatalf("USB移除未复用已知身份: %+v", e)
		}
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到真实增量")
	}
	again, err := s.Snapshot(context.Background())
	if err != nil || len(again.USBDevices) != 1 || again.USBDevices[0].Serial != "original" || !again.ObservedAt.Equal(snap.ObservedAt) {
		t.Fatalf("快照不是固定深副本: %+v %v", again, err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("取消原因丢失: %v", err)
	}
	select {
	case <-f.done:
	default:
		t.Fatal("订阅未关闭")
	}
	if _, err := s.Snapshot(context.Background()); err == nil {
		t.Fatal("退出后仍暴露旧轮就绪")
	}
}

func TestSnapshotWaitScanFailureAndContext(t *testing.T) {
	f := newFakeSubscription()
	entered, release := make(chan struct{}), make(chan struct{})
	scanErr := model.NewError(model.CodeIO, "数据库读取失败", nil)
	s := testSource(t, usbRunner(f, func(ctx context.Context) ([]byte, error) {
		close(entered)
		select {
		case <-release:
			return nil, scanErr
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}))
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background(), make(chan model.Event)) }()
	<-entered
	waitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.Snapshot(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("快照等待不响应ctx: %v", err)
	}
	waiting := make(chan error, 1)
	go func() { _, err := s.Snapshot(context.Background()); waiting <- err }()
	close(release)
	if err := <-done; model.CodeOf(err) != model.CodeIO {
		t.Fatalf("初扫错误丢失: %v", err)
	}
	if err := <-waiting; err == nil {
		t.Fatal("初扫失败仍给快照")
	}
	select {
	case <-f.done:
	default:
		t.Fatal("初扫失败未清理")
	}
}

func TestSnapshotReconcilesBufferedUSBAndNoSyntheticEvent(t *testing.T) {
	f := newFakeSubscription()
	s := testSource(t, usbRunner(f, func(context.Context) ([]byte, error) {
		for _, line := range []string{"UDEV [1] add /devices/usb1/1-3 (usb)", "ACTION=add", "DEVPATH=/devices/usb1/1-3", "SUBSYSTEM=usb", "DEVTYPE=usb_device", "PRODUCT=abcd/ef01/1", ""} {
			f.lines <- line
		}
		return []byte(usbDatabase), nil
	}))
	ctx, cancel := context.WithCancel(context.Background())
	out, done := make(chan model.Event, 4), make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	snap := awaitSnapshot(t, s)
	// 扫描结束的读取屏障必须消化已经排队的完整记录，纳入基线而非补造新增。
	if !snap.USBKnown || len(snap.USBDevices) != 2 {
		t.Fatal(snap)
	}
	select {
	case event := <-out:
		t.Fatalf("扫描期间记录伪造成新增: %+v", event)
	default:
	}
	cancel()
	<-done
}

func TestScanWaitsForRealSubscriptionReadyAndPermissionFailure(t *testing.T) {
	f := newFakeSubscription()
	f.ready = make(chan error, 1)
	started := make(chan struct{})
	var scans atomic.Int32
	r := usbRunner(f, func(context.Context) ([]byte, error) { scans.Add(1); return nil, nil })
	r.startFn = func(context.Context, string, []string, readyMode) (subscription, error) {
		close(started)
		return f, nil
	}
	s := testSource(t, r)
	done := make(chan error, 1)
	go func() { done <- s.Run(context.Background(), make(chan model.Event)) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.Snapshot(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("未确认就绪便交付快照: %v", err)
	}
	if scans.Load() != 0 {
		t.Fatal("真实订阅就绪前执行了初扫")
	}
	f.ready <- model.NewError(model.CodePermissionDenied, "BecomeMonitor拒绝", nil)
	if err := <-done; model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("握手权限错误丢失: %v", err)
	}
	select {
	case <-f.done:
	default:
		t.Fatal("握手失败未清理")
	}
}

func TestConfirmedEmptySnapshot(t *testing.T) {
	f := newFakeSubscription()
	s := testSource(t, usbRunner(f, func(context.Context) ([]byte, error) { return nil, nil }))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, make(chan model.Event)) }()
	snapshot := awaitSnapshot(t, s)
	if !snapshot.USBKnown || len(snapshot.USBDevices) != 0 || snapshot.SessionPresent != nil {
		t.Fatalf("空与未知语义混淆: %+v", snapshot)
	}
	cancel()
	<-done
}

func TestLogindUsesOnlySystemBusAndVerifiesTargetSession(t *testing.T) {
	f := newFakeSubscription()
	r := fakeRunner{
		runFn: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("systemd 258 (258.1)\n"), nil
			}
			if !strings.Contains(strings.Join(args, " "), "--system") {
				t.Error("logind查询未限定系统总线")
			}
			switch args[len(args)-1] {
			case loginService:
				return []byte(`{"type":"s","data":[":1.9"]}`), nil
			case "ListSessions":
				return []byte(`{"type":"a(susso)","data":[[["c1",1000,"alice","seat0","/org/freedesktop/login1/session/c1"]]]}`), nil
			case "User":
				return []byte(`{"type":"(uo)","data":[[1000,"/org/freedesktop/login1/user/_1000"]]}`), nil
			case "Id":
				return []byte(`{"type":"s","data":["c1"]}`), nil
			default:
				return nil, errors.New("未预期的查询")
			}
		},
		startFn: func(_ context.Context, _ string, args []string, mode readyMode) (subscription, error) {
			if mode != readyNotify || !strings.Contains(strings.Join(args, " "), "--system") {
				t.Error("订阅未使用系统总线与通知握手")
			}
			return f, nil
		},
	}
	s := NewSource(Config{BusctlPath: filepath.Join(t.TempDir(), "busctl"), SessionID: "c1"})
	s.runner, s.platform, s.uid = r, "linux", 1000
	ctx, cancel := context.WithCancel(context.Background())
	out, done := make(chan model.Event, 4), make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	snapshot := awaitSnapshot(t, s)
	if snapshot.USBKnown || snapshot.SessionPresent == nil || !*snapshot.SessionPresent {
		t.Fatal(snapshot)
	}
	*snapshot.SessionPresent = false
	f.lines <- `{"type":"signal","sender":":1.9","path":"/org/freedesktop/login1","interface":"org.freedesktop.login1.Manager","member":"SessionNew","payload":{"type":"so","data":["other","/org/freedesktop/login1/session/other"]}}`
	f.lines <- `{"type":"signal","sender":":1.9","path":"/org/freedesktop/login1","interface":"org.freedesktop.login1.Manager","member":"SessionNew","payload":{"type":"so","data":["c1","/org/freedesktop/login1/session/c1"]}}`
	f.lines <- `{"type":"signal","sender":":1.9","path":"/org/freedesktop/login1","interface":"org.freedesktop.login1.Manager","member":"PrepareForSleep","payload":{"type":"b","data":[true]}}`
	f.lines <- `{"type":"signal","sender":":1.9","path":"/org/freedesktop/login1","interface":"org.freedesktop.login1.Manager","member":"PrepareForSleep","payload":{"type":"b","data":[false]}}`
	for _, kind := range []model.EventKind{model.EventSessionStarted, model.EventResume} {
		select {
		case event := <-out:
			if event.Kind != kind || event.USB != nil {
				t.Fatal(event)
			}
			if err := event.Validate(); err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("未收到核验后的会话/恢复事件")
		}
	}
	again, err := s.Snapshot(context.Background())
	if err != nil || !*again.SessionPresent {
		t.Fatalf("会话快照未深拷贝: %+v %v", again, err)
	}
	cancel()
	<-done
}

func (f *fakeSubscription) terminate(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
	_ = f.Close()
}

func TestReconnectCleansOldRoundAndWaitsNewReady(t *testing.T) {
	first, second := newFakeSubscription(), newFakeSubscription()
	second.ready = make(chan error, 1)
	var starts, scans atomic.Int32
	paused, continueReconnect, secondStarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	r := usbRunner(first, func(context.Context) ([]byte, error) {
		n := scans.Add(1)
		if n == 1 {
			return []byte(usbDatabase), nil
		}
		return []byte(strings.ReplaceAll(usbDatabase, "original", "new-round")), nil
	})
	r.startFn = func(context.Context, string, []string, readyMode) (subscription, error) {
		if starts.Add(1) == 1 {
			return first, nil
		}
		close(secondStarted)
		return second, nil
	}
	s := testSource(t, r)
	s.pause = func(ctx context.Context, _ time.Duration) error {
		close(paused)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-continueReconnect:
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan model.Event)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	original := awaitSnapshot(t, s)
	first.terminate(model.NewError(model.CodeTransport, "连接断开", nil))
	<-paused
	select {
	case <-first.done:
	default:
		t.Fatal("重连前未清理旧订阅")
	}
	close(continueReconnect)
	<-secondStarted
	waitCtx, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	if _, err := s.Snapshot(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("重连误用旧轮就绪: %v", err)
	}
	if scans.Load() != 1 {
		t.Fatal("新轮就绪前已扫描")
	}
	second.ready <- nil
	// 先断言无缓冲消费者尚未读取时 Snapshot 已返回，证明 s.publish 先于 out 补发。
	again := awaitSnapshot(t, s)
	if !again.ObservedAt.Equal(original.ObservedAt) || again.USBDevices[0].Serial != "original" {
		t.Fatal("重连改写本Run固定启动快照")
	}
	var removed, added model.Event
	select {
	case removed = <-out:
	case <-time.After(time.Second):
		t.Fatal("未补发重连窗口期的 usb_removed")
	}
	select {
	case added = <-out:
	case <-time.After(time.Second):
		t.Fatal("未补发重连窗口期的 usb_added")
	}
	if removed.Kind != model.EventUSBRemoved || removed.USB == nil || removed.USB.Serial != "original" {
		t.Fatalf("重连移除差分不符: %+v", removed)
	}
	if added.Kind != model.EventUSBAdded || added.USB == nil || added.USB.Serial != "new-round" {
		t.Fatalf("重连新增差分不符: %+v", added)
	}
	if !added.ObservedAt.After(removed.ObservedAt) {
		t.Fatalf("同路径换设备补发时间戳必须严格递增: removed=%v added=%v", removed.ObservedAt, added.ObservedAt)
	}
	if err := removed.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := added.Validate(); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-done
	select {
	case <-second.done:
	default:
		t.Fatal("重连后取消未清理")
	}
}

func TestReconnectBudgetIsFinite(t *testing.T) {
	started := make(chan *fakeSubscription, 4)
	var count atomic.Int32
	r := fakeRunner{
		runFn: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "--version" {
				return []byte("258\n"), nil
			}
			return nil, nil
		},
		startFn: func(context.Context, string, []string, readyMode) (subscription, error) {
			f := newFakeSubscription()
			count.Add(1)
			started <- f
			return f, nil
		},
	}
	s := testSource(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, make(chan model.Event)) }()
	for i := 0; i < 3; i++ {
		var f *fakeSubscription
		select {
		case f = <-started:
		case <-time.After(time.Second):
			t.Fatal("没有建立预期重连")
		}
		awaitSnapshot(t, s)
		f.terminate(model.NewError(model.CodeTransport, "连接断开", nil))
	}
	select {
	case err := <-done:
		if model.CodeOf(err) != model.CodeTransport || count.Load() != 3 {
			t.Fatalf("重连预算或错误分类不符: %d %v", count.Load(), err)
		}
	case <-time.After(time.Second):
		t.Fatal("重连没有按预算停止")
	}
}

func TestExplicitMissingSessionSnapshotIsFalseRatherThanUnknown(t *testing.T) {
	f := newFakeSubscription()
	r := fakeRunner{
		runFn: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[len(args)-1] {
			case "--version":
				return []byte("systemd 258\n"), nil
			case loginService:
				return []byte(`{"type":"s","data":[":1.9"]}`), nil
			case "ListSessions":
				return []byte(`{"type":"a(susso)","data":[[]]}`), nil
			default:
				return nil, errors.New("未预期查询")
			}
		},
		startFn: func(context.Context, string, []string, readyMode) (subscription, error) { return f, nil },
	}
	s := NewSource(Config{BusctlPath: filepath.Join(t.TempDir(), "busctl"), SessionID: "not-present"})
	s.runner, s.platform, s.uid = r, "linux", 1000
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, make(chan model.Event)) }()
	snapshot := awaitSnapshot(t, s)
	if snapshot.SessionPresent == nil || *snapshot.SessionPresent || snapshot.USBKnown {
		t.Fatalf("明确缺席被改成未知或USB已知: %+v", snapshot)
	}
	cancel()
	<-done
}

func TestReconnectPreservesRetryBudgetOnTransientScanError(t *testing.T) {
	first, second, third := newFakeSubscription(), newFakeSubscription(), newFakeSubscription()
	var starts, scans atomic.Int32
	r := usbRunner(first, func(context.Context) ([]byte, error) {
		switch scans.Add(1) {
		case 1:
			return []byte(usbDatabase), nil
		case 2:
			return nil, model.NewError(model.CodeIO, "重连初扫瞬时失败", nil)
		default:
			return []byte(usbDatabase), nil
		}
	})
	r.startFn = func(context.Context, string, []string, readyMode) (subscription, error) {
		switch starts.Add(1) {
		case 1:
			return first, nil
		case 2:
			return second, nil
		default:
			return third, nil
		}
	}
	s := testSource(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, make(chan model.Event, 4)) }()
	awaitSnapshot(t, s)
	first.terminate(model.NewError(model.CodeTransport, "连接断开", nil))
	// 第二轮 baselineScan 返回 CodeIO 时必须保留重试预算进入第三轮并恢复。
	deadline := time.Now().Add(time.Second)
	for starts.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if starts.Load() != 3 {
		t.Fatalf("重连轮瞬时扫盘错误提前放弃重试预算: starts=%d", starts.Load())
	}
	awaitSnapshot(t, s)
	cancel()
	<-done
}

func TestReconnectUSBKnownDowngradeDoesNotFabricateRemoval(t *testing.T) {
	first, logindFirst, logindSecond := newFakeSubscription(), newFakeSubscription(), newFakeSubscription()
	var udevStarts, logindStarts atomic.Int32
	secondReady := make(chan struct{})
	udevPath := filepath.Join(t.TempDir(), "udevadm")
	busctlPath := filepath.Join(t.TempDir(), "busctl")
	r := fakeRunner{
		runFn: func(_ context.Context, cmdPath string, args ...string) ([]byte, error) {
			if cmdPath == udevPath {
				if len(args) == 1 && args[0] == "--version" {
					return []byte("258\n"), nil
				}
				return []byte(usbDatabase), nil
			}
			switch args[len(args)-1] {
			case "--version":
				return []byte("systemd 258\n"), nil
			case loginService:
				return []byte(`{"type":"s","data":[":1.9"]}`), nil
			case "ListSessions":
				return []byte(`{"type":"a(susso)","data":[[["c1",1000,"alice","seat0","/org/freedesktop/login1/session/c1"]]]}`), nil
			default:
				return nil, errors.New("未预期查询")
			}
		},
		startFn: func(_ context.Context, _ string, _ []string, mode readyMode) (subscription, error) {
			if mode == readyUdev {
				if udevStarts.Add(1) == 1 {
					return first, nil
				}
				return nil, model.NewError(model.CodeDaemonUnavailable, "udev临时不可用", nil)
			}
			if logindStarts.Add(1) == 1 {
				return logindFirst, nil
			}
			close(secondReady)
			return logindSecond, nil
		},
	}
	s := NewSource(Config{
		UdevadmPath: udevPath,
		BusctlPath:  busctlPath,
		SessionID:   "c1",
	})
	s.runner, s.platform, s.uid = r, "linux", 1000
	s.infrastructure = func() error { return nil }
	s.pause = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan model.Event, 4)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	snap := awaitSnapshot(t, s)
	if !snap.USBKnown || len(snap.USBDevices) != 1 {
		t.Fatalf("首轮应同时启用 USB 且已知设备: %+v", snap)
	}
	// 第一轮同时具备 udev 与 logind；断连后仅 logind 恢复（usbKnown: true -> false）。
	first.terminate(model.NewError(model.CodeTransport, "udev断开", nil))
	select {
	case <-secondReady:
	case <-time.After(time.Second):
		t.Fatal("未进入仅 logind 的重连轮")
	}
	awaitSnapshot(t, s)
	// 用真实 PrepareForSleep(false) 作为顺序屏障，确保差分循环已完全走完而无伪造移除事件。
	logindSecond.lines <- `{"type":"signal","sender":":1.9","path":"/org/freedesktop/login1","interface":"org.freedesktop.login1.Manager","member":"PrepareForSleep","payload":{"type":"b","data":[false]}}`
	select {
	case e := <-out:
		if e.Kind != model.EventResume {
			t.Fatalf("usbKnown 单侧降级不应伪造移除事件，期望屏障 EventResume，实际: %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("重连轮未投递屏障 EventResume")
	}
	cancel()
	<-done
}

func TestReconnectSessionStartedFalseToTrueWithSessionID(t *testing.T) {
	first, second := newFakeSubscription(), newFakeSubscription()
	var listCalls, starts atomic.Int32
	r := fakeRunner{
		runFn: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch args[len(args)-1] {
			case "--version":
				return []byte("systemd 258\n"), nil
			case loginService:
				return []byte(`{"type":"s","data":[":1.9"]}`), nil
			case "ListSessions":
				if listCalls.Add(1) <= 2 {
					return []byte(`{"type":"a(susso)","data":[[]]}`), nil
				}
				return []byte(`{"type":"a(susso)","data":[[["c1",1000,"alice","seat0","/org/freedesktop/login1/session/c1"]]]}`), nil
			default:
				return nil, errors.New("未预期查询")
			}
		},
		startFn: func(context.Context, string, []string, readyMode) (subscription, error) {
			if starts.Add(1) == 1 {
				return first, nil
			}
			return second, nil
		},
	}
	s := NewSource(Config{BusctlPath: filepath.Join(t.TempDir(), "busctl"), SessionID: "c1"})
	s.runner, s.platform, s.uid = r, "linux", 1000
	s.pause = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan model.Event, 4)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()
	snap := awaitSnapshot(t, s)
	if snap.SessionPresent == nil || *snap.SessionPresent {
		t.Fatalf("首轮会话应为 false: %+v", snap)
	}
	first.terminate(model.NewError(model.CodeTransport, "logind断开", nil))
	select {
	case e := <-out:
		if e.Kind != model.EventSessionStarted || e.Attributes["session_id"] != "c1" {
			t.Fatalf("重连 false->true 必须补发带 session_id 的 session_started: %+v", e)
		}
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("重连后未补发 session_started")
	}
	cancel()
	<-done
}

func TestSnapshotWaitsBeforeFirstRunAndFailsAfterExit(t *testing.T) {
	f := newFakeSubscription()
	s := testSource(t, usbRunner(f, func(context.Context) ([]byte, error) { return []byte(usbDatabase), nil }))

	// 首次 Run 前 Snapshot 应阻塞等待直到 ctx 超时，而不是立即返错。
	preCtx, preCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer preCancel()
	if _, err := s.Snapshot(preCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("首次 Run 前 Snapshot 应阻塞等待: %v", err)
	}

	// 提前挂起 Snapshot，随后启动 Run 应立即获得首轮基线。
	snapCh := make(chan Snapshot, 1)
	errCh := make(chan error, 1)
	go func() {
		snap, err := s.Snapshot(context.Background())
		snapCh <- snap
		errCh <- err
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, make(chan model.Event, 2)) }()
	if err := <-errCh; err != nil {
		t.Fatalf("等待首次 Run 后 Snapshot 失败: %v", err)
	}
	if snap := <-snapCh; !snap.USBKnown || len(snap.USBDevices) != 1 {
		t.Fatalf("首轮基线错误: %+v", snap)
	}

	// Run 结束后 Snapshot 必须立即返错（守护 source_test.go:284 契约）。
	cancel()
	<-done
	if _, err := s.Snapshot(context.Background()); err == nil {
		t.Fatal("Run 结束后 Snapshot 必须立即返错")
	}
}

func TestAdvanceObservedAtClampsAndPreservesMonotonic(t *testing.T) {
	s := testSource(t, usbRunner(newFakeSubscription(), func(context.Context) ([]byte, error) { return nil, nil }))
	base := time.Now()
	got := s.advanceObservedAt(base)
	if !got.Equal(base) || !strings.Contains(got.String(), "m=") {
		t.Fatalf("首次推进应保留原始单调时间: got=%v base=%v", got, base)
	}
	// 早于或等于当前水位时必须推进 1ns 且保留单调时钟读数（不剥离 m=）。
	for _, stale := range []time.Time{base.Add(-time.Second), base} {
		next := s.advanceObservedAt(stale)
		want := got.Add(time.Nanosecond)
		if !next.Equal(want) || !strings.Contains(next.String(), "m=") {
			t.Fatalf("滞后时间 %v 应钳制到 %v 并保留单调读数，实际: %v", stale, want, next)
		}
		got = next
	}
	// 零值按当前时刻推进且仍严格晚于当前水位。
	afterZero := s.advanceObservedAt(time.Time{})
	if !afterZero.After(got) || !strings.Contains(afterZero.String(), "m=") {
		t.Fatalf("零值时间应单调递增且保留单调读数: prev=%v next=%v", got, afterZero)
	}
	// 真正更晚的观测时间保持原值。
	future := afterZero.Add(5 * time.Millisecond)
	if next := s.advanceObservedAt(future); !next.Equal(future) || !strings.Contains(next.String(), "m=") {
		t.Fatalf("更晚观测时间应保持原值: got=%v want=%v", next, future)
	}
}

func TestReconnectQueuedRemoveAfterDeltaNotStaleInAutomation(t *testing.T) {
	first, second := newFakeSubscription(), newFakeSubscription()
	var starts, scans atomic.Int32
	r := usbRunner(first, func(context.Context) ([]byte, error) {
		if scans.Add(1) == 1 {
			return []byte(usbDatabase), nil
		}
		return []byte(strings.ReplaceAll(usbDatabase, "original", "new-round")), nil
	})
	r.startFn = func(context.Context, string, []string, readyMode) (subscription, error) {
		if starts.Add(1) == 1 {
			return first, nil
		}
		return second, nil
	}
	s := testSource(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan model.Event)
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, out) }()

	// 首轮建立基线（含 original）。
	baselineSnap := awaitSnapshot(t, s)
	if !baselineSnap.USBKnown || len(baselineSnap.USBDevices) != 1 || baselineSnap.USBDevices[0].Serial != "original" {
		t.Fatalf("首轮基线异常: %+v", baselineSnap)
	}

	// 断连触发重连轮；在无缓冲 out 尚未被消费前向 second.lines 注入同路径真实 remove。
	first.terminate(model.NewError(model.CodeTransport, "连接断开", nil))
	deadline := time.Now().Add(time.Second)
	for starts.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if starts.Load() != 2 {
		t.Fatal("未进入第二轮重连订阅")
	}
	awaitSnapshot(t, s)
	// 此时主协程阻塞在重连差分 usb_removed(original) 发送上；提前注入同路径 remove(new-round)
	// 并等待其被 pump 读走入队，确保其采样时间早于后续 usb_added(new-round) 的发送时刻。
	for _, line := range []string{
		"UDEV  [99.1] remove /devices/usb1/1-2 (usb)",
		"ACTION=remove",
		"DEVPATH=/devices/usb1/1-2",
		"SUBSYSTEM=usb",
		"DEVTYPE=usb_device",
		"",
	} {
		second.lines <- line
	}
	for len(second.lines) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	// 留出极短调度窗口让 attachUdev 完成 time.Now() 采样并入队，同时慢消费者仍未读取 out。
	time.Sleep(10 * time.Millisecond)

	readEvent := func(label string) model.Event {
		select {
		case e := <-out:
			return e
		case <-time.After(time.Second):
			t.Fatalf("未收到 %s", label)
			return model.Event{}
		}
	}
	removedOld := readEvent("重连差分 usb_removed(original)")
	addedNew := readEvent("重连差分 usb_added(new-round)")
	removedNew := readEvent("实时 usb_removed(new-round)")

	if removedOld.Kind != model.EventUSBRemoved || removedOld.USB == nil || removedOld.USB.Serial != "original" {
		t.Fatalf("重连移除差分不符: %+v", removedOld)
	}
	if addedNew.Kind != model.EventUSBAdded || addedNew.USB == nil || addedNew.USB.Serial != "new-round" {
		t.Fatalf("重连新增差分不符: %+v", addedNew)
	}
	if removedNew.Kind != model.EventUSBRemoved || removedNew.USB == nil || removedNew.USB.Serial != "new-round" {
		t.Fatalf("实时移除事件不符: %+v", removedNew)
	}
	if !removedOld.ObservedAt.After(baselineSnap.ObservedAt) ||
		!addedNew.ObservedAt.After(removedOld.ObservedAt) ||
		!removedNew.ObservedAt.After(addedNew.ObservedAt) {
		t.Fatalf("事件时间戳未严格单调递增: baseline=%v removedOld=%v addedNew=%v removedNew=%v",
			baselineSnap.ObservedAt, removedOld.ObservedAt, addedNew.ObservedAt, removedNew.ObservedAt)
	}
	for _, ev := range []model.Event{removedOld, addedNew, removedNew} {
		if err := ev.Validate(); err != nil {
			t.Fatal(err)
		}
	}

	// 将首轮基线与三条真实事件顺序送入 automation.Engine，验证不被判定为 stale 或触发 rescan_required。
	engineEvents := make(chan model.Event, 4)
	switched := make(chan model.SwitchRequest, 2)
	rescanned := make(chan struct{}, 2)
	cfg := config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "main", Name: "主屏"}},
		InputSchemes: []model.InputScheme{{ID: "dp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}},
		Targets:      []model.Target{{ID: "pc", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "dp"}}}},
	}
	rules := []automation.Rule{
		{
			ID:      "on-new-round-removed",
			Enabled: true,
			When: automation.Condition{
				Kind:   model.EventUSBRemoved,
				Source: "linux",
				USB:    &automation.USBMatch{Serial: "new-round", Path: "/devices/usb1/1-2"},
			},
			Action: model.SwitchRequest{TargetID: "pc"},
		},
	}
	engine, err := automation.New(daemon.AutomationRuntime{
		Events: engineEvents,
		Rescan: func(context.Context) (daemon.Baseline, error) {
			rescanned <- struct{}{}
			return daemon.Baseline{
				ObservedAt: baselineSnap.ObservedAt,
				USBKnown:   baselineSnap.USBKnown,
				USBDevices: append([]model.USBDevice(nil), baselineSnap.USBDevices...),
			}, nil
		},
		Switch: func(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
			switched <- req
			return model.SwitchResult{RequestID: req.ID}, nil
		},
	}, cfg, rules)
	if err != nil {
		t.Fatal(err)
	}
	engCtx, engCancel := context.WithCancel(context.Background())
	engDone := make(chan error, 1)
	go func() { engDone <- engine.Run(engCtx) }()
	select {
	case <-rescanned:
	case <-time.After(time.Second):
		t.Fatal("automation.Engine 未完成首轮基线补扫")
	}
	engineEvents <- removedOld
	engineEvents <- addedNew
	engineEvents <- removedNew
	select {
	case req := <-switched:
		if req.TargetID != "pc" {
			t.Fatalf("规则动作目标不符: %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("automation.Engine 未执行实时 usb_removed(new-round) 规则，可能被判为 stale")
	}
	for _, rec := range engine.Records() {
		if rec.Decision.Reason == "stale" || rec.Decision.Reason == "rescan_required" {
			t.Fatalf("事件流触发意外丢弃/重扫: %+v", rec)
		}
	}
	engCancel()
	<-engDone
	cancel()
	<-done
}
