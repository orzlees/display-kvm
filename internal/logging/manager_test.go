package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestManagerReconfigureLevelDirSizeAndCleaner(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "logs-1")
	dir2 := filepath.Join(t.TempDir(), "logs-2")

	cfg := DefaultConfig()
	cfg.Dir = dir1
	cfg.FileBase = "displaykvmd"
	cfg.Level = LevelWarn
	cfg.AutoClean = false
	cfg.RetentionDays = 7

	mgr, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	// 在 Reconfigure 之前派生的子 Logger 也必须实时响应等级、目录与格式变更。
	child := mgr.Logger().With("component", "ipc")

	child.Debug("suppressed-debug")
	child.Info("suppressed-info")
	child.Warn("visible-warn-1")

	data1, err := os.ReadFile(filepath.Join(dir1, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("ReadFile(dir1) error: %v", err)
	}
	if strings.Contains(string(data1), "suppressed-") {
		t.Fatalf("dir1 should not contain debug/info at warn level:\n%s", string(data1))
	}
	if !strings.Contains(string(data1), "visible-warn-1") {
		t.Fatalf("dir1 missing visible-warn-1:\n%s", string(data1))
	}

	// 在 dir2 预先放入一个过期归档和一个无关文件，验证热切目录并开启 AutoClean 后立即清理过期归档。
	if err := os.MkdirAll(dir2, 0o700); err != nil {
		t.Fatalf("MkdirAll(dir2) error: %v", err)
	}
	oldArchive := filepath.Join(dir2, "displaykvmd-20250101-000000.000.log")
	keepFile := filepath.Join(dir2, "user-note.txt")
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	for _, p := range []string{oldArchive, keepFile} {
		if err := os.WriteFile(p, []byte("old-data\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error: %v", p, err)
		}
		_ = os.Chtimes(p, oldTime, oldTime)
	}

	// 模拟共享配置热更新（不传 FileBase，应自动继承 displaykvmd）。
	nextCfg := Config{
		Dir:             dir2,
		Level:           LevelDebug,
		MaxSizeMB:       1,
		AutoClean:       true,
		RetentionDays:   7,
		Format:          FormatJSON,
		CleanupInterval: 50 * time.Millisecond,
	}
	if err := mgr.Reconfigure(nextCfg); err != nil {
		t.Fatalf("Reconfigure(dir2) error: %v", err)
	}
	if mgr.Level() != slog.LevelDebug {
		t.Fatalf("Level() = %v, want debug", mgr.Level())
	}
	if eff := mgr.EffectiveConfig(); eff.Dir != dir2 || eff.FileBase != "displaykvmd" || eff.MaxSizeMB != 1 || !eff.AutoClean {
		t.Fatalf("EffectiveConfig() unexpected: %+v", eff)
	}

	// 旧目录句柄应已立即关闭，删除旧目录应直接成功。
	if err := os.RemoveAll(dir1); err != nil {
		t.Fatalf("RemoveAll(dir1) failed after Reconfigure: %v", err)
	}

	// 热切到 dir2 并启用 AutoClean 后，dir2 内的过期归档已被清理，无关文件保留。
	if _, err := os.Lstat(oldArchive); !os.IsNotExist(err) {
		t.Fatalf("oldArchive in dir2 should be cleaned on Reconfigure, err=%v", err)
	}
	if _, err := os.Lstat(keepFile); err != nil {
		t.Fatalf("keepFile in dir2 should be preserved, err=%v", err)
	}

	// 之前派生的 child logger 应立即按新等级（debug）与新格式（JSON）写入 dir2。
	child.Debug("visible-debug-in-dir2", "ipc_token", "secret-val")

	data2, err := os.ReadFile(filepath.Join(dir2, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("ReadFile(dir2) error: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(bytesTrimSpace(data2), &parsed); err != nil {
		t.Fatalf("dir2 log is not valid JSON (%v):\n%s", err, string(data2))
	}
	if parsed["msg"] != "visible-debug-in-dir2" || parsed["component"] != "ipc" || parsed["ipc_token"] != RedactedValue {
		t.Fatalf("unexpected JSON record: %+v", parsed)
	}

	// 非法重配（无效等级）必须失败且不影响现有运行状态。
	badCfg := nextCfg
	badCfg.Level = "invalid"
	if err := mgr.Reconfigure(badCfg); err == nil {
		t.Fatalf("Reconfigure(invalid level) expected error, got nil")
	}
	if mgr.Level() != slog.LevelDebug {
		t.Fatalf("Level() changed after failed Reconfigure: %v", mgr.Level())
	}

	// 验证真实 1 MB 阈值通过 Manager 触发滚动，随后测试 CleanNow()。
	largePayload := strings.Repeat("A", 16*1024)
	for i := 0; i < 80; i++ {
		mgr.Logger().Warn("bulk", "idx", i, "blob", largePayload)
	}
	entries, err := os.ReadDir(dir2)
	if err != nil {
		t.Fatalf("ReadDir(dir2) error: %v", err)
	}
	rotated := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "displaykvmd-") && strings.HasSuffix(e.Name(), ".log") {
			rotated++
			// 将生成的归档回拨到 10 天前以验证 CleanNow() 统计。
			_ = os.Chtimes(filepath.Join(dir2, e.Name()), oldTime, oldTime)
		}
	}
	if rotated == 0 {
		t.Fatalf("expected at least 1 rotated archive after >1MB writes in dir2")
	}

	cleanRes, err := mgr.CleanNow()
	if err != nil {
		t.Fatalf("CleanNow() error: %v", err)
	}
	if cleanRes.RemovedFiles != rotated || cleanRes.FreedBytes <= 0 {
		t.Fatalf("CleanNow() = %+v, want RemovedFiles=%d FreedBytes>0", cleanRes, rotated)
	}

	// 验证 Close 优雅停止后台定时清理协程，无 goroutine 泄漏且幂等。
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	if err := mgr.Reconfigure(nextCfg); !errors.Is(err, ErrClosed) {
		t.Fatalf("Reconfigure(after close) err = %v, want ErrClosed", err)
	}
	if _, err := mgr.CleanNow(); !errors.Is(err, ErrClosed) {
		t.Fatalf("CleanNow(after close) err = %v, want ErrClosed", err)
	}
}

