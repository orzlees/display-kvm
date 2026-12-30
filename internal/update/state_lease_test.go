package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func realTempStateDir(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	return filepath.Join(base, "update")
}

func TestStateAtomicWriteReadAndTruncation(t *testing.T) {
	stateDir := realTempStateDir(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	longNotes := strings.Repeat("中文更新说明-🚀-", 600) + "\x00hidden"

	want := State{
		SchemaVersion:         StateSchemaVersion,
		Status:                StatusAvailable,
		Topology:              TopologyCoreOnly,
		InstallDir:            "/opt/displaykvm",
		LastDesktopInstallDir: "/opt/displaykvm-gui",
		ETag:                  `"etag-1"`,
		ETagIncludePrerelease: true,
		LastCheckedAt:         &now,
		TargetVersion:         "v26.02.01",
		TargetPrerelease:      true,
		PublishedAt:           "2026-02-01T10:00:00Z",
		ReleaseURL:            "https://github.com/orzlees/display-kvm/releases/tag/v26.02.01",
		ReleaseNotes:          longNotes,
		AssetNames:            []string{"displaykvm-v26.02.01-linux-amd64.tar.gz"},
	}

	if err := WriteStateAtomic(stateDir, want); err != nil {
		t.Fatalf("WriteStateAtomic 失败: %v", err)
	}
	got, err := ReadStateSnapshot(StateFilePath(stateDir))
	if err != nil {
		t.Fatalf("ReadStateSnapshot 失败: %v", err)
	}
	if got.Status != StatusAvailable || got.TargetVersion != "v26.02.01" || got.ETag != `"etag-1"` {
		t.Fatalf("读回状态不符: %+v", got)
	}
	if len(got.ReleaseNotes) > MaxReleaseNotesBytes || !utf8.ValidString(got.ReleaseNotes) || strings.ContainsRune(got.ReleaseNotes, '\x00') {
		t.Fatalf("ReleaseNotes 截断或清洗失败: len=%d validUTF8=%t", len(got.ReleaseNotes), utf8.ValidString(got.ReleaseNotes))
	}
	if runtime.GOOS != "windows" {
		dirInfo, _ := os.Lstat(stateDir)
		fileInfo, _ := os.Lstat(StateFilePath(stateDir))
		if dirInfo.Mode().Perm() != 0o700 || fileInfo.Mode().Perm() != 0o600 {
			t.Fatalf("私有权限不符: dir=%#o file=%#o", dirInfo.Mode().Perm(), fileInfo.Mode().Perm())
		}
	}
}

func TestStateReadRejectsSymlinkBadPermAndOversize(t *testing.T) {
	t.Run("rejects_unix_0644_perm", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix 0644 权限校验仅在 Unix 宿主适用")
		}
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		statePath := StateFilePath(stateDir)
		if err := os.Chmod(statePath, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateSnapshot(statePath); err == nil {
			t.Fatal("0644 状态文件未被拒绝")
		}
	})

	t.Run("rejects_symlink", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		statePath := StateFilePath(stateDir)
		realTarget := filepath.Join(filepath.Dir(stateDir), "outside.json")
		if err := os.WriteFile(realTarget, []byte(`{"schema_version":1,"status":"idle"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(statePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realTarget, statePath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("Windows 环境无符号链接创建权限: %v", err)
			}
			t.Fatal(err)
		}
		if _, err := ReadStateSnapshot(statePath); err == nil {
			t.Fatal("符号链接状态文件未被拒绝读取")
		}
		if err := WriteStateAtomic(stateDir, NewIdleState()); err == nil {
			t.Fatal("符号链接目标未被拒绝覆盖写入")
		}
	})

	t.Run("rejects_oversize_and_corrupt_cross_platform", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		statePath := StateFilePath(stateDir)

		oversize := make([]byte, MaxStateBytes+10)
		for i := range oversize {
			oversize[i] = ' '
		}
		if err := os.WriteFile(statePath, oversize, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateSnapshot(statePath); err == nil {
			t.Fatal("超大状态文件未被拒绝")
		}

		if err := os.WriteFile(statePath, []byte(`{"schema_version":1,"status":`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateSnapshot(statePath); err == nil {
			t.Fatal("损坏 JSON 状态文件未被拒绝")
		}
	})
}

func TestLockTryAndBlockingAcquire(t *testing.T) {
	stateDir := realTempStateDir(t)
	lock1, err := TryAcquireLock(stateDir)
	if err != nil {
		t.Fatalf("首次加锁失败: %v", err)
	}
	if _, err := TryAcquireLock(stateDir); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("重复非阻塞加锁期望 ErrLockBusy，实际 %v", err)
	}

	// 有界超时等待在未释放时返回 ErrLockBusy
	if _, err := AcquireLockBlocking(context.Background(), stateDir, 60*time.Millisecond); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("超时阻塞加锁期望 ErrLockBusy，实际 %v", err)
	}

	// 持锁者在 50ms 后释放，阻塞等待者应成功拿到锁
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = lock1.Release()
	}()
	lock2, err := AcquireLockBlocking(context.Background(), stateDir, 2*time.Second)
	if err != nil {
		t.Fatalf("释放后阻塞加锁应成功，实际 %v", err)
	}
	if err := lock2.Release(); err != nil {
		t.Fatalf("释放 lock2 失败: %v", err)
	}
}

func TestIsHolderAliveAndPIDReuseDefense(t *testing.T) {
	selfLease := CurrentProcessLease(RoleDaemon)
	if !IsHolderAlive(selfLease) {
		t.Fatalf("当前进程租约应判定存活: %+v", selfLease)
	}
	// 同 PID 但启动时间戳不同（模拟 PID 复用）必须判死
	reused := selfLease
	reused.StartedAtUnixNano++
	if IsHolderAlive(reused) {
		t.Fatal("PID 复用（启动时间不同）必须判定为已死亡")
	}
	// 注入其他 PID 存活核验
	origQuery := queryProcessStartTime
	t.Cleanup(func() { queryProcessStartTime = origQuery })
	queryProcessStartTime = func(pid int) (int64, bool) {
		if pid == 999991 {
			return 1234567890, true
		}
		return 0, false
	}
	if !IsHolderAlive(HolderLease{PID: 999991, StartedAtUnixNano: 1234567890, Role: RoleDaemon}) {
		t.Fatal("精确匹配的外部活跃进程应判存活")
	}
	if IsHolderAlive(HolderLease{PID: 999991, StartedAtUnixNano: 9999999999, Role: RoleDaemon}) {
		t.Fatal("外部 PID 复用应判死")
	}
	if IsHolderAlive(HolderLease{PID: 999992, StartedAtUnixNano: 1234567890, Role: RoleDaemon}) {
		t.Fatal("已退出外部进程应判死")
	}
}

func TestRecoverStaleLease_SweepsOrphanOrPreservesStagedReady(t *testing.T) {
	stateDir := realTempStateDir(t)
	installDir := filepath.Join(filepath.Dir(stateDir), "install")
	if err := ensurePrivateStateDir(stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}

	deadHolder := &HolderLease{PID: 999999, StartedAtUnixNano: 1, Role: RoleDaemon}

	// 场景 A：无 staged-ready.json，孤儿暂存目录必须清扫并收敛回 idle
	orphan1 := filepath.Join(stateDir, StageDirPrefix+"orphan1")
	orphan2 := filepath.Join(installDir, StageDirPrefix+"orphan2")
	for _, d := range []string{orphan1, orphan2} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	st := State{SchemaVersion: StateSchemaVersion, Status: StatusStaging, Holder: deadHolder}
	recovered, err := RecoverStaleLease(stateDir, installDir, &st)
	if err != nil || !recovered {
		t.Fatalf("RecoverStaleLease(无staged-ready) 失败: recovered=%t err=%v", recovered, err)
	}
	if st.Status != StatusIdle || st.Reason != ReasonRecoveredFromStaleLease || st.Holder != nil {
		t.Fatalf("收敛状态不符: %+v", st)
	}
	for _, d := range []string{orphan1, orphan2} {
		if _, err := os.Stat(d); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("孤儿暂存目录未被清理: %s", d)
		}
	}

	// 场景 B：存在校验完好的 staged-ready.json，保留对应暂存目录、清扫其他孤儿并收敛为 staged_pending_restart
	validStage := filepath.Join(stateDir, StageDirPrefix+"valid")
	extraOrphan := filepath.Join(stateDir, StageDirPrefix+"stale")
	for _, d := range []string{validStage, extraOrphan} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	meta := StagedReadyMeta{
		SchemaVersion: StateSchemaVersion,
		Version:       "v26.03.01",
		Topology:      TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     validStage,
		AssetNames:    []string{"displaykvm-v26.03.01-darwin-arm64.tar.gz"},
	}
	rawMeta, _ := json.Marshal(meta)
	if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, rawMeta); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawMeta)
	digest := hex.EncodeToString(sum[:])

	st2 := State{
		SchemaVersion:    StateSchemaVersion,
		Status:           StatusApplying,
		Holder:           deadHolder,
		StagedMetaSHA256: digest,
	}
	recovered, err = RecoverStaleLease(stateDir, installDir, &st2)
	if err != nil || !recovered {
		t.Fatalf("RecoverStaleLease(有效staged-ready) 失败: recovered=%t err=%v", recovered, err)
	}
	if st2.Status != StatusStagedPendingRestart || st2.StagedDir != validStage || st2.TargetVersion != "v26.03.01" || st2.Reason != ReasonRecoveredFromStaleLease {
		t.Fatalf("未正确收敛为 staged_pending_restart: %+v", st2)
	}
	if _, err := os.Stat(validStage); err != nil {
		t.Fatalf("有效暂存目录不应被删除: %v", err)
	}
	if _, err := os.Stat(extraOrphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("额外孤儿目录未被清理: %s", extraOrphan)
	}

	// 场景 C：活着的持锁者不应触发恢复
	live := CurrentProcessLease(RoleDaemon)
	st3 := State{SchemaVersion: StateSchemaVersion, Status: StatusDownloading, Holder: &live}
	if rec, err := RecoverStaleLease(stateDir, installDir, &st3); err != nil || rec || st3.Status != StatusDownloading {
		t.Fatalf("活跃持锁者不应被误恢复: rec=%t err=%v st=%+v", rec, err, st3)
	}

	// 场景 D：WriteStagedReadyAtomic 空白状态目录快速失败
	for _, badDir := range []string{"", "   "} {
		if _, _, err := WriteStagedReadyAtomic(badDir, meta); err == nil {
			t.Fatalf("WriteStagedReadyAtomic(%q) 应当快速失败", badDir)
		}
	}
}
