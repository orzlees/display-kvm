package logging

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRotatingWriterSizeSplitAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 12, 6, 23, 30, 0, 123*int(time.Millisecond), time.Local)

	w, err := NewRotatingWriter(dir, "displaykvmd", 120, WithWriterClock(func() time.Time { return fixedNow }))
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}
	defer func() { _ = w.Close() }()

	// 写入多条记录，在同一固定时间戳下触发多次轮转，验证归档命名严格单调且绝不互相覆盖丢行。
	var expectedLines []string
	for i := 0; i < 25; i++ {
		line := fmt.Sprintf("entry-%02d: payload-for-rotation-check-1234567890\n", i)
		expectedLines = append(expectedLines, line)
		n, err := w.Write([]byte(line))
		if err != nil {
			t.Fatalf("Write(%d) error: %v", i, err)
		}
		if n != len(line) {
			t.Fatalf("Write(%d) n = %d, want %d", i, n, len(line))
		}
	}

	// 单条日志大于 maxBytes 时，先轮转旧非空文件再完整写入该大日志，不得产生 0 字节空归档。
	oversized := "oversized-" + strings.Repeat("X", 200) + "\n"
	expectedLines = append(expectedLines, oversized)
	if _, err := w.Write([]byte(oversized)); err != nil {
		t.Fatalf("Write(oversized) error: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}

	archiveRe := regexp.MustCompile(`^displaykvmd-\d{8}-\d{6}\.\d{3}\.log$`)
	archiveCount := 0
	seenLines := make(map[string]int)

	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(dir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			t.Fatalf("ReadFile(%s) error: %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("file %q should not be empty (0 bytes)", name)
		}
		if name != "displaykvmd.log" {
			if !archiveRe.MatchString(name) {
				t.Fatalf("unexpected archive name %q", name)
			}
			archiveCount++
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			seenLines[line+"\n"]++
		}
	}

	if archiveCount < 5 {
		t.Fatalf("archiveCount = %d, want >= 5", archiveCount)
	}
	for _, want := range expectedLines {
		if seenLines[want] != 1 {
			t.Fatalf("line %q count = %d, want 1", strings.TrimSpace(want), seenLines[want])
		}
	}
	if len(seenLines) != len(expectedLines) {
		t.Fatalf("total distinct lines = %d, want %d", len(seenLines), len(expectedLines))
	}
}

func TestRotatingWriterPermissionsAndSymlinkSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits and symlink creation require non-Windows")
	}

	base := t.TempDir()
	logDir := filepath.Join(base, "isolated_logs")
	w, err := NewRotatingWriter(logDir, "desktop", 1024)
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}
	if _, err := w.Write([]byte("hello\n")); err != nil {
		t.Fatalf("Write() error: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	dirInfo, err := os.Lstat(logDir)
	if err != nil {
		t.Fatalf("Lstat(logDir) error: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("logDir perm = %o, want no group/other bits (0700)", perm)
	}

	fileInfo, err := os.Lstat(filepath.Join(logDir, "desktop.log"))
	if err != nil {
		t.Fatalf("Lstat(desktop.log) error: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm&0o177 != 0 {
		t.Fatalf("active file perm = %o, want 0600", perm)
	}

	// 符号链接日志目录必须被拒绝。
	realTarget := filepath.Join(base, "real_target")
	if err := os.Mkdir(realTarget, 0o700); err != nil {
		t.Fatalf("Mkdir() error: %v", err)
	}
	symlinkDir := filepath.Join(base, "symlink_dir")
	if err := os.Symlink(realTarget, symlinkDir); err != nil {
		t.Fatalf("Symlink() error: %v", err)
	}
	if _, err := NewRotatingWriter(symlinkDir, "desktop", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("NewRotatingWriter() on symlink dir err = %v, want ErrUnsafePath and os.ErrPermission", err)
	}

	// 既有 0755 目录应放行（兼容 umask 022 下新建的自定义目录）；0775 与 0777 必须拒绝。
	dir0755 := filepath.Join(base, "dir_0755")
	if err := os.Mkdir(dir0755, 0o755); err != nil {
		t.Fatalf("Mkdir(0755) error: %v", err)
	}
	if err := os.Chmod(dir0755, 0o755); err != nil {
		t.Fatalf("Chmod(0755) error: %v", err)
	}
	w0755, err := NewRotatingWriter(dir0755, "desktop", 1024)
	if err != nil {
		t.Fatalf("NewRotatingWriter(0755 existing dir) unexpected error: %v", err)
	}
	if err := w0755.Close(); err != nil {
		t.Fatalf("Close(0755) error: %v", err)
	}

	for _, badPerm := range []os.FileMode{0o775, 0o777} {
		badDir := filepath.Join(base, fmt.Sprintf("dir_%o", badPerm))
		if err := os.Mkdir(badDir, 0o700); err != nil {
			t.Fatalf("Mkdir(%o) error: %v", badPerm, err)
		}
		if err := os.Chmod(badDir, badPerm); err != nil {
			t.Fatalf("Chmod(%o) error: %v", badPerm, err)
		}
		if _, err := NewRotatingWriter(badDir, "desktop", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("NewRotatingWriter(%o dir) err = %v, want ErrUnsafePath and os.ErrPermission", badPerm, err)
		}
	}

	// 符号链接活跃日志文件必须被拒绝（防止覆盖外部文件）。
	outsideFile := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("precious"), 0o600); err != nil {
		t.Fatalf("WriteFile(outside) error: %v", err)
	}
	symFileDir := filepath.Join(base, "symfile_dir")
	if err := os.Mkdir(symFileDir, 0o700); err != nil {
		t.Fatalf("Mkdir() error: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(symFileDir, "desktop.log")); err != nil {
		t.Fatalf("Symlink(active) error: %v", err)
	}
	if _, err := NewRotatingWriter(symFileDir, "desktop", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("NewRotatingWriter() on symlink active file err = %v, want ErrUnsafePath and os.ErrPermission", err)
	}
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(gotOutside) != "precious" {
		t.Fatalf("outside file altered: content=%q err=%v", string(gotOutside), err)
	}

	// 无读端 FIFO 必须通过 O_NONBLOCK 立即拒绝且不得挂起启动。
	fifoDir := filepath.Join(base, "fifo_dir")
	if err := os.Mkdir(fifoDir, 0o700); err != nil {
		t.Fatalf("Mkdir(fifoDir) error: %v", err)
	}
	fifoPath := filepath.Join(fifoDir, "desktop.log")
	if out, err := exec.Command("mkfifo", "-m", "0600", fifoPath).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo() error: %v (%s)", err, string(out))
	}
	done := make(chan error, 1)
	go func() {
		_, openErr := NewRotatingWriter(fifoDir, "desktop", 1024)
		done <- openErr
	}()
	select {
	case fifoErr := <-done:
		if !errors.Is(fifoErr, ErrUnsafePath) || !errors.Is(fifoErr, os.ErrPermission) {
			t.Fatalf("NewRotatingWriter(FIFO) err = %v, want ErrUnsafePath and os.ErrPermission", fifoErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("NewRotatingWriter(FIFO) hung waiting for reader")
	}

	// 硬链接与过宽权限活跃文件必须被拒绝。
	hardDir := filepath.Join(base, "hard_dir")
	if err := os.Mkdir(hardDir, 0o700); err != nil {
		t.Fatalf("Mkdir(hardDir) error: %v", err)
	}
	if err := os.Link(outsideFile, filepath.Join(hardDir, "desktop.log")); err != nil {
		t.Fatalf("Link() error: %v", err)
	}
	if _, err := NewRotatingWriter(hardDir, "desktop", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("NewRotatingWriter(hardlink) err = %v, want ErrUnsafePath and os.ErrPermission", err)
	}

	wideFileDir := filepath.Join(base, "wide_file_dir")
	if err := os.Mkdir(wideFileDir, 0o700); err != nil {
		t.Fatalf("Mkdir(wideFileDir) error: %v", err)
	}
	wideLog := filepath.Join(wideFileDir, "desktop.log")
	if err := os.WriteFile(wideLog, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile(wideLog) error: %v", err)
	}
	if err := os.Chmod(wideLog, 0o644); err != nil {
		t.Fatalf("Chmod(wideLog) error: %v", err)
	}
	if _, err := NewRotatingWriter(wideFileDir, "desktop", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("NewRotatingWriter(0644 active file) err = %v, want ErrUnsafePath and os.ErrPermission", err)
	}
}

func TestRotatingWriterConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	w, err := NewRotatingWriter(dir, "concurrent", 512)
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}

	const workers = 12
	const linesPerWorker = 40

	var wg sync.WaitGroup
	errCh := make(chan error, workers*linesPerWorker)
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < linesPerWorker; i++ {
				line := fmt.Sprintf("worker=%02d seq=%03d payload=concurrent-write-check\n", id, i)
				if _, writeErr := w.Write([]byte(line)); writeErr != nil {
					errCh <- writeErr
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)

	for writeErr := range errCh {
		t.Fatalf("concurrent Write() error: %v", writeErr)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected rotated archives + active file, got %d files", len(entries))
	}

	seen := make(map[string]int, workers*linesPerWorker)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s) error: %v", e.Name(), err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line != "" {
				seen[line]++
			}
		}
	}

	wantTotal := workers * linesPerWorker
	if len(seen) != wantTotal {
		t.Fatalf("distinct lines = %d, want %d", len(seen), wantTotal)
	}
	for line, count := range seen {
		if count != 1 {
			t.Fatalf("line %q count = %d, want 1", line, count)
		}
	}
}

