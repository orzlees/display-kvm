package host

import (
	"log/slog"
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	defaultWindowWidth  = 1080
	defaultWindowHeight = 720
	minWindowWidth      = 860
	minWindowHeight     = 580
	// MacTitleBarHiddenInset 在 macOS 13–26 中将红绿灯置于 52px 融合工具栏带内，
	// 高度与前端 macOS 顶部拖拽安全区和标题栏对齐，避免遮挡与垂直错位。
	macTitleBarHeight = 52
)

// windowLifecycle隔离窗口事件和原生副作用。退出状态同时被窗口钩子和恢复入口读取，
// 使用原子状态避免单实例通知、关闭事件与退出菜单并发时重新显示已退出的窗口。
type windowLifecycle struct {
	showWindow     func()
	hideWindow     func()
	navigateWindow func(string)
	quitApp        func()
	quitting       atomic.Bool
}

func (l *windowLifecycle) closeWindow(event *application.WindowEvent) {
	if l.quitting.Load() {
		return
	}
	// 普通关闭保留唯一窗口及托盘；必须在同步钩子内取消，异步监听无法阻止
	// Wails销毁窗口。显式退出已先设置quitting，不能再被这里改成隐藏。
	event.Cancel()
	slog.Debug("拦截主窗口关闭并隐藏至托盘驻留")
	l.hideWindow()
}

func (l *windowLifecycle) restore() {
	if !l.quitting.Load() {
		slog.Debug("恢复显示桌面主窗口")
		l.showWindow()
	}
}

func (l *windowLifecycle) openStartupSettings() {
	if l.quitting.Load() {
		return
	}
	// 启动设置沿用同一窗口和恢复入口；只在明确菜单操作时导航，不能让
	// 登录启动或普通恢复自动跳转，也不能在退出后响应迟到的菜单回调。
	slog.Debug("通过宿主打开桌面设置视图", "route", "/startup/")
	l.navigateWindow("/startup/")
	l.restore()
}

func (l *windowLifecycle) quit() {
	if l.quitting.CompareAndSwap(false, true) {
		// 只退出桌面宿主；后台进程独立运行，不能在窗口或托盘退出路径停止后台。
		slog.Info("收到显式退出请求，开始退出桌面宿主")
		l.quitApp()
	}
}

// buildShowWindow 构造主窗口恢复回调（须在 UI 主线程执行）：
// 1. 仅初始以 --login-start（macOS Accessory）启动时，首次恢复先升级为 Regular，确保 Dock 与窗口获焦正常，重复恢复不重入；
// 2. 若窗口已最小化则先反最小化，再执行 Show + Focus，避免最小化窗口无法唤回。
func buildShowWindow(loginStart bool, isMinimised func() bool, unMinimise func(), showAndFocus func()) func() {
	var promotedRegular atomic.Bool
	return func() {
		if loginStart && promotedRegular.CompareAndSwap(false, true) {
			promoteRegularActivationPolicy()
		}
		if isMinimised != nil && isMinimised() && unMinimise != nil {
			unMinimise()
		}
		if showAndFocus != nil {
			showAndFocus()
		}
	}
}

// windowsThemeForPreference 将桌面主题偏好映射为 Windows 冷启动原生窗口主题，
// 避免用户显式选择浅色或深色时 Windows 11 Mica 标题栏/材质仍固定使用 SystemDefault。
func windowsThemeForPreference(theme string) application.Theme {
	pref, err := normalizeThemePreference(theme)
	if err != nil {
		return application.SystemDefault
	}
	switch pref {
	case ThemeLight:
		return application.Light
	case ThemeDark:
		return application.Dark
	default:
		return application.SystemDefault
	}
}

func launchOptions(args []string, restore func()) (application.Options, application.WebviewWindowOptions) {
	return launchOptionsForPlatform(args, restore, runtime.GOOS, nil)
}

func launchOptionsForPlatform(args []string, restore func(), goos string, theme *ThemeManager) (application.Options, application.WebviewWindowOptions) {
	silent := isLoginStart(args)
	policy := application.ActivationPolicyRegular
	if silent {
		// v3.1.0的Regular启动会主动激活应用，仅Hidden无法保证不抢前台。
		// 登录启动改用Accessory且隐藏窗口；手动恢复依靠托盘、reopen和单实例通知。
		policy = application.ActivationPolicyAccessory
	}
	backgroundColour := LightSurfaceColour
	winTheme := application.SystemDefault
	if theme != nil {
		backgroundColour = theme.BackgroundColour()
		winTheme = windowsThemeForPreference(theme.Theme())
	}
	// Windows 11 Mica 材质在 Wails v3.1.0 中要求 BackgroundTypeTranslucent 与前端透明根背景
	// （data-platform="windows"）联动才会透出系统材质；macOS 与 Linux 坚持纯公开实底色，
	// 配合 SetBackgroundColour 消除首帧闪黑并杜绝非 Mica 平台出现透明残影。
	backgroundType := application.BackgroundTypeSolid
	if goos == "windows" {
		backgroundType = application.BackgroundTypeTranslucent
	}
	return application.Options{
			Name: "DisplayKVM", Description: "简洁的显示器切换客户端",
			Mac: application.MacOptions{
				ActivationPolicy: policy,
				// 关闭窗口后继续驻留，退出只由明确的退出操作触发。
				ApplicationShouldTerminateAfterLastWindowClosed: false,
			},
			SingleInstance: &application.SingleInstanceOptions{
				UniqueID: "com.orzlee.displaykvm.desktop",
				OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
					// 两种启动共用实例标识。手动再次打开恢复原窗口；重复的登录任务
					// 只是确认驻留，不能打断用户当前工作或创建第二个长期GUI。
					if !isLoginStart(data.Args) {
						restore()
					}
				},
			},
		}, application.WebviewWindowOptions{
			Title:            "DisplayKVM",
			Width:            defaultWindowWidth,
			Height:           defaultWindowHeight,
			MinWidth:         minWindowWidth,
			MinHeight:        minWindowHeight,
			BackgroundType:   backgroundType,
			BackgroundColour: backgroundColour,
			URL:              "/",
			Hidden:           silent,
			Mac: application.MacWindow{
				// 仅使用公开 API MacTitleBarHiddenInset，确保无需私有编译标签即可实现融合标题栏。
				TitleBar:                application.MacTitleBarHiddenInset,
				InvisibleTitleBarHeight: macTitleBarHeight,
			},
			Windows: application.WindowsWindow{
				Theme:        winTheme,
				BackdropType: application.Mica,
			},
		}
}

func isLoginStart(args []string) bool {
	// 只读取宿主自己的精确标记，不改写参数或调用全局解析器；其它参数仍保留
	// 原有处理机会，参数终止符之后的同名文本也不应改变启动方式。
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--login-start" {
			return true
		}
	}
	return false
}
