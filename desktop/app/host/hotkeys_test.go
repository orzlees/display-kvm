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
