package host

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type fakeShortcutRegistrar struct {
	mu            sync.Mutex
	registered    map[string]func()
	registerCalls map[string]int
	unregCalls    map[string]int
	unregAllCalls int
	errorsByAccel map[string]error
	globalErr     error
}

func newFakeShortcutRegistrar() *fakeShortcutRegistrar {
	return &fakeShortcutRegistrar{
		registered:    make(map[string]func()),
		registerCalls: make(map[string]int),
		unregCalls:    make(map[string]int),
		errorsByAccel: make(map[string]error),
	}
}

func (f *fakeShortcutRegistrar) Register(accel string, callback func()) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registerCalls[accel]++
	if f.globalErr != nil {
		return f.globalErr
	}
	if err, ok := f.errorsByAccel[accel]; ok {
		return err
	}
	if _, exists := f.registered[accel]; exists {
		return errors.New("already registered")
	}
	f.registered[accel] = callback
	return nil
}

func (f *fakeShortcutRegistrar) Unregister(accel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unregCalls[accel]++
	delete(f.registered, accel)
	return nil
}

func (f *fakeShortcutRegistrar) UnregisterAll() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unregAllCalls++
	f.registered = make(map[string]func())
	return nil
}

func (f *fakeShortcutRegistrar) fire(accel string) bool {
	f.mu.Lock()
	cb := f.registered[accel]
	f.mu.Unlock()
	if cb == nil {
		return false
	}
	cb()
	return true
}

func (f *fakeShortcutRegistrar) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.registered)
}

func TestHotkeyManagerRejectsBareAndDangerousShortcuts(t *testing.T) {
	reg := newFakeShortcutRegistrar()
	mgr := newHotkeyManager("darwin", context.Background(), reg, nil)

	dangerous := []string{
		"", "a", "1", "F1", "Space", "Escape",
		"Cmd+Q", "Cmd+W", "Cmd+Tab", "Cmd+Space", "Cmd+H", "Cmd+M", "Cmd+Opt+Esc",
		"CmdOrCtrl+Q", "CmdOrCtrl+W", "Cmd+C", "Ctrl+C",
		"Alt+F4", "Alt+Tab", "Ctrl+Alt+Del", "Ctrl+Alt+Delete", "Ctrl+Shift+Esc", "Win+L",
	}
	bindings := make([]settings.HotkeyBinding, 0, len(dangerous))
	for i, accel := range dangerous {
		bindings = append(bindings, settings.HotkeyBinding{
			ID:          "hk-" + string(rune('a'+i%26)),
			Enabled:     true,
			Accelerator: accel,
			Action:      model.SwitchRequest{TargetID: "pc1", GroupID: "desk"},
		})
	}

	statuses := mgr.Sync(bindings)
	if len(statuses) != len(dangerous) {
		t.Fatalf("状态条数不匹配：got=%d want=%d", len(statuses), len(dangerous))
	}
	for i, st := range statuses {
		if st.Status != HotkeyStatusConflict || st.Message == "" {
			t.Errorf("高危或裸单键 %q 必须被拒绝并附原因：got=%+v", dangerous[i], st)
		}
	}
	if reg.count() != 0 {
		t.Fatalf("被拦截热键不得调用底层 OS 注册：registered=%d", reg.count())
	}
}

