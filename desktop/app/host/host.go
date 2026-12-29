// Package host隔离Wails原生宿主；纯Go处理器和测试均不导入此包。
package host

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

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
	if opts.Language == nil {
		return fmt.Errorf("桌面语言管理器未初始化")
	}
	language := opts.Language
	bridge := opts.Bridge
	theme := opts.Theme
	if theme == nil {
		theme = NewThemeManager(ThemeSystem)
	}
	hotkeys := opts.Hotkeys
	if hotkeys == nil {
		hotkeys = NewHotkeyManager(nil)
	}

	service := app.NewWithLanguage(func() (app.Client, error) { return coreclient.Connect("") }, language)
	defer service.Close()
	if err := service.SetAppearance(theme.Theme()); err != nil {
		slog.Warn("初始化同步桌面主题外观至服务失败", "theme", theme.Theme(), "error", err)
	}
	if bridge != nil {
		bridge.SetLanguage(language)
	}
	hotkeys.SetDispatcher(ServiceHotkeyDispatcher(service))

	var rootHandler http.Handler
	if opts.RootHandler != nil {
		rootHandler = opts.RootHandler(service)
		if rootHandler == nil {
			return fmt.Errorf("桌面根处理器初始化失败")
		}
	} else {
		mux := http.NewServeMux()
		for _, page := range opts.Pages {
			if page.Handler != nil {
				mux.Handle(page.Route, page.Handler(service))
			}
			if page.Resources != nil {
				mux.Handle(page.ResourcePath, http.StripPrefix(page.ResourcePath, http.FileServerFS(page.Resources)))
			}
		}
		// Wails 保留自身 /wails 路由；内嵌处理器提供 runtime.js 和页面资源。
		// 不调用 ListenAndServe，不新增端口，更不能把这个路由当成后台连接。
		if opts.Assets != nil {
			mux.Handle("/", application.BundledAssetFileServer(opts.Assets))
		}
		rootHandler = mux
	}

	parentCtx := opts.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	lifecycle := &windowLifecycle{}
	show := func() {
		application.InvokeAsync(func() {
			if ctx.Err() == nil {
				lifecycle.restore()
			}
		})
	}
	loginStart := isLoginStart(os.Args)
	options, windowOptions := launchOptionsForPlatform(os.Args, show, runtime.GOOS, theme)
	applyLanguageOptions(&options, &windowOptions, language.Snapshot())
	options.Assets = application.AssetOptions{Handler: rootHandler}
	native := application.New(options)
	if opts.Events != nil {
		opts.Events.bind(func(name string, payload any) {
			if ctx.Err() == nil {
				native.Event.Emit(name, payload)
			}
		})
	}
	window := native.Window.NewWithOptions(windowOptions)
	lifecycle.showWindow = buildShowWindow(loginStart, window.IsMinimised, window.UnMinimise, func() { window.Show().Focus() })
	lifecycle.hideWindow = func() { window.Hide() }
	// 改用 desktop:navigate 事件交由前端路由处理（配合脏草稿拦截），避免 window.SetURL 触发整页硬刷新丢草稿；
	// 窗口显示与聚焦仍由 lifecycle.openStartupSettings() 独立调用 restore() 完成。
	lifecycle.navigateWindow = buildNavigateWindowFunc(ctx, func(name string, payload any) {
		native.Event.Emit(name, payload)
	})
	lifecycle.quitApp = native.Quit
	window.RegisterHook(events.Common.WindowClosing, lifecycle.closeWindow)

	theme.bind(
		func(colour application.RGBA) {
			application.InvokeAsync(func() {
				if ctx.Err() == nil {
					window.SetBackgroundColour(colour)
				}
			})
		},
		func(state ThemeState) {
			dispatchHostThemeChange(ctx, state, opts.OnThemeChange, func(name string, payload any) {
				native.Event.Emit(name, payload)
			})
		},
	)
	hotkeys.SetOnStatusChange(func(statuses []HotkeyStatus) {
		if ctx.Err() != nil {
			return
		}
		if opts.OnHotkeyStatusChange != nil {
			opts.OnHotkeyStatusChange(statuses)
			return
		}
		native.Event.Emit(EventDesktopHotkeys, statuses)
	})
	hotkeys.SetOnAutoResume(func() {
		if ctx.Err() != nil {
			return
		}
		statuses := hotkeys.Statuses()
		if opts.OnHotkeyAutoResume != nil {
			opts.OnHotkeyAutoResume(statuses)
			return
		}
		native.Event.Emit(EventDesktopHotkeys, statuses)
		native.Event.Emit(EventDesktopHotkeysPaused, map[string]any{
			"paused": false,
			"reason": "ttl_expired",
		})
	})

	native.OnShutdown(func() {
		slog.Info("桌面宿主开始执行关闭清理")
		hotkeys.Close()
		if opts.OnShutdown != nil {
			opts.OnShutdown()
		}
		lifecycle.quitting.Store(true)
		cancel()
		service.Close()
	})
	if runtime.GOOS == "darwin" {
		// Wails默认reopen只Show；由同一恢复入口补上Focus，并取消默认监听，
		// 确保Dock、Finder或Spotlight再次打开时仍使用唯一的既有窗口。
		native.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(event *application.ApplicationEvent) {
			event.Cancel()
			show()
		})
	}
	actions := tray.NewWithLanguage(service, show, func() { application.InvokeAsync(lifecycle.quit) }, language)
	actions.SetStartupAction(func() {
		application.InvokeAsync(func() {
			if ctx.Err() == nil {
				lifecycle.openStartupSettings()
			}
		})
	})
	if opts.DaemonLauncher != nil {
		launcher := opts.DaemonLauncher
		actions.SetDaemonActions(
			func(actionCtx context.Context) error {
				startCtx, cancelStart := context.WithTimeout(actionCtx, 8*time.Second)
				defer cancelStart()
				return launcher.Start(startCtx, service)
			},
			func(actionCtx context.Context) error {
				stopCtx, cancelStop := context.WithTimeout(actionCtx, 8*time.Second)
				defer cancelStop()
				_, err := launcher.Stop(stopCtx, service)
				return err
			},
		)
	} else {
		actions.SetDaemonActions(nil, func(actionCtx context.Context) error {
			stopCtx, cancelStop := context.WithTimeout(actionCtx, 8*time.Second)
			defer cancelStop()
			_, err := service.StopDaemon(stopCtx)
			return err
		})
	}
	systemTray := native.SystemTray.New()
	catalog := language.Snapshot()
	systemTray.SetLabel(catalog.Text("tray.label", nil))
	systemTray.SetTooltip(catalog.Text("tray.tooltip", nil))
	applyTrayIcons(nativeTrayIconTarget{tray: systemTray}, runtime.GOOS)
	systemTray.OnClick(show)

	menu := application.NewMenu()
	activateEntry := newTrayEntryActivator(ctx, actions.Activate, func(tray.Entry, error) {
		show()
	})
	updateMenu := func() {
		// 复用菜单容器，让框架管理已显示旧项的生命周期；旧项即使晚到，仍由
		// service检查快照代际和当前忙碌状态，不能绕过窗口侧同一请求门禁。
		menu.Clear()
		populateNativeMenu(menu, actions.Menu(), activateEntry)
		systemTray.SetMenu(menu)
	}
	updateMenu()

	emitState := func() {
		if ctx.Err() != nil {
			return
		}
		if opts.OnStateSync != nil {
			opts.OnStateSync()
			return
		}
		native.Event.Emit(EventDesktopState, service.Snapshot())
	}

	// 窗口获得焦点时兜底同步最新状态与系统深浅外观，防止窗口隐藏期间错过事件。
	window.OnWindowEvent(events.Common.WindowFocus, func(*application.WindowEvent) {
		if ctx.Err() != nil {
			return
		}
		emitState()
		theme.SyncSystemTheme(native.Env.IsDarkMode(), false)
	})

	native.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) {
		if ctx.Err() != nil {
			return
		}
		theme.SyncSystemTheme(native.Env.IsDarkMode(), false)
	})

	languageUI := languageTarget{
		setWindowTitle: func(title string) { window.SetTitle(title) },
		setTrayLabel:   systemTray.SetLabel,
		setTrayTooltip: systemTray.SetTooltip,
		updateMenu:     updateMenu,
		emit:           func(catalog i18n.Catalog) { native.Event.Emit(EventDesktopLanguage, catalog) },
		execJS:         window.ExecJS,
	}
	applyLanguage := func(catalog i18n.Catalog) {
		if err := languageUI.apply(catalog); err != nil {
			slog.Warn("更新桌面语言通知失败", "locale", catalog.Locale, "error", err)
			return
		}
		slog.Debug("已同步桌面宿主界面语言", "locale", catalog.Locale)
	}
	// v3.1.0没有托盘可用性回执。创建菜单不代表系统实际显示了图标，因此不
	// AttachWindow；手动启动保留Dock与主窗口，登录启动保留reopen和单实例
	// 恢复作为备份。菜单栏真实可见性仍须人工观察，不能据此取消关闭驻留。
	native.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		slog.Info("桌面宿主应用启动就绪",
			"platform", runtime.GOOS,
			"initial_hotkeys", len(opts.InitialHotkeys),
			"theme", theme.Theme(),
		)
		if bridge != nil {
			bridge.bindNative(ctx, native, window)
		}
		// 启动就绪后立即同步一次系统深浅外观，确保“跟随系统”模式底色与当前系统一致。
		theme.SyncSystemTheme(native.Env.IsDarkMode(), true)
		application.InvokeAsync(func() {
			if ctx.Err() == nil {
				applyLanguage(language.Snapshot())
			}
		})
		hotkeys.Bind(ctx, native.GlobalShortcut)
		if len(opts.InitialHotkeys) > 0 {
			hotkeys.Sync(opts.InitialHotkeys)
		}
		emitState()
		// 通过多播 SubscribeChanges 独立接收服务与语言更新，避免与 api.Server.watchChanges 争抢单缓冲 Changes()。
		// 退订清理绑定在 startHostChangesWatcher 的长期监听协程 defer 内，避免 ApplicationStarted 返回即退订。
		startHostChangesWatcher(ctx, service.SubscribeChanges, language, application.InvokeAsync, func() {
			updateMenu()
			// 若已通过 EventBridge 接入统一 API Server，则由 API Server 统一向 Wails 与 SSE 推送
			// 完整工作台快照（避免同一次变更向 Wails 发送两种不同结构的 desktop:state 事件）。
			if opts.Events == nil {
				emitState()
			}
		}, applyLanguage)
		go func() {
			// 首次连接附加有界超时，避免后台 IPC 异常悬挂导致启动探测协程永久阻塞。
			reconnCtx, cancelReconn := context.WithTimeout(ctx, 5*time.Second)
			err := service.Reconnect(reconnCtx)
			cancelReconn()
			if err != nil {
				slog.Warn("首次连接桌面后台失败", "error", err)
				if opts.DaemonLauncher != nil && ctx.Err() == nil {
					startCtx, cancelStart := context.WithTimeout(ctx, 8*time.Second)
					defer cancelStart()
					if startErr := opts.DaemonLauncher.Start(startCtx, service); startErr != nil {
						slog.Warn("自动拉起随包 displaykvmd 后台失败，保持离线可用", "error", startErr)
					} else {
						slog.Info("已自动拉起并连接随包 displaykvmd 后台")
					}
				}
				return
			}
			slog.Info("首次连接桌面后台成功")
		}()
	})
	return native.Run()
}

