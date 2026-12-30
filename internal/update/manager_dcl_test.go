package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/settings"
)

func TestManager_ConcurrentPeriodicDCLAndMemorySync(t *testing.T) {
	stateDir := realTempStateDir(t)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})

	var calls atomic.Int32
	fetcher := &fakeFetcher{
		checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
			calls.Add(1)
			time.Sleep(40 * time.Millisecond)
			return CheckResult{ETag: `"etag-dcl"`, NoFormalRelease: true}, nil
		},
	}

	makeMgr := func(role string) *Manager {
		m, err := NewManager(ManagerOptions{
			Client:            fetcher,
			StateDir:          stateDir,
			SelfExe:           "/opt/dk/displaykvmd",
			GOOS:              "linux",
			GOARCH:            "amd64",
			CurrentVersion:    "v26.01.01",
			IsDevBuild:        boolPtr(false),
			Role:              role,
			InitialSettings:   settings.DefaultUpdateSettings(),
			NowFunc:           func() time.Time { return now },
			JitterFunc:        func(time.Duration) time.Duration { return 0 },
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	m1 := makeMgr(RoleDaemon)
	m2 := makeMgr(RoleDesktop)

	var wg sync.WaitGroup
	wg.Add(2)
	for _, mgr := range []*Manager{m1, m2} {
		go func(m *Manager) {
			defer wg.Done()
			if _, err := m.triggerInternal(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly}, true); err != nil {
				t.Errorf("并发周期检查报错: %v", err)
			}
		}(mgr)
	}
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("双 Manager 并发周期触发应仅产生 1 次网络请求，实际 %d", got)
	}
	for i, mgr := range []*Manager{m1, m2} {
		snap := mgr.Snapshot()
		if snap.LastCheckedAt == nil || !snap.LastCheckedAt.Equal(now) {
			t.Fatalf("实例 %d Snapshot().LastCheckedAt 未同步更新: %+v", i+1, snap)
		}
	}
}

func TestManager_TamperedStateFileFailsClosedWithoutNetwork(t *testing.T) {
	assertFailClosed := func(t *testing.T, stateDir string) {
		t.Helper()
		var calls atomic.Int32
		fetcher := &fakeFetcher{
			checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
				calls.Add(1)
				return CheckResult{NoFormalRelease: true}, nil
			},
		}
		eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
		mgr, err := NewManager(ManagerOptions{
			Client:            fetcher,
			StateDir:          stateDir,
			SelfExe:           "/opt/dk/displaykvmd",
			GOOS:              "linux",
			GOARCH:            "amd64",
			CurrentVersion:    "v26.01.01",
			IsDevBuild:        boolPtr(false),
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly, Force: true}); err == nil {
			t.Fatal("损坏或异常 update-state.json 必须 Fail-Closed 返回错误")
		}
		if calls.Load() != 0 {
			t.Fatalf("Fail-Closed 时严禁发起网络请求，实际调用 %d 次", calls.Load())
		}
	}

	t.Run("unix_0644_perm", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix 0644 权限 Fail-Closed 测试仅在 Unix 宿主适用")
		}
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(StateFilePath(stateDir), 0o644); err != nil {
			t.Fatal(err)
		}
		assertFailClosed(t, stateDir)
	})

	t.Run("corrupt_json_cross_platform", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(StateFilePath(stateDir), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertFailClosed(t, stateDir)
	})

	t.Run("oversize_state_cross_platform", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
			t.Fatal(err)
		}
		oversize := make([]byte, MaxStateBytes+10)
		for i := range oversize {
			oversize[i] = ' '
		}
		if err := os.WriteFile(StateFilePath(stateDir), oversize, 0o600); err != nil {
			t.Fatal(err)
		}
		assertFailClosed(t, stateDir)
	})
}

