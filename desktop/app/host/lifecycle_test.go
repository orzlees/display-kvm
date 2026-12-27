package host

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/tray"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestLaunchOptionsKeepManualWindowAndLoginStartSilent(t *testing.T) {
	for _, tt := range []struct {
		name   string
		args   []string
		hidden bool
		policy application.ActivationPolicy
	}{
		{"manual", []string{"DisplayKVM"}, false, application.ActivationPolicyRegular},
		{"login", []string{"DisplayKVM", "--login-start"}, true, application.ActivationPolicyAccessory},
		{"other arguments", []string{"DisplayKVM", "--other"}, false, application.ActivationPolicyRegular},
		{"argument terminator", []string{"DisplayKVM", "--", "--login-start"}, false, application.ActivationPolicyRegular},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options, window := launchOptions(tt.args, func() { t.Fatal("启动选项不能主动显示窗口") })
			if window.Hidden != tt.hidden || options.Mac.ActivationPolicy != tt.policy {
				t.Fatalf("启动模式错误：hidden=%v, policy=%v", window.Hidden, options.Mac.ActivationPolicy)
			}
			if options.Mac.ApplicationShouldTerminateAfterLastWindowClosed {
				t.Fatal("关闭主窗口不应结束 GUI")
			}
		})
	}
}

func TestWindowLifecycleRepeatedCloseAndRestoreRetainsWindow(t *testing.T) {
	visible, focused, destroyed := true, true, false
	lifecycle := windowLifecycle{
		showWindow: func() { visible, focused = true, true },
		hideWindow: func() { visible, focused = false, false },
		quitApp:    func() { destroyed = true },
	}
	for range 3 {
		event := application.NewWindowEvent()
		lifecycle.closeWindow(event)
		if !event.IsCancelled() || visible || focused || destroyed {
			t.Fatalf("关闭应取消销毁并隐藏：cancelled=%v visible=%v focused=%v destroyed=%v", event.IsCancelled(), visible, focused, destroyed)
		}
		lifecycle.restore()
		if !visible || !focused || destroyed {
			t.Fatalf("恢复应显示并聚焦保留的窗口：visible=%v focused=%v destroyed=%v", visible, focused, destroyed)
		}
	}
}

func TestWindowLifecycleQuitBypassesHideAndRejectsLateRestore(t *testing.T) {
	visible, running := true, true
	lifecycle := windowLifecycle{
		showWindow: func() { visible = true },
		hideWindow: func() { t.Fatal("显式退出后的关闭事件不能转成隐藏") },
		quitApp:    func() { visible, running = false, false },
	}
	lifecycle.quit()
	event := application.NewWindowEvent()
	lifecycle.closeWindow(event)
	lifecycle.restore()
	if event.IsCancelled() || visible || running {
		t.Fatalf("退出后不能阻止关闭或恢复窗口：cancelled=%v visible=%v running=%v", event.IsCancelled(), visible, running)
	}
}

func TestSingleInstanceManualLaunchRestoresAndLoginLaunchStaysSilent(t *testing.T) {
	var uniqueID string
	for _, initialArgs := range [][]string{{"DisplayKVM"}, {"DisplayKVM", "--login-start"}} {
		visible, focused := false, false
		lifecycle := windowLifecycle{showWindow: func() { visible, focused = true, true }}
		options, _ := launchOptions(initialArgs, lifecycle.restore)
		if options.SingleInstance == nil || options.SingleInstance.UniqueID == "" {
			t.Fatal("两种启动形式均必须启用单实例")
		}
		if uniqueID != "" && uniqueID != options.SingleInstance.UniqueID {
			t.Fatal("手动与登录启动必须共用同一实例标识")
		}
		uniqueID = options.SingleInstance.UniqueID
		options.SingleInstance.OnSecondInstanceLaunch(application.SecondInstanceData{Args: []string{"DisplayKVM", "--login-start"}})
		if visible || focused {
			t.Fatal("第二次登录启动请求不能显示或聚焦既有窗口")
		}
		options.SingleInstance.OnSecondInstanceLaunch(application.SecondInstanceData{Args: []string{"DisplayKVM"}})
		if !visible || !focused {
			t.Fatal("手动再次打开必须恢复既有窗口")
		}
	}
}

