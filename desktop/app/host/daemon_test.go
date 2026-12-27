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
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type fakeProfileReader struct {
	profile loginstart.ServiceProfile
	err     error
}

func (f fakeProfileReader) Profile(context.Context) (loginstart.ServiceProfile, error) {
	return f.profile, f.err
}

type fakeReconnector struct {
	mu           sync.Mutex
	failCount    int
	calls        int
	connected    bool
	delay        time.Duration
	onReconnect  func(attempt int) error
}

func (f *fakeReconnector) Reconnect(ctx context.Context) error {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	f.calls++
	call := f.calls
	if f.onReconnect != nil {
		fn := f.onReconnect
		f.mu.Unlock()
		return fn(call)
	}
	if f.connected {
		f.mu.Unlock()
		return nil
	}
	if call > f.failCount {
		f.connected = true
		f.mu.Unlock()
		return nil
	}
	f.mu.Unlock()
	return errors.New("daemon offline")
}

func writeFakeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonLauncherFindBinarySiblingFirstThenLookPath(t *testing.T) {
	dir := t.TempDir()
	appBin := filepath.Join(dir, "DisplayKVM")
	writeFakeExecutable(t, appBin)

	binName := "displaykvmd"
	if runtime.GOOS == "windows" {
		binName = "displaykvmd.exe"
	}
	siblingDaemon := filepath.Join(dir, binName)
	writeFakeExecutable(t, siblingDaemon)

	launcher := NewDaemonLauncher(nil)
	launcher.executable = func() (string, error) { return appBin, nil }
	launcher.lookPath = func(string) (string, error) { return "/usr/local/bin/" + binName, nil }

	found, err := launcher.FindDaemonBinary()
	if err != nil {
		t.Fatalf("FindDaemonBinary failed: %v", err)
	}
	if found != siblingDaemon {
		t.Fatalf("expected sibling %q, got %q", siblingDaemon, found)
	}

	// Remove sibling -> falls back to LookPath
	if err := os.Remove(siblingDaemon); err != nil {
		t.Fatal(err)
	}
	fallbackPath := filepath.Join(t.TempDir(), binName)
	launcher.lookPath = func(name string) (string, error) {
		if name != binName {
			t.Fatalf("unexpected lookPath name %q", name)
		}
		return fallbackPath, nil
	}
	found, err = launcher.FindDaemonBinary()
	if err != nil {
		t.Fatalf("FindDaemonBinary fallback failed: %v", err)
	}
	if found != fallbackPath {
		t.Fatalf("expected lookPath fallback %q, got %q", fallbackPath, found)
	}
}

func TestDaemonLauncherResolveOrCreateSettingsPathAndDarwinM1DDC(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	daemonBin := filepath.Join(binDir, "displaykvmd")
	m1ddcBin := filepath.Join(binDir, "m1ddc")
	writeFakeExecutable(t, daemonBin)
	writeFakeExecutable(t, m1ddcBin)

	// 1. Auto-creates ~/.config/displaykvm/settings.json with sibling m1ddc on darwin
	launcher := NewDaemonLauncher(fakeProfileReader{err: os.ErrNotExist})
	launcher.goos = "darwin"
	launcher.homeDir = func() (string, error) { return home, nil }

	path, err := launcher.ResolveOrCreateSettingsPath(context.Background(), daemonBin)
	if err != nil {
		t.Fatalf("ResolveOrCreateSettingsPath failed: %v", err)
	}
	expected := filepath.Join(home, ".config", "displaykvm", "settings.json")
	if path != expected {
		t.Fatalf("expected %q, got %q", expected, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated settings: %v", err)
	}
	doc, err := settings.Load(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("generated settings must be valid settings.Document: %v\n%s", err, string(raw))
	}
	if doc.Runtime.ToolPath != m1ddcBin {
		t.Fatalf("expected darwin sibling m1ddc %q, got %q", m1ddcBin, doc.Runtime.ToolPath)
	}

	// 2. Existing profile config path takes priority over default path
	profileCfg := filepath.Join(t.TempDir(), "custom-settings.json")
	var buf bytes.Buffer
	if err := settings.Encode(&buf, settings.NewDocument()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profileCfg, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	launcher.profiles = fakeProfileReader{
		profile: loginstart.ServiceProfile{Version: 2, ConfigPath: profileCfg},
	}
	path2, err := launcher.ResolveOrCreateSettingsPath(context.Background(), daemonBin)
	if err != nil {
		t.Fatalf("ResolveOrCreateSettingsPath with profile failed: %v", err)
	}
	if path2 != profileCfg {
		t.Fatalf("expected profile config %q, got %q", profileCfg, path2)
	}
}

func TestDaemonLauncherStartConcurrentNoDuplicateSpawns(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	binName := "displaykvmd"
	if runtime.GOOS == "windows" {
		binName = "displaykvmd.exe"
	}
	daemonBin := filepath.Join(binDir, binName)
	writeFakeExecutable(t, daemonBin)

	var spawnCount atomic.Int32
	reconn := &fakeReconnector{failCount: 2}

	launcher := NewDaemonLauncher(nil)
	launcher.executable = func() (string, error) { return filepath.Join(binDir, "DisplayKVM"), nil }
	launcher.homeDir = func() (string, error) { return home, nil }
	launcher.pollTimeout = 2 * time.Second
	launcher.pollBackoffs = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	launcher.spawn = func(binary, settingsPath string) error {
		spawnCount.Add(1)
		if binary != daemonBin {
			t.Errorf("unexpected binary %q", binary)
		}
		if settingsPath == "" {
			t.Errorf("empty settingsPath")
		}
		return nil
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = launcher.Start(context.Background(), reconn)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d got unexpected error: %v", i, err)
		}
	}
	if got := spawnCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 daemon spawn across concurrent callers, got %d", got)
	}
}