func TestManager_PreservesStagedPendingRestartOnSameVersionHTTP200(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"
	stateDir, installDir, readyDir, digest := seedStagedReadyFixture(t, "v26.02.01", asset)
	var stageCalled atomic.Int32
	mgr := newStagedTestManager(t, stateDir, installDir, "v26.02.01", asset,
		func(ctx context.Context, req StageRequest) (StageResult, error) {
			stageCalled.Add(1)
			return StageResult{StagedDir: readyDir, StagedMetaSHA256: digest}, nil
		})

	// 返回 HTTP 200 同版本 v26.02.01：无论 check_only 还是 stage_install 均须保持 staged_pending_restart 且 0 次调用 StageFunc
	for _, mode := range []TriggerMode{TriggerModeCheckOnly, TriggerModeStageInstall} {
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: mode, Force: true})
		if err != nil {
			t.Fatalf("mode=%s 意外失败: %v", mode, err)
		}
		assertStagedState(t, st, "v26.02.01", asset, readyDir, digest)
	}
	if stageCalled.Load() != 0 {
		t.Fatalf("同版本已就绪时 StageFunc 应调用 0 次，实际 %d", stageCalled.Load())
	}
	if _, err := os.Stat(readyDir); err != nil {
		t.Fatalf("已就绪暂存目录受损: %v", err)
	}
}

func seedStagedReadyFixture(t *testing.T, version, assetName string) (stateDir, installDir, readyDir, digest string) {
	t.Helper()
	stateDir = realTempStateDir(t)
	installDir = filepath.Join(filepath.Dir(stateDir), "install")
	readyDir = filepath.Join(stateDir, StageDirPrefix+strings.ReplaceAll(version, ".", "-"))
	if err := ensurePrivateStateDir(stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(readyDir, stagePayloadDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}
	relayPath := filepath.Join(readyDir, stagePayloadDir, "displaykvmd")
	if err := os.WriteFile(relayPath, []byte("relay-bin-"+version), 0o755); err != nil {
		t.Fatal(err)
	}
	relaySHA, _, err := hashFileSHA256(relayPath)
	if err != nil {
		t.Fatal(err)
	}
	meta := StagedReadyMeta{
		SchemaVersion: StateSchemaVersion,
		Version:       version,
		Topology:      TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     readyDir,
		AssetNames:    []string{assetName},
		RelayRelPath:  stagePayloadDir + "/displaykvmd",
		RelaySHA256:   relaySHA,
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, rawMeta); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readyDir, StagedReadyFileName), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawMeta)
	digest = hex.EncodeToString(sum[:])
	if err := WriteStateAtomic(stateDir, State{
		SchemaVersion:    StateSchemaVersion,
		Status:           StatusStagedPendingRestart,
		TargetVersion:    version,
		AssetNames:       []string{assetName},
		InstallDir:       installDir,
		StagedDir:        readyDir,
		StagedMetaSHA256: digest,
	}); err != nil {
		t.Fatal(err)
	}
	return stateDir, installDir, readyDir, digest
}

