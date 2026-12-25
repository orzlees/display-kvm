package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

// DaemonProfileReader 抽象开机自启服务档案读取，避免 host 反向依赖 desktop/views/startup。
type DaemonProfileReader interface {
	Profile(ctx context.Context) (loginstart.ServiceProfile, error)
}

// DaemonReconnector 抽象共享后台服务的重连接口，*app.Service 直接满足此契约。
type DaemonReconnector interface {
	Reconnect(ctx context.Context) error
}

// DaemonStopper 抽象共享后台服务的优雅停止接口，*app.Service 直接满足此契约。
type DaemonStopper interface {
	StopDaemon(ctx context.Context) (alreadyStopped bool, err error)
}

type daemonExitEvent struct {
	pid       int
	err       error
	stderr    string
	truncated bool
}

// DaemonLauncher 负责按需定位并拉起随包（或 PATH 中）的 displaykvmd 后台进程，
// 并在缺失配置时自动初始化合法的最小 settings.json，彻底消除用户手工命令行启动门槛。
type DaemonLauncher struct {
	mu       sync.Mutex
	profiles DaemonProfileReader

	goos             string
	executable       func() (string, error)
	lookPath         func(string) (string, error)
	validateLookPath func(string) error
	homeDir          func() (string, error)
	userConfigDir    func() (string, error)
	spawn            func(binary, settingsPath string) error
	spawnWithExit    func(binary, settingsPath string, onExit func(daemonExitEvent)) error
	pollTimeout      time.Duration
	pollBackoffs     []time.Duration
	stopPollTimeout  time.Duration
	stopPollBackoffs []time.Duration
	stopSettleDelay  time.Duration
	isDaemonGone     func() bool
}

// NewDaemonLauncher 构造随包后台启动器；profiles 允许为 nil（不支持自启或无档案时回退至默认配置路径）。
func NewDaemonLauncher(profiles DaemonProfileReader) *DaemonLauncher {
	return &DaemonLauncher{
		profiles:         profiles,
		goos:             runtime.GOOS,
		executable:       os.Executable,
		lookPath:         exec.LookPath,
		validateLookPath: defaultValidateLookPath,
		homeDir:          os.UserHomeDir,
		userConfigDir:    os.UserConfigDir,
		spawn:            spawnDetachedDaemon,
		pollTimeout:      5 * time.Second,
		pollBackoffs: []time.Duration{
			100 * time.Millisecond,
			150 * time.Millisecond,
			200 * time.Millisecond,
			250 * time.Millisecond,
			350 * time.Millisecond,
			500 * time.Millisecond,
		},
		stopPollTimeout: 6 * time.Second,
		stopPollBackoffs: []time.Duration{
			50 * time.Millisecond,
			100 * time.Millisecond,
			150 * time.Millisecond,
			200 * time.Millisecond,
			300 * time.Millisecond,
			500 * time.Millisecond,
		},
		stopSettleDelay: 25 * time.Millisecond,
		isDaemonGone:    defaultIsDaemonGone,
	}
}

func (l *DaemonLauncher) daemonBinaryName() string {
	if l.goos == "windows" {
		return "displaykvmd.exe"
	}
	return "displaykvmd"
}

