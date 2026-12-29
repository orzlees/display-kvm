// displaykvmd是显式启动的登录后用户后台，不安装服务、不设置自启、不启动GUI。
// 登录任务只传入私有启动档案，仍进入同一后台运行及独占IPC路径。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/orzlee/displayKvm/internal/backend"
	darwinbackend "github.com/orzlee/displayKvm/internal/backend/darwin"
	linuxbackend "github.com/orzlee/displayKvm/internal/backend/linux"
	windowsbackend "github.com/orzlee/displayKvm/internal/backend/windows"
	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type options struct {
	settingsPath string
	toolPath     string
	busctlPath   string
	udevadmPath  string
	toolResolver controltools.Resolver
}

func main() {
	// 早于参数解析、配置加载与 IPC 独占锁接管 --internal-update-relay 接力助手模式。
	if handled, code := update.RunRelayFromArgs(os.Args[1:], update.RelayRuntimeOptions{}); handled {
		os.Exit(code)
	}
	opts, err := parseOptions(os.Args[1:], loginstart.LoadServiceProfile)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, ipc.PublicError(err))
		// 保留原flag解析失败的用法退出码；档案读取或权限错误仍按运行失败报告。
		if model.CodeOf(err) == model.CodeInvalidRequest {
			os.Exit(2)
		}
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, opts); err != nil {
		// 仅输出可序列化错误说明，不打印私有端点、认证材料或外部命令原始输出。
		fmt.Fprintln(os.Stderr, ipc.PublicError(err))
		os.Exit(1)
	}
}

// 参数只选择完整文档入口；运行工具统一由该文档提供，避免登录任务和直接启动
// 因命令行覆盖而使用不同后端。显式空值也参与互斥，不能悄悄忽略一个入口。
func parseOptions(args []string, load func(string) (loginstart.ServiceProfile, error)) (options, error) {
	var opts options
	var startupProfile string
	fs := flag.NewFlagSet("displaykvmd", flag.ContinueOnError)
	fs.StringVar(&opts.settingsPath, "settings", "", "完整配置文件绝对路径，不与启动档案参数混用")
	fs.StringVar(&startupProfile, "startup-profile", "", "私有启动档案绝对路径，不与-settings混用")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, err
		}
		return opts, model.NewError(model.CodeInvalidRequest, "后台命令行参数无效", err)
	}
	if len(fs.Args()) != 0 {
		return opts, model.NewError(model.CodeInvalidRequest, "后台不接受额外位置参数", nil)
	}
	var hasProfile, hasSettings bool
	fs.Visit(func(entry *flag.Flag) {
		switch entry.Name {
		case "startup-profile":
			hasProfile = true
		case "settings":
			hasSettings = true
		}
	})
	if hasProfile && hasSettings {
		return opts, model.NewError(model.CodeInvalidRequest, "-settings和-startup-profile不能混用", nil)
	}
	if !hasProfile && !hasSettings {
		return opts, model.NewError(model.CodeInvalidRequest, "必须指定-settings或-startup-profile", nil)
	}
	if hasSettings && (opts.settingsPath == "" || !filepath.IsAbs(opts.settingsPath)) {
		return opts, model.NewError(model.CodeInvalidRequest, "-settings必须指定完整配置文件绝对路径", nil)
	}
	if !hasProfile {
		return opts, nil
	}
	if startupProfile == "" || !filepath.IsAbs(startupProfile) {
		return opts, model.NewError(model.CodeInvalidRequest, "-startup-profile必须指定私有档案绝对路径", nil)
	}
	profile, err := load(startupProfile)
	if err != nil {
		return opts, err
	}
	if profile.Version != 2 {
		return opts, model.NewError(model.CodeUnsupportedVersion, "不支持的启动档案版本", nil)
	}
	if !filepath.IsAbs(profile.ConfigPath) {
		return opts, model.NewError(model.CodeInvalidConfig, "启动档案必须选择完整配置文件绝对路径", nil)
	}
	opts.settingsPath = profile.ConfigPath
	return opts, nil
}