func newStagedTestManager(
	t *testing.T,
	stateDir, installDir, remoteTag, remoteAsset string,
	stageFn func(context.Context, StageRequest) (StageResult, error),
) *Manager {
	t.Helper()
	fetcher, keys := signedReleaseFetcher(t, remoteTag, remoteAsset)
	virtualSelfExe := path.Join("/opt/dk", "displaykvmd")
	eval, stat, readBI := makeVirtualFS(map[string]string{virtualSelfExe: "github.com/orzlee/displayKvm"})
	mgr, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          stateDir,
		InstallDir:        installDir,
		SelfExe:           virtualSelfExe,
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		TrustedKeys:       keys,
		InitialSettings:   settings.DefaultUpdateSettings(),
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
		StageFunc:         stageFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func assertStagedState(t *testing.T, st State, version, asset, readyDir, digest string) {
	t.Helper()
	if st.Status != StatusStagedPendingRestart || st.TargetVersion != version || st.StagedDir != readyDir || st.StagedMetaSHA256 != digest {
		t.Fatalf("就绪状态不符期望(version=%s dir=%s digest=%s): %+v", version, readyDir, digest, st)
	}
	if len(st.AssetNames) != 1 || st.AssetNames[0] != asset {
		t.Fatalf("AssetNames 不符期望(%s): %+v", asset, st.AssetNames)
	}
}

func TestManager_AdvancesOrRollsBackStagedPendingRestartOnVersionChange(t *testing.T) {
	const oldAsset = "displaykvm-v26.02.01-linux-amd64.tar.gz"
	const newAsset = "displaykvm-v26.03.01-linux-amd64.tar.gz"

	t.Run("higher_version_advances_stage", func(t *testing.T) {
		stateDir, installDir, oldReadyDir, _ := seedStagedReadyFixture(t, "v26.02.01", oldAsset)
		newReadyDir := filepath.Join(stateDir, StageDirPrefix+"v26-03-01")
		var stageCalled atomic.Int32
		mgr := newStagedTestManager(t, stateDir, installDir, "v26.03.01", newAsset,
			func(ctx context.Context, req StageRequest) (StageResult, error) {
				stageCalled.Add(1)
				if err := os.MkdirAll(newReadyDir, 0o700); err != nil {
					return StageResult{}, err
				}
				return StageResult{StagedDir: newReadyDir, StagedMetaSHA256: "new-meta-sha256"}, nil
			})
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeStageInstall, Force: true})
		if err != nil {
			t.Fatalf("更高版本暂存失败: %v", err)
		}
		if stageCalled.Load() != 1 || st.StagedDir == oldReadyDir {
			t.Fatalf("应调用 1 次 StageFunc 并切换目录，实际 called=%d dir=%s", stageCalled.Load(), st.StagedDir)
		}
		assertStagedState(t, st, "v26.03.01", newAsset, newReadyDir, "new-meta-sha256")
	})

	t.Run("higher_version_stage_failure_rolls_back_and_cleans_orphan", func(t *testing.T) {
		stateDir, installDir, oldReadyDir, oldDigest := seedStagedReadyFixture(t, "v26.02.01", oldAsset)
		tmpDir := filepath.Join(installDir, ".displaykvm-stage-v26-03-01-tmp")
		mgr := newStagedTestManager(t, stateDir, installDir, "v26.03.01", newAsset,
			func(ctx context.Context, req StageRequest) (StageResult, error) {
				if err := os.MkdirAll(tmpDir, 0o700); err != nil {
					return StageResult{}, err
				}
				return StageResult{}, errors.New("stage io failure")
			})
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeStageInstall, Force: true})
		if err == nil {
			t.Fatal("StageFunc 失败时 Trigger 必须返回错误")
		}
		assertStagedState(t, st, "v26.02.01", oldAsset, oldReadyDir, oldDigest)
		if _, err := os.Stat(oldReadyDir); err != nil {
			t.Fatalf("旧 v26.02.01 就绪目录应保持存活: %v", err)
		}
		if _, err := os.Stat(tmpDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("半成品暂存目录 %s 应被清理，stat err=%v", tmpDir, err)
		}
	})

	t.Run("lower_remote_version_keeps_existing_staged", func(t *testing.T) {
		stateDir, installDir, oldReadyDir, oldDigest := seedStagedReadyFixture(t, "v26.02.01", oldAsset)
		var stageCalled atomic.Int32
		mgr := newStagedTestManager(t, stateDir, installDir, "v26.01.05", "displaykvm-v26.01.05-linux-amd64.tar.gz",
			func(ctx context.Context, req StageRequest) (StageResult, error) {
				stageCalled.Add(1)
				return StageResult{}, nil
			})
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeStageInstall, Force: true})
		if err != nil {
			t.Fatalf("远端更低版本检查意外失败: %v", err)
		}
		if stageCalled.Load() != 0 {
			t.Fatalf("远端更低版本时 StageFunc 应调用 0 次，实际 %d", stageCalled.Load())
		}
		assertStagedState(t, st, "v26.02.01", oldAsset, oldReadyDir, oldDigest)
	})
}