func TestRotatingWriterReconfigureDirAndFallback(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "dir1")
	dir2 := filepath.Join(t.TempDir(), "dir2")

	var fallback bytes.Buffer
	w, err := NewRotatingWriter(dir1, "displaykvmd", 1024, WithWriterFallback(&fallback))
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}

	if _, err := w.Write([]byte("before-switch\n")); err != nil {
		t.Fatalf("Write(before) error: %v", err)
	}

	// 切换到非法目录（已存在的普通文件）必须失败并原子保留原句柄。
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("file"), 0o600); err != nil {
		t.Fatalf("WriteFile(blocking) error: %v", err)
	}
	if err := w.Reconfigure(blockingFile, "displaykvmd", 1024); err == nil {
		t.Fatalf("Reconfigure(blockingFile) expected error, got nil")
	}
	if _, err := w.Write([]byte("still-in-dir1\n")); err != nil {
		t.Fatalf("Write(after failed reconfigure) error: %v", err)
	}

	// 正常切换到 dir2：旧目录句柄应立即关闭（可安全删除旧目录），新写入落到 dir2。
	if err := w.Reconfigure(dir2, "displaykvmd", 2048); err != nil {
		t.Fatalf("Reconfigure(dir2) error: %v", err)
	}
	if got := w.ActivePath(); got != filepath.Join(dir2, "displaykvmd.log") {
		t.Fatalf("ActivePath() = %q, want %q", got, filepath.Join(dir2, "displaykvmd.log"))
	}

	dir1Data, err := os.ReadFile(filepath.Join(dir1, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("ReadFile(dir1) error: %v", err)
	}
	if !strings.Contains(string(dir1Data), "before-switch") || !strings.Contains(string(dir1Data), "still-in-dir1") {
		t.Fatalf("dir1 content unexpected: %q", string(dir1Data))
	}
	if err := os.RemoveAll(dir1); err != nil {
		t.Fatalf("RemoveAll(dir1) failed (old handle may still be open): %v", err)
	}

	if _, err := w.Write([]byte("after-switch\n")); err != nil {
		t.Fatalf("Write(after) error: %v", err)
	}
	dir2Data, err := os.ReadFile(filepath.Join(dir2, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("ReadFile(dir2) error: %v", err)
	}
	if !strings.Contains(string(dir2Data), "after-switch") {
		t.Fatalf("dir2 content unexpected: %q", string(dir2Data))
	}

	// 模拟底层文件被外部意外关闭以验证写失败安全降级到 fallback。
	w.mu.Lock()
	_ = w.file.Close()
	w.mu.Unlock()
	if _, err := w.Write([]byte("degraded-payload\n")); err == nil {
		t.Fatalf("Write() on broken fd expected error, got nil")
	}
	if !strings.Contains(fallback.String(), "degraded-payload") {
		t.Fatalf("fallback buffer = %q, want degraded-payload", fallback.String())
	}

	// 故障后下次写入应自动重开活跃文件实现自愈。
	if _, err := w.Write([]byte("recovered-payload\n")); err != nil {
		t.Fatalf("Write(recovered) error: %v", err)
	}
	dir2After, err := os.ReadFile(filepath.Join(dir2, "displaykvmd.log"))
	if err != nil {
		t.Fatalf("ReadFile(dir2 after recovery) error: %v", err)
	}
	if !strings.Contains(string(dir2After), "recovered-payload") {
		t.Fatalf("dir2 after recovery missing recovered-payload: %q", string(dir2After))
	}

	// 关闭后幂等且拒绝写入。
	if err := w.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	if _, err := w.Write([]byte("after-close\n")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Write(after close) err = %v, want ErrClosed", err)
	}
}

func TestRotatingWriterMaxArchivesAndRotateCooldown(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	w, err := NewRotatingWriter(
		dir,
		"capped",
		100,
		WithWriterClock(func() time.Time { return now }),
		WithMaxArchives(3),
	)
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}
	defer func() { _ = w.Close() }()

	// 写入足以触发远超 3 次轮转的数据，验证历史归档总数稳定不超过 3。
	payload := strings.Repeat("Z", 80) + "\n"
	for i := 0; i < 10; i++ {
		if _, err := w.Write([]byte(payload)); err != nil {
			t.Fatalf("Write(%d) error: %v", i, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error: %v", err)
	}
	archiveCount := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "capped-") && strings.HasSuffix(e.Name(), ".log") {
			archiveCount++
		}
	}
	if archiveCount != 3 {
		t.Fatalf("archiveCount = %d, want 3", archiveCount)
	}

	// 验证轮转失败冷却阈值基于重开恢复后的 w.size + 64 KiB 计算（不会因 closeFileLocked 清零而退化）。
	coolDir := t.TempDir()
	coolNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	cw, err := NewRotatingWriter(
		coolDir,
		"cool",
		1024,
		WithWriterClock(func() time.Time { return coolNow }),
	)
	if err != nil {
		t.Fatalf("NewRotatingWriter(cool) error: %v", err)
	}
	defer func() { _ = cw.Close() }()

	initial := bytes.Repeat([]byte("A"), 80*1024)
	if _, err := cw.Write(initial); err != nil {
		t.Fatalf("Write(initial) error: %v", err)
	}

	// 实盘路径验证：若非 root 且在 Unix 上，将目录临时设为 0500 使 os.Rename 失败而 openLocked 重开成功，
	// 确认冷却阈值基于恢复后的 w.size + 64 KiB 计算（不会因 closeFileLocked 清零而退化）。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(coolDir, 0o500); err != nil {
			t.Fatalf("Chmod(coolDir, 0500) error: %v", err)
		}
		defer func() { _ = os.Chmod(coolDir, 0o700) }()

		small := bytes.Repeat([]byte("B"), 1024)
		if _, err := cw.Write(small); err != nil {
			t.Fatalf("Write(small triggering failed rotate) unexpected error: %v", err)
		}
		cw.mu.Lock()
		wantAfterReopen := int64(len(initial)+len(small)) + rotateRetryBytes
		// recordRotateFailureLocked 基于重开后的 80 KiB 计算阈值，再写入 small 后总大小仍小于阈值。
		if cw.nextRotateRetrySize != int64(len(initial))+rotateRetryBytes {
			got := cw.nextRotateRetrySize
			cw.mu.Unlock()
			t.Fatalf("nextRotateRetrySize after failed rotate = %d, want %d (len(initial)+64KiB)", got, int64(len(initial))+rotateRetryBytes)
		}
		firstRetryAt := cw.nextRotateRetry
		cw.mu.Unlock()

		// 冷却期内继续小增量写入，不应重试并刷新 nextRotateRetry。
		coolNow = coolNow.Add(500 * time.Millisecond)
		if _, err := cw.Write(small); err != nil {
			t.Fatalf("Write(small during cooldown) error: %v", err)
		}
		cw.mu.Lock()
		if !cw.nextRotateRetry.Equal(firstRetryAt) || cw.size >= wantAfterReopen {
			gotRetry := cw.nextRotateRetry
			gotSize := cw.size
			cw.mu.Unlock()
			t.Fatalf("cooldown broken unexpectedly: retry=%v (want %v), size=%d", gotRetry, firstRetryAt, gotSize)
		}
		// 恢复目录权限并推进时间超过 2s 后，下一次写入应正常完成轮转并清零冷却状态。
		cw.mu.Unlock()
		if err := os.Chmod(coolDir, 0o700); err != nil {
			t.Fatalf("Chmod(coolDir, 0700) error: %v", err)
		}
		coolNow = coolNow.Add(2 * time.Second)
		if _, err := cw.Write(small); err != nil {
			t.Fatalf("Write(after cooldown recovery) error: %v", err)
		}
		cw.mu.Lock()
		if !cw.nextRotateRetry.IsZero() || cw.nextRotateRetrySize != 0 {
			cw.mu.Unlock()
			t.Fatalf("cooldown state not cleared after successful rotation")
		}
		cw.mu.Unlock()
		return
	}

	cw.mu.Lock()
	cw.recordRotateFailureLocked(cw.size)
	wantRetrySize := cw.size + rotateRetryBytes
	if cw.nextRotateRetrySize != wantRetrySize {
		cw.mu.Unlock()
		t.Fatalf("nextRotateRetrySize = %d, want %d", cw.nextRotateRetrySize, wantRetrySize)
	}
	if cw.shouldAttemptRotateLocked() {
		cw.mu.Unlock()
		t.Fatalf("shouldAttemptRotateLocked() = true immediately after failure, want false")
	}
	cw.size += 1024
	coolNow = coolNow.Add(500 * time.Millisecond)
	if cw.shouldAttemptRotateLocked() {
		cw.mu.Unlock()
		t.Fatalf("shouldAttemptRotateLocked() = true before 2s and 64KiB, want false")
	}
	cw.size = wantRetrySize
	if !cw.shouldAttemptRotateLocked() {
		cw.mu.Unlock()
		t.Fatalf("shouldAttemptRotateLocked() = false at retry size threshold, want true")
	}
	cw.size = wantRetrySize - 100
	coolNow = coolNow.Add(2 * time.Second)
	if !cw.shouldAttemptRotateLocked() {
		cw.mu.Unlock()
		t.Fatalf("shouldAttemptRotateLocked() = false after 2s cooldown, want true")
	}
	cw.mu.Unlock()
}

func TestRotatingWriterInvalidMaxBytesAndDirCollision(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewRotatingWriter(dir, "bad", 0); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewRotatingWriter(maxBytes=0) err = %v, want ErrInvalidConfig", err)
	}

	w, err := NewRotatingWriter(dir, "good", 1024)
	if err != nil {
		t.Fatalf("NewRotatingWriter() error: %v", err)
	}
	defer func() { _ = w.Close() }()

	if err := w.Reconfigure(dir, "good", -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Reconfigure(maxBytes=-1) err = %v, want ErrInvalidConfig", err)
	}

	if runtime.GOOS != "windows" {
		collideDir := filepath.Join(dir, "collide.log")
		if err := os.Mkdir(collideDir, 0o700); err != nil {
			t.Fatalf("Mkdir(collide.log) error: %v", err)
		}
		if _, err := NewRotatingWriter(dir, "collide", 1024); !errors.Is(err, ErrUnsafePath) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("NewRotatingWriter(dir colliding with active log) err = %v, want ErrUnsafePath and os.ErrPermission", err)
		}
	}
}
