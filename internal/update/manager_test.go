package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/settings"
)

type fakeFetcher struct {
	mu        sync.Mutex
	checkFn   func(ctx context.Context, req CheckRequest) (CheckResult, error)
	fetchFn   func(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error)
	checkReqs []CheckRequest
	fetchURLs []string
}

func (f *fakeFetcher) CheckLatestRelease(ctx context.Context, req CheckRequest) (CheckResult, error) {
	f.mu.Lock()
	f.checkReqs = append(f.checkReqs, req)
	fn := f.checkFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return CheckResult{NoFormalRelease: true}, nil
}

func (f *fakeFetcher) FetchSmallAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	f.mu.Lock()
	f.fetchURLs = append(f.fetchURLs, rawURL)
	fn := f.fetchFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, rawURL, maxBytes)
	}
	return nil, ErrAssetNotFound
}

func signTestManifest(t *testing.T, ver string, assetNames ...string) (map[string][32]byte, []byte, []byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var pub32 [32]byte
	copy(pub32[:], pub)
	assets := make([]ManifestAsset, 0, len(assetNames))
	for _, n := range assetNames {
		assets = append(assets, ManifestAsset{Name: n, Size: 1024, SHA256: strings.Repeat("a", 64)})
	}
	manifest := ReleaseManifest{
		SchemaVersion:     buildinfo.UpdaterSchemaVersion,
		Repo:              buildinfo.ReleaseRepo,
		Version:           ver,
		Commit:            strings.Repeat("b", 40),
		PublishedAt:       "2026-02-01T10:00:00Z",
		MinUpdaterVersion: "0.0.0",
		Assets:            assets,
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte(ManifestDomainPrefix), rawManifest...)
	sigBytes := ed25519.Sign(priv, payload)
	sigDoc := ReleaseManifestSignature{
		SchemaVersion: buildinfo.UpdaterSchemaVersion,
		KeyID:         "prod-2026-01",
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sigBytes),
	}
	rawSig, err := json.Marshal(sigDoc)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][32]byte{"prod-2026-01": pub32}, rawManifest, rawSig
}

func signedReleaseFetcher(t *testing.T, tag string, assetNames ...string) (*fakeFetcher, map[string][32]byte) {
	t.Helper()
	keys, rawManifest, rawSig := signTestManifest(t, tag, assetNames...)
	rel := &ReleaseInfo{
		ID:          42,
		TagName:     tag,
		PublishedAt: "2026-02-01T10:00:00Z",
		HTMLURL:     "https://github.com/orzlees/display-kvm/releases/tag/" + tag,
		Body:        "修复多项问题",
		Assets: []ReleaseAsset{
			{Name: ReleaseManifestAssetName, BrowserDownloadURL: "https://github.com/dl/release-manifest.json"},
			{Name: ReleaseManifestSigAssetName, BrowserDownloadURL: "https://github.com/dl/release-manifest.json.sig"},
		},
	}
	fetcher := &fakeFetcher{
		checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
			if req.ETag == `"etag-v26"` {
				return CheckResult{NotModified: true, ETag: `"etag-v26"`}, nil
			}
			return CheckResult{ETag: `"etag-v26"`, Release: rel}, nil
		},
		fetchFn: func(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
			if strings.HasSuffix(rawURL, ".sig") {
				return rawSig, nil
			}
			return rawManifest, nil
		},
	}
	return fetcher, keys
}

func boolPtr(v bool) *bool { return &v }

func TestManager_CheckOnlyNeverStages_AndETagPrereleaseSwitch(t *testing.T) {
	stateDir := realTempStateDir(t)
	fetcher, keys := signedReleaseFetcher(t, "v26.02.01", "displaykvm-v26.02.01-linux-amd64.tar.gz")
	var stageCalled atomic.Int32
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)

	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})
	mgr, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          stateDir,
		SelfExe:           "/opt/dk/displaykvmd",
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		TrustedKeys:       keys,
		InitialSettings:   settings.DefaultUpdateSettings(),
		NowFunc:           func() time.Time { return now },
		JitterFunc:        func(time.Duration) time.Duration { return 0 },
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
		StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
			stageCalled.Add(1)
			return StageResult{StagedDir: filepath.Join(stateDir, StageDirPrefix+"1")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1) check_only 发现合法签名更新 -> available，严禁调用 StageFunc
	st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
	if err != nil || st.Status != StatusAvailable || stageCalled.Load() != 0 || st.ETag != `"etag-v26"` {
		t.Fatalf("check_only 结果异常: st=%+v stageCalled=%d err=%v", st, stageCalled.Load(), err)
	}

	// 2) 同频道再次检查应携带旧 ETag 命中 304 并保持 available
	st2, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
	if err != nil || st2.Status != StatusAvailable {
		t.Fatalf("304 应保持 available: st=%+v err=%v", st2, err)
	}
	if fetcher.checkReqs[1].ETag != `"etag-v26"` {
		t.Fatalf("同频道应发送旧 ETag，实际 %q", fetcher.checkReqs[1].ETag)
	}

	// 3) 切换 include_prerelease 后必须忽略旧 ETag
	cfg := settings.DefaultUpdateSettings()
	cfg.IncludePrerelease = true
	if err := mgr.ReloadSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly}); err != nil {
		t.Fatal(err)
	}
	if fetcher.checkReqs[2].ETag != "" || !fetcher.checkReqs[2].IncludePrerelease {
		t.Fatalf("切换 include_prerelease 后必须忽略旧 ETag，实际 req=%+v", fetcher.checkReqs[2])
	}
}