func TestManager_ETagBypassAutoStageStagedHealAndTopologyRecovery(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"

	t.Run("periodic_auto_install_bypasses_etag_after_check_only", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
		fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
		eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
		var stageCalled atomic.Int32
		mgr, err := NewManager(ManagerOptions{
			Client: fetcher, StateDir: stateDir, SelfExe: "/opt/dk/displaykvmd",
			GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
			TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
			NowFunc: func() time.Time { return now }, JitterFunc: func(time.Duration) time.Duration { return 0 },
			EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
			StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
				stageCalled.Add(1)
				return StageResult{StagedDir: filepath.Join(stateDir, StageDirPrefix+"auto"), StagedMetaSHA256: strings.Repeat("d", 64)}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// 1) 手动 check_only 写入 available + ETag
		st1, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
		if err != nil || st1.Status != StatusAvailable || st1.ETag != `"etag-v26"` || stageCalled.Load() != 0 {
			t.Fatalf("check_only 状态异常: st=%+v err=%v", st1, err)
		}
		// 2) 次日周期检查（auto_install=true）必须绕过旧 ETag，不卡在 304 available，自动推进暂存
		now = now.Add(25 * time.Hour)
		st2, err := mgr.triggerInternal(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly}, true)
		if err != nil || st2.Status != StatusStagedPendingRestart || stageCalled.Load() != 1 {
			t.Fatalf("周期检查应绕过 ETag 自动推进暂存: st=%+v stage=%d err=%v", st2, stageCalled.Load(), err)
		}
		if fetcher.checkReqs[1].ETag != "" {
			t.Fatalf("周期自动推进时应清空 ETag，实际发送 %q", fetcher.checkReqs[1].ETag)
		}
	})

	t.Run("missing_or_tampered_staged_bypasses_etag_and_self_heals", func(t *testing.T) {
		stateDir, installDir, readyDir, digest := seedStagedReadyFixture(t, "v26.02.01", asset)
		stInit, _ := ReadStateSnapshot(StateFilePath(stateDir))
		stInit.ETag = `"etag-v26"`
		if err := WriteStateAtomic(stateDir, stInit); err != nil {
			t.Fatal(err)
		}
		fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
		virtualSelfExe := path.Join("/opt/dk", "displaykvmd")
		eval, stat, readBI := makeVirtualFS(map[string]string{virtualSelfExe: "github.com/orzlee/displayKvm"})
		mgr, err := NewManager(ManagerOptions{
			Client: fetcher, StateDir: stateDir, InstallDir: installDir, SelfExe: virtualSelfExe,
			GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
			TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
			EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
			StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
				return StageResult{StagedDir: readyDir, StagedMetaSHA256: digest}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		// 磁盘暂存完好时携带 ETag 命中 304 并维持 staged_pending_restart
		stOK, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
		if err != nil || stOK.Status != StatusStagedPendingRestart || fetcher.checkReqs[0].ETag != `"etag-v26"` {
			t.Fatalf("完好暂存应走 ETag 304: st=%+v req=%+v err=%v", stOK, fetcher.checkReqs[0], err)
		}
		// 删除磁盘暂存目录后再次 check_only 必须绕过 ETag 自愈回 available 且归零悬空路径
		if err := os.RemoveAll(readyDir); err != nil {
			t.Fatal(err)
		}
		stHealed, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
		if err != nil || stHealed.Status != StatusAvailable || stHealed.StagedDir != "" || stHealed.StagedMetaSHA256 != "" {
			t.Fatalf("暂存丢失后应绕过 ETag 自愈为 available 并清空悬空路径: st=%+v err=%v", stHealed, err)
		}
		if fetcher.checkReqs[1].ETag != "" {
			t.Fatalf("暂存失效时应绕过 ETag，实际发送 %q", fetcher.checkReqs[1].ETag)
		}
	})

	t.Run("topology_recovery_from_manual_only_bypasses_etag", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
		eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
		// 模拟上次因拓扑只读/受限落盘 available_manual_only + ETag
		if err := WriteStateAtomic(stateDir, State{
			SchemaVersion: StateSchemaVersion,
			Status:        StatusAvailableManualOnly,
			Reason:        "install_dir_not_writable",
			ETag:          `"etag-v26"`,
			TargetVersion: "v26.02.01",
		}); err != nil {
			t.Fatal(err)
		}
		mgr, err := NewManager(ManagerOptions{
			Client: fetcher, StateDir: stateDir, SelfExe: "/opt/dk/displaykvmd",
			GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
			TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
			EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
		})
		if err != nil {
			t.Fatal(err)
		}
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
		if err != nil || st.Status != StatusAvailable {
			t.Fatalf("拓扑恢复后应绕过 ETag 重评为 available: st=%+v err=%v", st, err)
		}
		if fetcher.checkReqs[0].ETag != "" {
			t.Fatalf("拓扑恢复重评时应绕过旧 ETag，实际发送 %q", fetcher.checkReqs[0].ETag)
		}
	})
}

func TestManager_SyncDesktopInstallDirSurvivesLockContention(t *testing.T) {
	stateDir := realTempStateDir(t)
	if err := WriteStateAtomic(stateDir, State{
		SchemaVersion:         StateSchemaVersion,
		Status:                StatusIdle,
		LastDesktopInstallDir: "/opt/old-desktop",
	}); err != nil {
		t.Fatal(err)
	}
	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
	mgr, err := NewManager(ManagerOptions{
		Client:            &fakeFetcher{},
		StateDir:          stateDir,
		SelfExe:           "/opt/dk/displaykvmd",
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 持锁制造 SyncDesktopInstallDir 锁竞争，使新路径仅更新在内存
	lock, err := TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr.SyncDesktopInstallDir("/opt/new-desktop")
	_ = lock.Release()

	// 后续持锁检查时，prepareLockedState 必须优先保留内存最新 /opt/new-desktop，不被旧磁盘 /opt/old-desktop 覆盖
	st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
	if err != nil {
		t.Fatal(err)
	}
	if st.LastDesktopInstallDir != "/opt/new-desktop" {
		t.Fatalf("锁竞争后的最新桌面目录被旧磁盘值覆盖: got=%q want=%q", st.LastDesktopInstallDir, "/opt/new-desktop")
	}
}

func TestManager_ETagBypassOnVersionChange(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"
	cases := []struct {
		name           string
		status         UpdateStatus
		reason, target string
		currentVersion string
		manualOnly     bool
		wantStatus     UpdateStatus
		wantETag       string
	}{
		{"available_manual_only_upgraded", StatusAvailableManualOnly, "install_dir_not_writable", "v26.02.01", "v26.02.01", true, StatusUpToDate, ""},
		{"available_upgraded", StatusAvailable, "", "v26.02.01", "v26.02.01", false, StatusUpToDate, ""},
		{"up_to_date_local_downgrade", StatusUpToDate, "", "v26.02.01", "v26.01.01", false, StatusAvailable, ""},
		{"up_to_date_invalid_target", StatusUpToDate, "", "not-a-version", "v26.02.01", false, StatusUpToDate, ""},
		{"up_to_date_same_version_304", StatusUpToDate, "", "v26.02.01", "v26.02.01", false, StatusUpToDate, `"etag-v26"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := realTempStateDir(t)
			initState := State{
				SchemaVersion: StateSchemaVersion, Status: tc.status, Reason: tc.reason,
				ETag: `"etag-v26"`, TargetVersion: tc.target,
			}
			if err := WriteStateAtomic(stateDir, initState); err != nil {
				t.Fatal(err)
			}
			fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
			files := map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"}
			var autostartFn func(context.Context) string
			if tc.manualOnly {
				files["/opt/other-desktop/displaykvm"] = desktopMainModulePath
				autostartFn = func(context.Context) string { return "/opt/other-desktop/displaykvm" }
			}
			eval, stat, readBI := makeVirtualFS(files)
			mgr, err := NewManager(ManagerOptions{
				Client: fetcher, StateDir: stateDir, SelfExe: "/opt/dk/displaykvmd",
				GOOS: "linux", GOARCH: "amd64", CurrentVersion: tc.currentVersion, IsDevBuild: boolPtr(false),
				TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
				AutostartDesktopPathFunc: autostartFn, EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
			})
			if err != nil {
				t.Fatal(err)
			}
			st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
			if err != nil || st.Status != tc.wantStatus {
				t.Fatalf("期望状态 %s，实际 st=%+v err=%v", tc.wantStatus, st, err)
			}
			if fetcher.checkReqs[0].ETag != tc.wantETag {
				t.Fatalf("请求 ETag 不符: got=%q want=%q", fetcher.checkReqs[0].ETag, tc.wantETag)
			}
		})
	}
}

func TestManager_ETagBypassOnAppliedRelaunching(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"
	stateDir := realTempStateDir(t)
	if err := WriteStateAtomic(stateDir, State{
		SchemaVersion: StateSchemaVersion,
		Status:        StatusAppliedRelaunching,
		ETag:          `"etag-v26"`,
		TargetVersion: "v26.02.01",
	}); err != nil {
		t.Fatal(err)
	}
	fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
	mgr, err := NewManager(ManagerOptions{
		Client: fetcher, StateDir: stateDir, SelfExe: "/opt/dk/displaykvmd",
		GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.02.01", IsDevBuild: boolPtr(false),
		TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
		EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
	if err != nil || st.Status != StatusUpToDate {
		t.Fatalf("applied_relaunching 态重查应绕过 304 收敛 up_to_date: st=%+v err=%v", st, err)
	}
	if fetcher.checkReqs[0].ETag != "" {
		t.Fatalf("applied_relaunching 应清空 ETag，实际发送 %q", fetcher.checkReqs[0].ETag)
	}
}

func TestManager_ETagBypassOnDegradation(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"
	cases := []struct {
		name       string
		seeded     bool
		manualOnly bool
		dropKeys   bool
	}{
		{name: "available_to_manual_only_topology", manualOnly: true},
		{name: "available_to_missing_trusted_keys", dropKeys: true},
		{name: "staged_pending_restart_to_manual_only_topology", seeded: true, manualOnly: true},
		{name: "staged_pending_restart_to_missing_trusted_keys", seeded: true, dropKeys: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stateDir, installDir string
			if tc.seeded {
				stateDir, installDir, _, _ = seedStagedReadyFixture(t, "v26.02.01", asset)
				stInit, _ := ReadStateSnapshot(StateFilePath(stateDir))
				stInit.ETag = `"etag-v26"`
				if err := WriteStateAtomic(stateDir, stInit); err != nil {
					t.Fatal(err)
				}
			} else {
				stateDir = realTempStateDir(t)
				installDir = "/opt/dk"
				if err := WriteStateAtomic(stateDir, State{
					SchemaVersion: StateSchemaVersion, Status: StatusAvailable,
					ETag: `"etag-v26"`, TargetVersion: "v26.02.01", InstallDir: installDir,
				}); err != nil {
					t.Fatal(err)
				}
			}
			fetcher, keys := signedReleaseFetcher(t, "v26.02.01", asset)
			if tc.dropKeys {
				keys = map[string][32]byte{}
			}
			selfExe := path.Join("/opt/dk", "displaykvmd")
			if !tc.seeded {
				selfExe = path.Join(installDir, "displaykvmd")
			}
			files := map[string]string{selfExe: "github.com/orzlee/displayKvm"}
			var autostartFn func(context.Context) string
			if tc.manualOnly {
				files["/opt/other-desktop/displaykvm"] = desktopMainModulePath
				autostartFn = func(context.Context) string { return "/opt/other-desktop/displaykvm" }
			}
			eval, stat, readBI := makeVirtualFS(files)
			mgr, err := NewManager(ManagerOptions{
				Client: fetcher, StateDir: stateDir, InstallDir: installDir, SelfExe: selfExe,
				GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
				TrustedKeys: keys, InitialSettings: settings.DefaultUpdateSettings(),
				AutostartDesktopPathFunc: autostartFn, EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
			})
			if err != nil {
				t.Fatal(err)
			}
			st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
			if err != nil || st.Status != StatusAvailableManualOnly || st.StagedDir != "" || st.StagedMetaSHA256 != "" {
				t.Fatalf("降级后应绕过 ETag 收敛为 available_manual_only 且清空暂存指针: st=%+v err=%v", st, err)
			}
			if fetcher.checkReqs[0].ETag != "" {
				t.Fatalf("降级重评应清空 ETag，实际发送 %q", fetcher.checkReqs[0].ETag)
			}
		})
	}
}

func TestManager_FailStateClearsInvalidStagedPointers(t *testing.T) {
	const asset = "displaykvm-v26.02.01-linux-amd64.tar.gz"

	t.Run("corrupt_staged_on_version_invalid_clears_pointers", func(t *testing.T) {
		stateDir, installDir, readyDir, _ := seedStagedReadyFixture(t, "v26.02.01", asset)
		if err := os.RemoveAll(readyDir); err != nil {
			t.Fatal(err)
		}
		fetcher := &fakeFetcher{
			checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
				return CheckResult{ETag: `"etag-bad"`, Release: &ReleaseInfo{TagName: "bad-tag"}}, nil
			},
		}
		virtualSelfExe := path.Join("/opt/dk", "displaykvmd")
		eval, stat, readBI := makeVirtualFS(map[string]string{virtualSelfExe: "github.com/orzlee/displayKvm"})
		mgr, err := NewManager(ManagerOptions{
			Client: fetcher, StateDir: stateDir, InstallDir: installDir, SelfExe: virtualSelfExe,
			GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
			InitialSettings: settings.DefaultUpdateSettings(),
			EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
		})
		if err != nil {
			t.Fatal(err)
		}
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly, Force: true})
		if err == nil || st.Status != StatusFailed || st.LastErrorCode != "version_invalid" {
			t.Fatalf("应进入 version_invalid 失败态: st=%+v err=%v", st, err)
		}
		if st.StagedDir != "" || st.StagedMetaSHA256 != "" {
			t.Fatalf("失效暂存落盘 failed 时必须清空 StagedDir/StagedMetaSHA256: %+v", st)
		}
	})

	t.Run("valid_staged_preserved_on_transient_check_error", func(t *testing.T) {
		stateDir, installDir, readyDir, digest := seedStagedReadyFixture(t, "v26.02.01", asset)
		fetcher := &fakeFetcher{
			checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
				return CheckResult{}, errors.New("temporary network outage")
			},
		}
		virtualSelfExe := path.Join("/opt/dk", "displaykvmd")
		eval, stat, readBI := makeVirtualFS(map[string]string{virtualSelfExe: "github.com/orzlee/displayKvm"})
		mgr, err := NewManager(ManagerOptions{
			Client: fetcher, StateDir: stateDir, InstallDir: installDir, SelfExe: virtualSelfExe,
			GOOS: "linux", GOARCH: "amd64", CurrentVersion: "v26.01.01", IsDevBuild: boolPtr(false),
			InitialSettings: settings.DefaultUpdateSettings(),
			EvalSymlinksFunc: eval, StatFunc: stat, ReadBuildInfoFunc: readBI,
		})
		if err != nil {
			t.Fatal(err)
		}
		st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly, Force: true})
		if err == nil || st.Status != StatusFailed || st.LastErrorCode != "check_failed" {
			t.Fatalf("网络故障应落盘 check_failed: st=%+v err=%v", st, err)
		}
		if st.StagedDir != readyDir || st.StagedMetaSHA256 != digest {
			t.Fatalf("磁盘暂存完好时临时检查失败不应误清有效暂存指针: %+v", st)
		}
	})
}