func TestHotkeyManagerNormalizedDuplicateAndDisabledHandling(t *testing.T) {
	reg := newFakeShortcutRegistrar()
	mgr := newHotkeyManager("darwin", context.Background(), reg, nil)

	bindings := []settings.HotkeyBinding{
		{ID: "disabled-first", Enabled: false, Accelerator: "Cmd+Shift+1", Action: model.SwitchRequest{TargetID: "pc0", GroupID: "desk"}},
		{ID: "first", Enabled: true, Accelerator: "CmdOrCtrl+Shift+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		{ID: "dup-alias", Enabled: true, Accelerator: "shift+command+1", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
		{ID: "second", Enabled: true, Accelerator: "Control+Option+2", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
		{ID: "dup-order", Enabled: true, Accelerator: "alt+ctrl+2", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
	}

	statuses := mgr.Sync(bindings)
	want := []HotkeyState{
		HotkeyStatusDisabled,
		HotkeyStatusActive,
		HotkeyStatusConflict,
		HotkeyStatusActive,
		HotkeyStatusConflict,
	}
	for i, w := range want {
		if statuses[i].Status != w {
			t.Errorf("binding[%d] (%s) 状态错误：got=%s want=%s msg=%q", i, bindings[i].ID, statuses[i].Status, w, statuses[i].Message)
		}
	}
	if !strings.Contains(statuses[2].Message, "first") || !strings.Contains(statuses[4].Message, "second") {
		t.Fatalf("重复冲突提示应指出占用的绑定ID：dup1=%q dup2=%q", statuses[2].Message, statuses[4].Message)
	}
	if reg.count() != 2 {
		t.Fatalf("应仅注册2条有效热键：got=%d", reg.count())
	}
}

func TestHotkeyManagerCapturesOSConflictAndUnsupportedWithoutBreakingOthers(t *testing.T) {
	reg := newFakeShortcutRegistrar()
	reg.errorsByAccel["Ctrl+Alt+1"] = errors.New("the shortcut is already registered by another application")
	reg.errorsByAccel["Ctrl+Alt+2"] = errors.ErrUnsupported
	mgr := newHotkeyManager("windows", context.Background(), reg, nil)

	statuses := mgr.Sync([]settings.HotkeyBinding{
		{ID: "conflict", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		{ID: "unsupported", Enabled: true, Accelerator: "Ctrl+Alt+2", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
		{ID: "ok", Enabled: true, Accelerator: "Ctrl+Alt+3", Action: model.SwitchRequest{TargetID: "pc3", GroupID: "desk"}},
	})

	if statuses[0].Status != HotkeyStatusConflict || statuses[0].Message == "" {
		t.Fatalf("OS 冲突应标记为 conflict：%#v", statuses[0])
	}
	if statuses[1].Status != HotkeyStatusUnsupported || statuses[1].Message == "" {
		t.Fatalf("平台不支持错误应标记为 unsupported：%#v", statuses[1])
	}
	if statuses[2].Status != HotkeyStatusActive {
		t.Fatalf("单条热键注册失败不得影响其余热键：%#v", statuses[2])
	}

	// 无宿主注册器时降级为 unsupported 而非崩溃
	nilMgr := newHotkeyManager("linux", context.Background(), nil, nil)
	nilStatuses := nilMgr.Sync([]settings.HotkeyBinding{
		{ID: "ok", Enabled: true, Accelerator: "Ctrl+Alt+3", Action: model.SwitchRequest{TargetID: "pc3", GroupID: "desk"}},
	})
	if len(nilStatuses) != 1 || nilStatuses[0].Status != HotkeyStatusUnsupported {
		t.Fatalf("未绑定注册器时应标记 unsupported：%+v", nilStatuses)
	}
}

func TestHotkeyManagerDiffSyncPauseResumeAndAsyncDispatch(t *testing.T) {
	reg := newFakeShortcutRegistrar()
	dispatched := make(chan model.SwitchRequest, 4)
	release := make(chan struct{})
	mgr := newHotkeyManager("linux", context.Background(), reg, func(_ context.Context, action model.SwitchRequest) error {
		<-release
		dispatched <- action
		return nil
	})

	var eventCount int
	mgr.SetOnStatusChange(func(statuses []HotkeyStatus) {
		eventCount++
	})

	first := []settings.HotkeyBinding{
		{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		{ID: "hk2", Enabled: true, Accelerator: "Ctrl+Alt+2", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
	}
	mgr.Sync(first)
	if reg.registerCalls["Ctrl+Alt+1"] != 1 || reg.registerCalls["Ctrl+Alt+2"] != 1 {
		t.Fatalf("初次同步应分别注册一次：%+v", reg.registerCalls)
	}

	// 差量更新：hk1 键位不变仅换目标，hk2 删除，hk3 新增
	second := []settings.HotkeyBinding{
		{ID: "hk1", Enabled: true, Accelerator: "alt+ctrl+1", Action: model.SwitchRequest{TargetID: "pc9", GroupID: "desk"}},
		{ID: "hk3", Enabled: true, Accelerator: "Ctrl+Alt+3", Action: model.SwitchRequest{TargetID: "pc3", DisplayIDs: []model.DisplayID{"d1"}}},
	}
	mgr.Sync(second)
	if reg.registerCalls["Ctrl+Alt+1"] != 1 || reg.unregCalls["Ctrl+Alt+1"] != 0 {
		t.Fatalf("未改变键位的热键不应重复注销/注册：reg=%+v unreg=%+v", reg.registerCalls, reg.unregCalls)
	}
	if reg.unregCalls["Ctrl+Alt+2"] != 1 || reg.registerCalls["Ctrl+Alt+3"] != 1 {
		t.Fatalf("差量增删热键调用错误：reg=%+v unreg=%+v", reg.registerCalls, reg.unregCalls)
	}

	// 异步触发验证：回调立刻返回，即使 dispatcher 尚未放行
	if !reg.fire("Ctrl+Alt+1") {
		t.Fatal("已注册的 Ctrl+Alt+1 未找到回调")
	}
	select {
	case <-dispatched:
		t.Fatal("dispatcher 被门闩阻塞时不应提前完成")
	default:
	}
	close(release)
	select {
	case got := <-dispatched:
		if got.TargetID != "pc9" || got.GroupID != "desk" {
			t.Fatalf("差量更新后应派发最新 Action：got=%+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("异步派发超时")
	}

	// 暂挂录制期：释放 OS 注册，且迟到回调不触发派发
	reg.mu.Lock()
	staleCallback := reg.registered["Ctrl+Alt+1"]
	reg.mu.Unlock()
	mgr.Pause()
	if !mgr.IsPaused() || reg.count() != 0 {
		t.Fatalf("Pause 必须释放全部 OS 热键：paused=%v count=%d", mgr.IsPaused(), reg.count())
	}
	staleCallback()
	time.Sleep(30 * time.Millisecond)
	select {
	case got := <-dispatched:
		t.Fatalf("Pause 期间迟到的回调不得触发切屏：%+v", got)
	default:
	}

	// Resume 恢复 OS 注册并重新响应触发
	resumed := mgr.Resume()
	if mgr.IsPaused() || reg.count() != 2 || len(resumed) != 2 || resumed[0].Status != HotkeyStatusActive {
		t.Fatalf("Resume 必须恢复全部有效热键：paused=%v count=%d statuses=%+v", mgr.IsPaused(), reg.count(), resumed)
	}
	if !reg.fire("Ctrl+Alt+3") {
		t.Fatal("Resume 后 Ctrl+Alt+3 应重新可触发")
	}
	select {
	case got := <-dispatched:
		if got.TargetID != "pc3" || len(got.DisplayIDs) != 1 || got.DisplayIDs[0] != "d1" {
			t.Fatalf("Resume 后派发动作错误：got=%+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Resume 后异步派发超时")
	}

	mgr.Close()
	if reg.unregAllCalls != 1 || eventCount == 0 {
		t.Fatalf("Close 必须调用 UnregisterAll 且状态变更应通知监听者：unregAll=%d events=%d", reg.unregAllCalls, eventCount)
	}
}

type fakeSwitchClient struct {
	mu       sync.Mutex
	cfg      config.Config
	devices  []model.Device
	switched chan model.SwitchRequest
}

func (c *fakeSwitchClient) Configuration() (config.Config, error) { return c.cfg, nil }
func (c *fakeSwitchClient) Enumerate(context.Context) ([]model.Device, error) {
	return c.devices, nil
}
func (c *fakeSwitchClient) Switch(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.switched <- req
	return model.SwitchResult{
		RequestID: req.ID,
		Displays: []model.DisplayResult{
			{DisplayID: "d1", State: model.StateConfirmed},
		},
	}, nil
}

func TestServiceHotkeyDispatcherTriggersServiceSwitch(t *testing.T) {
	lang, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeSwitchClient{
		cfg: config.Config{
			Version: config.CurrentVersion,
			Displays: []model.Display{
				{ID: "d1", Name: "主屏", Binding: &model.Binding{Path: "path-d1"}},
			},
			InputSchemes: []model.InputScheme{
				{ID: "dp1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15},
			},
			Targets: []model.Target{
				{ID: "pc1", Name: "工作站", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "dp1"}}},
			},
			Groups: []model.Group{
				{ID: "desk", Name: "桌面", DisplayIDs: []model.DisplayID{"d1"}},
			},
		},
		devices: []model.Device{
			{BackendID: "dev1", Identity: model.IdentityHints{Path: "path-d1"}},
		},
		switched: make(chan model.SwitchRequest, 1),
	}
	svc := app.NewWithLanguage(func() (app.Client, error) { return client, nil }, lang)
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	dispatch := ServiceHotkeyDispatcher(svc)
	if err := dispatch(context.Background(), model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}); err != nil {
		t.Fatalf("通过 ServiceHotkeyDispatcher 发起屏组切换失败：%v", err)
	}
	select {
	case req := <-client.switched:
		if req.TargetID != "pc1" || req.GroupID != "desk" {
			t.Fatalf("后台收到的切换请求不匹配：%+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServiceHotkeyDispatcher 未异步派发到后台客户端")
	}
}

type hotkeyTestLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []slog.Record
}

func (h *hotkeyTestLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.min
}

func (h *hotkeyTestLogHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, rec.Clone())
	h.mu.Unlock()
	return nil
}

func (h *hotkeyTestLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *hotkeyTestLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *hotkeyTestLogHandler) countBy(level slog.Level, substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == level && strings.Contains(r.Message, substr) {
			n++
		}
	}
	return n
}

// TestHotkeyManagerBoundedSingleFlightDispatchAndLogging 回归验证隐患 3：
// 高频并发连按 50 次时最大并发派发协程严格 <= 1、OS 回调零阻塞、释放后保持低延迟响应，
// Close 能及时取消在途派发上下文，且内存 slog 捕获注册/触发失败 Warn 与防堆积 Debug 日志。
func TestHotkeyManagerBoundedSingleFlightDispatchAndLogging(t *testing.T) {
	handler := &hotkeyTestLogHandler{min: slog.LevelDebug}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	reg := newFakeShortcutRegistrar()
	reg.errorsByAccel["Ctrl+Alt+9"] = errors.New("hotkey already taken")

	var (
		activeCount atomic.Int32
		maxActive   atomic.Int32
		totalRuns   atomic.Int32
		failMode    atomic.Bool
	)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	nextDone := make(chan model.SwitchRequest, 2)

	mgr := newHotkeyManager("linux", context.Background(), reg, func(ctx context.Context, action model.SwitchRequest) error {
		cur := activeCount.Add(1)
		for {
			old := maxActive.Load()
			if cur <= old || maxActive.CompareAndSwap(old, cur) {
				break
			}
		}
		defer activeCount.Add(-1)

		run := totalRuns.Add(1)
		if run == 1 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		}
		if failMode.Load() {
			nextDone <- action
			return errors.New("switch dispatch failed")
		}
		nextDone <- action
		return nil
	})
	t.Cleanup(mgr.Close)

	mgr.Sync([]settings.HotkeyBinding{
		{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		{ID: "hk2", Enabled: true, Accelerator: "Ctrl+Alt+2", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
		{ID: "hk9", Enabled: true, Accelerator: "Ctrl+Alt+9", Action: model.SwitchRequest{TargetID: "pc9", GroupID: "desk"}},
	})

	// 第 1 次触发进入阻塞门闩，紧接着高频连按 50 次（交替触发两个热键）。
	if !reg.fire("Ctrl+Alt+1") {
		t.Fatal("Ctrl+Alt+1 未注册")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("首次派发未进入 dispatcher")
	}

	startBurst := time.Now()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				reg.fire("Ctrl+Alt+1")
			} else {
				reg.fire("Ctrl+Alt+2")
			}
		}(i)
	}
	wg.Wait()
	if elapsed := time.Since(startBurst); elapsed > 500*time.Millisecond {
		t.Fatalf("高频热键回调必须非阻塞立即返回，实际耗时=%v", elapsed)
	}
	if gotMax := maxActive.Load(); gotMax > 1 {
		t.Fatalf("有界单飞保护失效：最大并发派发协程数=%d（要求 <= 1）", gotMax)
	}
	if gotRuns := totalRuns.Load(); gotRuns != 1 {
		t.Fatalf("阻塞期间不得堆积额外派发，实际运行次数=%d", gotRuns)
	}

	// 释放门闩后等待信号量释放，验证下一次触发保持低延迟响应并捕获失败 Warn 日志。
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for activeCount.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// 等待 goroutine defer 释放 dispatchSem（极短时间）。
	failMode.Store(true)
	lowLatencyStart := time.Now()
	fired := false
	for time.Now().Before(deadline) {
		reg.fire("Ctrl+Alt+2")
		select {
		case got := <-nextDone:
			if got.TargetID != "pc2" {
				t.Fatalf("释放门闩后下一次触发动作不匹配：%+v", got)
			}
			fired = true
		case <-time.After(15 * time.Millisecond):
		}
		if fired {
			break
		}
	}
	if !fired {
		t.Fatal("释放门闩后热键未能恢复响应")
	}
	if elapsed := time.Since(lowLatencyStart); elapsed > 500*time.Millisecond {
		t.Fatalf("释放门闩后热键响应延迟过高：%v", elapsed)
	}

	// 等待失败日志落入内存 handler。
	for time.Now().Before(deadline) && handler.countBy(slog.LevelWarn, "全局快捷键触发切屏失败") == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	if handler.countBy(slog.LevelWarn, "注册操作系统全局快捷键失败") == 0 {
		t.Fatal("未捕获 OS 热键注册失败 Warn 日志")
	}
	if handler.countBy(slog.LevelWarn, "全局快捷键触发切屏失败") == 0 {
		t.Fatal("未捕获热键派发失败 Warn 日志")
	}
	if handler.countBy(slog.LevelDebug, "拦截并发堆积触发") == 0 {
		t.Fatal("未捕获单飞防堆积 Debug 日志")
	}
}

// blockingShortcutRegistrar 在 Register/Unregister 内可挂起阻塞，用于模拟 Wails 主线程 InvokeSync 互锁场景。
type blockingShortcutRegistrar struct {
	*fakeShortcutRegistrar

	blockMu         sync.Mutex
	onRegisterEnter chan string
	releaseRegister chan struct{}
	onUnregEnter    chan string
	releaseUnreg    chan struct{}
}

func newBlockingShortcutRegistrar() *blockingShortcutRegistrar {
	return &blockingShortcutRegistrar{
		fakeShortcutRegistrar: newFakeShortcutRegistrar(),
	}
}

func (b *blockingShortcutRegistrar) armRegisterBlock() (entered <-chan string, release func()) {
	ch := make(chan string, 4)
	rel := make(chan struct{})
	b.blockMu.Lock()
	b.onRegisterEnter = ch
	b.releaseRegister = rel
	b.blockMu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.blockMu.Lock()
			b.onRegisterEnter = nil
			b.releaseRegister = nil
			b.blockMu.Unlock()
			close(rel)
		})
	}
}

func (b *blockingShortcutRegistrar) armUnregisterBlock() (entered <-chan string, release func()) {
	ch := make(chan string, 4)
	rel := make(chan struct{})
	b.blockMu.Lock()
	b.onUnregEnter = ch
	b.releaseUnreg = rel
	b.blockMu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.blockMu.Lock()
			b.onUnregEnter = nil
			b.releaseUnreg = nil
			b.blockMu.Unlock()
			close(rel)
		})
	}
}