func TestDaemonLauncherStartAlreadyReachableSkipsSpawn(t *testing.T) {
	var spawnCount atomic.Int32
	reconn := &fakeReconnector{connected: true}

	launcher := NewDaemonLauncher(nil)
	launcher.spawn = func(string, string) error {
		spawnCount.Add(1)
		return nil
	}
	if err := launcher.Start(context.Background(), reconn); err != nil {
		t.Fatalf("Start failed when already connected: %v", err)
	}
	if got := spawnCount.Load(); got != 0 {
		t.Fatalf("expected 0 spawns when daemon already reachable, got %d", got)
	}
}

type fakeStopper struct {
	mu             sync.Mutex
	calls          int
	alreadyStopped bool
	err            error
	onStop         func(ctx context.Context) (bool, error)
}

func (f *fakeStopper) StopDaemon(ctx context.Context) (bool, error) {
	f.mu.Lock()
	f.calls++
	fn := f.onStop
	already := f.alreadyStopped
	err := f.err
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return already, err
}

func TestDaemonLauncherStopPollsAndSerializesWithStart(t *testing.T) {
	t.Run("Stop轮询确认退出并阻塞并发Start直至锁释放", func(t *testing.T) {
		home := t.TempDir()
		binDir := t.TempDir()
		binName := "displaykvmd"
		if runtime.GOOS == "windows" {
			binName = "displaykvmd.exe"
		}
		writeFakeExecutable(t, filepath.Join(binDir, binName))

		var (
			probeCalls  atomic.Int32
			daemonGone  atomic.Bool
			spawnedOnce atomic.Bool
			eventsMu    sync.Mutex
			events      []string
		)
		record := func(ev string) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		}

		stopEntered := make(chan struct{})
		releaseExit := make(chan struct{})

		launcher := NewDaemonLauncher(nil)
		launcher.executable = func() (string, error) { return filepath.Join(binDir, "DisplayKVM"), nil }
		launcher.homeDir = func() (string, error) { return home, nil }
		launcher.pollTimeout = 2 * time.Second
		launcher.pollBackoffs = []time.Duration{5 * time.Millisecond}
		launcher.stopPollTimeout = 2 * time.Second
		launcher.stopPollBackoffs = []time.Duration{5 * time.Millisecond}
		launcher.stopSettleDelay = 0
		launcher.isDaemonGone = func() bool {
			if probeCalls.Add(1) == 1 {
				close(stopEntered)
			}
			return daemonGone.Load()
		}
		launcher.spawn = func(string, string) error {
			record("spawn")
			spawnedOnce.Store(true)
			return nil
		}

		stopper := &fakeStopper{}
		reconn := &fakeReconnector{failCount: 1}

		stopDone := make(chan error, 1)
		go func() {
			already, err := launcher.Stop(context.Background(), stopper)
			if err == nil && already {
				err = errors.New("expected alreadyStopped=false")
			}
			record("stop-done")
			stopDone <- err
		}()

		select {
		case <-stopEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("Stop 未进入退场轮询")
		}

		// 在 Stop 尚未确认后台退出前并发触发 Start，Start 必须被 l.mu 阻塞直到 Stop 完成。
		startDone := make(chan error, 1)
		go func() {
			startDone <- launcher.Start(context.Background(), reconn)
		}()

		time.Sleep(30 * time.Millisecond)
		if spawnedOnce.Load() {
			t.Fatal("Stop 尚未确认后台释放锁前，Start 不得抢先拉起新后台")
		}

		// 模拟旧后台删除 endpoint.json 并释放锁。
		daemonGone.Store(true)
		close(releaseExit)

		if err := <-stopDone; err != nil {
			t.Fatalf("Stop 失败: %v", err)
		}
		if err := <-startDone; err != nil {
			t.Fatalf("Start 失败: %v", err)
		}
		eventsMu.Lock()
		gotEvents := append([]string(nil), events...)
		eventsMu.Unlock()
		if len(gotEvents) < 2 || gotEvents[0] != "stop-done" || gotEvents[1] != "spawn" {
			t.Fatalf("停止与启动互斥顺序错误，期望 stop-done 先于 spawn，得到: %v", gotEvents)
		}
	})

	t.Run("已停止跳过轮询与退出超时返回CodeTimeout", func(t *testing.T) {
		var probeCalls atomic.Int32
		launcher := NewDaemonLauncher(nil)
		launcher.stopPollTimeout = 40 * time.Millisecond
		launcher.stopPollBackoffs = []time.Duration{10 * time.Millisecond}
		launcher.stopSettleDelay = 0
		launcher.isDaemonGone = func() bool {
			probeCalls.Add(1)
			return false
		}

		already, err := launcher.Stop(context.Background(), &fakeStopper{alreadyStopped: true})
		if err != nil || !already {
			t.Fatalf("alreadyStopped=true 应直接成功: already=%v err=%v", already, err)
		}
		if probeCalls.Load() != 0 {
			t.Fatalf("alreadyStopped=true 不应轮询退出探测，实际调用 %d 次", probeCalls.Load())
		}

		_, err = launcher.Stop(context.Background(), &fakeStopper{alreadyStopped: false})
		if model.CodeOf(err) != model.CodeTimeout {
			t.Fatalf("后台持续不退出时应返回 CodeTimeout，得到: %v", err)
		}
	})
}

