package update

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestColdStart_BackupCleanupRespectsLockAndStagedReady(t *testing.T) {
	root := realTempDir(t)
	stateDir := filepath.Join(root, "state")
	installDir := filepath.Join(root, "install")
	_ = os.MkdirAll(installDir, 0o755)

	backups := []string{
		filepath.Join(installDir, ".displaykvm-prev-11223344"),
		filepath.Join(installDir, ".displaykvm-backup-55667788.bak"),
		filepath.Join(installDir, ".displaykvm-relay-99aabbcc.exe"),
	}
	createBackups := func() {
		for _, p := range backups {
			if err := os.WriteFile(p, []byte("in-flight"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertAllExist := func(ctx string) {
		t.Helper()
		for _, p := range backups {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("%s: 不得误删在途备份 %s: %v", ctx, filepath.Base(p), err)
			}
		}
	}
	assertAllRemoved := func(ctx string) {
		t.Helper()
		for _, p := range backups {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("%s: 应已清理旧备份 %s: %v", ctx, filepath.Base(p), err)
			}
		}
	}

	// 场景 1：持住 update.lock 时冷启动（含 reexec）绝不能误删在途备份与接力副本。
	createBackups()
	lock, err := TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = MaybeCommitOnColdStart(RoleDaemon, nil, ColdStartOptions{StateDir: stateDir, InstallDir: installDir, CurrentVersion: "v1.0.0"})
	assertAllExist("持锁非reexec冷启动")
	t.Setenv(EnvUpdateReexec, "1")
	_ = MaybeCommitOnColdStart(RoleDaemon, nil, ColdStartOptions{StateDir: stateDir, InstallDir: installDir, CurrentVersion: "v2.0.0"})
	assertAllExist("持锁reexec冷启动")
	_ = lock.Release()

	// 场景 2：存在有效 staged-ready.json 时（即便未持锁，例如另进程正准备提交），绝不能误删备份。
	_, _ = setupStagedDirForCommit(t, installDir, stateDir, installDir, "", TopologyCoreOnly, false, map[string]string{
		"displaykvmd": "daemon-v2",
	})
	_ = MaybeCommitOnColdStart(RoleDaemon, nil, ColdStartOptions{
		StateDir: stateDir, InstallDir: installDir, CurrentVersion: "v1.0.0",
		IsDaemonBusyFunc: func() bool { return true },
	})
	assertAllExist("存在staged-ready且未消费")
	t.Setenv(EnvUpdateReexec, "1")
	_ = MaybeCommitOnColdStart(RoleDaemon, nil, ColdStartOptions{StateDir: stateDir, InstallDir: installDir, CurrentVersion: "v2.0.0"})
	assertAllExist("存在staged-ready且reexec")

	// 场景 3：释锁且移除 staged-ready.json 后再次冷启动，彻底清扫全部旧备份。
	removeStagedReadyIfRegular(StagedReadyPath(stateDir))
	_ = MaybeCommitOnColdStart(RoleDaemon, nil, ColdStartOptions{StateDir: stateDir, InstallDir: installDir, CurrentVersion: "v2.0.0"})
	assertAllRemoved("释锁且无staged-ready后冷启动")
}

func TestColdStart_RejectsMismatchedInstallDir(t *testing.T) {
	root := realTempDir(t)
	stateDir := filepath.Join(root, "state")
	appA := filepath.Join(root, "DisplayKvm.app")
	appAMacOS := filepath.Join(appA, "Contents", "MacOS")
	appBMacOS := filepath.Join(root, "OtherDisplayKvm.app", "Contents", "MacOS")
	_ = os.MkdirAll(appAMacOS, 0o755)
	_ = os.MkdirAll(appBMacOS, 0o755)

	_, _ = setupStagedDirForCommit(t, root, stateDir, appAMacOS, appA, TopologyMacOSApp, false, map[string]string{
		"DisplayKvm.app/Contents/MacOS/displaykvmd": "v2",
	})
	started := false
	handled := MaybeCommitOnColdStart(RoleDesktop, nil, ColdStartOptions{
		StateDir: stateDir, InstallDir: appBMacOS, CurrentVersion: "v1.0.0", GOOS: "darwin",
		StartRelayFunc: func(string, []string) error { started = true; return nil },
		ExitFunc:       func(int) {},
	})
	if handled || started {
		t.Fatal("不同 InstallDir 的 .app 不得误接管他包暂存更新")
	}
}

func TestRelay_LockTimeoutKeepsAliveWithDirectReexec(t *testing.T) {
	root := realTempDir(t)
	stateDir := filepath.Join(root, "state")
	installDir := filepath.Join(root, "DisplayKvm.app", "Contents", "MacOS")
	_ = os.MkdirAll(installDir, 0o755)

	// 预先持住 update.lock 制造锁超时
	lock, err := TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	var launchedExe string
	var launchedArgs, launchedEnv []string
	args := buildRelayCLIArgs(RoleDesktop, stateDir, installDir, 12345, time.Now().UnixNano(), []string{"-settings", "/tmp/a.json"})
	handled, code := RunRelayFromArgs(args, RelayRuntimeOptions{
		GOOS:              "darwin",
		LockTimeout:       50 * time.Millisecond,
		WaitParentFunc:    func(int, int64, time.Duration) error { return nil },
		SleepFunc:         func(time.Duration) {},
		LaunchFunc: func(exe string, argv []string, env []string) error {
			launchedExe, launchedArgs, launchedEnv = exe, argv, env
			return nil
		},
	})
	if !handled || code != 0 {
		t.Fatalf("锁超时保活重拉原版后应返回 handled=true, code=0: got handled=%v code=%d", handled, code)
	}
	wantExe := filepath.Join(installDir, "displaykvm")
	if launchedExe != wantExe {
		t.Fatalf("lock_failed 应直拉可执行文件以透传 REEXEC（避免 macOS open 死循环）: got=%q want=%q", launchedExe, wantExe)
	}
	if !slices.Equal(launchedArgs, []string{"-settings", "/tmp/a.json"}) {
		t.Fatalf("lock_failed 保活重拉未透传原始参数: got=%v", launchedArgs)
	}
	if !slices.Contains(launchedEnv, EnvUpdateReexec+"=1") {
		t.Fatalf("lock_failed 保活重拉必须注入 %s=1", EnvUpdateReexec)
	}
	logRaw, err := os.ReadFile(filepath.Join(stateDir, RelayLogFileName))
	if err != nil || !strings.Contains(string(logRaw), "[lock_failed]") {
		t.Fatalf("update-relay.log 必须记录 lock_failed: err=%v log=%s", err, string(logRaw))
	}
}

func TestRelay_FailRelayCommitCleansOrphansAndZerosStagedFields(t *testing.T) {
	t.Run("staged_invalid_cleans_orphans_and_persists_failed", func(t *testing.T) {
		root := realTempDir(t)
		stateDir := filepath.Join(root, "state")
		installDir := filepath.Join(root, "install")
		_ = os.MkdirAll(installDir, 0o755)
		orphan := filepath.Join(installDir, StageDirPrefix+"orphan-invalid")
		_ = os.MkdirAll(orphan, 0o700)

		if err := WriteStateAtomic(stateDir, State{
			SchemaVersion:    StateSchemaVersion,
			Status:           StatusStagedPendingRestart,
			StagedDir:        orphan,
			StagedMetaSHA256: strings.Repeat("a", 64),
		}); err != nil {
			t.Fatal(err)
		}
		if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, []byte(`{"schema_version":1,"version":"bad"}`)); err != nil {
			t.Fatal(err)
		}

		args := buildRelayCLIArgs(RoleDaemon, stateDir, installDir, 12345, time.Now().UnixNano(), nil)
		handled, code := RunRelayFromArgs(args, RelayRuntimeOptions{
			WaitParentFunc: func(int, int64, time.Duration) error { return nil },
			LaunchFunc:     func(string, []string, []string) error { return nil },
			SleepFunc:      func(time.Duration) {},
		})
		if !handled || code != 0 {
			t.Fatalf("staged_invalid 保活重拉后应返回 handled=true code=0: got %v %d", handled, code)
		}
		if _, err := os.Stat(orphan); !os.IsNotExist(err) {
			t.Fatalf("staged_invalid 必须清扫孤儿暂存目录: %v", err)
		}
		if _, err := os.Stat(StagedReadyPath(stateDir)); !os.IsNotExist(err) {
			t.Fatalf("staged_invalid 必须删除 staged-ready.json: %v", err)
		}
		st, err := ReadStateSnapshot(StateFilePath(stateDir))
		if err != nil || st.Status != StatusFailed || st.LastErrorCode != "staged_invalid" || st.StagedDir != "" || st.StagedMetaSHA256 != "" || st.Holder != nil {
			t.Fatalf("staged_invalid 落盘状态异常: err=%v st=%+v", err, st)
		}
	})

	t.Run("commit_failed_cleans_orphans_and_persists_failed", func(t *testing.T) {
		root := realTempDir(t)
		stateDir := filepath.Join(root, "state")
		installDir := filepath.Join(root, "install")
		_ = os.MkdirAll(installDir, 0o755)

		meta, digest := setupStagedDirForCommit(t, installDir, stateDir, installDir, "", TopologyCoreOnly, false, map[string]string{
			"displaykvmd": "daemon-v2",
		})
		if err := WriteStateAtomic(stateDir, State{
			SchemaVersion:    StateSchemaVersion,
			Status:           StatusStagedPendingRestart,
			StagedDir:        meta.StagedDir,
			StagedMetaSHA256: digest,
		}); err != nil {
			t.Fatal(err)
		}

		args := buildRelayCLIArgs(RoleDaemon, stateDir, installDir, 12345, time.Now().UnixNano(), nil)
		handled, code := RunRelayFromArgs(args, RelayRuntimeOptions{
			WaitParentFunc: func(int, int64, time.Duration) error { return nil },
			CommitFunc:     func(StagedReadyMeta, CommitOptions) error { return errors.New("simulated commit fail") },
			LaunchFunc:     func(string, []string, []string) error { return nil },
			SleepFunc:      func(time.Duration) {},
		})
		if !handled || code != 0 {
			t.Fatalf("commit_failed 保活重拉后应返回 handled=true code=0: got %v %d", handled, code)
		}
		if _, err := os.Stat(meta.StagedDir); !os.IsNotExist(err) {
			t.Fatalf("commit_failed 必须清扫暂存目录: %v", err)
		}
		if _, err := os.Stat(StagedReadyPath(stateDir)); !os.IsNotExist(err) {
			t.Fatalf("commit_failed 必须删除 staged-ready.json: %v", err)
		}
		st, err := ReadStateSnapshot(StateFilePath(stateDir))
		if err != nil || st.Status != StatusFailed || st.LastErrorCode != "commit_failed" || st.StagedDir != "" || st.StagedMetaSHA256 != "" || st.Holder != nil {
			t.Fatalf("commit_failed 落盘状态异常: err=%v st=%+v", err, st)
		}
	})
}