// FindDaemonBinary 优先在当前桌面可执行文件同目录查找随包 displaykvmd（Windows 为 displaykvmd.exe），
// 未找到时再回退至系统 PATH（exec.LookPath）。
func (l *DaemonLauncher) FindDaemonBinary() (string, error) {
	binName := l.daemonBinaryName()
	if l.executable != nil {
		if exePath, err := l.executable(); err == nil && exePath != "" {
			dirs := []string{filepath.Dir(exePath)}
			if resolved, evalErr := filepath.EvalSymlinks(exePath); evalErr == nil && resolved != "" {
				resolvedDir := filepath.Dir(resolved)
				if resolvedDir != dirs[0] {
					dirs = append(dirs, resolvedDir)
				}
			}
			for _, dir := range dirs {
				candidate := filepath.Join(dir, binName)
				if l.isUsableExecutable(candidate) {
					if abs, absErr := filepath.Abs(candidate); absErr == nil {
						return abs, nil
					}
					return candidate, nil
				}
			}
		}
	}
	if l.lookPath != nil {
		if found, err := l.lookPath(binName); err == nil && found != "" {
			if abs, absErr := filepath.Abs(found); absErr == nil {
				found = abs
			}
			if l.validateLookPath != nil {
				if valErr := l.validateLookPath(found); valErr != nil {
					slog.Warn("拒绝未通过安全校验的 PATH 候选后台程序", "binary", found, "error", valErr)
					return "", model.NewError(
						model.CodeBackendUnavailable,
						fmt.Sprintf("系统 PATH 中的 %s 后台程序未通过安全校验", binName),
						valErr,
					)
				}
			}
			return found, nil
		}
	}
	return "", model.NewError(
		model.CodeBackendUnavailable,
		fmt.Sprintf("未找到随包或系统 PATH 中的 %s 后台程序，请检查应用包完整性", binName),
		os.ErrNotExist,
	)
}

// defaultValidateLookPath 校验 PATH 回退候选路径：实际存在时拒绝符号链接与非普通文件；
// 不存在路径保留放行以兼容无文件系统单测桩，其他 Lstat 错误一律拒收。
func defaultValidateLookPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("拒绝符号链接或非普通文件 %q", path)
	}
	return nil
}

func (l *DaemonLauncher) isUsableExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// Windows 文件系统不提供 POSIX 执行位，仅在非 Windows 宿主且目标非 Windows 时校验 0o111。
	return runtime.GOOS == "windows" || l.goos == "windows" || info.Mode().Perm()&0o111 != 0
}

// ResolveOrCreateSettingsPath 按优先级确定后台完整配置文件路径：
// 1. 已保存的登录启动服务档案中指定的 ConfigPath（必须为绝对路径且通过 os.Lstat 普通文件校验；档案损坏或路径非法直接阻断）；
// 2. ~/.config/displaykvm/settings.json（三端统一默认路径，仅 homeDir 失败时回退 <UserConfigDir>/displaykvm/settings.json）；
// 3. 仅默认路径确认为 os.ErrNotExist 时自动创建目录（权限 0700）并写入合法的最小 settings.Document；
//    macOS 下同时自动探测 displaykvmd 同目录的随包 m1ddc 并填入 Runtime.ToolPath。
func (l *DaemonLauncher) ResolveOrCreateSettingsPath(ctx context.Context, daemonBinary string) (string, error) {
	if l.profiles != nil {
		profile, err := l.profiles.Profile(ctx)
		if err != nil {
			// 非 os.ErrNotExist（如档案格式损坏或权限错误）直接阻断，禁止静默穿透创建空白默认配置。
			if !errors.Is(err, os.ErrNotExist) {
				return "", model.NewError(model.CodeInvalidConfig, "读取登录启动服务档案失败", err)
			}
		} else if profile.ConfigPath != "" {
			if !filepath.IsAbs(profile.ConfigPath) {
				return "", model.NewError(model.CodeInvalidConfig, fmt.Sprintf("服务档案配置路径必须是绝对路径：%q", profile.ConfigPath), nil)
			}
			info, statErr := os.Lstat(profile.ConfigPath)
			if statErr != nil {
				return "", model.NewError(model.CodeInvalidConfig, fmt.Sprintf("无法访问服务档案配置文件：%q", profile.ConfigPath), statErr)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return "", model.NewError(model.CodeInvalidConfig, fmt.Sprintf("服务档案配置路径不是普通文件：%q", profile.ConfigPath), nil)
			}
			return profile.ConfigPath, nil
		}
	}
	defaultPath, err := l.defaultSettingsPath()
	if err != nil {
		return "", err
	}
	info, statErr := os.Lstat(defaultPath)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", model.NewError(model.CodeInvalidConfig, fmt.Sprintf("默认配置路径不是普通文件：%q", defaultPath), nil)
		}
		return defaultPath, nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return "", model.NewError(model.CodePermissionDenied, fmt.Sprintf("检查默认配置文件状态失败：%q", defaultPath), statErr)
	}
	configDir := filepath.Dir(defaultPath)
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", model.NewError(model.CodePermissionDenied, "创建默认配置目录失败", err)
	}
	doc := settings.NewDocument()
	if l.goos == "darwin" && daemonBinary != "" {
		if m1ddcPath := detectSiblingM1DDC(daemonBinary); m1ddcPath != "" {
			doc.Runtime.ToolPath = m1ddcPath
		}
	}
	var encoded bytes.Buffer
	if err := settings.Encode(&encoded, doc); err != nil {
		return "", err
	}
	if err := settings.AtomicManagedWrite(ctx, defaultPath, encoded.Bytes()); err != nil {
		return "", err
	}
	return defaultPath, nil
}