// TestDaemonHelperProcess 是跨平台子进程测试辅助入口，仅在 GO_WANT_HELPER_PROCESS=1 时执行。
func TestDaemonHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	switch os.Getenv("DAEMON_HELPER_MODE") {
	case "exit_err":
		fmt.Fprintln(os.Stderr, "daemon startup boom: lock busy")
		os.Exit(2)
	case "flood_stderr":
		// 输出远超受限缓冲上限的 stderr，验证父进程持续排空管道且严格截断。
		chunk := strings.Repeat("E", 1024) + "\n"
		for range 32 {
			_, _ = os.Stderr.WriteString(chunk)
		}
		os.Exit(3)
	case "exit_ok":
		os.Exit(0)
	default:
		os.Exit(0)
	}
}

type daemonTestLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type daemonTestLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []daemonTestLogRecord
}

func (h *daemonTestLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.min
}

func (h *daemonTestLogHandler) Handle(_ context.Context, rec slog.Record) error {
	attrs := make(map[string]any)
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, daemonTestLogRecord{
		level: rec.Level,
		msg:   rec.Message,
		attrs: attrs,
	})
	h.mu.Unlock()
	return nil
}

func (h *daemonTestLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *daemonTestLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *daemonTestLogHandler) snapshot() []daemonTestLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]daemonTestLogRecord, len(h.records))
	copy(out, h.records)
	return out
}

