package logging

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCleanerWhitelistAndProtection(t *testing.T) {
	base := t.TempDir()
	logDir := filepath.Join(base, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	oldTime := now.Add(-10 * 24 * time.Hour)
	freshTime := now.Add(-2 * 24 * time.Hour)

	writeFileWithTime := func(path, content string, ts time.Time) int64 {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error: %v", path, err)
		}
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s) error: %v", path, err)
		}
		return int64(len(content))
	}

	// 1. 应被清理的过期合法归档（含毫秒与无毫秒两种格式）。
	expired1 := filepath.Join(logDir, "displaykvmd-20261130-080000.123.log")
	expired2 := filepath.Join(logDir, "displaykvmd-20261130-090000.log")
	wantFreed := writeFileWithTime(expired1, "old-archive-one\n", oldTime)
	wantFreed += writeFileWithTime(expired2, "old-archive-two-longer\n", oldTime)

	// 2. 未过期的合法归档：必须保留。
	freshArchive := filepath.Join(logDir, "displaykvmd-20261208-120000.000.log")
	writeFileWithTime(freshArchive, "fresh-archive\n", freshTime)

	// 3. 活跃日志（即使 mtime 很旧）：必须保留。
	activeLog := filepath.Join(logDir, "displaykvmd.log")
	writeFileWithTime(activeLog, "active-log\n", oldTime)

	// 4. 其他组件归档、用户无关文件、伪造非法日期归档：全部必须保留。
	preservedFiles := []string{
		filepath.Join(logDir, "desktop-20261130-080000.000.log"),
		filepath.Join(logDir, "notes.txt"),
		filepath.Join(logDir, "custom.log"),
		filepath.Join(logDir, "displaykvmd.log.bak"),
		filepath.Join(logDir, "displaykvmd-backup.log"),
		filepath.Join(logDir, "displaykvmd-20261130.log"),
		filepath.Join(logDir, "displaykvmd-99999999-999999.000.log"),
		filepath.Join(logDir, "prefix-displaykvmd-20261130-080000.000.log"),
	}
	for _, p := range preservedFiles {
		writeFileWithTime(p, "keep-me\n", oldTime)
	}

	// 5. 同名归档模式的子目录：必须保留。
	matchingSubdir := filepath.Join(logDir, "displaykvmd-20261130-100000.000.log")
	if err := os.Mkdir(matchingSubdir, 0o700); err != nil {
		t.Fatalf("Mkdir(matchingSubdir) error: %v", err)
	}
	_ = os.Chtimes(matchingSubdir, oldTime, oldTime)

	// 6. 指向目录外的符号链接（即使文件名严格匹配归档规则）：链接本身与外部目标均不得删除。
	outsideFile := filepath.Join(base, "outside-secret.txt")
	writeFileWithTime(outsideFile, "outside-precious\n", oldTime)
	symlinkArchive := filepath.Join(logDir, "displaykvmd-20261130-110000.000.log")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outsideFile, symlinkArchive); err != nil {
			t.Fatalf("Symlink() error: %v", err)
		}
	}

	res, err := cleanDirAt(logDir, []string{"displaykvmd"}, 7, now)
	if err != nil {
		t.Fatalf("cleanDirAt() error: %v", err)
	}
	if res.RemovedFiles != 2 {
		t.Fatalf("RemovedFiles = %d, want 2", res.RemovedFiles)
	}
	if res.FreedBytes != wantFreed {
		t.Fatalf("FreedBytes = %d, want %d", res.FreedBytes, wantFreed)
	}

	// 验证过期归档已删除。
	for _, gone := range []string{expired1, expired2} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %q to be deleted, stat err = %v", gone, err)
		}
	}

	// 验证所有应保护的对象完好无损。
	mustExist := append([]string{freshArchive, activeLog, matchingSubdir, outsideFile}, preservedFiles...)
	if runtime.GOOS != "windows" {
		mustExist = append(mustExist, symlinkArchive)
	}
	for _, keep := range mustExist {
		if _, err := os.Lstat(keep); err != nil {
			t.Fatalf("protected path %q was unexpectedly removed or inaccessible: %v", keep, err)
		}
	}
}