func TestManagerReconfigureConcurrentRaceAndNoGoroutineLeak(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")

	baseGoroutines := runtime.NumGoroutine()

	cfg := DefaultConfig()
	cfg.Dir = dirA
	cfg.FileBase = "desktop"
	cfg.Level = LevelInfo
	cfg.AutoClean = true
	cfg.CleanupInterval = 10 * time.Millisecond

	mgr, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	child := mgr.Logger().With("module", "tray")
	var wg sync.WaitGroup

	// 并发写日志协程。
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				child.Info("concurrent-log", "worker", id, "seq", i, "token", "secret-concurrent")
			}
		}(g)
	}

	// 并发热重配与 CleanNow 协程：收集全部合法操作错误，不再以 _ = 吞错。
	opErrCh := make(chan error, 64)
	wg.Add(1)
	go func() {
		defer wg.Done()
		dirs := []string{dirA, dirB}
		levels := []string{LevelDebug, LevelInfo, LevelWarn}
		formats := []string{FormatText, FormatJSON}
		for i := 0; i < 12; i++ {
			next := Config{
				Dir:             dirs[i%len(dirs)],
				Level:           levels[i%len(levels)],
				MaxSizeMB:       1,
				AutoClean:       i%2 == 0,
				RetentionDays:   7,
				Format:          formats[i%len(formats)],
				CleanupInterval: 15 * time.Millisecond,
			}
			if err := mgr.Reconfigure(next); err != nil {
				opErrCh <- err
				return
			}
			if _, err := mgr.CleanNow(); err != nil {
				opErrCh <- err
				return
			}
			_ = mgr.Config()
			_ = mgr.EffectiveConfig()
		}
	}()

	wg.Wait()
	close(opErrCh)
	for opErr := range opErrCh {
		t.Fatalf("concurrent Manager operation error: %v", opErr)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	// 等待运行时回收已退出协程，严格断言无 goroutine 泄漏（<= baseGoroutines）。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine count after Close() = %d, baseline = %d (possible leak)", runtime.NumGoroutine(), baseGoroutines)
}

