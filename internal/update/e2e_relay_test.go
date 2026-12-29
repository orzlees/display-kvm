package update_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/update"
)

type stubRunRecord struct {
	Version   string   `json:"version"`
	Role      string   `json:"role"`
	Args      []string `json:"args"`
	ReexecEnv string   `json:"reexec_env"`
}

func realTempDirE2E(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		return resolved
	}
	return dir
}

func buildRealStubBinary(t *testing.T, outPath, version string) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ldflags := fmt.Sprintf("-X github.com/orzlee/displayKvm/internal/buildinfo.Version=%s", version)
	cmd := exec.Command("go", "build", "-ldflags", ldflags, "-o", outPath, "./internal/update/testdata/relaystub")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("编译真实桩二进制 %s 失败: %v\n%s", version, err, string(out))
	}
}

func packCoreTarGzWithBinaries(t *testing.T, outPath, stem string, files map[string][]byte) (int64, string) {
	t.Helper()
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	var sums strings.Builder
	for name, body := range files {
		mode := int64(0o644)
		if name == "displaykvmd" || name == "displaykvm" {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: stem + "/" + name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(body)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	sumsBytes := []byte(sums.String())
	if err := tw.WriteHeader(&tar.Header{Name: stem + "/SHA256SUMS", Mode: 0o644, Size: int64(len(sumsBytes)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(sumsBytes); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	return int64(len(raw)), hex.EncodeToString(h[:])
}

func signReleaseManifestForE2E(t *testing.T, priv ed25519.PrivateKey, keyID, version, assetName string, sz int64, sha string) ([]byte, []byte) {
	t.Helper()
	m := update.ReleaseManifest{
		SchemaVersion:     buildinfo.UpdaterSchemaVersion,
		Repo:              buildinfo.ReleaseRepo,
		Version:           version,
		Commit:            strings.Repeat("a", 40),
		PublishedAt:       "2026-12-29T00:00:00Z",
		MinUpdaterVersion: "v1.0.0",
		Assets:            []update.ManifestAsset{{Name: assetName, Size: sz, SHA256: sha}},
	}
	rawM, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte(update.ManifestDomainPrefix), rawM...)
	sigBytes := ed25519.Sign(priv, payload)
	sigObj := update.ReleaseManifestSignature{
		SchemaVersion: buildinfo.UpdaterSchemaVersion,
		KeyID:         keyID,
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sigBytes),
	}
	rawSig, err := json.Marshal(sigObj)
	if err != nil {
		t.Fatal(err)
	}
	return rawM, rawSig
}

func waitMarkerRecord(t *testing.T, markerPath string, timeout time.Duration) stubRunRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(markerPath); err == nil && len(raw) > 0 {
			var rec stubRunRecord
			if json.Unmarshal(raw, &rec) == nil && rec.Version != "" {
				return rec
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("等待标记文件 %s 超时 (%s)", markerPath, timeout)
	return stubRunRecord{}
}

func stageRealV2ViaTLS(t *testing.T, installDir, stateDir string, v2BinBytes []byte) update.StageResult {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var pub32 [32]byte
	copy(pub32[:], pub)
	trusted := map[string][32]byte{"test-2026": pub32}

	assetName := fmt.Sprintf("displaykvm-v2.0.0-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archPath := filepath.Join(t.TempDir(), assetName)
	sz, sha := packCoreTarGzWithBinaries(t, archPath, strings.TrimSuffix(assetName, ".tar.gz"), map[string][]byte{
		"displaykvmd":   v2BinBytes,
		"displaykvm":    v2BinBytes,
		"manifest.json": []byte(`{"version":"v2.0.0"}`),
	})
	archBytes, _ := os.ReadFile(archPath)
	sidecarBytes := []byte(fmt.Sprintf("%s  %s\n", sha, assetName))
	rawManifest, rawSig := signReleaseManifestForE2E(t, priv, "test-2026", "v2.0.0", assetName, sz, sha)

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + buildinfo.ReleaseRepo + "/releases/latest":
			rel := update.ReleaseInfo{
				ID: 100, TagName: "v2.0.0", PublishedAt: "2026-12-29T00:00:00Z",
				Assets: []update.ReleaseAsset{
					{Name: update.ReleaseManifestAssetName, Size: int64(len(rawManifest)), BrowserDownloadURL: srv.URL + "/manifest"},
					{Name: update.ReleaseManifestSigAssetName, Size: int64(len(rawSig)), BrowserDownloadURL: srv.URL + "/sig"},
					{Name: assetName, Size: sz, BrowserDownloadURL: srv.URL + "/dl-redirect"},
					{Name: assetName + ".sha256", Size: int64(len(sidecarBytes)), BrowserDownloadURL: srv.URL + "/sidecar"},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/manifest":
			_, _ = w.Write(rawManifest)
		case "/sig":
			_, _ = w.Write(rawSig)
		case "/sidecar":
			_, _ = w.Write(sidecarBytes)
		case "/dl-redirect":
			http.Redirect(w, r, srv.URL+"/asset-blob?X-Amz-Signature=secret-signed-token", http.StatusFound)
		case "/asset-blob":
			_, _ = w.Write(archBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := update.NewGitHubClient(update.GitHubClientOptions{APIBaseURL: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	checkRes, err := client.CheckLatestRelease(context.Background(), update.CheckRequest{})
	if err != nil || checkRes.Release == nil {
		t.Fatalf("CheckLatestRelease 失败: %v", err)
	}
	elig := update.EvaluateReleaseEligibility(update.EligibilityInput{
		CurrentVersion: "v1.0.0", ReleaseTag: checkRes.Release.TagName, ExpectedAssetName: assetName,
		TrustedKeys: trusted, RawManifest: rawManifest, RawSignature: rawSig, RawAssetSidecar: sidecarBytes,
	})
	if elig.Outcome != update.OutcomeEligible {
		t.Fatalf("Ed25519 验签门禁未放行: %+v", elig)
	}
	res, err := update.StageUpdate(context.Background(), update.StageOptions{
		Request: update.StageRequest{
			Release: checkRes.Release, Manifest: elig.Manifest, Signature: elig.Signature,
			Assets:   []update.ManifestAsset{*elig.Asset},
			Topology: update.TopologyResult{Topology: update.TopologyCoreOnly, InstallDir: installDir},
			StateDir: stateDir, InstallDir: installDir,
		},
		Downloader: client,
	})
	if err != nil {
		t.Fatalf("StageUpdate 失败: %v", err)
	}
	return res
}

func TestE2E_RealBinaryRelayUpgradeRollbackAndDualAutostart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("本 E2E 真实 tar.gz 桩测试面向 Unix（Darwin/Linux）宿主实跑")
	}
	binDir := t.TempDir()
	v1Bin := filepath.Join(binDir, "stub-v1")
	v2Bin := filepath.Join(binDir, "stub-v2")
	buildRealStubBinary(t, v1Bin, "v1.0.0")
	buildRealStubBinary(t, v2Bin, "v2.0.0")
	v1Bytes, err := os.ReadFile(v1Bin)
	if err != nil {
		t.Fatal(err)
	}
	v2Bytes, err := os.ReadFile(v2Bin)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("1_full_upgrade_preserves_args_and_unsets_reexec", func(t *testing.T) {
		root := realTempDirE2E(t)
		installDir := filepath.Join(root, "install")
		stateDir := filepath.Join(root, "state")
		_ = os.MkdirAll(installDir, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvmd"), v1Bytes, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvm"), v1Bytes, 0o755)

		_ = stageRealV2ViaTLS(t, installDir, stateDir, v2Bytes)

		marker := filepath.Join(root, "marker-v2.json")
		cmd := exec.Command(filepath.Join(installDir, "displaykvmd"), "-settings", "/tmp/custom.json")
		cmd.Env = append(os.Environ(), "STUB_STATE_DIR="+stateDir, "STUB_ROLE=daemon", "STUB_MARKER_FILE="+marker)
		if err := cmd.Run(); err != nil {
			t.Fatalf("v1 冷启动执行失败: %v", err)
		}
		rec := waitMarkerRecord(t, marker, 15*time.Second)
		if rec.Version != "v2.0.0" {
			t.Fatalf("升级后预期拉起 v2.0.0，实际=%+v", rec)
		}
		wantArgs := []string{"-settings", "/tmp/custom.json"}
		if !reflect.DeepEqual(rec.Args, wantArgs) {
			t.Fatalf("原始参数未完整透传: got=%v want=%v", rec.Args, wantArgs)
		}
		if rec.ReexecEnv != "" {
			t.Fatalf("DISPLAYKVM_UPDATE_REEXEC 未在入口首行 Unsetenv，残留=%q", rec.ReexecEnv)
		}
		logRaw, err := os.ReadFile(filepath.Join(stateDir, update.RelayLogFileName))
		if err != nil || !strings.Contains(string(logRaw), "[commit_ok]") {
			t.Fatalf("update-relay.log 缺少 commit_ok 记录: err=%v log=%s", err, string(logRaw))
		}
	})

	t.Run("2_commit_failure_rolls_back_and_keeps_v1_alive", func(t *testing.T) {
		root := realTempDirE2E(t)
		installDir := filepath.Join(root, "install")
		stateDir := filepath.Join(root, "state")
		_ = os.MkdirAll(installDir, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvmd"), v1Bytes, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvm"), v1Bytes, 0o755)

		res := stageRealV2ViaTLS(t, installDir, stateDir, v2Bytes)
		// 篡改暂存目录内 manifest.json（非接力助手文件），令冷启动拉起接力助手后在 CommitStagedUpdate 复验阶段触发失败并回滚保活。
		if err := os.WriteFile(filepath.Join(res.StagedDir, "payload", "manifest.json"), []byte("corrupted"), 0o644); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(root, "marker-rollback.json")
		cmd := exec.Command(filepath.Join(installDir, "displaykvmd"), "-settings", "/tmp/keepalive.json")
		cmd.Env = append(os.Environ(), "STUB_STATE_DIR="+stateDir, "STUB_ROLE=daemon", "STUB_MARKER_FILE="+marker)
		if err := cmd.Run(); err != nil {
			t.Fatalf("v1 冷启动执行失败: %v", err)
		}
		rec := waitMarkerRecord(t, marker, 15*time.Second)
		if rec.Version != "v1.0.0" {
			t.Fatalf("提交失败回滚后应重新拉起 v1.0.0 保活，实际=%+v", rec)
		}
		if !reflect.DeepEqual(rec.Args, []string{"-settings", "/tmp/keepalive.json"}) {
			t.Fatalf("回滚保活未保留原始参数: got=%v", rec.Args)
		}
		st, err := update.ReadStateSnapshot(update.StateFilePath(stateDir))
		if err != nil || st.Status != update.StatusFailed || st.LastErrorCode != "commit_failed" {
			t.Fatalf("提交失败后应写入 failed/commit_failed 状态: err=%v st=%+v", err, st)
		}
		if st.StagedDir != "" || st.StagedMetaSHA256 != "" || st.Holder != nil {
			t.Fatalf("提交失败后 StagedDir/StagedMetaSHA256/Holder 必须归零: %+v", st)
		}
		if _, err := os.Stat(res.StagedDir); !os.IsNotExist(err) {
			t.Fatalf("提交失败后孤儿暂存目录 %s 必须已清理: err=%v", res.StagedDir, err)
		}
		if _, err := os.Stat(update.StagedReadyPath(stateDir)); !os.IsNotExist(err) {
			t.Fatalf("提交失败后 staged-ready.json 必须已删除: err=%v", err)
		}
	})

	t.Run("3_zero_ms_dual_autostart_commits_once_and_launches_both_v2", func(t *testing.T) {
		root := realTempDirE2E(t)
		installDir := filepath.Join(root, "install")
		stateDir := filepath.Join(root, "state")
		_ = os.MkdirAll(installDir, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvmd"), v1Bytes, 0o755)
		_ = os.WriteFile(filepath.Join(installDir, "displaykvm"), v1Bytes, 0o755)

		_ = stageRealV2ViaTLS(t, installDir, stateDir, v2Bytes)

		deskMarker := filepath.Join(root, "marker-desktop.json")
		daemonMarker := filepath.Join(root, "marker-daemon.json")
		startGate := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-startGate
			c := exec.Command(filepath.Join(installDir, "displaykvm"))
			c.Env = append(os.Environ(), "STUB_STATE_DIR="+stateDir, "STUB_ROLE=desktop", "STUB_MARKER_FILE="+deskMarker)
			_ = c.Run()
		}()
		go func() {
			defer wg.Done()
			<-startGate
			c := exec.Command(filepath.Join(installDir, "displaykvmd"), "-settings", "/tmp/custom.json")
			c.Env = append(os.Environ(), "STUB_STATE_DIR="+stateDir, "STUB_ROLE=daemon", "STUB_MARKER_FILE="+daemonMarker)
			_ = c.Run()
		}()
		close(startGate)
		wg.Wait()

		deskRec := waitMarkerRecord(t, deskMarker, 15*time.Second)
		daemonRec := waitMarkerRecord(t, daemonMarker, 15*time.Second)
		if deskRec.Version != "v2.0.0" || daemonRec.Version != "v2.0.0" {
			t.Fatalf("双自启并发后两者均应以 v2.0.0 启动: desktop=%+v daemon=%+v", deskRec, daemonRec)
		}
		if !reflect.DeepEqual(daemonRec.Args, []string{"-settings", "/tmp/custom.json"}) {
			t.Fatalf("后台参数未保留: %+v", daemonRec)
		}
		logRaw, err := os.ReadFile(filepath.Join(stateDir, update.RelayLogFileName))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(logRaw), "[commit_ok]"); got != 1 {
			t.Fatalf("0ms 双自启并发必须仅提交 1 次，实际 commit_ok=%d\nlog:\n%s", got, string(logRaw))
		}
	})

	t.Run("4_macos_open_preserves_spaces_and_chinese_paths", func(t *testing.T) {
		installDir := "/Applications/我的 Display KVM.app/Contents/MacOS"
		rawArgs := []string{"-settings", "/Users/测试 用户/配置 目录/settings.json"}
		exe, argv, injectReexec := update.BuildRelaunchCommand(update.RoleDesktop, installDir, rawArgs, "darwin")
		if exe != "/usr/bin/open" || injectReexec {
			t.Fatalf("macOS 桌面拉起应走 /usr/bin/open 且不依赖 REEXEC env: exe=%q inject=%v", exe, injectReexec)
		}
		want := []string{"-n", "/Applications/我的 Display KVM.app", "--args", "-settings", "/Users/测试 用户/配置 目录/settings.json"}
		if !reflect.DeepEqual(argv, want) {
			t.Fatalf("macOS /usr/bin/open 参数含空格与中文时被拆词: got=%#v want=%#v", argv, want)
		}
	})
}
