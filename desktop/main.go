package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/host"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/uiassets"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

// hostBridgeAdapter 将 desktop/api.HostBridge 桥接至 Wails 原生宿主主题管理、事件总线与按需后台拉起。
// desktop:language 由 host.languageTarget 直接推送，desktop:theme 由 host.ThemeManager
// 推送带 effective/systemDark 的完整状态，此处跳过重复转发以避免 Wails 同事件双发。
type hostBridgeAdapter struct {
	*host.UpdateBridge
	theme    *host.ThemeManager
	events   *host.EventBridge
	launcher *host.DaemonLauncher
	service  *app.Service
}

func (a hostBridgeAdapter) SetTheme(theme string) error {
	if a.theme == nil {
		return nil
	}
	return a.theme.SetTheme(theme)
}

func (a hostBridgeAdapter) EmitEvent(name string, payload any) {
	if a.events == nil {
		return
	}
	switch name {
	case host.EventDesktopLanguage, host.EventDesktopTheme:
		return
	default:
		a.events.EmitEvent(name, payload)
	}
}

func (a hostBridgeAdapter) StartDaemon(ctx context.Context) error {
	if a.launcher == nil || a.service == nil {
		return errors.ErrUnsupported
	}
	return a.launcher.Start(ctx, a.service)
}

func (a hostBridgeAdapter) StopDaemon(ctx context.Context) (bool, error) {
	if a.launcher == nil || a.service == nil {
		return false, errors.ErrUnsupported
	}
	return a.launcher.Stop(ctx, a.service)
}

// hotkeyBridgeAdapter 将 desktop/app/host.HotkeyManager 适配为 desktop/api.HotkeyBridge。
type hotkeyBridgeAdapter struct {
	manager *host.HotkeyManager
}

func convertHotkeyStatuses(in []host.HotkeyStatus) []api.HotkeyStatus {
	out := make([]api.HotkeyStatus, 0, len(in))
	for _, st := range in {
		out = append(out, api.HotkeyStatus{
			ID:          st.ID,
			Accelerator: st.Accelerator,
			Enabled:     st.Enabled,
			State:       api.HotkeyStatusState(st.Status),
			Reason:      st.Message,
		})
	}
	return out
}

func (a hotkeyBridgeAdapter) Statuses() []api.HotkeyStatus {
	if a.manager == nil {
		return []api.HotkeyStatus{}
	}
	return convertHotkeyStatuses(a.manager.Statuses())
}

func (a hotkeyBridgeAdapter) Sync(bindings []settings.HotkeyBinding) []api.HotkeyStatus {
	if a.manager == nil {
		return []api.HotkeyStatus{}
	}
	return convertHotkeyStatuses(a.manager.Sync(bindings))
}

func (a hotkeyBridgeAdapter) Pause() error {
	if a.manager != nil {
		a.manager.Pause()
	}
	return nil
}

func (a hotkeyBridgeAdapter) Resume() error {
	if a.manager != nil {
		a.manager.Resume()
	}
	return nil
}

func (a hotkeyBridgeAdapter) Paused() bool {
	return a.manager != nil && a.manager.IsPaused()
}

const startupPreferencesTimeout = 5 * time.Second

type startupDesktopPreferences struct {
	Language   string
	Theme      string
	Hotkeys    []settings.HotkeyBinding
	LogManager *logging.Manager
}

func initDesktopBootstrapLogging() (*logging.Manager, func()) {
	prevDefault := slog.Default()
	cfg := logging.DefaultConfig()
	cfg.FileBase = "desktop"
	mgr, err := logging.New(cfg, logging.WithFallbackWriter(os.Stderr))
	if err != nil {
		slog.Warn("初始化桌面端兜底日志失败，继续启动", "error", err)
		return nil, func() {
			slog.SetDefault(prevDefault)
		}
	}
	slog.SetDefault(mgr.Logger())
	return mgr, func() {
		slog.SetDefault(prevDefault)
		_ = mgr.Close()
	}
}

