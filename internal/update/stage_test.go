package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"testing"
)

func makePackageTarGz(t *testing.T, outPath, stem string, files map[string]struct {
	body []byte
	exec bool
}) (int64, string) {
	t.Helper()
	var sumLines []string
	var entries []testArchiveEntry
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		item := files[name]
		mode := int64(0o644)
		if item.exec {
			mode = 0o755
		}
		entries = append(entries, testArchiveEntry{Name: stem + "/" + name, Body: item.body, Mode: mode})
		h := sha256.Sum256(item.body)
		sumLines = append(sumLines, fmt.Sprintf("%s  %s\n", hex.EncodeToString(h[:]), name))
	}
	entries = append(entries, testArchiveEntry{
		Name: stem + "/SHA256SUMS",
		Body: []byte(strings.Join(sumLines, "")),
		Mode: 0o644,
	})
	buildTarGz(t, outPath, entries)
	sha, sz, err := hashFileSHA256(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return sz, sha
}

func fakeBuildInfo(mainPath, goos, goarch string) *debug.BuildInfo {
	return &debug.BuildInfo{
		Main: debug.Module{Path: mainPath},
		Settings: []debug.BuildSetting{
			{Key: "GOOS", Value: goos},
			{Key: "GOARCH", Value: goarch},
		},
	}
}

func TestPreflight_DiskSpaceAndPlatformDiagnostics(t *testing.T) {
	dir := t.TempDir()

	// 1. 磁盘空间不足拦截（1 GiB 下限与 3x archive 上限）
	err := checkDiskSpaceWith(dir, 1024, func(string) (uint64, bool, error) {
		return MinFreeDiskBytes - 1, false, nil
	})
	if DiagnosticCodeOf(err) != DiagInsufficientDiskSpace {
		t.Fatalf("预期 insufficient_disk_space, got=%v", err)
	}
	err = checkDiskSpaceWith(dir, 600<<20, func(string) (uint64, bool, error) {
		return 1500 << 20, false, nil // < 3 * 600 MiB = 1800 MiB
	})
	if DiagnosticCodeOf(err) != DiagInsufficientDiskSpace {
		t.Fatalf("预期 3x 归档体积不足返回 insufficient_disk_space, got=%v", err)
	}

	// 2. macOS 全部 4 项前置诊断码
	macTopo := TopologyResult{
		Topology:     TopologyMacOSApp,
		InstallDir:   filepath.Join(dir, "DisplayKvm.app", "Contents", "MacOS"),
		AppBundleDir: filepath.Join(dir, "DisplayKvm.app"),
	}
	if code := DiagnosticCodeOf(preflightInstallDirWith(macTopo, "darwin", "amd64", 0, PreflightOptions{})); code != DiagMacOSDarwinAMD64Unsupported {
		t.Fatalf("darwin/amd64 诊断码错误: %q", code)
	}
	transTopo := TopologyResult{
		Topology:     TopologyMacOSApp,
		InstallDir:   "/private/var/folders/xx/AppTranslocation/abc/d/DisplayKvm.app/Contents/MacOS",
		AppBundleDir: "/private/var/folders/xx/AppTranslocation/abc/d/DisplayKvm.app",
	}
	if code := DiagnosticCodeOf(preflightInstallDirWith(transTopo, "darwin", "arm64", 0, PreflightOptions{})); code != DiagMacOSAppTranslocation {
		t.Fatalf("AppTranslocation 诊断码错误: %q", code)
	}
	roErr := preflightInstallDirWith(macTopo, "darwin", "arm64", 0, PreflightOptions{
		AvailableDiskBytesFn: func(string) (uint64, bool, error) { return 10 << 30, true, nil },
	})
	if DiagnosticCodeOf(roErr) != DiagMacOSReadOnlyDMG {
		t.Fatalf("只读 DMG 诊断码错误: %v", roErr)
	}

	// 3. macOS 真实写权限探针：不可写目录精确返回 macos_root_applications_perm 且零残留，可写目录通过且零残留
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roParent := filepath.Join(dir, "readonly-apps")
		appDir := filepath.Join(roParent, "DisplayKvm.app")
		if err := os.MkdirAll(filepath.Join(appDir, "Contents", "MacOS"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(roParent, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roParent, 0o755) })
		permTopo := TopologyResult{
			Topology:     TopologyMacOSApp,
			InstallDir:   filepath.Join(appDir, "Contents", "MacOS"),
			AppBundleDir: appDir,
		}
		permErr := preflightInstallDirWith(permTopo, "darwin", "arm64", 0, PreflightOptions{
			AvailableDiskBytesFn: func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		})
		if DiagnosticCodeOf(permErr) != DiagMacOSRootApplicationsPerm {
			t.Fatalf("不可写父目录应映射 macos_root_applications_perm, got=%v", permErr)
		}
		entries, _ := os.ReadDir(roParent)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".displaykvm-write-probe-") {
				t.Fatalf("不可写目录残留写权限探针文件: %s", e.Name())
			}
		}
	}
	rwParent := filepath.Join(dir, "writable-apps")
	rwApp := filepath.Join(rwParent, "DisplayKvm.app")
	if err := os.MkdirAll(filepath.Join(rwApp, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	rwTopo := TopologyResult{Topology: TopologyMacOSApp, InstallDir: filepath.Join(rwApp, "Contents", "MacOS"), AppBundleDir: rwApp}
	if err := preflightInstallDirWith(rwTopo, "darwin", "arm64", 0, PreflightOptions{
		AvailableDiskBytesFn: func(string) (uint64, bool, error) { return 10 << 30, false, nil },
	}); err != nil {
		t.Fatalf("可写目录预检应通过: %v", err)
	}
	entries, _ := os.ReadDir(rwParent)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".displaykvm-write-probe-") {
			t.Fatalf("可写目录残留写权限探针文件: %s", e.Name())
		}
	}

	// 4. Linux 分目录拦截与 Windows 非固定盘拦截
	splitErr := preflightInstallDirWith(TopologyResult{Topology: TopologySplitManual, DiagnosticCode: DiagLinuxSplitInstallLayout}, "linux", "amd64", 0, PreflightOptions{})
	if DiagnosticCodeOf(splitErr) != DiagLinuxSplitInstallLayout {
		t.Fatalf("Linux 分目录应返回 linux_split_install_layout, got=%v", splitErr)
	}
	winErr := preflightInstallDirWith(TopologyResult{Topology: TopologyWindowsDesktop, InstallDir: dir}, "windows", "amd64", 0, PreflightOptions{
		AvailableDiskBytesFn: func(string) (uint64, bool, error) { return 0, false, errors.New(DiagWindowsUnsupportedDrive) },
	})
	if DiagnosticCodeOf(winErr) != DiagWindowsUnsupportedDrive {
		t.Fatalf("Windows 非固定盘应返回 windows_unsupported_drive, got=%v", winErr)
	}
}