// buildNavigateWindowFunc 构造基于 Wails 事件总线的站内导航回调，替代 window.SetURL(route)。
// 边界：若冷启动极早期前端监听尚未挂载即点击托盘「设置…」，本次导航事件可能未被接收，但窗口唤醒不受影响。
func buildNavigateWindowFunc(ctx context.Context, emit func(name string, payload any)) func(string) {
	return func(route string) {
		if (ctx != nil && ctx.Err() != nil) || emit == nil || route == "" {
			return
		}
		emit(EventDesktopNavigate, NavigateEventPayload{Route: route})
	}
}

// dispatchHostThemeChange 统一分发主题状态变更：若上层注入了 OnThemeChange（负责 SSE+Wails 双发）
// 则直接交由上层并立即返回，避免再次触发 native.Event.Emit 导致 Wails 端重复收帧。
func dispatchHostThemeChange(ctx context.Context, state ThemeState, onThemeChange func(ThemeState), emitNative func(string, any)) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	if onThemeChange != nil {
		onThemeChange(state)
		return
	}
	if emitNative != nil {
		emitNative(EventDesktopTheme, state)
	}
}

func isTrayDaemonAction(kind string) bool {
	switch kind {
	case "start_daemon", "stop_daemon", "connect", "refresh":
		return true
	default:
		return false
	}
}