func applyDesktopLoadedLogging(current *logging.Manager, cfg settings.LoggingSettings) *logging.Manager {
	target := cfg.ToLoggingConfig("desktop")
	if current != nil {
		if err := current.Reconfigure(target); err != nil {
			slog.Warn("应用配置中的桌面日志策略失败，继续沿用兜底目录", "dir", target.EffectiveDir(), "error", err)
		}
		return current
	}
	mgr, err := logging.New(target, logging.WithFallbackWriter(os.Stderr))
	if err != nil {
		slog.Warn("按配置初始化桌面日志失败，继续启动", "dir", target.EffectiveDir(), "error", err)
		return nil
	}
	slog.SetDefault(mgr.Logger())
	return mgr
}

// loadStartupDesktopPreferences 在有界超时和父应用上下文约束下只读加载语言、主题、热键与日志策略。
// 首次没有档案、平台不支持自启、读取超时或文档损坏时均安全降级为默认值，绝不阻断桌面启动或覆盖原文件。
func loadStartupDesktopPreferences(
	parentCtx context.Context,
	manager startup.Manager,
	files *settings.Store,
	logManager *logging.Manager,
	timeout time.Duration,
) startupDesktopPreferences {
	prefs := startupDesktopPreferences{
		Language:   "system",
		Theme:      host.ThemeSystem,
		LogManager: logManager,
	}
	if manager != nil && files != nil {
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		if timeout <= 0 {
			timeout = startupPreferencesTimeout
		}
		ctx, cancel := context.WithTimeout(parentCtx, timeout)
		defer cancel()

		profile, profileErr := manager.Profile(ctx)
		if profileErr != nil {
			if !errors.Is(profileErr, os.ErrNotExist) {
				slog.Warn("读取选中完整文档位置失败，桌面端使用默认偏好设置", "error", profileErr)
			}
			return prefs
		}
		if err := ctx.Err(); err != nil {
			slog.Warn("读取桌面启动偏好前上下文已取消或超时，使用默认偏好设置", "path", profile.ConfigPath, "error", err)
			return prefs
		}
		snapshot, readErr := files.ReadFile(profile.ConfigPath)
		if readErr != nil {
			slog.Warn("读取选中配置文件失败，桌面端保持兜底日志策略与默认偏好", "path", profile.ConfigPath, "error", readErr)
			return prefs
		}
		prefs.LogManager = applyDesktopLoadedLogging(logManager, snapshot.Document.Logging)
		if snapshot.Document.Desktop.Language != "" {
			prefs.Language = snapshot.Document.Desktop.Language
		}
		if snapshot.Document.Desktop.Theme != "" {
			prefs.Theme = snapshot.Document.Desktop.Theme
		}
		prefs.Hotkeys = append([]settings.HotkeyBinding{}, snapshot.Document.Desktop.Hotkeys...)
		slog.Info("已从配置文件加载桌面启动偏好",
			"path", profile.ConfigPath,
			"language", prefs.Language,
			"theme", prefs.Theme,
			"hotkeys", len(prefs.Hotkeys),
		)
	}
	return prefs
}

// initDesktopLanguage 初始化桌面语言管理器。
// 当配置文件中记录了非法语言偏好时，仅在内存中降级为 "system" 并记录 Warn，
// 不改写磁盘文件且不阻断桌面启动；仅当兜底 "system" 仍失败（如内嵌词典损坏）时返回错误。
func initDesktopLanguage(preference string, preferred []string) (*i18n.Manager, error) {
	language, err := i18n.New(preference, preferred)
	if err == nil {
		return language, nil
	}
	if preference == "system" {
		return nil, err
	}
	slog.Warn("配置中的桌面语言偏好无效，已在内存中降级为跟随系统", "preference", preference, "error", err)
	language, err = i18n.New("system", preferred)
	if err != nil {
		return nil, err
	}
	return language, nil
}