func run(ctx context.Context, opts options) (result error) {
	// 早于日志、配置与 IPC 独占锁执行冷启动暂存更新无锁快检与接力提交。
	update.MaybeCommitOnColdStart(update.RoleDaemon, os.Args[1:], update.ColdStartOptions{
		IsDaemonBusyFunc: isDaemonBusyForColdStart,
	})

	// 启动早期即以默认临时目录 + warn 兜底初始化 displaykvmd.log，
	// 保证在读取 settings.json 之前、读取失败或被桌面 DaemonLauncher 脱离拉起（无 stdout/stderr）时
	// 都能稳定记录启动诊断；日志目录异常绝不阻断守护进程启动。
	logManager, restoreDefault := initBootstrapLogging("displaykvmd")
	var activeManager *runtimeManager
	// 在 unified.writer.Close() 之前注册单一退出 defer（LIFO 最后执行）：
	// 覆盖后续全部提前返回路径，确保 writer.Close() 与实例锁关闭期间 slog.Default() 仍有效，
	// 并先恢复 prevDefault 再关闭 activeManager 或 logManager，避免悬空默认日志器与重复关闭。
	defer func() {
		restoreDefault()
		if activeManager != nil {
			activeManager.closeLogging()
			return
		}
		if logManager != nil {
			_ = logManager.Close()
		}
	}()

	// 程序位置与后端同时绑定，并贯穿后续失败重读。命令行和文档不提供
	// 解析器入口，避免随包工具被PATH或另一套安装位置配置悄悄覆盖。
	if opts.toolResolver == (controltools.Resolver{}) {
		resolver, err := controltools.Current()
		if err != nil {
			slog.Error("解析随包控制工具位置失败", "error", ipc.PublicError(err))
			return err
		}
		opts.toolResolver = resolver
	}
	store, err := settings.NewStore(settings.Options{})
	if err != nil {
		slog.Error("初始化完整配置存储失败", "error", ipc.PublicError(err))
		return err
	}
	unified, err := openUnifiedSettings(ctx, opts.settingsPath, opts.toolResolver, store)
	if err != nil {
		slog.Error("加载完整配置文件失败", "settings_path", opts.settingsPath, "error", ipc.PublicError(err))
		return err
	}
	defer func() { result = errors.Join(result, unified.writer.Close()) }()
	document := unified.snapshot.Document
	// 加载配置后立即热切换至配置中的日志策略，无需重启进程。
	logManager = applyLoadedLogging(logManager, document.Logging, "displaykvmd")
	cfg, rules, schedules := document.Configuration, document.Rules, document.Schedules
	opts.toolPath, opts.busctlPath, opts.udevadmPath = unified.resolved.ToolPath, unified.resolved.BusctlPath, unified.resolved.UdevadmPath
	configDirectory, err := os.UserConfigDir()
	if err != nil || configDirectory == "" {
		return model.NewError(model.CodePermissionDenied, "无法确定当前用户配置目录", err)
	}
	instance, err := ipc.Acquire(configDirectory)
	if err != nil {
		slog.Error("获取后台独占实例锁失败", "error", ipc.PublicError(err))
		return err
	}
	defer func() { result = errors.Join(result, instance.Close()) }()
	var selected backend.Backend
	switch runtime.GOOS {
	case "darwin":
		selected = darwinbackend.New(opts.toolPath, nil)
	case "linux":
		selected = linuxbackend.New(opts.toolPath, nil)
	case "windows":
		// Windows 使用系统原生 DXVA2 / ADL / NVAPI 适配；具体链路能力仍在实际调用时核验，不隐式回退其他后端。
		selected = windowsbackend.NewNative()
	default:
		return model.NewError(model.CodeBackendUnavailable, "当前平台没有可用显示器后端", nil)
	}
	// 没有规则且没有日程时明确关闭，不注册空规则引擎；没有自动化消费者时仍保留能力查询
	// 和emit_event不可用语义。真正引擎由后台调用Run并等待退出，不能自行启动。
	// 管理器让同一系统实例锁贯穿全部轮次，每轮仍只有一个队列和真实Engine。
	fmt.Fprintln(os.Stderr, "已加载完整配置文件中的自动化设置")
	if len(schedules) > 0 {
		fmt.Fprintf(os.Stderr, "已加载%d条显式日程；恢复跳过保证取决于真实恢复来源。\n", len(schedules))
	}
	slog.Info("displaykvmd 启动配置加载完成", "rules", len(rules), "schedules", len(schedules))
	// 队列与只读发现快照使用同一次严格加载的cfg，期间不重读原文件。必须先
	// 完成私有快照再发布端点，防止界面连入已运行后台后找不到真实分组和目标。
	manager := newRuntimeManager(opts, instance, selected, schedules)
	manager.settingsWriter, manager.settingsSnapshot, manager.saveSettings = unified.writer, unified.snapshot, unified.writer.Save
	if historyStore, histErr := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: configDirectory}); histErr == nil {
		manager.historyStore = historyStore
	} else {
		slog.Warn("初始化配置改动历史仓库失败，自动快照与历史回退将不可用", "error", ipc.PublicError(histErr))
	}
	manager.settingsMu.Lock()
	manager.logManager = logManager
	manager.settingsMu.Unlock()
	if updMgr, updErr := initDaemonUpdateManager(document.EffectiveUpdateSettings()); updErr == nil {
		manager.startUpdateManager(ctx, updMgr)
	} else {
		slog.Warn("初始化后台更新调度器失败，自动检查将不可用", "error", ipc.PublicError(updErr))
	}
	activeManager = manager
	err = manager.run(ctx, cfg, rules)
	// 仅纯取消表示正常停止；若取消与清理错误一起返回，仍继续向外报告真实失败。
	if err == context.Canceled {
		slog.Info("displaykvmd 收到停止信号并正常退出")
		return nil
	}
	if err != nil {
		slog.Error("displaykvmd 异常退出", "error", ipc.PublicError(err))
	}
	return err
}

func initBootstrapLogging(fileBase string) (*logging.Manager, func()) {
	prevDefault := slog.Default()
	restoreDefault := func() {
		slog.SetDefault(prevDefault)
	}
	cfg := logging.DefaultConfig()
	cfg.FileBase = fileBase
	mgr, err := logging.New(cfg, logging.WithFallbackWriter(os.Stderr))
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化兜底日志失败（继续启动）：%v\n", err)
		return nil, restoreDefault
	}
	slog.SetDefault(mgr.Logger())
	return mgr, restoreDefault
}

func applyLoadedLogging(current *logging.Manager, cfg settings.LoggingSettings, fileBase string) *logging.Manager {
	target := cfg.ToLoggingConfig(fileBase)
	if current != nil {
		if err := current.Reconfigure(target); err != nil {
			slog.Warn("应用配置中的日志策略失败，继续沿用兜底日志目录", "dir", target.EffectiveDir(), "error", err)
		}
		return current
	}
	mgr, err := logging.New(target, logging.WithFallbackWriter(os.Stderr))
	if err != nil {
		fmt.Fprintf(os.Stderr, "按配置初始化日志失败（继续启动）：%v\n", err)
		return nil
	}
	slog.SetDefault(mgr.Logger())
	return mgr
}