func (l *DaemonLauncher) defaultSettingsPath() (string, error) {
	// 与 desktop/api/settings_profile.go 保持三端统一 ~/.config/displaykvm/settings.json，
	// 仅在无法解析用户主目录时回退至 os.UserConfigDir()。
	if l.homeDir != nil {
		if home, err := l.homeDir(); err == nil && home != "" {
			return filepath.Join(home, ".config", "displaykvm", "settings.json"), nil
		}
	}
	userCfgDir := l.userConfigDir
	if userCfgDir == nil {
		userCfgDir = os.UserConfigDir
	}
	cfgDir, err := userCfgDir()
	if err != nil || cfgDir == "" {
		return "", model.NewError(model.CodePermissionDenied, "无法确定当前用户默认配置目录", err)
	}
	return filepath.Join(cfgDir, "displaykvm", "settings.json"), nil
}

// detectSiblingM1DDC 在 displaykvmd 同目录探测普通可执行文件 m1ddc（拒绝符号链接，与 controltools 契约保持一致）。
func detectSiblingM1DDC(daemonBinary string) string {
	dirs := []string{filepath.Dir(daemonBinary)}
	if resolved, err := filepath.EvalSymlinks(daemonBinary); err == nil && resolved != "" {
		resolvedDir := filepath.Dir(resolved)
		if resolvedDir != dirs[0] {
			dirs = append(dirs, resolvedDir)
		}
	}
	for _, dir := range dirs {
		candidate := filepath.Join(dir, "m1ddc")
		if abs, err := filepath.Abs(candidate); err == nil {
			candidate = abs
		}
		info, err := os.Lstat(candidate)
		if err != nil {
			continue
		}
		// Windows NTFS 元信息始终不设 POSIX 0o111 执行位；真实 Windows 不会进入 darwin 分支，
		// 此处保留非 Windows 宿主上的严格可执行位约束，仅对 Windows 跨平台模拟单测豁免。
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
			continue
		}
		return candidate
	}
	return ""
}

