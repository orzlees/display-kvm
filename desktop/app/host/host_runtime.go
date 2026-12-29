package host

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/tray"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type hostRuntime struct {
	opts          RuntimeOptions
	language      *i18n.Manager
	bridge        *StartupBridge
	theme         *ThemeManager
	hotkeys       *HotkeyManager
	service       *app.Service
	rootHandler   http.Handler
	ctx           context.Context
	cancel        context.CancelFunc
	lifecycle     *windowLifecycle
	show          func()
	native        *application.App
	window        *application.WebviewWindow
	systemTray    *application.SystemTray
	updateMenu    func()
	emitState     func()
	applyLanguage func(i18n.Catalog)
}

func buildRootHandler(opts RuntimeOptions, service *app.Service) (http.Handler, error) {
	if opts.RootHandler != nil {
		rootHandler := opts.RootHandler(service)
		if rootHandler == nil {
			return nil, fmt.Errorf("桌面根处理器初始化失败")
		}
		return rootHandler, nil
	}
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
	return mux, nil
}

func (rt *hostRuntime) setupMainWindow() {
	loginStart := isLoginStart(os.Args)
	options, windowOptions := launchOptionsForPlatform(os.Args, rt.show, runtime.GOOS, rt.theme)
	applyLanguageOptions(&options, &windowOptions, rt.language.Snapshot())
	options.Assets = application.AssetOptions{Handler: rt.rootHandler}
	rt.native = application.New(options)
	if rt.opts.Events != nil {
		rt.opts.Events.bind(func(name string, payload any) {
			if rt.ctx.Err() == nil {
				rt.native.Event.Emit(name, payload)
			}
		})
	}
	rt.window = rt.native.Window.NewWithOptions(windowOptions)
	rt.lifecycle.showWindow = buildShowWindow(loginStart, rt.window.IsMinimised, rt.window.UnMinimise, func() { rt.window.Show().Focus() })
	rt.lifecycle.hideWindow = func() { rt.window.Hide() }
	// 改用 desktop:navigate 事件交由前端路由处理（配合脏草稿拦截），避免 window.SetURL 触发整页硬刷新丢草稿；
	// 窗口显示与聚焦仍由 lifecycle.openStartupSettings() 独立调用 restore() 完成。
	rt.lifecycle.navigateWindow = buildNavigateWindowFunc(rt.ctx, func(name string, payload any) {
		rt.native.Event.Emit(name, payload)
	})
	rt.lifecycle.quitApp = rt.native.Quit
	if rt.opts.UpdateBridge != nil {
		rt.opts.UpdateBridge.bindQuit(func() { application.InvokeAsync(rt.lifecycle.quit) })
	}
	rt.window.RegisterHook(events.Common.WindowClosing, rt.lifecycle.closeWindow)
}

func (rt *hostRuntime) bindHostBridges() {
	rt.theme.bind(
		func(colour application.RGBA) {
			application.InvokeAsync(func() {
				if rt.ctx.Err() == nil {
					rt.window.SetBackgroundColour(colour)
				}
			})
		},
		func(state ThemeState) {
			dispatchHostThemeChange(rt.ctx, state, rt.opts.OnThemeChange, func(name string, payload any) {
				rt.native.Event.Emit(name, payload)
			})
		},
	)
	rt.hotkeys.SetOnStatusChange(func(statuses []HotkeyStatus) {
		if rt.ctx.Err() != nil {
			return
		}
		if rt.opts.OnHotkeyStatusChange != nil {
			rt.opts.OnHotkeyStatusChange(statuses)
			return
		}
		rt.native.Event.Emit(EventDesktopHotkeys, statuses)
	})
	rt.hotkeys.SetOnAutoResume(func() {
		if rt.ctx.Err() != nil {
			return
		}
		statuses := rt.hotkeys.Statuses()
		if rt.opts.OnHotkeyAutoResume != nil {
			rt.opts.OnHotkeyAutoResume(statuses)
			return
		}
		rt.native.Event.Emit(EventDesktopHotkeys, statuses)
		rt.native.Event.Emit(EventDesktopHotkeysPaused, map[string]any{
			"paused": false,
			"reason": "ttl_expired",
		})
	})
}

