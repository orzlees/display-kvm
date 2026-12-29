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
	if runtime.GOOS == "windows" {
		t.Skip("Unix 权限 Fail-Closed 测试")
	}
	stateDir := realTempStateDir(t)
	if err := WriteStateAtomic(stateDir, NewIdleState()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(StateFilePath(stateDir), 0o644); err != nil {
		t.Fatal(err)
	}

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
		t.Fatal("update-state.json 权限为 0644 时必须 Fail-Closed 返回错误")
	}
	if calls.Load() != 0 {
		t.Fatalf("Fail-Closed 时严禁发起网络请求，实际调用 %d 次", calls.Load())
	}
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
	if err := os.MkdirAll(readyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := StagedReadyMeta{
		SchemaVersion: StateSchemaVersion,
		Version:       version,
		Topology:      TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     readyDir,
		AssetNames:    []string{assetName},
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(stateDir, StagedReadyFileName, rawMeta); err != nil {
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
	eval, stat, readBI := makeVirtualFS(map[string]string{filepath.Join(installDir, "displaykvmd"): "github.com/orzlee/displayKvm"})
	mgr, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          stateDir,
		InstallDir:        installDir,
		SelfExe:           filepath.Join(installDir, "displaykvmd"),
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