// TestSpawnDetachedDaemonCapturesWaitErrorAndBoundedStderr 回归验证隐患 5：
// 1. 后台脱离进程启动后立即返回不阻塞；
// 2. 异步捕获 cmd.Wait() 错误与 stderr 写入 slog.Warn；
// 3. 超长 stderr 严格截断在缓冲上限内（stderr_truncated=true）且绝不阻塞子进程退出。
func TestSpawnDetachedDaemonCapturesWaitErrorAndBoundedStderr(t *testing.T) {
	t.Run("捕获非零退出错误与stderr并记Warn", func(t *testing.T) {
		logs := &daemonTestLogHandler{min: slog.LevelDebug}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		done := make(chan struct{})
		var gotErr error
		var gotStderr string
		var gotTruncated bool

		cmd := exec.Command(os.Args[0], "-test.run=^TestDaemonHelperProcess$")
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "DAEMON_HELPER_MODE=exit_err")

		start := time.Now()
		if err := startDetachedDaemonCommand(cmd, "fake-displaykvmd", daemonStderrMaxBytes, func(_ int, waitErr error, stderr string, truncated bool) {
			gotErr = waitErr
			gotStderr = stderr
			gotTruncated = truncated
			close(done)
		}); err != nil {
			t.Fatalf("startDetachedDaemonCommand 启动失败: %v", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("脱离后台启动不应阻塞调用方: elapsed=%v", elapsed)
		}

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("等待子进程回收超时")
		}
		if gotErr == nil {
			t.Fatal("非零退出子进程必须捕获 cmd.Wait() 错误")
		}
		if !strings.Contains(gotStderr, "daemon startup boom: lock busy") || gotTruncated {
			t.Fatalf("stderr 捕获异常: stderr=%q truncated=%v", gotStderr, gotTruncated)
		}

		sawWarn := false
		for _, r := range logs.snapshot() {
			if r.level == slog.LevelWarn && strings.Contains(r.msg, "后台进程异常退出") {
				if strings.Contains(fmt.Sprint(r.attrs["stderr"]), "daemon startup boom") &&
					r.attrs["stderr_truncated"] == false &&
					r.attrs["binary"] == "fake-displaykvmd" &&
					r.attrs["error"] != nil {
					sawWarn = true
				}
			}
		}
		if !sawWarn {
			t.Fatalf("未捕获包含 stderr 与 error 的 Warn 日志: %+v", logs.snapshot())
		}
	})

	t.Run("超长stderr严格截断且不阻塞子进程", func(t *testing.T) {
		logs := &daemonTestLogHandler{min: slog.LevelWarn}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		const limit = 256
		done := make(chan struct{})
		var gotErr error
		var gotStderr string
		var gotTruncated bool

		cmd := exec.Command(os.Args[0], "-test.run=^TestDaemonHelperProcess$")
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "DAEMON_HELPER_MODE=flood_stderr")

		if err := startDetachedDaemonCommand(cmd, "fake-displaykvmd", limit, func(_ int, waitErr error, stderr string, truncated bool) {
			gotErr = waitErr
			gotStderr = stderr
			gotTruncated = truncated
			close(done)
		}); err != nil {
			t.Fatalf("启动超长 stderr 子进程失败: %v", err)
		}

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("超长 stderr 子进程退出超时（可能发生管道写阻塞）")
		}
		if gotErr == nil {
			t.Fatal("期望捕获非零退出错误")
		}
		if !gotTruncated || len(gotStderr) > limit {
			t.Fatalf("超长 stderr 必须截断至 %d 字节内并标记 truncated=true: len=%d truncated=%v", limit, len(gotStderr), gotTruncated)
		}

		sawTruncatedWarn := false
		for _, r := range logs.snapshot() {
			if r.level == slog.LevelWarn && r.attrs["stderr_truncated"] == true {
				sawTruncatedWarn = true
			}
		}
		if !sawTruncatedWarn {
			t.Fatalf("未在 Warn 日志中记录 stderr_truncated=true: %+v", logs.snapshot())
		}
	})

	t.Run("spawnDetachedDaemon入口直测非阻塞与异步捕获", func(t *testing.T) {
		logs := &daemonTestLogHandler{min: slog.LevelWarn}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		// 测试二进制不识别 -settings 参数，会在全平台迅速写 stderr 并以非零码退出。
		if err := spawnDetachedDaemon(os.Args[0], filepath.Join(t.TempDir(), "settings.json")); err != nil {
			t.Fatalf("spawnDetachedDaemon 启动失败: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, r := range logs.snapshot() {
				if r.level == slog.LevelWarn && strings.Contains(r.msg, "后台进程异常退出") && strings.TrimSpace(fmt.Sprint(r.attrs["stderr"])) != "" {
					return
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("spawnDetachedDaemon 未异步记录异常退出与 stderr 日志: %+v", logs.snapshot())
	})
}

func mustSymlinkOrSkipNonCIWindows(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
		if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
			(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
			t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
		}
		t.Fatalf("创建符号链接失败: %v", err)
	}
}

func TestDaemonLauncherResolveOrCreateSettingsPathSecurityAndFallback(t *testing.T) {
	t.Run("档案读取非ErrNotExist错误直接阻断且不创建默认配置", func(t *testing.T) {
		home := t.TempDir()
		userCfg := t.TempDir()
		corruptErr := errors.New("corrupt service profile")
		launcher := NewDaemonLauncher(fakeProfileReader{err: corruptErr})
		launcher.homeDir = func() (string, error) { return home, nil }
		launcher.userConfigDir = func() (string, error) { return userCfg, nil }

		_, err := launcher.ResolveOrCreateSettingsPath(context.Background(), "")
		if !errors.Is(err, corruptErr) || model.CodeOf(err) != model.CodeInvalidConfig {
			t.Fatalf("损坏档案必须立即阻断并返回 CodeInvalidConfig: %v", err)
		}
		defaultPath := filepath.Join(home, ".config", "displaykvm", "settings.json")
		if _, statErr := os.Lstat(defaultPath); !os.IsNotExist(statErr) {
			t.Fatalf("损坏档案阻断时严禁创建默认配置: %v", statErr)
		}
	})

	t.Run("档案ConfigPath为相对路径_不存在_目录_软链均直接阻断", func(t *testing.T) {
		home := t.TempDir()
		userCfg := t.TempDir()
		targetFile := filepath.Join(t.TempDir(), "real-settings.json")
		if err := os.WriteFile(targetFile, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		dirPath := t.TempDir()
		symlinkPath := filepath.Join(t.TempDir(), "link-settings.json")
		cases := []struct {
			name string
			path string
		}{
			{name: "relative", path: "relative/settings.json"},
			{name: "missing", path: filepath.Join(t.TempDir(), "missing.json")},
			{name: "directory", path: dirPath},
			{name: "symlink", path: symlinkPath},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.name == "symlink" {
					mustSymlinkOrSkipNonCIWindows(t, targetFile, tc.path)
				}
				launcher := NewDaemonLauncher(fakeProfileReader{
					profile: loginstart.ServiceProfile{Version: 2, ConfigPath: tc.path},
				})
				launcher.homeDir = func() (string, error) { return home, nil }
				launcher.userConfigDir = func() (string, error) { return userCfg, nil }

				_, err := launcher.ResolveOrCreateSettingsPath(context.Background(), "")
				if model.CodeOf(err) != model.CodeInvalidConfig {
					t.Fatalf("%s 场景应返回 CodeInvalidConfig，实际: %v", tc.name, err)
				}
				defaultPath := filepath.Join(home, ".config", "displaykvm", "settings.json")
				if _, statErr := os.Lstat(defaultPath); !os.IsNotExist(statErr) {
					t.Fatalf("%s 场景严禁穿透创建默认配置: %v", tc.name, statErr)
				}
			})
		}
	})

	t.Run("默认路径预置软链或目录时在写入前阻断", func(t *testing.T) {
		newDefault := func(t *testing.T) (string, string) {
			t.Helper()
			home := t.TempDir()
			cfgDir := filepath.Join(home, ".config", "displaykvm")
			if err := os.MkdirAll(cfgDir, 0o700); err != nil {
				t.Fatal(err)
			}
			return home, filepath.Join(cfgDir, "settings.json")
		}

		t.Run("directory", func(t *testing.T) {
			home, defaultPath := newDefault(t)
			// 目录占位同样必须被阻断。
			if err := os.Mkdir(defaultPath, 0o700); err != nil {
				t.Fatal(err)
			}
			launcher := NewDaemonLauncher(fakeProfileReader{err: os.ErrNotExist})
			launcher.homeDir = func() (string, error) { return home, nil }

			if _, err := launcher.ResolveOrCreateSettingsPath(context.Background(), ""); model.CodeOf(err) != model.CodeInvalidConfig {
				t.Fatalf("默认路径为目录时必须阻断并返回 CodeInvalidConfig: %v", err)
			}
		})

		t.Run("symlink", func(t *testing.T) {
			home, defaultPath := newDefault(t)
			realTarget := filepath.Join(t.TempDir(), "victim.json")
			original := []byte("original-content")
			if err := os.WriteFile(realTarget, original, 0o600); err != nil {
				t.Fatal(err)
			}
			mustSymlinkOrSkipNonCIWindows(t, realTarget, defaultPath)
			launcher := NewDaemonLauncher(fakeProfileReader{err: os.ErrNotExist})
			launcher.homeDir = func() (string, error) { return home, nil }

			if _, err := launcher.ResolveOrCreateSettingsPath(context.Background(), ""); model.CodeOf(err) != model.CodeInvalidConfig {
				t.Fatalf("默认路径为软链时必须阻断并返回 CodeInvalidConfig: %v", err)
			}
			got, err := os.ReadFile(realTarget)
			if err != nil || !bytes.Equal(got, original) {
				t.Fatalf("软链目标不得被写入或破坏: content=%q err=%v", string(got), err)
			}
		})

		t.Run("dangling_symlink", func(t *testing.T) {
			home, defaultPath := newDefault(t)
			// 悬空软链同样必须被 os.Lstat 拦截。
			mustSymlinkOrSkipNonCIWindows(t, filepath.Join(t.TempDir(), "dangling.json"), defaultPath)
			launcher := NewDaemonLauncher(fakeProfileReader{err: os.ErrNotExist})
			launcher.homeDir = func() (string, error) { return home, nil }

			if _, err := launcher.ResolveOrCreateSettingsPath(context.Background(), ""); model.CodeOf(err) != model.CodeInvalidConfig {
				t.Fatalf("默认路径为悬空软链时必须阻断并返回 CodeInvalidConfig: %v", err)
			}
		})
	})

	t.Run("homeDir失败时回退userConfigDir且双失败返回CodePermissionDenied", func(t *testing.T) {
		userCfg := t.TempDir()
		launcher := NewDaemonLauncher(nil)
		launcher.homeDir = func() (string, error) { return "", errors.New("no home") }
		launcher.userConfigDir = func() (string, error) { return userCfg, nil }

		got, err := launcher.ResolveOrCreateSettingsPath(context.Background(), "")
		if err != nil {
			t.Fatalf("homeDir 失败时应回退 userConfigDir: %v", err)
		}
		want := filepath.Join(userCfg, "displaykvm", "settings.json")
		if got != want {
			t.Fatalf("回退路径不一致: got=%q want=%q", got, want)
		}

		launcher.userConfigDir = func() (string, error) { return "", errors.New("no config dir") }
		if _, err := launcher.ResolveOrCreateSettingsPath(context.Background(), ""); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("homeDir 与 userConfigDir 均失败应返回 CodePermissionDenied: %v", err)
		}
	})
}

