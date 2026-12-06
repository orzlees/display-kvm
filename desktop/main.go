package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"sync"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/app/host"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/uiassets"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/settings"
)

// hostBridgeAdapter 将 desktop/api.HostBridge 桥接至 Wails 原生宿主主题管理、事件总线与按需后台拉起。
// desktop:language 由 host.languageTarget 直接推送，desktop:theme 由 host.ThemeManager
// 推送带 effective/systemDark 的完整状态，此处跳过重复转发以避免 Wails 同事件双发。
type hostBridgeAdapter struct {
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

func initDesktopBootstrapLogging() (*logging.Manager, func()) {
	prevDefault := slog.Default()
	cfg := logging.DefaultConfig()
	cfg.FileBase = "desktop"
	mgr, err := logging.New(cfg, logging.WithFallbackWriter(os.Stderr))
	if err != nil {
		log.Printf("初始化桌面端兜底日志失败（继续启动）：%v", err)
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
		log.Printf("按配置初始化桌面日志失败（继续启动）：%v", err)
		return nil
	}
	slog.SetDefault(mgr.Logger())
	return mgr
}

func main() {
	// 启动最早期即以默认临时目录 + warn 兜底初始化 desktop.log，
	// 读取 settings.json 成功后立即热切换至配置参数；日志异常绝不阻断桌面端启动。
	logManager, closeLogging := initDesktopBootstrapLogging()
	defer closeLogging()

	var manager startup.Manager
	loginManager, err := loginstart.New(loginstart.Options{})
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// 未实现登录启动管理的平台优雅降级：必须保持 startup.Manager 接口为无类型 nil，
			// 避免传入 (*loginstart.Manager)(nil) 导致下游 b.manager == nil 判空失效。
			log.Printf("当前平台不支持登录启动管理，已降级启动：%v", err)
		} else {
			log.Fatalf("初始化登录启动管理失败：%v", err)
		}
	} else {
		manager = loginManager
	}
	files, err := settings.NewStore(settings.Options{})
	if err != nil {
		log.Fatalf("初始化完整配置存储失败：%v", err)
	}
	preferred, languageErr := host.SystemLanguages()
	if languageErr != nil {
		log.Printf("读取系统语言失败，跟随系统将使用英文：%v", languageErr)
	}
	// 语言、主题与全局热键只从已选完整文档只读加载，不依赖后台是否在线。
	// 首次没有档案或平台不支持自启时使用默认值；损坏或不可读的档案/文档只保留诊断，
	// 不保存默认值，也不替换用户原文件。
	preference := "system"
	initialTheme := host.ThemeSystem
	var initialHotkeys []settings.HotkeyBinding
	if manager != nil {
		profile, profileErr := manager.Profile(context.Background())
		if profileErr != nil {
			if !errors.Is(profileErr, os.ErrNotExist) {
				log.Printf("读取选中完整文档位置失败：%v", profileErr)
			}
		} else if snapshot, readErr := files.ReadFile(profile.ConfigPath); readErr != nil {
			log.Printf("读取选中文档的桌面偏好设置失败：%v", readErr)
			slog.Warn("读取选中配置文件失败，桌面端保持兜底日志策略", "path", profile.ConfigPath, "error", readErr)
		} else {
			logManager = applyDesktopLoadedLogging(logManager, snapshot.Document.Logging)
			if snapshot.Document.Desktop.Language != "" {
				preference = snapshot.Document.Desktop.Language
			}
			if snapshot.Document.Desktop.Theme != "" {
				initialTheme = snapshot.Document.Desktop.Theme
			}
			initialHotkeys = append([]settings.HotkeyBinding{}, snapshot.Document.Desktop.Hotkeys...)
		}
	}
	defer func() {
		if logManager != nil {
			_ = logManager.Close()
		}
	}()
	language, err := i18n.New(preference, preferred)
	if err != nil {
		log.Fatalf("初始化桌面语言失败：%v", err)
	}
	theme := host.NewThemeManager(initialTheme)
	hotkeys := host.NewHotkeyManager(nil)
	events := host.NewEventBridge()
	assets, err := uiassets.FS()
	if err != nil {
		log.Fatalf("加载桌面前端静态资源失败：%v", err)
	}
	appPath, err := host.ApplicationPath()
	if err != nil {
		log.Fatalf("定位 DisplayKVM 应用失败：%v", err)
	}
	bridge := host.NewStartupBridge()
	bridge.SetLanguage(language)
	settingsBackend := startup.NewBackend(manager, files, appPath)
	daemonLauncher := host.NewDaemonLauncher(manager)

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
		Assets:         assets,
		Bridge:         bridge,
		Language:       language,
		Theme:          theme,
		Hotkeys:        hotkeys,
		InitialHotkeys: initialHotkeys,
		Events:         events,
		DaemonLauncher: daemonLauncher,
		RootHandler: func(service *app.Service) http.Handler {
			srv, srvErr := api.NewServer(api.Options{
				Service:  service,
				Settings: settingsBackend,
				Dialogs:  bridge,
				Host: hostBridgeAdapter{
					theme:    theme,
					events:   events,
					launcher: daemonLauncher,
					service:  service,
				},
				Hotkeys: hotkeyBridgeAdapter{manager: hotkeys},
				Logging: logManager,
				Assets:  assets,
			})
			if srvErr != nil {
				log.Printf("初始化桌面 API 服务器失败：%v", srvErr)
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
		OnHotkeyStatusChange: func(statuses []host.HotkeyStatus) {
			converted := convertHotkeyStatuses(statuses)
			if srv := currentServer(); srv != nil {
				srv.Broadcast(host.EventDesktopHotkeys, converted)
				return
			}
			events.EmitEvent(host.EventDesktopHotkeys, converted)
		},
		OnShutdown: func() {
			if srv := currentServer(); srv != nil {
				srv.Close()
			}
		},
	}
	if err := host.RunWithOptions(opts); err != nil {
		log.Fatalf("启动 DisplayKVM 客户端失败：%v", err)
	}
}