func TestStartupSettingsRestoresHiddenWindowAtLocalRoute(t *testing.T) {
	route, visible, focused := "/", true, true
	lifecycle := windowLifecycle{
		showWindow:     func() { visible, focused = true, true },
		hideWindow:     func() { visible, focused = false, false },
		navigateWindow: func(path string) { route = path },
	}
	event := application.NewWindowEvent()
	lifecycle.closeWindow(event)
	if visible || !event.IsCancelled() {
		t.Fatal("关闭应保留并隐藏既有窗口")
	}
	lifecycle.openStartupSettings()
	if route != "/startup/" || !visible || !focused {
		t.Fatalf("启动设置应在既有窗口显示并聚焦：route=%q visible=%v focused=%v", route, visible, focused)
	}
	lifecycle.closeWindow(application.NewWindowEvent())
	lifecycle.restore()
	if route != "/startup/" || !visible || !focused {
		t.Fatal("打开启动设置后，普通关闭与恢复仍应保留当前页面")
	}
}

func TestStartupSettingsRejectsNavigationAfterQuit(t *testing.T) {
	route, visible := "/", false
	lifecycle := windowLifecycle{
		showWindow:     func() { visible = true },
		navigateWindow: func(path string) { route = path },
		quitApp:        func() {},
	}
	lifecycle.quit()
	lifecycle.openStartupSettings()
	if route != "/" || visible {
		t.Fatalf("退出后的迟到菜单动作不能导航或恢复：route=%q visible=%v", route, visible)
	}
}

func TestWindowLifecycleLoginStartRestorePromotesBeforeUnMinimiseAndShow(t *testing.T) {
	origPromote := promoteRegularActivationPolicy
	t.Cleanup(func() { promoteRegularActivationPolicy = origPromote })

	t.Run("login-start首次恢复先升级Regular再反最小化与显示且不重入", func(t *testing.T) {
		var mu sync.Mutex
		var steps []string
		minimised := true
		promoteRegularActivationPolicy = func() {
			mu.Lock()
			steps = append(steps, "promote")
			mu.Unlock()
		}
		lifecycle := windowLifecycle{
			showWindow: buildShowWindow(
				true,
				func() bool { return minimised },
				func() {
					mu.Lock()
					steps = append(steps, "unminimise")
					mu.Unlock()
					minimised = false
				},
				func() {
					mu.Lock()
					steps = append(steps, "show_focus")
					mu.Unlock()
				},
			),
		}

		lifecycle.restore()
		wantFirst := []string{"promote", "unminimise", "show_focus"}
		if !reflect.DeepEqual(steps, wantFirst) {
			t.Fatalf("--login-start 首次恢复顺序错误：got=%v want=%v", steps, wantFirst)
		}

		// 二次最小化再恢复，不得重入 promoteRegularActivationPolicy。
		steps = nil
		minimised = true
		lifecycle.restore()
		wantSecond := []string{"unminimise", "show_focus"}
		if !reflect.DeepEqual(steps, wantSecond) {
			t.Fatalf("重复恢复不得再次升级激活策略：got=%v want=%v", steps, wantSecond)
		}

		// 非最小化窗口恢复不应调用 UnMinimise。
		steps = nil
		minimised = false
		lifecycle.restore()
		wantThird := []string{"show_focus"}
		if !reflect.DeepEqual(steps, wantThird) {
			t.Fatalf("非最小化窗口恢复不应调用 UnMinimise：got=%v want=%v", steps, wantThird)
		}
	})

	t.Run("非login-start启动恢复不触发激活策略升级但仍反最小化", func(t *testing.T) {
		var steps []string
		promoteRegularActivationPolicy = func() {
			steps = append(steps, "promote")
		}
		lifecycle := windowLifecycle{
			showWindow: buildShowWindow(
				false,
				func() bool { return true },
				func() { steps = append(steps, "unminimise") },
				func() { steps = append(steps, "show_focus") },
			),
		}

		lifecycle.restore()
		want := []string{"unminimise", "show_focus"}
		if !reflect.DeepEqual(steps, want) {
			t.Fatalf("非 --login-start 恢复不应升级激活策略：got=%v want=%v", steps, want)
		}
	})

	t.Run("并发首次恢复仅升级一次激活策略", func(t *testing.T) {
		var promotes atomic.Int32
		var shows atomic.Int32
		promoteRegularActivationPolicy = func() { promotes.Add(1) }
		lifecycle := windowLifecycle{
			showWindow: buildShowWindow(
				true,
				func() bool { return false },
				nil,
				func() { shows.Add(1) },
			),
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lifecycle.restore()
			}()
		}
		wg.Wait()
		if promotes.Load() != 1 || shows.Load() != 8 {
			t.Fatalf("并发恢复应精确升级一次激活策略：promotes=%d shows=%d", promotes.Load(), shows.Load())
		}
	})
}

type hostTestLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *hostTestLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *hostTestLogHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, rec.Clone())
	h.mu.Unlock()
	return nil
}
func (h *hostTestLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *hostTestLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *hostTestLogHandler) debugCount(substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == slog.LevelDebug && strings.Contains(r.Message, substr) {
			n++
		}
	}
	return n
}

func TestWindowLifecycleTraySingleFlightDropsDuplicateDaemonActions(t *testing.T) {
	logs := &hostTestLogHandler{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	started := make(chan string, 8)
	release := make(chan struct{})
	showDone := make(chan struct{}, 1)
	var daemonCalls atomic.Int32
	var errorCalls atomic.Int32
	failNext := atomic.Bool{}

	activate := newTrayEntryActivator(
		context.Background(),
		func(_ context.Context, entry tray.Entry) error {
			if isTrayDaemonAction(entry.Kind) {
				daemonCalls.Add(1)
				started <- entry.Kind
				if failNext.Load() {
					return errors.New("boom")
				}
				<-release
				return nil
			}
			if entry.Kind == "show" {
				showDone <- struct{}{}
			}
			return nil
		},
		func(tray.Entry, error) {
			errorCalls.Add(1)
		},
	)

	// 首次点击 start_daemon 进入执行并阻塞在 release。
	activate(tray.Entry{Kind: "start_daemon"})
	select {
	case kind := <-started:
		if kind != "start_daemon" {
			t.Fatalf("首个执行动作应为 start_daemon：got=%q", kind)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("首个 start_daemon 未启动")
	}

	// 在途阻塞期间，连点 start_daemon/stop_daemon/connect/refresh 必须立即被单飞门禁丢弃。
	for _, dup := range []string{"start_daemon", "stop_daemon", "connect", "refresh", "start_daemon"} {
		activate(tray.Entry{Kind: dup})
	}

	// 普通 UI 动作（如 show）不能被后台启停单飞门禁阻塞。
	activate(tray.Entry{Kind: "show"})
	select {
	case <-showDone:
	case <-time.After(2 * time.Second):
		t.Fatal("show 动作不应被后台单飞门禁阻塞")
	}

	if daemonCalls.Load() != 1 {
		t.Fatalf("首调未结束前不得并发放行重复启停/连接/刷新：calls=%d", daemonCalls.Load())
	}
	if logs.debugCount("忽略重复点击") < 5 {
		t.Fatalf("被单飞门禁丢弃的连点必须记录 slog.Debug：got=%d", logs.debugCount("忽略重复点击"))
	}

	// 释放首调后门禁自动解除，验证 refresh 连点同样被单飞拦截且不误触发 onError 弹窗。
	close(release)
	refreshDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(refreshDeadline) {
		activate(tray.Entry{Kind: "refresh"})
		select {
		case kind := <-started:
			if kind != "refresh" {
				t.Fatalf("释放后预期执行 refresh：got=%q", kind)
			}
			goto duringRefresh
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("首调结束后单飞门禁未释放，refresh 未执行")

duringRefresh:
	// release 已关闭，改用阻塞通道重测 refresh 连点场景：通过新激活器断言并发 refresh 零重入且零 onError。
	refreshStarted := make(chan struct{}, 2)
	refreshRelease := make(chan struct{})
	var refreshCalls atomic.Int32
	var refreshErrors atomic.Int32
	activateRefresh := newTrayEntryActivator(
		context.Background(),
		func(_ context.Context, entry tray.Entry) error {
			if entry.Kind == "refresh" {
				refreshCalls.Add(1)
				refreshStarted <- struct{}{}
				<-refreshRelease
			}
			return nil
		},
		func(tray.Entry, error) {
			refreshErrors.Add(1)
		},
	)
	activateRefresh(tray.Entry{Kind: "refresh"})
	select {
	case <-refreshStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("首个 refresh 未启动")
	}
	for range 3 {
		activateRefresh(tray.Entry{Kind: "refresh"})
	}
	close(refreshRelease)
	if refreshCalls.Load() != 1 || refreshErrors.Load() != 0 {
		t.Fatalf("并发 refresh 必须被单飞拦截且不得触发 onError：calls=%d errors=%d", refreshCalls.Load(), refreshErrors.Load())
	}

	// 继续验证失败返回后单飞门禁不泄漏锁。
	failNext.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		activate(tray.Entry{Kind: "stop_daemon"})
		select {
		case kind := <-started:
			if kind != "stop_daemon" {
				t.Fatalf("释放后动作应为 stop_daemon：got=%q", kind)
			}
			goto afterStop
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("refresh 结束后单飞门禁未释放，stop_daemon 未执行")

afterStop:
	// 等待失败回调触发并确认下一次 connect 仍可执行（失败不泄漏锁）。
	errDeadline := time.Now().Add(2 * time.Second)
	for errorCalls.Load() == 0 && time.Now().Before(errDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if errorCalls.Load() != 1 {
		t.Fatalf("托盘动作失败应触发 onError 回调：calls=%d", errorCalls.Load())
	}

	connectDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(connectDeadline) {
		activate(tray.Entry{Kind: "connect"})
		select {
		case kind := <-started:
			if kind != "connect" {
				t.Fatalf("预期执行 connect：got=%q", kind)
			}
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("失败返回后单飞门禁未释放，connect 无法执行")
}

func TestNavigateWindowEmitsEventAndRespectsCancel(t *testing.T) {
	t.Run("正常发射desktop:navigate与JSON负载", func(t *testing.T) {
		var gotName string
		var gotPayload any
		var calls int
		nav := buildNavigateWindowFunc(context.Background(), func(name string, payload any) {
			calls++
			gotName = name
			gotPayload = payload
		})
		nav("/startup/")
		if calls != 1 {
			t.Fatalf("应精确发射 1 次导航事件：calls=%d", calls)
		}
		if gotName != EventDesktopNavigate {
			t.Fatalf("事件名不匹配：got=%q want=%q", gotName, EventDesktopNavigate)
		}
		if EventDesktopNavigate != "desktop:navigate" {
			t.Fatalf("事件常量值不匹配：got=%q want=%q", EventDesktopNavigate, "desktop:navigate")
		}
		want := NavigateEventPayload{Route: "/startup/"}
		if gotPayload != want {
			t.Fatalf("事件负载不匹配：got=%#v want=%#v", gotPayload, want)
		}
		raw, err := json.Marshal(gotPayload)
		if err != nil {
			t.Fatalf("序列化负载失败：%v", err)
		}
		if string(raw) != `{"route":"/startup/"}` {
			t.Fatalf("JSON 契约不匹配：got=%s", raw)
		}
	})

	t.Run("context取消后不再发射", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		nav := buildNavigateWindowFunc(ctx, func(string, any) { calls++ })
		cancel()
		nav("/startup/")
		if calls != 0 {
			t.Fatalf("context 取消后不应发射导航事件：calls=%d", calls)
		}
	})

	t.Run("空route不发射且emit为nil不panic", func(t *testing.T) {
		calls := 0
		nav := buildNavigateWindowFunc(context.Background(), func(string, any) { calls++ })
		nav("")
		if calls != 0 {
			t.Fatalf("空 route 不应发射导航事件：calls=%d", calls)
		}

		nilEmit := buildNavigateWindowFunc(context.Background(), nil)
		nilEmit("/startup/")

		nilCtxCalls := 0
		nilCtx := buildNavigateWindowFunc(nil, func(name string, payload any) { //nolint:staticcheck // SA1012: 刻意验证 nil context 防御分支
			nilCtxCalls++
			if name != EventDesktopNavigate || payload != (NavigateEventPayload{Route: "/startup/"}) {
				t.Fatalf("nil context 发射内容错误：name=%q payload=%#v", name, payload)
			}
		})
		nilCtx("/startup/")
		if nilCtxCalls != 1 {
			t.Fatalf("nil context 时仍应允许正常发射：calls=%d", nilCtxCalls)
		}
	})
}
