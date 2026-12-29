// Package host隔离Wails原生宿主；纯Go处理器和测试均不导入此包。
package host

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"runtime"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/tray"
	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	EventDesktopState         = "desktop:state"
	EventDesktopLanguage      = "desktop:language"
	EventDesktopTheme         = "desktop:theme"
	EventDesktopHotkeys       = "desktop:hotkeys"
	EventDesktopHotkeysPaused = "desktop:hotkeys:paused"
	EventDesktopNavigate      = "desktop:navigate"
	EventDesktopUpdate        = "desktop:update"
)

// NavigateEventPayload 描述宿主向前端派发的站内路由导航事件负载。
type NavigateEventPayload struct {
	Route string `json:"route"`
}

// EventBridge 在构造 RootHandler 时即可注入上层 API，待 Wails 原生应用创建后绑定至 native.Event.Emit。
type EventBridge struct {
	mu   sync.RWMutex
	emit func(name string, payload any)
}

func NewEventBridge() *EventBridge { return &EventBridge{} }

func (b *EventBridge) bind(emit func(name string, payload any)) {
	b.mu.Lock()
	b.emit = emit
	b.mu.Unlock()
}

// EmitEvent 线程安全地向 Wails 原生事件总线发送事件；宿主尚未就绪或已关闭时静默忽略。
func (b *EventBridge) EmitEvent(name string, payload any) {
	b.mu.RLock()
	emit := b.emit
	b.mu.RUnlock()
	if emit != nil {
		emit(name, payload)
	}
}

// Page供后续页面注册处理器和内嵌资源；处理器接收同一个service，不另建连接。
// Route、ResourcePath须各自使用独立前缀，避免未来页面争写main或覆盖手动入口。
type Page struct {
	Route        string
	Handler      func(*app.Service) http.Handler
	ResourcePath string
	Resources    fs.FS
}

// RuntimeOptions 描述新版原生宿主的完整装配参数；保留 Run(...) 兼容既有入口。
type RuntimeOptions struct {
	Context              context.Context
	Assets               fs.FS
	RootHandler          func(*app.Service) http.Handler
	Bridge               *StartupBridge
	Language             *i18n.Manager
	Theme                *ThemeManager
	Hotkeys              *HotkeyManager
	InitialHotkeys       []settings.HotkeyBinding
	Events               *EventBridge
	OnStateSync          func()
	OnThemeChange        func(ThemeState)
	OnHotkeyStatusChange func([]HotkeyStatus)
	OnHotkeyAutoResume   func([]HotkeyStatus)
	OnShutdown           func()
	DaemonLauncher       *DaemonLauncher
	UpdateBridge         *UpdateBridge
	Pages                []Page
}

func Run(assets fs.FS, bridge *StartupBridge, language *i18n.Manager, pages ...Page) error {
	return RunWithOptions(RuntimeOptions{
		Assets:   assets,
		Bridge:   bridge,
		Language: language,
		Pages:    pages,
	})
}

func RunWithOptions(opts RuntimeOptions) error {
	rt, err := initHostServices(opts)
	if err != nil {
		return err
	}
	defer rt.service.Close()
	defer rt.cancel()

	rt.setupMainWindow()
	rt.bindHostBridges()
	rt.setupTrayAndMenu()
	rt.bindLifecycleHooks()
	return rt.native.Run()
}