func TestCleanerSymlinkDirAndEdgeCases(t *testing.T) {
	// 不存在的目录返回 0 且不报错。
	res, err := CleanDir(filepath.Join(t.TempDir(), "does-not-exist"), []string{"displaykvmd"}, 7)
	if err != nil {
		t.Fatalf("CleanDir(non-existent) unexpected error: %v", err)
	}
	if res.RemovedFiles != 0 || res.FreedBytes != 0 {
		t.Fatalf("CleanDir(non-existent) = %+v, want zero", res)
	}

	// 负保留天数报错且包装 ErrInvalidConfig。
	if _, err := CleanDir(t.TempDir(), []string{"displaykvmd"}, -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("CleanDir(retention=-1) err = %v, want ErrInvalidConfig", err)
	}

	// retentionDays == 0 清理全部匹配归档但保留活跃日志与无关文件。
	dirZero := t.TempDir()
	now := time.Now()
	arch := filepath.Join(dirZero, "desktop-20261206-100000.000.log")
	active := filepath.Join(dirZero, "desktop.log")
	unrelated := filepath.Join(dirZero, "readme.txt")
	for _, p := range []string{arch, active, unrelated} {
		if err := os.WriteFile(p, []byte("data\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error: %v", p, err)
		}
		_ = os.Chtimes(p, now.Add(-time.Second), now.Add(-time.Second))
	}
	resZero, err := cleanDirAt(dirZero, []string{"desktop"}, 0, now)
	if err != nil {
		t.Fatalf("cleanDirAt(retention=0) error: %v", err)
	}
	if resZero.RemovedFiles != 1 {
		t.Fatalf("RemovedFiles(retention=0) = %d, want 1", resZero.RemovedFiles)
	}
	if _, err := os.Lstat(active); err != nil {
		t.Fatalf("active log should be kept when retention=0: %v", err)
	}
	if _, err := os.Lstat(unrelated); err != nil {
		t.Fatalf("unrelated file should be kept when retention=0: %v", err)
	}

	// 符号链接目录本身必须被拒绝，目标目录中的任何文件都不应被删。
	if runtime.GOOS != "windows" {
		base := t.TempDir()
		realDir := filepath.Join(base, "real")
		if err := os.Mkdir(realDir, 0o700); err != nil {
			t.Fatalf("Mkdir() error: %v", err)
		}
		targetArchive := filepath.Join(realDir, "displaykvmd-20200101-000000.000.log")
		if err := os.WriteFile(targetArchive, []byte("old"), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}
		old := time.Now().Add(-365 * 24 * time.Hour)
		_ = os.Chtimes(targetArchive, old, old)

		symDir := filepath.Join(base, "sym")
		if err := os.Symlink(realDir, symDir); err != nil {
			t.Fatalf("Symlink() error: %v", err)
		}
		if _, err := CleanDir(symDir, []string{"displaykvmd"}, 7); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("CleanDir(symlink dir) err = %v, want ErrUnsafePath and os.ErrPermission", err)
		}
		if _, err := os.Lstat(targetArchive); err != nil {
			t.Fatalf("file inside symlink target dir should not be deleted: %v", err)
		}

		// 组/全局可写目录（如 0777）必须被 verifyLogDir 拒绝并返回 ErrUnsafePath。
		worldWritableDir := filepath.Join(base, "world-writable")
		if err := os.Mkdir(worldWritableDir, 0o700); err != nil {
			t.Fatalf("Mkdir(world-writable) error: %v", err)
		}
		if err := os.Chmod(worldWritableDir, 0o777); err != nil {
			t.Fatalf("Chmod(0777) error: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(worldWritableDir, 0o700) })
		wwArchive := filepath.Join(worldWritableDir, "displaykvmd-20200101-000000.000.log")
		if err := os.WriteFile(wwArchive, []byte("old"), 0o600); err != nil {
			t.Fatalf("WriteFile(wwArchive) error: %v", err)
		}
		_ = os.Chtimes(wwArchive, old, old)
		if _, err := CleanDir(worldWritableDir, []string{"displaykvmd"}, 7); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("CleanDir(0777 dir) err = %v, want ErrUnsafePath and os.ErrPermission", err)
		}
		if _, err := os.Lstat(wwArchive); err != nil {
			t.Fatalf("archive inside 0777 dir should not be deleted: %v", err)
		}
	}
}