// dispatchDesktopThemeChange 将完整主题状态双发至 SSE 与 Wails 原生事件总线。
// 因 hostBridgeAdapter.EmitEvent 会过滤 EventDesktopTheme 以防 api 路径回环，
// 此处必须同时调用 broadcast（推 SSE）与 emitWails（推 Wails），保证双端各精确收到 1 帧。
func dispatchDesktopThemeChange(broadcast func(string, any), emitWails func(string, any), state host.ThemeState) {
	if broadcast != nil {
		broadcast(host.EventDesktopTheme, state)
	}
	if emitWails != nil {
		emitWails(host.EventDesktopTheme, state)
	}
}

func main() {
	if err := runMain(); err != nil {
		os.Exit(1)
	}
}

func runMain() error {
	// 早于 Wails / 单实例锁 / 日志与配置初始化接管接力助手或冷启动暂存更新提交。
	if handled, code := update.RunRelayFromArgs(os.Args[1:], update.RelayRuntimeOptions{}); handled {
		os.Exit(code)
	}
	update.MaybeCommitOnColdStart(update.RoleDesktop, os.Args[1:], update.ColdStartOptions{
		IsDaemonBusyFunc: app.IsDaemonBusyForColdStart,
	})

	// 启动最早期即以默认临时目录 + warn 兜底初始化 desktop.log，
	// 读取 settings.json 成功后立即热切换至配置参数；日志异常绝不阻断桌面端启动。
	bootstrapLogManager, closeBootstrapLogging := initDesktopBootstrapLogging()
	logManager := bootstrapLogManager
	defer func() {
		// 若兜底初始化失败但后续按配置新建了 logManager，退出时一并关闭，避免重复关闭同一实例。
		if logManager != nil && logManager != bootstrapLogManager {
			_ = logManager.Close()
		}
		closeBootstrapLogging()
	}()

	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()

	var manager startup.Manager
	loginManager, err := loginstart.New(loginstart.Options{})
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// 未实现登录启动管理的平台优雅降级：必须保持 startup.Manager 接口为无类型 nil，
			// 避免传入 (*loginstart.Manager)(nil) 导致下游 b.manager == nil 判空失效。
			slog.Warn("当前平台不支持登录启动管理，已降级启动", "error", err)
		} else {
			slog.Error("初始化登录启动管理失败", "error", err)
			return fmt.Errorf("初始化登录启动管理失败：%w", err)
		}
	} else {
		manager = loginManager
	}
	files, err := settings.NewStore(settings.Options{})
	if err != nil {
		slog.Error("初始化完整配置存储失败", "error", err)
		return fmt.Errorf("初始化完整配置存储失败：%w", err)
	}
	preferred, languageErr := host.SystemLanguages()
	if languageErr != nil {
		slog.Warn("读取系统语言失败，跟随系统将使用英文", "error", languageErr)
	}
	// 语言、主题与全局热键只从已选完整文档只读加载，不依赖后台是否在线。
	// 首次没有档案或平台不支持自启时使用默认值；损坏或不可读的档案/文档只保留诊断，
	// 不保存默认值，也不替换用户原文件。
	prefs := loadStartupDesktopPreferences(appCtx, manager, files, logManager, startupPreferencesTimeout)
	logManager = prefs.LogManager
	language, err := initDesktopLanguage(prefs.Language, preferred)
	if err != nil {
		slog.Error("初始化桌面语言失败", "preference", prefs.Language, "error", err)
		return fmt.Errorf("初始化桌面语言失败：%w", err)
	}
	theme := host.NewThemeManager(prefs.Theme)
	hotkeys := host.NewHotkeyManager(nil)
	events := host.NewEventBridge()
	assets, err := uiassets.FS()
	if err != nil {
		slog.Error("加载桌面前端静态资源失败", "error", err)
		return fmt.Errorf("加载桌面前端静态资源失败：%w", err)
	}
	appPath, err := host.ApplicationPath()
	if err != nil {
		slog.Error("定位 DisplayKVM 应用失败", "error", err)
		return fmt.Errorf("定位 DisplayKVM 应用失败：%w", err)
	}
	bridge := host.NewStartupBridge()
	bridge.SetLanguage(language)
	settingsBackend := startup.NewBackend(manager, files, appPath)
	daemonLauncher := host.NewDaemonLauncher(manager)
	updateBridge := host.NewUpdateBridge(cancelApp)

	var (
		serverMu  sync.RWMutex
		apiServer *api.Server
	)
	currentServer := func() *api.Server {
		serverMu.RLock()
		defer serverMu.RUnlock()
		return apiServer
	}

	opts := host.RuntimeOptions{
		Context:        appCtx,
		Assets:         assets,
		Bridge:         bridge,
		Language:       language,
		Theme:          theme,
		Hotkeys:        hotkeys,
		InitialHotkeys: prefs.Hotkeys,
		Events:         events,
		DaemonLauncher: daemonLauncher,
		UpdateBridge:   updateBridge,
		RootHandler: func(service *app.Service) http.Handler {
			srv, srvErr := api.NewServer(api.Options{
				Service:  service,
				Settings: settingsBackend,
				Dialogs:  bridge,
				Host: hostBridgeAdapter{
					UpdateBridge: updateBridge,
					theme:        theme,
					events:       events,
					launcher:     daemonLauncher,
					service:      service,
				},
				Hotkeys: hotkeyBridgeAdapter{manager: hotkeys},
				Logging: logManager,
				Assets:  assets,
			})
			if srvErr != nil {
				slog.Error("初始化桌面 API 服务器失败", "error", srvErr)
				return nil
			}
			serverMu.Lock()
			apiServer = srv
			serverMu.Unlock()
			return srv
		},
		OnStateSync: func() {
			if srv := currentServer(); srv != nil {
				srv.BroadcastState()
			}
		},
		OnThemeChange: func(state host.ThemeState) {
			var broadcast func(string, any)
			if srv := currentServer(); srv != nil {
				broadcast = srv.Broadcast
			}
			dispatchDesktopThemeChange(broadcast, events.EmitEvent, state)
		},
		OnHotkeyStatusChange: func(statuses []host.HotkeyStatus) {
			converted := convertHotkeyStatuses(statuses)
			if srv := currentServer(); srv != nil {
				srv.Broadcast(host.EventDesktopHotkeys, converted)
				return
			}
			events.EmitEvent(host.EventDesktopHotkeys, converted)
		},
		OnHotkeyAutoResume: func(statuses []host.HotkeyStatus) {
			converted := convertHotkeyStatuses(statuses)
			pausedPayload := map[string]any{
				"paused": false,
				"reason": "ttl_expired",
			}
			if srv := currentServer(); srv != nil {
				srv.Broadcast(host.EventDesktopHotkeys, converted)
				srv.Broadcast(host.EventDesktopHotkeysPaused, pausedPayload)
				return
			}
			events.EmitEvent(host.EventDesktopHotkeys, converted)
			events.EmitEvent(host.EventDesktopHotkeysPaused, pausedPayload)
		},
		OnShutdown: func() {
			slog.Info("收到桌面关闭回调，关闭 API 服务并取消应用上下文")
			cancelApp()
			if srv := currentServer(); srv != nil {
				srv.Close()
			}
		},
	}
	slog.Info("启动 DisplayKVM 桌面客户端", "language", prefs.Language, "theme", prefs.Theme)
	if err := host.RunWithOptions(opts); err != nil {
		slog.Error("启动 DisplayKVM 客户端失败", "error", err)
		return fmt.Errorf("启动 DisplayKVM 客户端失败：%w", err)
	}
	slog.Info("DisplayKVM 桌面客户端已正常退出")
	return nil
}