// Start 串行化按需启动流程：若后台已可达则直接返回 nil；否则以脱离方式拉起 displaykvmd，
// 并以短退避轮询 service.Reconnect 直至后台就绪或超出有界等待窗口。
func (l *DaemonLauncher) Start(ctx context.Context, service DaemonReconnector) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if service == nil {
		return model.NewError(model.CodeBackendUnavailable, "共享后台服务未初始化", nil)
	}
	if err := ctx.Err(); err != nil {
		return model.NewError(model.CodeCanceled, "启动后台前请求已取消", err)
	}
	if err := service.Reconnect(ctx); err == nil {
		slog.Debug("后台服务已在线，跳过按需拉起")
		return nil
	}
	binaryPath, err := l.FindDaemonBinary()
	if err != nil {
		slog.Warn("定位随包 displaykvmd 后台程序失败", "error", err)
		return err
	}
	settingsPath, err := l.ResolveOrCreateSettingsPath(ctx, binaryPath)
	if err != nil {
		slog.Warn("准备后台完整配置文件路径失败", "binary", binaryPath, "error", err)
		return err
	}
	slog.Info("按需拉起随包 displaykvmd 后台进程", "binary", binaryPath, "settings_path", settingsPath)
	exitCh := make(chan daemonExitEvent, 1)
	notifyExit := func(ev daemonExitEvent) {
		select {
		case exitCh <- ev:
		default:
		}
	}
	if err := l.invokeSpawn(binaryPath, settingsPath, notifyExit); err != nil {
		slog.Warn("启动随包 displaykvmd 后台进程失败", "binary", binaryPath, "settings_path", settingsPath, "error", err)
		return model.NewError(model.CodeBackendUnavailable, "启动 displaykvmd 后台进程失败", err)
	}

	timeout := l.pollTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	var lastExit *daemonExitEvent
	attempt := 0
	for {
		delay := l.backoffForAttempt(attempt)
		attempt++
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		if delay > remaining {
			delay = remaining
		}
		timer := time.NewTimer(delay)
		var earlyExit *daemonExitEvent
		select {
		case <-ctx.Done():
			timer.Stop()
			slog.Debug("等待后台就绪已取消", "attempts", attempt, "error", ctx.Err())
			return model.NewError(model.CodeCanceled, "等待后台就绪已取消", ctx.Err())
		case ev := <-exitCh:
			timer.Stop()
			evCopy := ev
			earlyExit = &evCopy
			lastExit = &evCopy
		case <-timer.C:
		}
		if err := service.Reconnect(ctx); err == nil {
			slog.Info("随包 displaykvmd 后台已就绪并连接", "binary", binaryPath, "attempts", attempt)
			return nil
		} else {
			lastErr = err
		}
		if earlyExit == nil {
			select {
			case ev := <-exitCh:
				evCopy := ev
				earlyExit = &evCopy
				lastExit = &evCopy
			default:
			}
		}
		if earlyExit != nil {
			slog.Warn("随包 displaykvmd 后台进程在就绪前退出",
				"binary", binaryPath,
				"pid", earlyExit.pid,
				"attempts", attempt,
				"exit_error", earlyExit.err,
				"stderr", earlyExit.stderr,
				"stderr_truncated", earlyExit.truncated,
				"reconnect_error", lastErr,
			)
			return formatDaemonEarlyExitError(*earlyExit, lastErr)
		}
		if !time.Now().Before(deadline) {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("reconnect timed out")
	}
	if lastExit == nil {
		select {
		case ev := <-exitCh:
			evCopy := ev
			lastExit = &evCopy
		default:
		}
	}
	if lastExit != nil {
		slog.Warn("已拉起 displaykvmd 后台但等待连接超时（进程已退出）",
			"binary", binaryPath,
			"pid", lastExit.pid,
			"attempts", attempt,
			"exit_error", lastExit.err,
			"stderr", lastExit.stderr,
			"stderr_truncated", lastExit.truncated,
			"error", lastErr,
		)
		return formatDaemonEarlyExitError(*lastExit, lastErr)
	}
	slog.Warn("已拉起 displaykvmd 后台但等待连接超时", "binary", binaryPath, "attempts", attempt, "error", lastErr)
	return model.NewError(model.CodeDaemonUnavailable, "已拉起 displaykvmd 后台但等待连接超时，请稍后重试或检查诊断", lastErr)
}

func (l *DaemonLauncher) invokeSpawn(binary, settingsPath string, onExit func(daemonExitEvent)) error {
	if l.spawnWithExit != nil {
		return l.spawnWithExit(binary, settingsPath, onExit)
	}
	if l.spawn == nil {
		return errors.New("未配置后台进程启动器")
	}
	// 默认 spawn 未被单测覆写时启用子进程退出通知，保证 Start 在早退时携带受限 stderr 立即返回。
	if reflect.ValueOf(l.spawn).Pointer() == reflect.ValueOf(spawnDetachedDaemon).Pointer() {
		return spawnDetachedDaemonWithExit(binary, settingsPath, onExit)
	}
	return l.spawn(binary, settingsPath)
}