func TestDaemonLauncherLookPathSecurityValidation(t *testing.T) {
	t.Run("默认校验钩子拒收真实存在的软链", func(t *testing.T) {
		dir := t.TempDir()
		realBin := filepath.Join(dir, "real-displaykvmd")
		writeFakeExecutable(t, realBin)
		linkBin := filepath.Join(dir, "displaykvmd")
		mustSymlinkOrSkipNonCIWindows(t, realBin, linkBin)

		launcher := NewDaemonLauncher(nil)
		launcher.executable = func() (string, error) { return "", errors.New("no sibling") }
		launcher.lookPath = func(string) (string, error) { return linkBin, nil }

		if _, err := launcher.FindDaemonBinary(); model.CodeOf(err) != model.CodeBackendUnavailable {
			t.Fatalf("默认 LookPath 校验必须拒收软链并返回 CodeBackendUnavailable: %v", err)
		}
	})

	t.Run("可注入校验钩子拦截不合格候选", func(t *testing.T) {
		dir := t.TempDir()
		candidate := filepath.Join(dir, "displaykvmd")
		writeFakeExecutable(t, candidate)

		rejectErr := errors.New("unexpected buildinfo module")
		launcher := NewDaemonLauncher(nil)
		launcher.executable = func() (string, error) { return "", errors.New("no sibling") }
		launcher.lookPath = func(string) (string, error) { return candidate, nil }
		launcher.validateLookPath = func(path string) error {
			if path != candidate {
				t.Fatalf("校验钩子收到意外路径: %q", path)
			}
			return rejectErr
		}

		_, err := launcher.FindDaemonBinary()
		if !errors.Is(err, rejectErr) || model.CodeOf(err) != model.CodeBackendUnavailable {
			t.Fatalf("自定义校验钩子失败应拒收候选: %v", err)
		}
	})
}