func TestManagerReconfigureWhitespaceInheritAndOldCloseSync(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "sync-1")
	dir2 := filepath.Join(t.TempDir(), "sync-2")

	cfg := DefaultConfig()
	cfg.Dir = dir1
	cfg.FileBase = "displaykvmd"
	cfg.Format = FormatJSON
	cfg.Level = LevelWarn
	cfg.AutoClean = false

	mgr, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	// 传入纯空白 FileBase 与 Format 时，应继承原有 displaykvmd / json，而非退回默认值。
	wsCfg := Config{
		Dir:           dir1,
		Level:         LevelInfo,
		MaxSizeMB:     5,
		AutoClean:     false,
		RetentionDays: 7,
		FileBase:      "   ",
		Format:        "  \t ",
	}
	if err := mgr.Reconfigure(wsCfg); err != nil {
		t.Fatalf("Reconfigure(whitespace) error: %v", err)
	}
	if eff := mgr.EffectiveConfig(); eff.FileBase != "displaykvmd" || eff.Format != FormatJSON {
		t.Fatalf("whitespace Reconfigure lost inherited fields: %+v", eff)
	}

	// 模拟旧 fd 已被外部意外关闭：切换到 dir2 时新文件已成功接管，仅旧句柄 Close() 报错。
	// Manager 必须同步更新元数据、等级与 ActivePath 防止状态失步，同时把旧句柄关闭错误返回给调用方。
	mgr.writer.mu.Lock()
	_ = mgr.writer.file.Close()
	mgr.writer.mu.Unlock()

	switchCfg := Config{
		Dir:           dir2,
		Level:         LevelDebug,
		MaxSizeMB:     2,
		AutoClean:     true,
		RetentionDays: 3,
	}
	err = mgr.Reconfigure(switchCfg)
	if err == nil {
		t.Fatalf("Reconfigure() expected old-handle close error, got nil")
	}
	var closeErr *oldHandleCloseError
	if !errors.As(err, &closeErr) {
		t.Fatalf("Reconfigure() error = %T (%v), want *oldHandleCloseError", err, err)
	}
	if eff := mgr.EffectiveConfig(); eff.Dir != dir2 || eff.Level != LevelDebug || eff.MaxSizeMB != 2 || !eff.AutoClean || eff.RetentionDays != 3 {
		t.Fatalf("Manager metadata desynced after old-handle close error: %+v", eff)
	}
	if mgr.Level() != slog.LevelDebug {
		t.Fatalf("Manager Level() = %v, want debug", mgr.Level())
	}
	if got := mgr.ActivePath(); got != filepath.Join(dir2, "displaykvmd.log") {
		t.Fatalf("ActivePath() = %q, want %q", got, filepath.Join(dir2, "displaykvmd.log"))
	}

	mgr.Logger().Debug("written-to-dir2-after-close-err")
	data2, readErr := os.ReadFile(filepath.Join(dir2, "displaykvmd.log"))
	if readErr != nil {
		t.Fatalf("ReadFile(dir2) error: %v", readErr)
	}
	if !strings.Contains(string(data2), "written-to-dir2-after-close-err") {
		t.Fatalf("dir2 log missing message after reconfigure: %q", string(data2))
	}
}

func TestManagerSyncDefaultMaxArchivesLockFreeEnabledAndWarnCallback(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)

	// 预先放置 DefaultMaxArchives + 3 个未过期归档，验证启动清理透传 DefaultMaxArchives。
	for i := 0; i < DefaultMaxArchives+3; i++ {
		ts := now.Add(-time.Duration(DefaultMaxArchives+3-i) * time.Minute)
		name := fmt.Sprintf("displaykvmd-%s.log", ts.Format(archiveTimestampLayout))
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("old\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error: %v", name, err)
		}
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s) error: %v", name, err)
		}
	}

	cfg := DefaultConfig()
	cfg.Dir = dir
	cfg.FileBase = "displaykvmd"
	cfg.Level = LevelWarn
	cfg.AutoClean = true
	cfg.RetentionDays = 365
	cfg.CleanupInterval = time.Hour

	mgr, err := New(cfg, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	if mgr.writer.maxArchives != DefaultMaxArchives {
		t.Fatalf("writer.maxArchives = %d, want %d", mgr.writer.maxArchives, DefaultMaxArchives)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}
	archives := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "displaykvmd-") && strings.HasSuffix(e.Name(), ".log") {
			archives++
		}
	}
	if archives != DefaultMaxArchives {
		t.Fatalf("archive count after startup clean = %d, want %d", archives, DefaultMaxArchives)
	}

	// 验证派生子 Logger Enabled() 走无锁快判：不触发 cachedImpl 初始化也能随等级变更实时生效。
	child := mgr.Logger().With("sub", "fastpath")
	dynChild, ok := child.Handler().(*dynamicHandler)
	if !ok {
		t.Fatalf("child handler type = %T, want *dynamicHandler", child.Handler())
	}
	if dynChild.Enabled(t.Context(), slog.LevelInfo) {
		t.Fatalf("child.Enabled(Info) = true at Warn level, want false")
	}
	if dynChild.cachedImpl != nil {
		t.Fatalf("child.Enabled() unexpectedly initialized cachedImpl")
	}
	if !dynChild.Enabled(t.Context(), slog.LevelWarn) {
		t.Fatalf("child.Enabled(Warn) = false at Warn level, want true")
	}

	// 验证未注入 WithOnError 时默认清理告警回调会输出 WARN。
	mgr.reportCleanError(errors.New("simulated cleanup failure"))
	if err := mgr.Sync(); err != nil {
		t.Fatalf("Sync() error: %v", err)
	}
	data, err := os.ReadFile(mgr.ActivePath())
	if err != nil {
		t.Fatalf("ReadFile(active) error: %v", err)
	}
	if !strings.Contains(string(data), "log archive cleanup failed") || !strings.Contains(string(data), "simulated cleanup failure") {
		t.Fatalf("default clean error warning missing from log:\n%s", string(data))
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	// 关闭后再调用 Sync 返回 ErrClosed；默认回调读 closed==true 后不再写入已关闭的 logger。
	if err := mgr.Sync(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Sync(after close) err = %v, want ErrClosed", err)
	}
	mgr.reportCleanError(errors.New("post-close failure"))
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