func formatDaemonEarlyExitError(ev daemonExitEvent, reconnectErr error) error {
	stderr := strings.TrimSpace(ev.stderr)
	truncated := ev.truncated
	if len(stderr) > daemonStderrMaxBytes {
		stderr = strings.TrimSpace(trimIncompleteTrailingUTF8(stderr[:daemonStderrMaxBytes]))
		truncated = true
	} else if truncated {
		stderr = strings.TrimSpace(trimIncompleteTrailingUTF8(stderr))
	}
	cause := ev.err
	if cause == nil {
		cause = reconnectErr
	} else if reconnectErr != nil {
		cause = errors.Join(ev.err, reconnectErr)
	}
	msg := "displaykvmd 后台进程启动后提前退出"
	if ev.err != nil {
		msg = fmt.Sprintf("displaykvmd 后台进程启动后提前退出（%v）", ev.err)
	}
	if stderr != "" {
		suffix := ""
		if truncated {
			suffix = "（stderr 已截断至 8KB）"
		}
		msg = fmt.Sprintf("%s：%s%s", msg, stderr, suffix)
	} else {
		msg = fmt.Sprintf("%s，请稍后重试或检查诊断", msg)
	}
	return model.NewError(model.CodeDaemonUnavailable, msg, cause)
}

func (l *DaemonLauncher) backoffForAttempt(attempt int) time.Duration {
	if len(l.pollBackoffs) == 0 {
		return 200 * time.Millisecond
	}
	if attempt < len(l.pollBackoffs) {
		return l.pollBackoffs[attempt]
	}
	return l.pollBackoffs[len(l.pollBackoffs)-1]
}

// Stop 与 Start 共用同一互斥锁：先通过共享服务发送优雅停止指令；若后台此前处于运行态，
// 则以短退避轮询（上限 6s）确认私有端点消失（后台已完成清理并释放 instance.lock）后再返回，
// 避免用户连点「停止 → 启动」撞上独占实例锁。
func (l *DaemonLauncher) Stop(ctx context.Context, service DaemonStopper) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if service == nil {
		return false, model.NewError(model.CodeBackendUnavailable, "共享后台服务未初始化", nil)
	}
	if err := ctx.Err(); err != nil {
		return false, model.NewError(model.CodeCanceled, "停止后台前请求已取消", err)
	}
	alreadyStopped, err := service.StopDaemon(ctx)
	if err != nil {
		slog.Warn("发送后台优雅停止指令失败", "error", err)
		return false, err
	}
	if alreadyStopped {
		slog.Debug("后台服务已处于停止状态")
		return true, nil
	}

	probe := l.isDaemonGone
	if probe == nil {
		probe = defaultIsDaemonGone
	}
	if probe() {
		slog.Info("后台服务已停止并完成退场", "attempts", 0)
		return false, l.settleStopLock(ctx)
	}

	timeout := l.stopPollTimeout
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	deadline := time.Now().Add(timeout)
	attempt := 0
	for {
		delay := l.stopBackoffForAttempt(attempt)
		attempt++
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		if delay > remaining {
			delay = remaining
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			slog.Debug("等待后台停止已取消", "attempts", attempt, "error", ctx.Err())
			return false, model.NewError(model.CodeCanceled, "等待后台停止已取消", ctx.Err())
		case <-timer.C:
		}
		if probe() {
			slog.Info("后台服务已确认退出并释放实例锁", "attempts", attempt)
			return false, l.settleStopLock(ctx)
		}
		if !time.Now().Before(deadline) {
			break
		}
	}
	slog.Warn("等待后台进程退出释放锁超时", "attempts", attempt)
	return false, model.NewError(model.CodeTimeout, "已发送停止指令，但等待后台进程退出释放锁超时，请稍后重试", context.DeadlineExceeded)
}

func (l *DaemonLauncher) stopBackoffForAttempt(attempt int) time.Duration {
	if len(l.stopPollBackoffs) == 0 {
		return 150 * time.Millisecond
	}
	if attempt < len(l.stopPollBackoffs) {
		return l.stopPollBackoffs[attempt]
	}
	return l.stopPollBackoffs[len(l.stopPollBackoffs)-1]
}

