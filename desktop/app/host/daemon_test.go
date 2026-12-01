package host

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