func TestDaemonLauncherStartEarlyExitReportsBoundedStderr(t *testing.T) {
	setup := func(t *testing.T) (*DaemonLauncher, string) {
		t.Helper()
		home := t.TempDir()
		binDir := t.TempDir()
		binName := "displaykvmd"
		if runtime.GOOS == "windows" {
			binName = "displaykvmd.exe"
		}
		daemonBin := filepath.Join(binDir, binName)
		writeFakeExecutable(t, daemonBin)

		launcher := NewDaemonLauncher(nil)
		launcher.executable = func() (string, error) { return filepath.Join(binDir, "DisplayKVM"), nil }
		launcher.homeDir = func() (string, error) { return home, nil }
		launcher.pollTimeout = 5 * time.Second
		launcher.pollBackoffs = []time.Duration{2 * time.Second}
		return launcher, daemonBin
	}

	t.Run("子进程早退后仅复核1次Reconnect并携带受限stderr立即返回", func(t *testing.T) {
		launcher, _ := setup(t)
		var reconnectCalls atomic.Int32
		reconn := &fakeReconnector{
			onReconnect: func(int) error {
				reconnectCalls.Add(1)
				return errors.New("daemon offline")
			},
		}
		hugeStderr := strings.Repeat("Z", daemonStderrMaxBytes+512)
		launcher.spawnWithExit = func(_, _ string, onExit func(daemonExitEvent)) error {
			go func() {
				time.Sleep(20 * time.Millisecond)
				onExit(daemonExitEvent{
					pid:       4242,
					err:       errors.New("exit status 2"),
					stderr:    hugeStderr,
					truncated: false,
				})
			}()
			return nil
		}

		start := time.Now()
		err := launcher.Start(context.Background(), reconn)
		elapsed := time.Since(start)
		if model.CodeOf(err) != model.CodeDaemonUnavailable {
			t.Fatalf("早退应返回 CodeDaemonUnavailable: %v", err)
		}
		if elapsed > 1*time.Second {
			t.Fatalf("早退后不应空等完整 pollTimeout: elapsed=%v", elapsed)
		}
		// 1 次 Start 入口探活 + 1 次早退终态复核 = 2 次。
		if got := reconnectCalls.Load(); got != 2 {
			t.Fatalf("早退后应仅做 1 次终态 Reconnect 复核（总计 2 次），实际=%d", got)
		}
		msg := err.Error()
		if !strings.Contains(msg, "已截断至 8KB") || strings.Contains(msg, hugeStderr) {
			t.Fatalf("早退错误必须截断超长 stderr 并附截断标记: len=%d", len(msg))
		}
		if len(msg) > daemonStderrMaxBytes+256 {
			t.Fatalf("早退错误总长度超出受限预期: len=%d", len(msg))
		}
	})

	t.Run("真实子进程早退立即失败并透出stderr摘要", func(t *testing.T) {
		launcher, _ := setup(t)
		reconn := &fakeReconnector{failCount: 100}
		launcher.spawnWithExit = func(binary, _ string, onExit func(daemonExitEvent)) error {
			cmd := exec.Command(os.Args[0], "-test.run=^TestDaemonHelperProcess$")
			cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "DAEMON_HELPER_MODE=exit_err")
			return startDetachedDaemonCommand(cmd, binary, daemonStderrMaxBytes, func(pid int, waitErr error, stderr string, truncated bool) {
				onExit(daemonExitEvent{pid: pid, err: waitErr, stderr: stderr, truncated: truncated})
			})
		}

		start := time.Now()
		err := launcher.Start(context.Background(), reconn)
		elapsed := time.Since(start)
		if model.CodeOf(err) != model.CodeDaemonUnavailable {
			t.Fatalf("真实早退应返回 CodeDaemonUnavailable: %v", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("真实早退不应空等完整 pollTimeout: elapsed=%v", elapsed)
		}
		if !strings.Contains(err.Error(), "daemon startup boom: lock busy") {
			t.Fatalf("早退错误应透出子进程 stderr 摘要: %v", err)
		}
	})

	t.Run("早退但终态Reconnect成功时视为就绪返回nil", func(t *testing.T) {
		launcher, _ := setup(t)
		reconn := &fakeReconnector{failCount: 1}
		launcher.spawnWithExit = func(_, _ string, onExit func(daemonExitEvent)) error {
			go func() {
				time.Sleep(15 * time.Millisecond)
				onExit(daemonExitEvent{pid: 99, err: nil, stderr: ""})
			}()
			return nil
		}

		if err := launcher.Start(context.Background(), reconn); err != nil {
			t.Fatalf("早退后终态 Reconnect 成功应返回 nil: %v", err)
		}
	})

	t.Run("多字节UTF8跨越8KB截断边界不产生乱码", func(t *testing.T) {
		// 3 字节中文字符重复后 8192 % 3 == 2，硬按字节切片必然在末尾留下 2 字节残缺码元。
		zhStderr := strings.Repeat("错", daemonStderrMaxBytes/3+100)

		buf := newBoundedStderrBuffer(daemonStderrMaxBytes)
		// 模拟跨写边界：先写入前半段，再写入超出上限的后半段。
		split := 100
		if _, err := buf.Write([]byte(zhStderr[:split])); err != nil {
			t.Fatalf("首次写入失败: %v", err)
		}
		if _, err := buf.Write([]byte(zhStderr[split:])); err != nil {
			t.Fatalf("二次写入失败: %v", err)
		}
		gotBuf, gotTrunc := buf.Snapshot()
		if !gotTrunc || len(gotBuf) > daemonStderrMaxBytes || !utf8.ValidString(gotBuf) || strings.ContainsRune(gotBuf, utf8.RuneError) {
			t.Fatalf("boundedStderrBuffer 截断中文后必须保持合法 UTF-8: len=%d truncated=%v valid=%v", len(gotBuf), gotTrunc, utf8.ValidString(gotBuf))
		}
		if wantLen := (daemonStderrMaxBytes / 3) * 3; len(gotBuf) != wantLen {
			t.Fatalf("截断后应回退至完整字符边界: got=%d want=%d", len(gotBuf), wantLen)
		}

		// 经 Start + formatDaemonEarlyExitError 端到端验证。
		launcher, _ := setup(t)
		reconn := &fakeReconnector{failCount: 100}
		launcher.spawnWithExit = func(_, _ string, onExit func(daemonExitEvent)) error {
			go func() {
				time.Sleep(15 * time.Millisecond)
				onExit(daemonExitEvent{
					pid:       5150,
					err:       errors.New("exit status 2"),
					stderr:    zhStderr,
					truncated: false,
				})
			}()
			return nil
		}
		err := launcher.Start(context.Background(), reconn)
		if model.CodeOf(err) != model.CodeDaemonUnavailable {
			t.Fatalf("早退应返回 CodeDaemonUnavailable: %v", err)
		}
		msg := err.Error()
		if !utf8.ValidString(msg) || strings.ContainsRune(msg, utf8.RuneError) {
			t.Fatalf("早退错误消息含非法 UTF-8 或替换符: valid=%v", utf8.ValidString(msg))
		}
		if !strings.Contains(msg, "已截断至 8KB") {
			t.Fatalf("早退错误应包含截断提示: %q", msg)
		}

		// 前部既有非法字节不得因尾部截断回退而被误删。
		mixed := "\xff" + strings.Repeat("a", daemonStderrMaxBytes-3) + "中"
		trimmed := trimIncompleteTrailingUTF8(mixed[:daemonStderrMaxBytes])
		if len(trimmed) != daemonStderrMaxBytes-2 || !strings.HasPrefix(trimmed, "\xffaaa") {
			t.Fatalf("trimIncompleteTrailingUTF8 应仅剥离尾部残缺码元: len=%d", len(trimmed))
		}
	})
}