func TestManager_ExplicitStageInstallOverridesAutoInstallFalse(t *testing.T) {
	stateDir := realTempStateDir(t)
	fetcher, keys := signedReleaseFetcher(t, "v26.02.01", "displaykvm-v26.02.01-linux-amd64.tar.gz")
	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})

	cfg := settings.DefaultUpdateSettings()
	cfg.AutoCheck = false
	cfg.AutoInstall = false

	var stageCalled atomic.Int32
	mgr, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          stateDir,
		SelfExe:           "/opt/dk/displaykvmd",
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		TrustedKeys:       keys,
		InitialSettings:   cfg,
		JitterFunc:        func(time.Duration) time.Duration { return 0 },
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
		StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
			stageCalled.Add(1)
			return StageResult{StagedDir: filepath.Join(stateDir, StageDirPrefix+"ok"), StagedMetaSHA256: strings.Repeat("c", 64)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeStageInstall})
	if err != nil || st.Status != StatusStagedPendingRestart || stageCalled.Load() != 1 {
		t.Fatalf("显式 stage_install 签验通过时即使 AutoInstall=false 也应允许暂存: st=%+v stage=%d err=%v", st, stageCalled.Load(), err)
	}

	// 缺少公钥时显式 stage_install 仍须 Fail-Closed 落 available_manual_only 并报错
	mgrNoKey, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          realTempStateDir(t),
		SelfExe:           "/opt/dk/displaykvmd",
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		TrustedKeys:       map[string][32]byte{},
		InitialSettings:   cfg,
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
		StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
			t.Fatal("未配置公钥时绝不能调用 StageFunc")
			return StageResult{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	stNoKey, errNoKey := mgrNoKey.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeStageInstall})
	if errNoKey == nil || stNoKey.Status != StatusAvailableManualOnly || stNoKey.Reason != string(ReasonTrustedKeysUnconfigured) {
		t.Fatalf("无公钥 Fail-Closed 不符: st=%+v err=%v", stNoKey, errNoKey)
	}
}

func TestManager_RateLimitBackoffRespectedEvenWithForce(t *testing.T) {
	stateDir := realTempStateDir(t)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})

	var calls atomic.Int32
	fetcher := &fakeFetcher{
		checkFn: func(ctx context.Context, req CheckRequest) (CheckResult, error) {
			calls.Add(1)
			return CheckResult{}, &RateLimitError{
				StatusCode: 429,
				RetryAfter: 10 * time.Minute,
				ResetAt:    now.Add(10 * time.Minute),
				URL:        "https://api.github.com/repos/orzlees/display-kvm/releases/latest",
			}
		},
	}

	mgr, err := NewManager(ManagerOptions{
		Client:            fetcher,
		StateDir:          stateDir,
		SelfExe:           "/opt/dk/displaykvmd",
		GOOS:              "linux",
		GOARCH:            "amd64",
		CurrentVersion:    "v26.01.01",
		IsDevBuild:        boolPtr(false),
		NowFunc:           func() time.Time { return now },
		EvalSymlinksFunc:  eval,
		StatFunc:          stat,
		ReadBuildInfoFunc: readBI,
	})
	if err != nil {
		t.Fatal(err)
	}

	st, err := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly})
	var rlErr *RateLimitError
	if !errors.As(err, &rlErr) || st.NextAllowedCheckAt == nil {
		t.Fatalf("首次限流应记录 NextAllowedCheckAt 并返回 RateLimitError: st=%+v err=%v", st, err)
	}
	// 退避窗口内即使 Force=true 也必须拦截且零网络请求
	_, err2 := mgr.Trigger(context.Background(), TriggerRequest{Mode: TriggerModeCheckOnly, Force: true})
	if !errors.As(err2, &rlErr) || calls.Load() != 1 {
		t.Fatalf("429 退避期内即使 Force=true 也应拒绝网络请求: calls=%d err=%v", calls.Load(), err2)
	}
}