// newTrayEntryActivator 构造托盘条目激活器，对 start_daemon/stop_daemon/connect/refresh
// 施加非阻塞 atomic.Bool 单飞门禁，防止用户连点并发启停后台、重复连接或连点刷新误报忙态弹窗。
func newTrayEntryActivator(
	ctx context.Context,
	activate func(context.Context, tray.Entry) error,
	onError func(tray.Entry, error),
) func(tray.Entry) {
	var inFlight atomic.Bool
	return func(entry tray.Entry) {
		singleFlight := isTrayDaemonAction(entry.Kind)
		if singleFlight && !inFlight.CompareAndSwap(false, true) {
			slog.Debug("已有托盘后台操作正在执行，忽略重复点击", "kind", entry.Kind)
			return
		}
		// 连接读取不能阻塞原生菜单回调；界面动作和后台等待都归同一GUI生命周期。
		go func() {
			if singleFlight {
				defer inFlight.Store(false)
			}
			if activate == nil {
				return
			}
			if err := activate(ctx, entry); err != nil {
				slog.Warn("执行托盘操作失败", "kind", entry.Kind, "error", err)
				if onError != nil {
					onError(entry, err)
				}
			}
		}()
	}
}

type nativeTrayIconTarget struct {
	tray *application.SystemTray
}

func (t nativeTrayIconTarget) SetTemplateIcon(icon []byte) { t.tray.SetTemplateIcon(icon) }
func (t nativeTrayIconTarget) SetIcon(icon []byte)         { t.tray.SetIcon(icon) }
func (t nativeTrayIconTarget) SetDarkModeIcon(icon []byte) { t.tray.SetDarkModeIcon(icon) }

// populateNativeMenu 将分层托盘模型递归映射为 Wails 原生菜单及子菜单。
func populateNativeMenu(menu *application.Menu, entries []tray.Entry, onActivate func(tray.Entry)) {
	for _, entry := range entries {
		switch entry.Kind {
		case "separator":
			menu.AddSeparator()
		case "submenu":
			sub := menu.AddSubmenu(entry.Label)
			populateNativeMenu(sub, entry.Children, onActivate)
		case "status":
			menu.Add(entry.Label).SetEnabled(false)
		default:
			item := menu.Add(entry.Label).SetEnabled(entry.Enabled)
			if onActivate != nil {
				item.OnClick(func(*application.Context) {
					onActivate(entry)
				})
			}
		}
	}
}