func (b *blockingShortcutRegistrar) Register(accel string, callback func()) error {
	b.blockMu.Lock()
	enter := b.onRegisterEnter
	rel := b.releaseRegister
	b.blockMu.Unlock()
	if enter != nil && rel != nil {
		enter <- accel
		<-rel
	}
	return b.fakeShortcutRegistrar.Register(accel, callback)
}

func (b *blockingShortcutRegistrar) Unregister(accel string) error {
	b.blockMu.Lock()
	enter := b.onUnregEnter
	rel := b.releaseUnreg
	b.blockMu.Unlock()
	if enter != nil && rel != nil {
		enter <- accel
		<-rel
	}
	return b.fakeShortcutRegistrar.Unregister(accel)
}

func (f *fakeShortcutRegistrar) unregAllCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unregAllCalls
}

// TestHotkeyManagerCloseNonBlockingDuringInFlightOps 验证 K03：
// 在 Sync/Pause/Resume 持有 opMu 且阻塞于 registrar.Register/Unregister 时调用 Close() 必须立即返回不死锁，
// 在途操作解除阻塞后必须兜底触发 UnregisterAll()、不覆写注册表与 Statuses、不触发关闭后晚到 onStatusChange。
func TestHotkeyManagerCloseNonBlockingDuringInFlightOps(t *testing.T) {
	t.Run("Sync阻塞于Register时Close无死锁且退出兜底清理", func(t *testing.T) {
		reg := newBlockingShortcutRegistrar()
		mgr := newHotkeyManager("darwin", context.Background(), reg, nil)

		var closedFlag atomic.Bool
		var lateEvents atomic.Int32
		mgr.SetOnStatusChange(func(_ []HotkeyStatus) {
			if closedFlag.Load() {
				lateEvents.Add(1)
			}
		})

		entered, release := reg.armRegisterBlock()
		defer release()

		syncDone := make(chan []HotkeyStatus, 1)
		go func() {
			syncDone <- mgr.Sync([]settings.HotkeyBinding{
				{ID: "hk1", Enabled: true, Accelerator: "Cmd+Shift+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
				{ID: "hk2", Enabled: true, Accelerator: "Cmd+Shift+2", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
			})
		}()

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("Sync 未进入 registrar.Register 阻塞点")
		}

		// Close 必须非阻塞立即返回（模拟 Wails OnShutdown 主线程回调）。
		closedFlag.Store(true)
		closeDone := make(chan struct{})
		go func() {
			mgr.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Close() 在 opMu 被 Sync 占用时发生死锁/阻塞")
		}

		// 放行在途 Register，确认 Sync 退出前兜底 UnregisterAll 且无状态/事件残留。
		release()
		select {
		case got := <-syncDone:
			if len(got) != 0 {
				t.Fatalf("关闭期间完成的 Sync 不应返回非空状态：got=%+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("放行后 Sync 未及时退出")
		}

		if got := reg.unregAllCount(); got != 1 {
			t.Fatalf("在途 Sync 退出时必须兜底调用 UnregisterAll 一次：got=%d", got)
		}
		if reg.count() != 0 {
			t.Fatalf("兜底清理后底层注册表必须为空：count=%d", reg.count())
		}
		if len(mgr.Statuses()) != 0 {
			t.Fatalf("Close 后 Statuses 必须为空（禁止被晚到 syncLocked 覆写）：got=%+v", mgr.Statuses())
		}
		if lateEvents.Load() != 0 {
			t.Fatalf("Close 后禁止触发晚到 onStatusChange：count=%d", lateEvents.Load())
		}
	})

	t.Run("Pause阻塞于Unregister时Close无死锁且退出兜底清理", func(t *testing.T) {
		reg := newBlockingShortcutRegistrar()
		mgr := newHotkeyManager("linux", context.Background(), reg, nil)
		mgr.Sync([]settings.HotkeyBinding{
			{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		})

		entered, release := reg.armUnregisterBlock()
		defer release()

		pauseDone := make(chan struct{})
		go func() {
			mgr.Pause()
			close(pauseDone)
		}()

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("Pause 未进入 registrar.Unregister 阻塞点")
		}

		closeDone := make(chan struct{})
		go func() {
			mgr.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Close() 在 opMu 被 Pause 占用时发生死锁/阻塞")
		}

		release()
		select {
		case <-pauseDone:
		case <-time.After(2 * time.Second):
			t.Fatal("放行后 Pause 未及时退出")
		}

		if got := reg.unregAllCount(); got != 1 {
			t.Fatalf("在途 Pause 退出时必须兜底调用 UnregisterAll 一次：got=%d", got)
		}
		if reg.count() != 0 {
			t.Fatalf("兜底清理后注册表必须为空：count=%d", reg.count())
		}
	})

	t.Run("Resume阻塞于Register时Close无死锁且退出兜底清理", func(t *testing.T) {
		reg := newBlockingShortcutRegistrar()
		mgr := newHotkeyManager("windows", context.Background(), reg, nil)
		mgr.Sync([]settings.HotkeyBinding{
			{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
		})
		mgr.Pause()

		var closedFlag atomic.Bool
		var lateEvents atomic.Int32
		mgr.SetOnStatusChange(func(_ []HotkeyStatus) {
			if closedFlag.Load() {
				lateEvents.Add(1)
			}
		})

		entered, release := reg.armRegisterBlock()
		defer release()

		resumeDone := make(chan []HotkeyStatus, 1)
		go func() {
			resumeDone <- mgr.Resume()
		}()

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("Resume 未进入 registrar.Register 阻塞点")
		}

		closedFlag.Store(true)
		closeDone := make(chan struct{})
		go func() {
			mgr.Close()
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Close() 在 opMu 被 Resume 占用时发生死锁/阻塞")
		}

		release()
		select {
		case got := <-resumeDone:
			if len(got) != 0 {
				t.Fatalf("关闭期间完成的 Resume 不应返回非空状态：got=%+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("放行后 Resume 未及时退出")
		}

		if got := reg.unregAllCount(); got != 1 {
			t.Fatalf("在途 Resume 退出时必须兜底调用 UnregisterAll 一次：got=%d", got)
		}
		if reg.count() != 0 || len(mgr.Statuses()) != 0 || lateEvents.Load() != 0 {
			t.Fatalf("Resume 兜底清理后不得有残留：count=%d statuses=%d lateEvents=%d",
				reg.count(), len(mgr.Statuses()), lateEvents.Load())
		}
	})
}

// TestHotkeyManagerOperationsAfterCloseAreNoOp 验证 Close() 后再调用 bindRegistrar/Sync/Resume/Pause
// 不会重新注册、不触发 onStatusChange、也不新建泄漏 runCancel。
func TestHotkeyManagerOperationsAfterCloseAreNoOp(t *testing.T) {
	initialReg := newFakeShortcutRegistrar()
	mgr := newHotkeyManager("darwin", context.Background(), initialReg, nil)

	var events atomic.Int32
	mgr.SetOnStatusChange(func(_ []HotkeyStatus) {
		events.Add(1)
	})

	mgr.Close()
	if initialReg.unregAllCount() != 1 {
		t.Fatalf("首次 Close 应调用 UnregisterAll 一次：got=%d", initialReg.unregAllCount())
	}

	// 重复 Close 幂等且不重复触发 UnregisterAll。
	mgr.Close()
	if initialReg.unregAllCount() != 1 {
		t.Fatalf("重复 Close 不应重复调用 UnregisterAll：got=%d", initialReg.unregAllCount())
	}

	// Close 后再调用 bindRegistrar：严禁替换 registrar、严禁分配新 cancel、严禁进入同步。
	freshReg := newFakeShortcutRegistrar()
	bindStatuses := mgr.bindRegistrar(context.Background(), freshReg)
	if len(bindStatuses) != 0 {
		t.Fatalf("Close 后 bindRegistrar 应返回空状态：got=%+v", bindStatuses)
	}
	mgr.stateMu.RLock()
	gotCancel := mgr.cancel
	gotRegistrar := mgr.registrar
	mgr.stateMu.RUnlock()
	if gotCancel != nil {
		t.Fatal("Close 后 bindRegistrar 不得新建或写入 m.cancel")
	}
	if gotRegistrar == freshReg {
		t.Fatal("Close 后 bindRegistrar 不得覆写 m.registrar")
	}

	// Close 后再调用 Sync/Resume/Pause 均为空操作。
	syncStatuses := mgr.Sync([]settings.HotkeyBinding{
		{ID: "hk1", Enabled: true, Accelerator: "Cmd+Shift+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
	})
	resumeStatuses := mgr.Resume()
	mgr.Pause()

	if len(syncStatuses) != 0 || len(resumeStatuses) != 0 || len(mgr.Statuses()) != 0 {
		t.Fatalf("Close 后 Sync/Resume 不得产生状态：sync=%+v resume=%+v statuses=%+v",
			syncStatuses, resumeStatuses, mgr.Statuses())
	}
	if initialReg.count() != 0 || freshReg.count() != 0 || len(freshReg.registerCalls) != 0 {
		t.Fatalf("Close 后严禁再调用 Register：initial=%d fresh=%d calls=%+v",
			initialReg.count(), freshReg.count(), freshReg.registerCalls)
	}
	if events.Load() != 0 {
		t.Fatalf("Close 后不得触发 onStatusChange：count=%d", events.Load())
	}
}

// TestHotkeyParserCrossPlatformModifierFoldingAndKeyWhitelist 验证 A02：
// - darwin 下 meta/super 折叠为 cmd、命中危险键黑名单与查重，win 被显式拒绝；
// - 非 darwin 下 cmd/command 折叠为 super、命中 super+l 危险键黑名单与查重；
// - plus 与 "=" 折叠为同一物理键查重；
// - 非白名单 Shift 符号键被拒，合法 ASCII 物理键放行。
func TestHotkeyParserCrossPlatformModifierFoldingAndKeyWhitelist(t *testing.T) {
	t.Run("darwin修饰键折叠与Win拒绝", func(t *testing.T) {
		for _, dangerous := range []string{"Meta+Q", "Super+Q", "Meta+Tab", "Super+Space", "Meta+C", "Win+1", "Win+L"} {
			if got, err := parseAndValidateHotkey(dangerous, "darwin"); err == nil {
				t.Errorf("darwin 下 %q 必须被拒绝，却解析为 %+v", dangerous, got)
			}
		}

		// 同组合内 Meta+Cmd / Super+Command 判重复修饰键。
		for _, dupMod := range []string{"Meta+Cmd+1", "Super+Command+2", "CmdOrCtrl+Meta+3"} {
			if got, err := parseAndValidateHotkey(dupMod, "darwin"); err == nil {
				t.Errorf("darwin 下 %q 应判重复修饰键，却解析为 %+v", dupMod, got)
			}
		}

		reg := newFakeShortcutRegistrar()
		mgr := newHotkeyManager("darwin", context.Background(), reg, nil)
		statuses := mgr.Sync([]settings.HotkeyBinding{
			{ID: "first", Enabled: true, Accelerator: "Meta+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
			{ID: "dup-cmd", Enabled: true, Accelerator: "Cmd+1", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
			{ID: "dup-super", Enabled: true, Accelerator: "Super+1", Action: model.SwitchRequest{TargetID: "pc3", GroupID: "desk"}},
			{ID: "win-rejected", Enabled: true, Accelerator: "Win+2", Action: model.SwitchRequest{TargetID: "pc4", GroupID: "desk"}},
		})
		if statuses[0].Status != HotkeyStatusActive || statuses[0].Normalized != "cmd+1" {
			t.Fatalf("darwin 下 Meta+1 应折叠为 cmd+1 并激活：got=%+v", statuses[0])
		}
		if statuses[1].Status != HotkeyStatusConflict || !strings.Contains(statuses[1].Message, "first") {
			t.Fatalf("darwin 下 Cmd+1 必须与 Meta+1 判重复：got=%+v", statuses[1])
		}
		if statuses[2].Status != HotkeyStatusConflict || !strings.Contains(statuses[2].Message, "first") {
			t.Fatalf("darwin 下 Super+1 必须与 Meta+1 判重复：got=%+v", statuses[2])
		}
		if statuses[3].Status != HotkeyStatusConflict || statuses[3].Message == "" {
			t.Fatalf("darwin 下 Win+2 必须被拒绝：got=%+v", statuses[3])
		}
		if reg.registerCalls["Cmd+1"] != 1 || reg.count() != 1 {
			t.Fatalf("darwin 下仅应向 Wails 注册 Cmd+1 一次：calls=%+v count=%d", reg.registerCalls, reg.count())
		}
	})

	t.Run("非darwin修饰键折叠与黑名单查重", func(t *testing.T) {
		for _, goos := range []string{"windows", "linux"} {
			for _, dangerous := range []string{"Cmd+L", "Command+L", "Meta+L", "Win+L", "Cmd+Tab"} {
				if got, err := parseAndValidateHotkey(dangerous, goos); err == nil {
					t.Errorf("%s 下 %q 应折叠为 super 命中危险键黑名单，却解析为 %+v", goos, dangerous, got)
				}
			}
			for _, dupMod := range []string{"Cmd+Super+1", "Command+Win+2", "Meta+Cmd+3"} {
				if got, err := parseAndValidateHotkey(dupMod, goos); err == nil {
					t.Errorf("%s 下 %q 应判重复修饰键，却解析为 %+v", goos, dupMod, got)
				}
			}

			reg := newFakeShortcutRegistrar()
			mgr := newHotkeyManager(goos, context.Background(), reg, nil)
			statuses := mgr.Sync([]settings.HotkeyBinding{
				{ID: "first", Enabled: true, Accelerator: "Cmd+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
				{ID: "dup-super", Enabled: true, Accelerator: "Super+1", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
				{ID: "dup-win", Enabled: true, Accelerator: "Win+1", Action: model.SwitchRequest{TargetID: "pc3", GroupID: "desk"}},
			})
			if statuses[0].Status != HotkeyStatusActive || statuses[0].Normalized != "super+1" {
				t.Fatalf("%s 下 Cmd+1 应折叠为 super+1 并激活：got=%+v", goos, statuses[0])
			}
			if statuses[1].Status != HotkeyStatusConflict || !strings.Contains(statuses[1].Message, "first") {
				t.Fatalf("%s 下 Super+1 必须与 Cmd+1 判重复：got=%+v", goos, statuses[1])
			}
			if statuses[2].Status != HotkeyStatusConflict || !strings.Contains(statuses[2].Message, "first") {
				t.Fatalf("%s 下 Win+1 必须与 Cmd+1 判重复：got=%+v", goos, statuses[2])
			}
			if reg.registerCalls["Super+1"] != 1 || reg.count() != 1 {
				t.Fatalf("%s 下仅应向 Wails 注册 Super+1 一次：calls=%+v count=%d", goos, reg.registerCalls, reg.count())
			}
		}
	})

	t.Run("Plus与等号同物理键折叠查重", func(t *testing.T) {
		for _, goos := range []string{"darwin", "windows", "linux"} {
			mod := "Ctrl+Shift"
			if goos == "darwin" {
				mod = "Cmd"
			}
			reg := newFakeShortcutRegistrar()
			mgr := newHotkeyManager(goos, context.Background(), reg, nil)
			statuses := mgr.Sync([]settings.HotkeyBinding{
				{ID: "plus-key", Enabled: true, Accelerator: mod + "+Plus", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
				{ID: "eq-key", Enabled: true, Accelerator: mod + "+=", Action: model.SwitchRequest{TargetID: "pc2", GroupID: "desk"}},
			})
			if statuses[0].Status != HotkeyStatusActive {
				t.Fatalf("%s 下 %s+Plus 应激活：got=%+v", goos, mod, statuses[0])
			}
			if statuses[1].Status != HotkeyStatusConflict || !strings.Contains(statuses[1].Message, "plus-key") {
				t.Fatalf("%s 下 %s+= 必须与 %s+Plus 判重复：got=%+v", goos, mod, mod, statuses[1])
			}
			if statuses[0].Normalized != statuses[1].Normalized || !strings.HasSuffix(statuses[0].Normalized, "+=") {
				t.Fatalf("%s 下 Plus 与 = 应折叠为同一规范键：plus=%q eq=%q", goos, statuses[0].Normalized, statuses[1].Normalized)
			}
			if reg.count() != 1 {
				t.Fatalf("%s 下 Plus 与 = 仅允许注册 1 条：count=%d", goos, reg.count())
			}
		}
	})

	t.Run("单字符主键白名单收紧与合法ASCII放行", func(t *testing.T) {
		validKeys := []string{
			"a", "Z", "0", "9",
			"`", "-", "=", "[", "]", "\\", ";", "'", ",", ".", "/", "Plus",
		}
		for _, k := range validKeys {
			parsed, err := parseAndValidateHotkey("Ctrl+Alt+"+k, "windows")
			if err != nil {
				t.Errorf("合法 ASCII 主键 %q 应放行，却报错：%v", k, err)
			}
			if parsed.normalized == "" || parsed.wailsAccel == "" {
				t.Errorf("合法 ASCII 主键 %q 解析结果为空：%+v", k, parsed)
			}
		}

		invalidKeys := []string{
			"!", "@", "#", "$", "%", "^", "&", "*", "(", ")", "_",
			"{", "}", "|", ":", "\"", "<", ">", "?", "~",
		}
		for _, k := range invalidKeys {
			if got, err := parseAndValidateHotkey("Ctrl+Alt+"+k, "windows"); err == nil {
				t.Errorf("非白名单符号主键 %q 必须被拒绝，却解析为 %+v", k, got)
			}
		}
	})
}

// TestServiceHotkeyDispatcherLocalValidationLogsWarning 验证 维7-P2：
// 当热键切屏动作未指定 group_id 且 len(DisplayIDs) != 1（如多屏 ID 或多屏环境省略 display_ids）时，
// 必须本地早退返回明确错误并输出带完整上下文的 slog.Warn 日志。
func TestServiceHotkeyDispatcherLocalValidationLogsWarning(t *testing.T) {
	handler := &hotkeyTestLogHandler{min: slog.LevelDebug}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	lang, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeSwitchClient{
		cfg: config.Config{
			Version: config.CurrentVersion,
			Displays: []model.Display{
				{ID: "d1", Name: "主屏", Binding: &model.Binding{Path: "path-d1"}},
				{ID: "d2", Name: "副屏", Binding: &model.Binding{Path: "path-d2"}},
			},
			InputSchemes: []model.InputScheme{
				{ID: "dp1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15},
			},
			Targets: []model.Target{
				{ID: "pc1", Name: "工作站", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "dp1"}}},
			},
		},
		devices: []model.Device{
			{BackendID: "dev1", Identity: model.IdentityHints{Path: "path-d1"}},
			{BackendID: "dev2", Identity: model.IdentityHints{Path: "path-d2"}},
		},
		switched: make(chan model.SwitchRequest, 2),
	}
	svc := app.NewWithLanguage(func() (app.Client, error) { return client, nil }, lang)
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	dispatch := ServiceHotkeyDispatcher(svc)

	// 场景 1：len(DisplayIDs) == 2（非 1）本地早退并写 Warn。
	if err := dispatch(context.Background(), model.SwitchRequest{
		TargetID:   "pc1",
		DisplayIDs: []model.DisplayID{"d1", "d2"},
	}); err == nil {
		t.Fatal("多台 DisplayIDs 且无 GroupID 时应本地早退返错")
	}

	// 场景 2：多屏快照下省略 DisplayIDs 与 GroupID（len == 0 && len(Displays) == 2）本地早退并写 Warn。
	if err := dispatch(context.Background(), model.SwitchRequest{
		TargetID: "pc1",
	}); err == nil {
		t.Fatal("多屏环境下未指定 DisplayIDs 或 GroupID 时应本地早退返错")
	}

	if got := handler.countBy(slog.LevelWarn, "快捷键切屏动作缺少明确屏组或单台显示器"); got != 2 {
		t.Fatalf("应记录 2 条本地拦截 Warn 日志：got=%d", got)
	}
	select {
	case req := <-client.switched:
		t.Fatalf("本地拦截动作不应下发到后台客户端：%+v", req)
	default:
	}
}

type fakePauseTimerEntry struct {
	duration time.Duration
	fn       func()
	timer    *time.Timer
}

// TestHotkeyManagerPauseTTLRenewalResumeInvalidationAndLockFreeCallback 验证 Wave 1.4 热键 Pause TTL 闭环：
// 1. 首次 Pause 触发注销并挂载 120s TTL；
// 2. 重入 Pause 递增 pauseGen、停旧 timer 并续期完整 120s，且跳过重复 OS Unregister；
// 3. 过期旧 timer 回调静默失效；
// 4. 有效 timer 回调自动恢复并先完全释放 opMu，再于锁外执行 onAutoResume（回调内反调 Statuses/IsPaused/Pause 零死锁）；
// 5. Resume 主动停 timer 并递增 pauseGen，使在途旧 timer 回调静默失效不误触发 onAutoResume。
func TestHotkeyManagerPauseTTLRenewalResumeInvalidationAndLockFreeCallback(t *testing.T) {
	reg := newFakeShortcutRegistrar()
	mgr := newHotkeyManager("darwin", context.Background(), reg, nil)
	defer mgr.Close()

	var (
		timersMu sync.Mutex
		timers   []fakePauseTimerEntry
	)
	mgr.afterFunc = func(d time.Duration, fn func()) *time.Timer {
		// 使用超长真实 Timer 仅作为 Stop() 载体，绝不靠 wall-clock sleep 赌时序，由测试显式触发 fn。
		tm := time.AfterFunc(24*time.Hour, func() {})
		timersMu.Lock()
		timers = append(timers, fakePauseTimerEntry{duration: d, fn: fn, timer: tm})
		timersMu.Unlock()
		return tm
	}

	bindings := []settings.HotkeyBinding{
		{
			ID:          "hk1",
			Enabled:     true,
			Accelerator: "Cmd+Shift+1",
			Action:      model.SwitchRequest{TargetID: "pc1", GroupID: "desk"},
		},
	}
	mgr.Sync(bindings)
	if reg.count() != 1 {
		t.Fatalf("初始 Sync 应注册 1 条热键，got=%d", reg.count())
	}

	// 1. 首次 Pause：注销 1 次，挂载 120s timer #1
	mgr.Pause()
	if !mgr.IsPaused() {
		t.Fatal("Pause 后应处于暂挂态")
	}
	reg.mu.Lock()
	unregAfterFirst := reg.unregCalls["Cmd+Shift+1"]
	reg.mu.Unlock()
	if unregAfterFirst != 1 {
		t.Fatalf("首次 Pause 应调用 Unregister 1 次，got=%d", unregAfterFirst)
	}

	// 2. 重入 Pause：续期 120s timer #2，跳过重复 Unregister
	mgr.Pause()
	reg.mu.Lock()
	unregAfterSecond := reg.unregCalls["Cmd+Shift+1"]
	reg.mu.Unlock()
	if unregAfterSecond != 1 {
		t.Fatalf("重入 Pause 必须跳过重复 Unregister：before=%d after=%d", unregAfterFirst, unregAfterSecond)
	}

	timersMu.Lock()
	if len(timers) != 2 {
		timersMu.Unlock()
		t.Fatalf("两次 Pause 应挂载 2 个 timer：got=%d", len(timers))
	}
	if timers[0].duration != defaultHotkeyPauseTTL || timers[1].duration != defaultHotkeyPauseTTL {
		timersMu.Unlock()
		t.Fatalf("默认 Pause TTL 必须为 120s：got=%v, %v", timers[0].duration, timers[1].duration)
	}
	staleFn := timers[0].fn
	activeFn := timers[1].fn
	timersMu.Unlock()

	var autoResumeCalls atomic.Int32
	reenteredPauseDone := make(chan struct{})
	mgr.SetOnAutoResume(func() {
		autoResumeCalls.Add(1)
		// 锁外回调强校验：反调 Statuses()、IsPaused() 与 Pause()（争抢 opMu）必须零 AB-BA 死锁
		if mgr.IsPaused() {
			t.Errorf("onAutoResume 触发时 IsPaused 应为 false")
		}
		if len(mgr.Statuses()) != 1 {
			t.Errorf("onAutoResume 触发时应恢复 1 条热键状态")
		}
		mgr.Pause()
		close(reenteredPauseDone)
	})

	// 3. 触发已过期 timer #1 回调：必须静默失效
	staleFn()
	if !mgr.IsPaused() || autoResumeCalls.Load() != 0 || reg.count() != 0 {
		t.Fatalf("过期 pauseGen 回调不应恢复或触发 onAutoResume：paused=%v calls=%d reg=%d",
			mgr.IsPaused(), autoResumeCalls.Load(), reg.count())
	}

	// 4. 触发有效 timer #2 回调：自动恢复、重新注册并锁外执行 onAutoResume（含重入 Pause）
	done := make(chan struct{})
	go func() {
		activeFn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("TTL 自动恢复回调中反调 Pause() 发生死锁")
	}
	select {
	case <-reenteredPauseDone:
	default:
		t.Fatal("onAutoResume 回调未执行")
	}
	if autoResumeCalls.Load() != 1 {
		t.Fatalf("onAutoResume 应恰好触发 1 次：got=%d", autoResumeCalls.Load())
	}

	// 5. Resume 主动取消第 3 个 timer（由 onAutoResume 内反调 Pause 挂载），随后即使旧回调晚到也不误触发
	timersMu.Lock()
	if len(timers) != 3 {
		timersMu.Unlock()
		t.Fatalf("onAutoResume 反调 Pause 后应挂载第 3 个 timer：got=%d", len(timers))
	}
	thirdFn := timers[2].fn
	timersMu.Unlock()

	mgr.Resume()
	if mgr.IsPaused() || reg.count() != 1 {
		t.Fatalf("Resume 后应恢复注册：paused=%v reg=%d", mgr.IsPaused(), reg.count())
	}
	thirdFn()
	if autoResumeCalls.Load() != 1 {
		t.Fatalf("Resume 后过期 timer 回调不得再次触发 onAutoResume：got=%d", autoResumeCalls.Load())
	}
}

// TestHotkeyManagerCloseDuringBlockedOpMuWithActivePauseTimer 验证持 opMu 阻塞且存在活跃 pauseTimer 时，
// Close() 严禁调用 opMu.Lock() 造成死锁，能立即返回并作废 timer，最终由 unlockOp 兜底释放。
func TestHotkeyManagerCloseDuringBlockedOpMuWithActivePauseTimer(t *testing.T) {
	reg := newBlockingShortcutRegistrar()

	mgr := newHotkeyManager("darwin", context.Background(), reg, nil)
	var capturedFn func()
	var capturedMu sync.Mutex
	mgr.afterFunc = func(_ time.Duration, fn func()) *time.Timer {
		capturedMu.Lock()
		capturedFn = fn
		capturedMu.Unlock()
		return time.AfterFunc(24*time.Hour, func() {})
	}
	var autoResumed atomic.Int32
	mgr.SetOnAutoResume(func() {
		autoResumed.Add(1)
	})

	// 先 Pause 挂载 pauseTimer，随后 Resume 将持 opMu 阻塞在 Register 中
	mgr.Sync([]settings.HotkeyBinding{
		{ID: "hk1", Enabled: true, Accelerator: "Cmd+Shift+1", Action: model.SwitchRequest{TargetID: "pc1", GroupID: "desk"}},
	})
	mgr.Pause()

	entered, release := reg.armRegisterBlock()
	resumeDone := make(chan struct{})
	go func() {
		mgr.Resume()
		close(resumeDone)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("Resume 未进入阻塞的 Register")
	}

	// opMu 正被阻塞占用时并发调用 Close()：必须立即返回，绝不死锁超时
	closeDone := make(chan struct{})
	go func() {
		mgr.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(500 * time.Millisecond):
		release()
		t.Fatal("Close() 在 opMu 被阻塞时发生死锁超时")
	}

	release()
	select {
	case <-resumeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("放行后 Resume 未及时退出")
	}

	// 即使旧 timer 回调在 Close 后晚到，也必须静默失效
	capturedMu.Lock()
	fn := capturedFn
	capturedMu.Unlock()
	if fn != nil {
		fn()
	}
	if autoResumed.Load() != 0 {
		t.Fatalf("Close 后旧 timer 回调不得触发 onAutoResume：got=%d", autoResumed.Load())
	}
	reg.mu.Lock()
	gotUnregAll := reg.unregAllCalls
	reg.mu.Unlock()
	if gotUnregAll != 1 {
		t.Fatalf("退出时必须经 unlockOp 兜底调用 UnregisterAll 1 次：got=%d", gotUnregAll)
	}
}