func TestStageUpdate_MacOSQuarantineCodesignAndSweepOldStage(t *testing.T) {
	root := realTempDir(t)
	stateDir := filepath.Join(root, "state")
	appsDir := filepath.Join(root, "Apps")
	liveApp := filepath.Join(appsDir, "DisplayKvm.app")
	liveMacOS := filepath.Join(liveApp, "Contents", "MacOS")
	if err := os.MkdirAll(liveMacOS, 0o755); err != nil {
		t.Fatal(err)
	}
	// 预先放置一个旧版孤儿暂存目录，验证 Carbon R2 优化 2：新版就绪后自动清扫旧版暂存目录。
	oldStage := filepath.Join(appsDir, StageDirPrefix+"v1.9.0-deadbeef")
	if err := os.MkdirAll(oldStage, 0o700); err != nil {
		t.Fatal(err)
	}

	assetName := "displaykvm-desktop-v2.0.0-darwin-arm64.tar.gz"
	archPath := filepath.Join(root, assetName)
	sz, sha := makePackageTarGz(t, archPath, "displaykvm-desktop-v2.0.0-darwin-arm64", map[string]struct {
		body []byte
		exec bool
	}{
		"DisplayKvm.app/Contents/Info.plist":          {body: []byte("<plist/>"), exec: false},
		"DisplayKvm.app/Contents/MacOS/displaykvm":    {body: []byte("gui-v2"), exec: true},
		"DisplayKvm.app/Contents/MacOS/displaykvmd":   {body: []byte("daemon-v2"), exec: true},
		"DisplayKvm.app/Contents/MacOS/displaykvm-cli": {body: []byte("cli-v2"), exec: true},
		"manifest.json":                               {body: []byte(`{"version":"v2.0.0"}`), exec: false},
	})
	archBytes, _ := os.ReadFile(archPath)
	sidecarBytes := []byte(fmt.Sprintf("%s  %s\n", sha, assetName))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + assetName:
			_, _ = w.Write(archBytes)
		case "/" + assetName + ".sha256":
			_, _ = w.Write(sidecarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, err := NewGitHubClient(GitHubClientOptions{APIBaseURL: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}

	req := StageRequest{
		Release: &ReleaseInfo{
			TagName: "v2.0.0",
			Assets: []ReleaseAsset{
				{Name: assetName, Size: sz, BrowserDownloadURL: srv.URL + "/" + assetName},
				{Name: assetName + ".sha256", Size: int64(len(sidecarBytes)), BrowserDownloadURL: srv.URL + "/" + assetName + ".sha256"},
			},
		},
		Manifest: &ReleaseManifest{Version: "v2.0.0"},
		Assets:   []ManifestAsset{{Name: assetName, Size: sz, SHA256: sha}},
		Topology: TopologyResult{Topology: TopologyMacOSApp, InstallDir: liveMacOS, AppBundleDir: liveApp},
		StateDir: stateDir, InstallDir: liveMacOS,
	}
	readBI := func(p string) (*debug.BuildInfo, error) {
		if filepath.Base(p) == "displaykvm" {
			return fakeBuildInfo(desktopMainModulePath, "darwin", "arm64"), nil
		}
		return fakeBuildInfo(coreMainModulePath, "darwin", "arm64"), nil
	}

	// 诊断码 5：quarantine 清理失败
	_, qErr := StageUpdate(context.Background(), StageOptions{
		Request: req, Downloader: client, GOOS: "darwin", GOARCH: "arm64",
		AvailableDiskFn:   func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn:   readBI,
		ClearQuarantineFn: func(context.Context, string) error { return errors.New("xattr denied") },
		VerifyCodesignFn:  func(context.Context, string) error { return nil },
	})
	if DiagnosticCodeOf(qErr) != DiagMacOSQuarantineClearFailed {
		t.Fatalf("预期 macos_quarantine_clear_failed, got=%v", qErr)
	}

	// 诊断码 6：codesign 失败（并确认半成品暂存目录已删除，旧版孤儿尚未被误删）
	_, cErr := StageUpdate(context.Background(), StageOptions{
		Request: req, Downloader: client, GOOS: "darwin", GOARCH: "arm64",
		AvailableDiskFn:   func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn:   readBI,
		ClearQuarantineFn: func(context.Context, string) error { return nil },
		VerifyCodesignFn:  func(context.Context, string) error { return errors.New("invalid signature") },
	})
	if DiagnosticCodeOf(cErr) != DiagMacOSCodesignInvalid {
		t.Fatalf("预期 macos_codesign_invalid, got=%v", cErr)
	}

	// 正常完成暂存，验证旧版暂存目录被自动清扫，新版保留且 staged-ready.json 校验通过
	res, err := StageUpdate(context.Background(), StageOptions{
		Request: req, Downloader: client, GOOS: "darwin", GOARCH: "arm64",
		AvailableDiskFn:   func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn:   readBI,
		ClearQuarantineFn: func(context.Context, string) error { return nil },
		VerifyCodesignFn:  func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("macOS 暂存失败: %v", err)
	}
	if _, err := os.Stat(oldStage); !os.IsNotExist(err) {
		t.Fatalf("新版就绪后应自动清扫旧版暂存目录: %v", err)
	}
	if _, err := os.Stat(res.StagedDir); err != nil {
		t.Fatalf("新版暂存目录应保留: %v", err)
	}
	meta, digest, err := ReadAndVerifyStagedReady(stateDir, liveMacOS, res.StagedMetaSHA256)
	if err != nil || meta == nil || digest != res.StagedMetaSHA256 {
		t.Fatalf("ReadAndVerifyStagedReady 校验失败: err=%v meta=%+v", err, meta)
	}

	// P1-2：用户重命名本地 .app（如“我的 Display KVM.app”），归档内仍是 DisplayKvm.app，全链路 stage+commit 应成功并保留用户自定义名。
	renamedApp := filepath.Join(appsDir, "我的 Display KVM.app")
	renamedMacOS := filepath.Join(renamedApp, "Contents", "MacOS")
	_ = os.MkdirAll(renamedMacOS, 0o755)
	_ = os.WriteFile(filepath.Join(renamedMacOS, "displaykvm"), []byte("gui-v1-custom"), 0o755)
	renamedReq := req
	renamedReq.Topology = TopologyResult{Topology: TopologyMacOSApp, InstallDir: renamedMacOS, AppBundleDir: renamedApp}
	renamedReq.InstallDir = renamedMacOS
	renamedRes, err := StageUpdate(context.Background(), StageOptions{
		Request: renamedReq, Downloader: client, GOOS: "darwin", GOARCH: "arm64",
		AvailableDiskFn:   func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn:   readBI,
		ClearQuarantineFn: func(context.Context, string) error { return nil },
		VerifyCodesignFn:  func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("重命名 .app 暂存失败: %v", err)
	}
	renamedMeta, renamedDigest, err := ReadAndVerifyStagedReady(stateDir, renamedMacOS, renamedRes.StagedMetaSHA256)
	if err != nil {
		t.Fatalf("重命名 .app 读取 staged-ready 失败: %v", err)
	}
	commitOpts := CommitOptions{StateDir: stateDir, RunID: "cust0001", ExpectedMetaSHA256: renamedDigest, GOOS: "darwin"}
	if runtime.GOOS != "darwin" {
		commitOpts.DarwinSwapFn = func(a, b string) error { return syscall.ENOTSUP }
	}
	if err := CommitStagedUpdate(*renamedMeta, commitOpts); err != nil {
		t.Fatalf("重命名 .app 提交失败: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(renamedMacOS, "displaykvm")); string(got) != "gui-v2" {
		t.Fatalf("重命名 .app 提交后活体未更新: got=%q", got)
	}
}

func TestStageUpdate_LinuxMergedIsolationAndCLIMasqueradeBlocked(t *testing.T) {
	root := realTempDir(t)
	stateDir := filepath.Join(root, "state")
	installDir := filepath.Join(root, "opt-displaykvm")
	if err := os.MkdirAll(filepath.Join(installDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	btJSON := []byte(`{"schema_version":1,"tools":[]}`)
	if err := os.WriteFile(filepath.Join(installDir, "bundled-tools.json"), btJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	deskName := "displaykvm-desktop-v2.0.0-linux-amd64.tar.gz"
	coreName := "displaykvm-v2.0.0-linux-amd64.tar.gz"
	deskSz, deskSHA := makePackageTarGz(t, filepath.Join(root, deskName), "displaykvm-desktop-v2.0.0-linux-amd64", map[string]struct {
		body []byte
		exec bool
	}{
		"displaykvm":    {body: []byte("GUI-BINARY-V2"), exec: true},
		"manifest.json": {body: []byte(`{"kind":"desktop"}`), exec: false},
	})
	coreSz, coreSHA := makePackageTarGz(t, filepath.Join(root, coreName), "displaykvm-v2.0.0-linux-amd64", map[string]struct {
		body []byte
		exec bool
	}{
		"displaykvm":         {body: []byte("CLI-BINARY-V2"), exec: true},
		"displaykvmd":        {body: []byte("DAEMON-BINARY-V2"), exec: true},
		"manifest.json":      {body: []byte(`{"kind":"core"}`), exec: false},
		"bundled-tools.json": {body: btJSON, exec: false},
		"lib/libddcutil.so":  {body: []byte("SO-V2"), exec: false},
	})
	deskBytes, _ := os.ReadFile(filepath.Join(root, deskName))
	coreBytes, _ := os.ReadFile(filepath.Join(root, coreName))
	deskSide := []byte(fmt.Sprintf("%s  %s\n", deskSHA, deskName))
	coreSide := []byte(fmt.Sprintf("%s  %s\n", coreSHA, coreName))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + deskName:
			_, _ = w.Write(deskBytes)
		case "/" + deskName + ".sha256":
			_, _ = w.Write(deskSide)
		case "/" + coreName:
			_, _ = w.Write(coreBytes)
		case "/" + coreName + ".sha256":
			_, _ = w.Write(coreSide)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, err := NewGitHubClient(GitHubClientOptions{APIBaseURL: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}

	req := StageRequest{
		Release: &ReleaseInfo{
			TagName: "v2.0.0",
			Assets: []ReleaseAsset{
				{Name: deskName, Size: deskSz, BrowserDownloadURL: srv.URL + "/" + deskName},
				{Name: deskName + ".sha256", Size: int64(len(deskSide)), BrowserDownloadURL: srv.URL + "/" + deskName + ".sha256"},
				{Name: coreName, Size: coreSz, BrowserDownloadURL: srv.URL + "/" + coreName},
				{Name: coreName + ".sha256", Size: int64(len(coreSide)), BrowserDownloadURL: srv.URL + "/" + coreName + ".sha256"},
			},
		},
		Manifest: &ReleaseManifest{Version: "v2.0.0"},
		Assets: []ManifestAsset{
			{Name: deskName, Size: deskSz, SHA256: deskSHA},
			{Name: coreName, Size: coreSz, SHA256: coreSHA},
		},
		Topology: TopologyResult{Topology: TopologyLinuxMerged, InstallDir: installDir},
		StateDir: stateDir, InstallDir: installDir,
	}

	// 1. CLI 冒充桌面 GUI（Main.Path == coreMainModulePath）必须被 debug/buildinfo 拦截且不留半成品目录
	_, err = StageUpdate(context.Background(), StageOptions{
		Request: req, Downloader: client, GOOS: "linux", GOARCH: "amd64",
		AvailableDiskFn: func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn: func(p string) (*debug.BuildInfo, error) {
			return fakeBuildInfo(coreMainModulePath, "linux", "amd64"), nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "模块身份不匹配") {
		t.Fatalf("CLI 冒充 GUI 必须被 BuildInfo 拦截, got=%v", err)
	}
	entries, _ := os.ReadDir(installDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), StageDirPrefix) {
			t.Fatalf("暂存失败后未清理半成品暂存目录: %s", e.Name())
		}
	}

	// 2. 合法合装：GUI 不被 CLI 覆写、CLI 映射 displaykvm-cli、双清单独立隔离、bundled-tools.json 一致故 NativeToolsChanged==false
	res, err := StageUpdate(context.Background(), StageOptions{
		Request: req, Downloader: client, GOOS: "linux", GOARCH: "amd64",
		AvailableDiskFn: func(string) (uint64, bool, error) { return 10 << 30, false, nil },
		ReadBuildInfoFn: func(p string) (*debug.BuildInfo, error) {
			if strings.Contains(p, "extract-0") && filepath.Base(p) == "displaykvm" {
				return fakeBuildInfo(desktopMainModulePath, "linux", "amd64"), nil
			}
			return fakeBuildInfo(coreMainModulePath, "linux", "amd64"), nil
		},
	})
	if err != nil {
		t.Fatalf("Linux 合装暂存失败: %v", err)
	}
	payload := filepath.Join(res.StagedDir, stagePayloadDir)
	if got, _ := os.ReadFile(filepath.Join(payload, "displaykvm")); string(got) != "GUI-BINARY-V2" {
		t.Fatalf("桌面 GUI 被误覆写: got=%q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(payload, "displaykvm-cli")); string(got) != "CLI-BINARY-V2" {
		t.Fatalf("核心 CLI 未正确映射为 displaykvm-cli: got=%q", got)
	}
	for _, iso := range []string{"manifest.desktop.json", "SHA256SUMS.desktop", "manifest.core.json", "SHA256SUMS.core"} {
		if !fileExistsRegular(filepath.Join(payload, iso)) {
			t.Fatalf("缺少隔离元数据文件: %s", iso)
		}
	}
	meta, _, err := ReadAndVerifyStagedReady(stateDir, installDir, res.StagedMetaSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if meta.NativeToolsChanged {
		t.Fatal("bundled-tools.json 一致且 lib/ 存在时 NativeToolsChanged 应为 false")
	}
}