func initHostServices(opts RuntimeOptions) (*hostRuntime, error) {
	if opts.Language == nil {
		return nil, fmt.Errorf("桌面语言管理器未初始化")
	}
	theme := opts.Theme
	if theme == nil {
		theme = NewThemeManager(ThemeSystem)
	}
	hotkeys := opts.Hotkeys
	if hotkeys == nil {
		hotkeys = NewHotkeyManager(nil)
	}

	service := app.NewWithLanguage(func() (app.Client, error) { return coreclient.Connect("") }, opts.Language)
	if err := service.SetAppearance(theme.Theme()); err != nil {
		slog.Warn("初始化同步桌面主题外观至服务失败", "theme", theme.Theme(), "error", err)
	}
	if opts.Bridge != nil {
		opts.Bridge.SetLanguage(opts.Language)
	}
	hotkeys.SetDispatcher(ServiceHotkeyDispatcher(service))

	rootHandler, err := buildRootHandler(opts, service)
	if err != nil {
		service.Close()
		return nil, err
	}

	parentCtx := opts.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	lifecycle := &windowLifecycle{}
	show := func() {
		application.InvokeAsync(func() {
			if ctx.Err() == nil {
				lifecycle.restore()
			}
		})
	}
	return &hostRuntime{
		opts:        opts,
		language:    opts.Language,
		bridge:      opts.Bridge,
		theme:       theme,
		hotkeys:     hotkeys,
		service:     service,
		rootHandler: rootHandler,
		ctx:         ctx,
		cancel:      cancel,
		lifecycle:   lifecycle,
		show:        show,
	}, nil
}

func (rt *hostRuntime) setupTrayAndMenu() {
	service := rt.service
	actions := tray.NewWithLanguage(service, rt.show, func() { application.InvokeAsync(rt.lifecycle.quit) }, rt.language)
	actions.SetStartupAction(func() {
		application.InvokeAsync(func() {
			if rt.ctx.Err() == nil {
				rt.lifecycle.openStartupSettings()
			}
		})
	})
	rt.configureTrayDaemonActions(actions)

	rt.systemTray = rt.native.SystemTray.New()
	catalog := rt.language.Snapshot()
	rt.systemTray.SetLabel(catalog.Text("tray.label", nil))
	rt.systemTray.SetTooltip(catalog.Text("tray.tooltip", nil))
	applyTrayIcons(nativeTrayIconTarget{tray: rt.systemTray}, runtime.GOOS)
	rt.systemTray.OnClick(rt.show)

	menu := application.NewMenu()
	activateEntry := newTrayEntryActivator(rt.ctx, actions.Activate, func(tray.Entry, error) {
		rt.show()
	})
	rt.updateMenu = func() {
		// 复用菜单容器，让框架管理已显示旧项的生命周期；旧项即使晚到，仍由
		// service检查快照代际和当前忙碌状态，不能绕过窗口侧同一请求门禁。
		menu.Clear()
		populateNativeMenu(menu, actions.Menu(), activateEntry)
		rt.systemTray.SetMenu(menu)
	}
	rt.updateMenu()
	rt.setupStateAndLanguageBridges()
}

func (rt *hostRuntime) bindLifecycleHooks() {
	rt.native.OnShutdown(func() {
		slog.Info("桌面宿主开始执行关闭清理")
		rt.hotkeys.Close()
		if rt.opts.OnShutdown != nil {
			rt.opts.OnShutdown()
		}
		rt.lifecycle.quitting.Store(true)
		rt.cancel()
		rt.service.Close()
	})
	if runtime.GOOS == "darwin" {
		// Wails默认reopen只Show；由同一恢复入口补上Focus，并取消默认监听，
		// 确保Dock、Finder或Spotlight再次打开时仍使用唯一的既有窗口。
		rt.native.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(event *application.ApplicationEvent) {
			event.Cancel()
			rt.show()
		})
	}
	// 窗口获得焦点时兜底同步最新状态与系统深浅外观，防止窗口隐藏期间错过事件。
	rt.window.OnWindowEvent(events.Common.WindowFocus, func(*application.WindowEvent) {
		if rt.ctx.Err() != nil {
			return
		}
		rt.emitState()
		rt.theme.SyncSystemTheme(rt.native.Env.IsDarkMode(), false)
	})
	rt.native.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) {
		if rt.ctx.Err() != nil {
			return
		}
		rt.theme.SyncSystemTheme(rt.native.Env.IsDarkMode(), false)
	})
	// v3.1.0没有托盘可用性回执。创建菜单不代表系统实际显示了图标，因此不
	// AttachWindow；手动启动保留Dock与主窗口，登录启动保留reopen和单实例
	// 恢复作为备份。菜单栏真实可见性仍须人工观察，不能据此取消关闭驻留。
	rt.native.Event.OnApplicationEvent(events.Common.ApplicationStarted, rt.onApplicationStarted)
}