func TestCleanerStartupAndPeriodic(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	oldTime := now.Add(-15 * 24 * time.Hour)

	startupExpired := filepath.Join(dir, "displaykvmd-20261125-080000.000.log")
	if err := os.WriteFile(startupExpired, []byte("expired-on-startup\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(startupExpired) error: %v", err)
	}
	_ = os.Chtimes(startupExpired, oldTime, oldTime)

	cfg := DefaultConfig()
	cfg.Dir = dir
	cfg.FileBase = "displaykvmd"
	cfg.AutoClean = true
	cfg.RetentionDays = 7
	cfg.CleanupInterval = 20 * time.Millisecond

	mgr, err := New(cfg, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	// 启动清理应在 New 返回时即完成。
	if _, err := os.Lstat(startupExpired); !os.IsNotExist(err) {
		t.Fatalf("startup expired archive still exists: err=%v", err)
	}

	// 运行期间出现的新过期归档应由周期定时清理器自动清除。
	periodicExpired := filepath.Join(dir, "displaykvmd-20261124-080000.000.log")
	if err := os.WriteFile(periodicExpired, []byte("expired-periodic\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(periodicExpired) error: %v", err)
	}
	_ = os.Chtimes(periodicExpired, oldTime, oldTime)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(periodicExpired); os.IsNotExist(err) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("periodic cleaner did not remove %q within timeout", periodicExpired)
}

func TestCleanerHugeRetentionDaysNoOverflow(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	oldTime := now.Add(-365 * 24 * time.Hour)

	archive := filepath.Join(dir, "displaykvmd-20251210-120000.000.log")
	if err := os.WriteFile(archive, []byte("precious-archive\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	if err := os.Chtimes(archive, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes() error: %v", err)
	}

	// 覆盖最大合法边界（106751）以及会导致 time.Duration 溢出的大值（106752、999999、math.MaxInt）。
	for _, days := range []int{int(maxRetentionDurationDays), int(maxRetentionDurationDays) + 1, 999999, math.MaxInt} {
		res, err := cleanDirAt(dir, []string{"displaykvmd"}, days, now)
		if err != nil {
			t.Fatalf("cleanDirAt(days=%d) unexpected error: %v", days, err)
		}
		if res.RemovedFiles != 0 || res.FreedBytes != 0 {
			t.Fatalf("cleanDirAt(days=%d) = %+v, want zero removals", days, res)
		}
		if _, err := os.Lstat(archive); err != nil {
			t.Fatalf("archive unexpectedly removed for retentionDays=%d: %v", days, err)
		}
	}
}

func TestCleanerMaxArchivesEnforcedWithHugeRetentionDays(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)

	// 构造 4 个未过期归档（其中最后两个 modTime 相同，验证按 (modTime, name) 升序淘汰最旧者）。
	names := []string{
		"displaykvmd-20261210-080000.000.log", // 最旧（t0）
		"displaykvmd-20261210-090000.000.log", // 次旧（t1）
		"displaykvmd-20261210-100000.000.log", // t2, 名称更小
		"displaykvmd-20261210-100000.001.log", // t2, 名称更大（应保留）
	}
	times := []time.Time{
		now.Add(-4 * time.Hour),
		now.Add(-3 * time.Hour),
		now.Add(-2 * time.Hour),
		now.Add(-2 * time.Hour),
	}
	for i, name := range names {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("archive-data\n"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error: %v", name, err)
		}
		if err := os.Chtimes(p, times[i], times[i]); err != nil {
			t.Fatalf("Chtimes(%s) error: %v", name, err)
		}
	}
	active := filepath.Join(dir, "displaykvmd.log")
	if err := os.WriteFile(active, []byte("active\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(active) error: %v", err)
	}
	unrelated := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(unrelated) error: %v", err)
	}

	// 超大 retentionDays 仅跳过过期判断，不跳过 maxArchives=2 的上限淘汰。
	res, err := cleanDirAtWithLimit(dir, []string{"displaykvmd"}, math.MaxInt, 2, now)
	if err != nil {
		t.Fatalf("cleanDirAtWithLimit() error: %v", err)
	}
	if res.RemovedFiles != 2 || res.FreedBytes != int64(2*len("archive-data\n")) {
		t.Fatalf("cleanDirAtWithLimit() = %+v, want RemovedFiles=2 FreedBytes=%d", res, 2*len("archive-data\n"))
	}
	for _, gone := range names[:2] {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected oldest archive %q to be evicted, err=%v", gone, err)
		}
	}
	for _, keep := range []string{filepath.Join(dir, names[2]), filepath.Join(dir, names[3]), active, unrelated} {
		if _, err := os.Lstat(keep); err != nil {
			t.Fatalf("expected %q to be preserved, err=%v", keep, err)
		}
	}
}