func (rt *hostRuntime) configureTrayDaemonActions(actions *tray.Controller) {
	if rt.opts.DaemonLauncher != nil {
		launcher := rt.opts.DaemonLauncher
		actions.SetDaemonActions(
			func(actionCtx context.Context) error {
				startCtx, cancelStart := context.WithTimeout(actionCtx, 8*time.Second)
				defer cancelStart()
				return launcher.Start(startCtx, rt.service)
			},
			func(actionCtx context.Context) error {
				stopCtx, cancelStop := context.WithTimeout(actionCtx, 8*time.Second)
				defer cancelStop()
				_, err := launcher.Stop(stopCtx, rt.service)
				return err
			},
		)
		return
	}
	actions.SetDaemonActions(nil, func(actionCtx context.Context) error {
		stopCtx, cancelStop := context.WithTimeout(actionCtx, 8*time.Second)
		defer cancelStop()
		_, err := rt.service.StopDaemon(stopCtx)
		return err
	})
}

func (rt *hostRuntime) setupStateAndLanguageBridges() {
	rt.emitState = func() {
		if rt.ctx.Err() != nil {
			return
		}
		if rt.opts.OnStateSync != nil {
			rt.opts.OnStateSync()
			return
		}
		rt.native.Event.Emit(EventDesktopState, rt.service.Snapshot())
	}

	languageUI := languageTarget{
		setWindowTitle: func(title string) { rt.window.SetTitle(title) },
		setTrayLabel:   rt.systemTray.SetLabel,
		setTrayTooltip: rt.systemTray.SetTooltip,
		updateMenu:     rt.updateMenu,
		emit:           func(c i18n.Catalog) { rt.native.Event.Emit(EventDesktopLanguage, c) },
		execJS:         rt.window.ExecJS,
	}
	rt.applyLanguage = func(c i18n.Catalog) {
		if err := languageUI.apply(c); err != nil {
			slog.Warn("更新桌面语言通知失败", "locale", c.Locale, "error", err)
			return
		}
		slog.Debug("已同步桌面宿主界面语言", "locale", c.Locale)
	}
}

func (rt *hostRuntime) onApplicationStarted(*application.ApplicationEvent) {
	slog.Info("桌面宿主应用启动就绪",
		"platform", runtime.GOOS,
		"initial_hotkeys", len(rt.opts.InitialHotkeys),
		"theme", rt.theme.Theme(),
	)
	if rt.bridge != nil {
		rt.bridge.bindNative(rt.ctx, rt.native, rt.window)
	}
	// 启动就绪后立即同步一次系统深浅外观，确保“跟随系统”模式底色与当前系统一致。
	rt.theme.SyncSystemTheme(rt.native.Env.IsDarkMode(), true)
	application.InvokeAsync(func() {
		if rt.ctx.Err() == nil {
			rt.applyLanguage(rt.language.Snapshot())
		}
	})
	rt.hotkeys.Bind(rt.ctx, rt.native.GlobalShortcut)
	if len(rt.opts.InitialHotkeys) > 0 {
		rt.hotkeys.Sync(rt.opts.InitialHotkeys)
	}
	rt.emitState()
	// 通过多播 SubscribeChanges 独立接收服务与语言更新，避免与 api.Server.watchChanges 争抢单缓冲 Changes()。
	// 退订清理绑定在 startHostChangesWatcher 的长期监听协程 defer 内，避免 ApplicationStarted 返回即退订。
	startHostChangesWatcher(rt.ctx, rt.service.SubscribeChanges, rt.language, application.InvokeAsync, func() {
		rt.updateMenu()
		// 若已通过 EventBridge 接入统一 API Server，则由 API Server 统一向 Wails 与 SSE 推送
		// 完整工作台快照（避免同一次变更向 Wails 发送两种不同结构的 desktop:state 事件）。
		if rt.opts.Events == nil {
			rt.emitState()
		}
	}, rt.applyLanguage)
	go rt.reconnectDaemonOnStart()
}

func (rt *hostRuntime) reconnectDaemonOnStart() {
	defer func() {
		if rt.opts.UpdateBridge != nil {
			rt.opts.UpdateBridge.markInitialDaemonConnectDone()
		}
	}()
	// 首次连接附加有界超时，避免后台 IPC 异常悬挂导致启动探测协程永久阻塞。
	reconnCtx, cancelReconn := context.WithTimeout(rt.ctx, 5*time.Second)
	err := rt.service.Reconnect(reconnCtx)
	cancelReconn()
	if err != nil {
		slog.Warn("首次连接桌面后台失败", "error", err)
		if rt.opts.DaemonLauncher != nil && rt.ctx.Err() == nil {
			startCtx, cancelStart := context.WithTimeout(rt.ctx, 8*time.Second)
			defer cancelStart()
			if startErr := rt.opts.DaemonLauncher.Start(startCtx, rt.service); startErr != nil {
				slog.Warn("自动拉起随包 displaykvmd 后台失败，保持离线可用", "error", startErr)
			} else {
				slog.Info("已自动拉起并连接随包 displaykvmd 后台")
			}
		}
		return
	}
	slog.Info("首次连接桌面后台成功")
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
