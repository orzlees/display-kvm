package host

import (
	"context"
	"errors"
	"strings"
	"sync"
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