func TestManager_StartStopCancelsInFlightAndHandlesStagedReady(t *testing.T) {
	// 子测试 1：在途暂存未写出 staged-ready.json 时 Stop 取消并清扫半成品、回落 idle
	t.Run("cancel without staged-ready cleans up to idle", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		fetcher, keys := signedReleaseFetcher(t, "v26.02.01", "displaykvm-v26.02.01-linux-amd64.tar.gz")
		eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})

		stageEntered := make(chan struct{})
		partialDir := filepath.Join(stateDir, StageDirPrefix+"partial")
		mgr, err := NewManager(ManagerOptions{
			Client:            fetcher,
			StateDir:          stateDir,
			SelfExe:           "/opt/dk/displaykvmd",
			GOOS:              "linux",
			GOARCH:            "amd64",
			CurrentVersion:    "v26.01.01",
			IsDevBuild:        boolPtr(false),
			TrustedKeys:       keys,
			InitialSettings:   settings.DefaultUpdateSettings(),
			JitterFunc:        func(time.Duration) time.Duration { return 0 },
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
			StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
				_ = os.MkdirAll(partialDir, 0o700)
				close(stageEntered)
				<-ctx.Done()
				return StageResult{}, ctx.Err()
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case <-stageEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("周期检查未在预期时间内进入 StageFunc")
		}
		if err := mgr.Stop(3 * time.Second); err != nil {
			t.Fatalf("Stop 应在 3s 内退出: %v", err)
		}
		snap := mgr.Snapshot()
		if snap.Status != StatusIdle || snap.Reason != "canceled" {
			t.Fatalf("取消半成品暂存应回落 idle: %+v", snap)
		}
		if _, err := os.Stat(partialDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("半成品暂存目录未被清理: %s", partialDir)
		}
	})

	// 子测试 2：在途暂存已写出合法 staged-ready.json 后被取消，必须完整保留 staged_pending_restart
	t.Run("cancel after staged-ready preserves staged_pending_restart", func(t *testing.T) {
		stateDir := realTempStateDir(t)
		fetcher, keys := signedReleaseFetcher(t, "v26.02.01", "displaykvm-v26.02.01-linux-amd64.tar.gz")
		eval, stat, readBI := makeVirtualFS(map[string]string{"/opt/dk/displaykvmd": "github.com/orzlee/displayKvm"})

		readyDir := filepath.Join(stateDir, StageDirPrefix+"ready")
		stageEntered := make(chan struct{})
		mgr, err := NewManager(ManagerOptions{
			Client:            fetcher,
			StateDir:          stateDir,
			SelfExe:           "/opt/dk/displaykvmd",
			GOOS:              "linux",
			GOARCH:            "amd64",
			CurrentVersion:    "v26.01.01",
			IsDevBuild:        boolPtr(false),
			TrustedKeys:       keys,
			InitialSettings:   settings.DefaultUpdateSettings(),
			JitterFunc:        func(time.Duration) time.Duration { return 0 },
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
			StageFunc: func(ctx context.Context, req StageRequest) (StageResult, error) {
				_ = os.MkdirAll(readyDir, 0o700)
				meta := StagedReadyMeta{
					SchemaVersion: StateSchemaVersion,
					Version:       "v26.02.01",
					Topology:      TopologyCoreOnly,
					InstallDir:    req.InstallDir,
					StagedDir:     readyDir,
					AssetNames:    []string{"displaykvm-v26.02.01-linux-amd64.tar.gz"},
				}
				raw, _ := json.Marshal(meta)
				_ = writePrivateFileAtomic(stateDir, StagedReadyFileName, raw)
				sum := sha256.Sum256(raw)
				close(stageEntered)
				<-ctx.Done()
				return StageResult{StagedDir: readyDir, StagedMetaSHA256: hex.EncodeToString(sum[:])}, ctx.Err()
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case <-stageEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("未进入 StageFunc")
		}
		if err := mgr.Stop(3 * time.Second); err != nil {
			t.Fatalf("Stop 超时: %v", err)
		}
		snap := mgr.Snapshot()
		if snap.Status != StatusStagedPendingRestart || snap.StagedDir != readyDir {
			t.Fatalf("已写出 staged-ready.json 时应完整保留 staged_pending_restart: %+v", snap)
		}
		if _, err := os.Stat(readyDir); err != nil {
			t.Fatalf("已就绪暂存目录不应被删除: %v", err)
		}
	})
}