func (l *DaemonLauncher) settleStopLock(ctx context.Context) error {
	if l.stopSettleDelay <= 0 {
		return nil
	}
	timer := time.NewTimer(l.stopSettleDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return model.NewError(model.CodeCanceled, "等待后台释放实例锁已取消", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// defaultIsDaemonGone 通过私有端点发现检测后台是否已完成退场清理。
// displaykvmd 在 runtimeManager.run 完全退出后才在 defer instance.Close 中删除 endpoint.json 并释放 instance.lock。
func defaultIsDaemonGone() bool {
	_, err := coreclient.Connect("")
	if err == nil {
		return false
	}
	return model.CodeOf(err) == model.CodeDaemonUnavailable
}

const daemonStderrMaxBytes = 8 * 1024

// boundedStderrBuffer 是并发安全的受限字节缓冲，用于捕获脱离后台子进程的 stderr 诊断输出。
// 写入超出上限后仍返回 len(p), nil，确保 os/exec 管道排空协程持续读取，避免写爆管道反压阻塞子进程。
type boundedStderrBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       bytes.Buffer
	truncated bool
}

func newBoundedStderrBuffer(limit int) *boundedStderrBuffer {
	if limit <= 0 {
		limit = daemonStderrMaxBytes
	}
	return &boundedStderrBuffer{limit: limit}
}

func (b *boundedStderrBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remaining])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

// trimIncompleteTrailingUTF8 剥离按字节上限截断后尾部残留的不完整 UTF-8 码元，
// 防止多字节字符（如中文）跨越 8KB 边界被硬切产生替换符 \ufffd，同时保留前部原有诊断文本。
func trimIncompleteTrailingUTF8(s string) string {
	for i := len(s) - 1; i >= 0 && len(s)-i < utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}

func (b *boundedStderrBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := b.buf.String()
	if b.truncated {
		text = trimIncompleteTrailingUTF8(text)
	}
	return strings.TrimSpace(text), b.truncated
}

func spawnDetachedDaemon(binary, settingsPath string) error {
	return spawnDetachedDaemonWithExit(binary, settingsPath, nil)
}

func spawnDetachedDaemonWithExit(binary, settingsPath string, onExit func(daemonExitEvent)) error {
	cmd := exec.Command(binary, "-settings", settingsPath)
	var callback func(pid int, waitErr error, stderr string, truncated bool)
	if onExit != nil {
		callback = func(pid int, waitErr error, stderr string, truncated bool) {
			onExit(daemonExitEvent{
				pid:       pid,
				err:       waitErr,
				stderr:    stderr,
				truncated: truncated,
			})
		}
	}
	return startDetachedDaemonCommand(cmd, binary, daemonStderrMaxBytes, callback)
}

func startDetachedDaemonCommand(cmd *exec.Cmd, binary string, stderrLimit int, onWaitDone func(pid int, waitErr error, stderr string, truncated bool)) error {
	stderrBuf := newBoundedStderrBuffer(stderrLimit)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = stderrBuf
	configureDetachedDaemon(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	// 异步回收子进程并记录退出错误与受限 stderr 缓冲；桌面退出时不等待该协程，
	// 保持脱离运行的后台进程不阻塞桌面退出。
	go func() {
		waitErr := cmd.Wait()
		stderrText, truncated := stderrBuf.Snapshot()
		if waitErr != nil {
			slog.Warn("随包 displaykvmd 后台进程异常退出",
				"pid", pid,
				"binary", binary,
				"error", waitErr,
				"stderr", stderrText,
				"stderr_truncated", truncated,
			)
		} else {
			slog.Info("随包 displaykvmd 后台进程已正常退出",
				"pid", pid,
				"binary", binary,
				"stderr", stderrText,
				"stderr_truncated", truncated,
			)
		}
		if onWaitDone != nil {
			onWaitDone(pid, waitErr, stderrText, truncated)
		}
	}()
	return nil
}
