package update

import (
	"os"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

type fakeFileInfo struct {
	name string
	dir  bool
}

func (f fakeFileInfo) Name() string { return f.name }
func (f fakeFileInfo) Size() int64  { return 1024 }
func (f fakeFileInfo) Mode() os.FileMode {
	if f.dir {
		return os.ModeDir | 0o755
	}
	return 0o755
}
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.dir }
func (f fakeFileInfo) Sys() any           { return nil }

func makeVirtualFS(files map[string]string) (func(string) (string, error), func(string) (os.FileInfo, error), func(string) (*debug.BuildInfo, error)) {
	eval := func(p string) (string, error) { return p, nil }
	stat := func(p string) (os.FileInfo, error) {
		if _, ok := files[p]; ok {
			return fakeFileInfo{name: p}, nil
		}
		return nil, os.ErrNotExist
	}
	readBI := func(p string) (*debug.BuildInfo, error) {
		modPath, ok := files[p]
		if !ok || modPath == "" {
			return nil, os.ErrNotExist
		}
		return &debug.BuildInfo{Main: debug.Module{Path: modPath}}, nil
	}
	return eval, stat, readBI
}

func TestDetectTopology_AllFiveTopologiesAndDiagnostics(t *testing.T) {
	t.Run("macos-app arm64", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/Applications/DisplayKvm.app/Contents/Info.plist":        "",
			"/Applications/DisplayKvm.app/Contents/MacOS/displaykvm":  desktopMainModulePath,
			"/Applications/DisplayKvm.app/Contents/MacOS/displaykvmd": "github.com/orzlee/displayKvm",
		})
		res := DetectTopology(DetectOptions{
			SelfExe:           "/Applications/DisplayKvm.app/Contents/MacOS/displaykvmd",
			GOOS:              "darwin",
			GOARCH:            "arm64",
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if res.Topology != TopologyMacOSApp || res.AppBundleDir != "/Applications/DisplayKvm.app" || res.ManualOnly || res.DiagnosticCode != "" {
			t.Fatalf("macos-app arm64 探测不符: %+v", res)
		}
	})

	t.Run("macos-app amd64 unsupported diagnostic", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/Applications/DisplayKvm.app/Contents/Info.plist":       "",
			"/Applications/DisplayKvm.app/Contents/MacOS/displaykvm": desktopMainModulePath,
		})
		res := DetectTopology(DetectOptions{
			SelfExe:           "/Applications/DisplayKvm.app/Contents/MacOS/displaykvm",
			GOOS:              "darwin",
			GOARCH:            "amd64",
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if res.Topology != TopologyMacOSApp || !res.ManualOnly || res.DiagnosticCode != DiagMacOSDarwinAMD64Unsupported {
			t.Fatalf("darwin/amd64 桌面应标记 macos_darwin_amd64_unsupported: %+v", res)
		}
	})

	t.Run("windows-desktop", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			`C:\Program Files\DisplayKVM\displaykvm.exe`:  desktopMainModulePath,
			`C:\Program Files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
		})
		res := DetectTopology(DetectOptions{
			SelfExe:           `C:\Program Files\DisplayKVM\displaykvmd.exe`,
			GOOS:              "windows",
			GOARCH:            "amd64",
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if res.Topology != TopologyWindowsDesktop || res.InstallDir != `C:\Program Files\DisplayKVM` {
			t.Fatalf("windows-desktop 探测不符: %+v", res)
		}
	})

	t.Run("linux-merged", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/opt/displaykvm/displaykvm":  desktopMainModulePath,
			"/opt/displaykvm/displaykvmd": "github.com/orzlee/displayKvm",
		})
		res := DetectTopology(DetectOptions{
			SelfExe:           "/opt/displaykvm/displaykvmd",
			GOOS:              "linux",
			GOARCH:            "amd64",
			EvalSymlinksFunc:  eval,
			StatFunc:          stat,
			ReadBuildInfoFunc: readBI,
		})
		if res.Topology != TopologyLinuxMerged || res.ManualOnly {
			t.Fatalf("linux-merged 探测不符: %+v", res)
		}
	})

	t.Run("core-only when displaykvm is CLI binary", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/usr/local/bin/displaykvm":  "github.com/orzlee/displayKvm",
			"/usr/local/bin/displaykvmd": "github.com/orzlee/displayKvm",
		})
		res := DetectTopology(DetectOptions{
			SelfExe:               "/usr/local/bin/displaykvmd",
			GOOS:                  "linux",
			GOARCH:                "arm64",
			EvalSymlinksFunc:      eval,
			StatFunc:              stat,
			ReadBuildInfoFunc:     readBI,
			LastDesktopInstallDir: "/opt/deleted-gui", // 外部桌面已删除，应忽略
		})
		if res.Topology != TopologyCoreOnly || res.ManualOnly {
			t.Fatalf("纯核心安装不应误判为 desktop 或 split-manual: %+v", res)
		}
	})

	t.Run("linux split-manual via Source A autostart", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/usr/local/bin/displaykvm":      "github.com/orzlee/displayKvm",
			"/usr/local/bin/displaykvmd":     "github.com/orzlee/displayKvm",
			"/opt/displaykvm-gui/displaykvm": desktopMainModulePath,
		})
		res := DetectTopology(DetectOptions{
			SelfExe:             "/usr/local/bin/displaykvmd",
			GOOS:                "linux",
			GOARCH:              "amd64",
			EvalSymlinksFunc:    eval,
			StatFunc:            stat,
			ReadBuildInfoFunc:   readBI,
			AutostartDesktopExe: "/opt/displaykvm-gui/displaykvm",
		})
		if res.Topology != TopologySplitManual || !res.ManualOnly || res.DiagnosticCode != DiagLinuxSplitInstallLayout {
			t.Fatalf("Linux 分目录来源 A 应判 split-manual + linux_split_install_layout: %+v", res)
		}
	})

	t.Run("windows split-manual via Source B last_desktop_install_dir", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			`C:\Core\displaykvm.exe`:    "github.com/orzlee/displayKvm",
			`C:\Core\displaykvmd.exe`:   "github.com/orzlee/displayKvm",
			`D:\Desktop\displaykvm.exe`: desktopMainModulePath,
		})
		res := DetectTopology(DetectOptions{
			SelfExe:               `C:\Core\displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "arm64",
			EvalSymlinksFunc:      eval,
			StatFunc:              stat,
			ReadBuildInfoFunc:     readBI,
			LastDesktopInstallDir: `D:\Desktop`,
		})
		if res.Topology != TopologySplitManual || !res.ManualOnly || res.DiagnosticCode != DiagSplitInstallLayout {
			t.Fatalf("Windows 分目录来源 B 应判 split-manual + split_install_layout: %+v", res)
		}
	})

	t.Run("darwin split-manual via .app in autostart", func(t *testing.T) {
		eval, stat, readBI := makeVirtualFS(map[string]string{
			"/usr/local/bin/displaykvmd":                             "github.com/orzlee/displayKvm",
			"/Applications/DisplayKvm.app/Contents/MacOS/displaykvm": desktopMainModulePath,
		})
		res := DetectTopology(DetectOptions{
			SelfExe:             "/usr/local/bin/displaykvmd",
			GOOS:                "darwin",
			GOARCH:              "arm64",
			EvalSymlinksFunc:    eval,
			StatFunc:            stat,
			ReadBuildInfoFunc:   readBI,
			AutostartDesktopExe: "/Applications/DisplayKvm.app",
		})
		if res.Topology != TopologySplitManual || !res.ManualOnly || res.DiagnosticCode != DiagSplitInstallLayout {
			t.Fatalf("macOS 分目录应判 split-manual: %+v", res)
		}
	})
}

func TestTargetAssets_ExactElevenReleaseArchives(t *testing.T) {
	const ver = "v26.02.01"
	allFound := map[string]bool{}

	cases := []struct {
		topo   Topology
		goos   string
		goarch string
		want   []string
	}{
		{TopologyCoreOnly, "darwin", "amd64", []string{"displaykvm-v26.02.01-darwin-amd64.tar.gz"}},
		{TopologyCoreOnly, "darwin", "arm64", []string{"displaykvm-v26.02.01-darwin-arm64.tar.gz"}},
		{TopologyCoreOnly, "linux", "amd64", []string{"displaykvm-v26.02.01-linux-amd64.tar.gz"}},
		{TopologyCoreOnly, "linux", "arm64", []string{"displaykvm-v26.02.01-linux-arm64.tar.gz"}},
		{TopologyCoreOnly, "windows", "amd64", []string{"displaykvm-v26.02.01-windows-amd64.zip"}},
		{TopologyCoreOnly, "windows", "arm64", []string{"displaykvm-v26.02.01-windows-arm64.zip"}},
		{TopologyMacOSApp, "darwin", "arm64", []string{"displaykvm-desktop-v26.02.01-darwin-arm64.tar.gz"}},
		{TopologyWindowsDesktop, "windows", "amd64", []string{"displaykvm-desktop-v26.02.01-windows-amd64.zip"}},
		{TopologyWindowsDesktop, "windows", "arm64", []string{"displaykvm-desktop-v26.02.01-windows-arm64.zip"}},
		{TopologyLinuxMerged, "linux", "amd64", []string{
			"displaykvm-desktop-v26.02.01-linux-amd64.tar.gz",
			"displaykvm-v26.02.01-linux-amd64.tar.gz",
		}},
		{TopologyLinuxMerged, "linux", "arm64", []string{
			"displaykvm-desktop-v26.02.01-linux-arm64.tar.gz",
			"displaykvm-v26.02.01-linux-arm64.tar.gz",
		}},
	}

	for _, tc := range cases {
		got, err := TargetAssets(tc.topo, tc.goos, tc.goarch, ver)
		if err != nil {
			t.Fatalf("%s/%s/%s 意外报错: %v", tc.topo, tc.goos, tc.goarch, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s/%s/%s got=%v want=%v", tc.topo, tc.goos, tc.goarch, got, tc.want)
		}
		for _, a := range got {
			allFound[a] = true
		}
	}
	if len(allFound) != 11 {
		t.Fatalf("应精确覆盖 11 份官方发布归档，实际去重后=%d: %v", len(allFound), allFound)
	}

	// 负测：darwin/amd64 桌面、split-manual、非法版本、不支持架构均报错
	if _, err := TargetAssets(TopologyMacOSApp, "darwin", "amd64", ver); err == nil || !strings.Contains(err.Error(), DiagMacOSDarwinAMD64Unsupported) {
		t.Fatalf("darwin/amd64 桌面应返回 macos_darwin_amd64_unsupported，实际 %v", err)
	}
	if _, err := TargetAssets(TopologySplitManual, "linux", "amd64", ver); err == nil {
		t.Fatal("split-manual 应报错")
	}
	if _, err := TargetAssets(TopologyCoreOnly, "linux", "386", ver); err == nil {
		t.Fatal("不支持架构应报错")
	}
	if _, err := TargetAssets(TopologyCoreOnly, "linux", "amd64", "bad-ver"); err == nil {
		t.Fatal("非法版本应报错")
	}
}

func TestTopoPathHelpers_HostIndependentAcrossDarwinLinuxWindows(t *testing.T) {
	// 无论宿主为 Windows 还是 Unix，目标为 darwin/linux 必须始终输出 POSIX 正斜杠语义，
	// 目标为 windows 必须始终输出规范反斜杠语义并正确处理盘符、根目录、UNC 与大小写无关比对。
	t.Run("posix_targets_never_emit_backslashes", func(t *testing.T) {
		for _, targetOS := range []string{"darwin", "linux"} {
			if got := topoClean(targetOS, "/Applications/DisplayKvm.app/Contents/MacOS/../MacOS/"); got != "/Applications/DisplayKvm.app/Contents/MacOS" {
				t.Fatalf("%s topoClean got=%q", targetOS, got)
			}
			if got := topoDir(targetOS, "/Applications/DisplayKvm.app/Contents/MacOS/displaykvmd"); got != "/Applications/DisplayKvm.app/Contents/MacOS" {
				t.Fatalf("%s topoDir got=%q", targetOS, got)
			}
			if got := topoBase(targetOS, "/Applications/DisplayKvm.app/Contents/MacOS/"); got != "MacOS" {
				t.Fatalf("%s topoBase got=%q", targetOS, got)
			}
			if got := topoJoin(targetOS, "/opt/displaykvm", "bin", "displaykvm"); got != "/opt/displaykvm/bin/displaykvm" {
				t.Fatalf("%s topoJoin got=%q", targetOS, got)
			}
			if !topoSameDir(targetOS, "/opt/displaykvm/", "/opt/displaykvm") {
				t.Fatalf("%s topoSameDir 同路径应返回 true", targetOS)
			}
		}
		if !topoSameDir("darwin", "/Applications/DisplayKvm.app", "/applications/displaykvm.app/") {
			t.Fatal("darwin topoSameDir 应对大小写不敏感")
		}
		if topoSameDir("linux", "/opt/DisplayKVM", "/opt/displaykvm") {
			t.Fatal("linux topoSameDir 应对大小写敏感")
		}
	})

	t.Run("windows_target_normalizes_drive_root_unc_and_slashes", func(t *testing.T) {
		if got := topoClean("windows", `C:/Program Files/DisplayKVM/sub/..`); got != `C:\Program Files\DisplayKVM` {
			t.Fatalf("windows topoClean slash got=%q", got)
		}
		if got := topoClean("windows", `C:\`); got != `C:\` {
			t.Fatalf("windows topoClean root got=%q", got)
		}
		if got := topoClean("windows", `\\filesrv\share\displaykvm\`); got != `\\filesrv\share\displaykvm` {
			t.Fatalf("windows topoClean UNC got=%q", got)
		}
		if got := topoClean("windows", `\\filesrv\share\`); got != `\\filesrv\share` {
			t.Fatalf("windows topoClean UNC root trailing slash got=%q", got)
		}
		if got := topoClean("windows", `\\?\C:\dir\sub\..`); got != `\\?\C:\dir` {
			t.Fatalf("windows topoClean extended drive got=%q", got)
		}
		if got := topoClean("windows", `\\?\C:\dir\..\..`); got != `\\?\C:\` {
			t.Fatalf("windows topoClean extended drive escape got=%q", got)
		}
		if got := topoClean("windows", `\\?\UNC\srv\share\sub\..\..`); got != `\\?\UNC\srv\share` {
			t.Fatalf("windows topoClean extended UNC escape got=%q", got)
		}
		if got := topoClean("windows", `\\?\unc\srv\share\sub\file.exe`); got != `\\?\UNC\srv\share\sub\file.exe` {
			t.Fatalf("windows topoClean extended UNC file got=%q", got)
		}
		if got := topoDir("windows", `C:\Program Files\DisplayKVM\displaykvmd.exe`); got != `C:\Program Files\DisplayKVM` {
			t.Fatalf("windows topoDir nested got=%q", got)
		}
		if got := topoDir("windows", `C:\displaykvmd.exe`); got != `C:\` {
			t.Fatalf("windows topoDir root file got=%q", got)
		}
		if got := topoDir("windows", `C:\`); got != `C:\` {
			t.Fatalf("windows topoDir root got=%q", got)
		}
		if got := topoDir("windows", `\\filesrv\share\a.exe`); got != `\\filesrv\share` {
			t.Fatalf("windows topoDir UNC root file got=%q", got)
		}
		if got := topoDir("windows", `\\?\UNC\srv\share\a.exe`); got != `\\?\UNC\srv\share` {
			t.Fatalf("windows topoDir extended UNC root file got=%q", got)
		}
		if got := topoDir("windows", `\\?\C:\a.exe`); got != `\\?\C:\` {
			t.Fatalf("windows topoDir extended drive root file got=%q", got)
		}
		if got := topoBase("windows", `C:\Program Files\DisplayKVM\displaykvmd.exe`); got != "displaykvmd.exe" {
			t.Fatalf("windows topoBase got=%q", got)
		}
		if got := topoBase("windows", `C:\`); got != `\` {
			t.Fatalf("windows topoBase root got=%q", got)
		}
		if got := topoJoin("windows", `C:/Program Files/DisplayKVM`, "displaykvm.exe"); got != `C:\Program Files\DisplayKVM\displaykvm.exe` {
			t.Fatalf("windows topoJoin forward-slash got=%q", got)
		}
		if got := topoJoin("windows", `C:`, "sub"); got != `C:sub` {
			t.Fatalf("windows topoJoin drive-relative got=%q want=%q", got, `C:sub`)
		}
		if got := topoJoin("windows", `C:`, "a", "b"); got != `C:a\b` {
			t.Fatalf("windows topoJoin drive-relative multi got=%q want=%q", got, `C:a\b`)
		}
		if got := topoJoin("windows", `C:\`, "sub"); got != `C:\sub` {
			t.Fatalf("windows topoJoin drive-root got=%q want=%q", got, `C:\sub`)
		}
		if got := topoJoin("windows", `C:\`, "displaykvm.exe"); got != `C:\displaykvm.exe` {
			t.Fatalf("windows topoJoin root got=%q", got)
		}
		if got := topoJoin("windows", `\\filesrv\share`, "dir", "displaykvm.exe"); got != `\\filesrv\share\dir\displaykvm.exe` {
			t.Fatalf("windows topoJoin UNC got=%q", got)
		}
		if got := topoJoin("windows", `\\?\UNC\srv\share`, "..", ".."); got != `\\?\UNC\srv\share` {
			t.Fatalf("windows topoJoin extended UNC no-escape got=%q", got)
		}
		if !topoSameDir("windows", `c:\Program Files\DisplayKVM\`, `C:/program files/DisplayKVM`) {
			t.Fatal("windows topoSameDir 应忽略盘符/目录大小写与正反斜杠差异")
		}
		if !topoSameDir("windows", `\\filesrv\share`, `\\filesrv\share\`) {
			t.Fatal("windows topoSameDir 应将 UNC 共享根有无尾斜杠视为同一目录")
		}
		if !topoSameDir("windows", `\\filesrv\share`, topoDir("windows", `\\filesrv\share\a.exe`)) {
			t.Fatal("windows topoSameDir 应将 UNC 共享根与 topoDir(根下文件) 视为同一目录")
		}
		if !topoSameDir("windows", `\\?\C:\Program Files\DisplayKVM`, `C:\program files\displaykvm\`) {
			t.Fatal("windows topoSameDir 应将 \\\\?\\ 扩展长度盘符路径与普通盘符路径视为同一目录")
		}
		if !topoSameDir("windows", `\\?\UNC\filesrv\share\sub`, `\\filesrv\share\sub\`) {
			t.Fatal("windows topoSameDir 应将 \\\\?\\UNC\\ 扩展路径与标准 UNC 路径视为同一目录")
		}
		if !topoSameDir("windows", `\\?\UNC\filesrv\share`, `\\filesrv\share\`) {
			t.Fatal("windows topoSameDir 应将 \\\\?\\UNC\\ 共享根与标准 UNC 共享根视为同一目录")
		}
	})

	t.Run("windows_volume_guid_paths", func(t *testing.T) {
		const vol = `\\?\Volume{12345678-1234-1234-1234-123456789abc}`

		if got := topoClean("windows", vol); got != vol {
			t.Fatalf("volume guid topoClean bare got=%q want=%q", got, vol)
		}
		if got := topoClean("windows", vol+`\`); got != vol {
			t.Fatalf("volume guid topoClean trailing slash got=%q want=%q", got, vol)
		}
		if got := topoClean("windows", vol+`\dir\..\..`); got != vol {
			t.Fatalf("volume guid topoClean parent traversal must not escape root: got=%q want=%q", got, vol)
		}
		if got := topoClean("windows", vol+`\sub\..\bin\displaykvmd.exe`); got != vol+`\bin\displaykvmd.exe` {
			t.Fatalf("volume guid topoClean nested got=%q", got)
		}

		if got := topoDir("windows", vol); got != vol {
			t.Fatalf("volume guid topoDir bare must stay at root without trailing dot: got=%q want=%q", got, vol)
		}
		if got := topoDir("windows", vol+`\`); got != vol {
			t.Fatalf("volume guid topoDir root slash got=%q want=%q", got, vol)
		}
		if got := topoDir("windows", vol+`\displaykvmd.exe`); got != vol {
			t.Fatalf("volume guid topoDir root file got=%q want=%q", got, vol)
		}
		if got := topoDir("windows", vol+`\sub\displaykvmd.exe`); got != vol+`\sub` {
			t.Fatalf("volume guid topoDir subdir file got=%q", got)
		}

		if got := topoJoin("windows", vol, "sub"); got != vol+`\sub` {
			t.Fatalf("volume guid topoJoin sub got=%q want=%q", got, vol+`\sub`)
		}
		if got := topoJoin("windows", vol+`\`, "sub", "displaykvm.exe"); got != vol+`\sub\displaykvm.exe` {
			t.Fatalf("volume guid topoJoin trailing slash got=%q", got)
		}
		if got := topoJoin("windows", vol, "..", ".."); got != vol {
			t.Fatalf("volume guid topoJoin traversal must not escape root: got=%q want=%q", got, vol)
		}

		if !topoSameDir("windows", vol, vol+`\`) {
			t.Fatal("volume guid topoSameDir 应将有无尾斜杠视为同一目录")
		}
		if !topoSameDir("windows", vol, strings.ToLower(vol)+`\`) {
			t.Fatal("volume guid topoSameDir 应忽略大小写与尾斜杠差异")
		}
		if !topoSameDir("windows", vol, topoDir("windows", vol+`\displaykvmd.exe`)) {
			t.Fatal("volume guid topoSameDir 应将卷根与 topoDir(卷根下文件) 视为同一目录")
		}
		if topoSameDir("windows", vol, vol+`\sub`) {
			t.Fatal("volume guid topoSameDir 不应将卷根与子目录判为同一目录")
		}

		// DetectTopology: 卷根同目录桌面安装应识别为 windows-desktop
		evalDesk, statDesk, readBIDesk := makeVirtualFS(map[string]string{
			vol + `\displaykvmd.exe`: "github.com/orzlee/displayKvm",
			vol + `\displaykvm.exe`:  desktopMainModulePath,
		})
		resDesk := DetectTopology(DetectOptions{
			SelfExe:           vol + `\displaykvmd.exe`,
			GOOS:              "windows",
			GOARCH:            "amd64",
			EvalSymlinksFunc:  evalDesk,
			StatFunc:          statDesk,
			ReadBuildInfoFunc: readBIDesk,
		})
		if resDesk.Topology != TopologyWindowsDesktop || resDesk.InstallDir != vol {
			t.Fatalf("volume guid 卷根同目录桌面应判 windows-desktop: %+v", resDesk)
		}

		// DetectTopology: 大小写不同且带尾斜杠的卷根 LastDesktopInstallDir 走 hasExternalLiveDesktop/topoSameDir，不应误报 split-manual
		evalSame, statSame, readBISame := makeVirtualFS(map[string]string{
			vol + `\displaykvmd.exe`:                 "github.com/orzlee/displayKvm",
			strings.ToLower(vol) + `\displaykvm.exe`: desktopMainModulePath,
		})
		resSame := DetectTopology(DetectOptions{
			SelfExe:               vol + `\displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalSame,
			StatFunc:              statSame,
			ReadBuildInfoFunc:     readBISame,
			LastDesktopInstallDir: strings.ToLower(vol) + `\`,
		})
		if resSame.Topology != TopologyCoreOnly || resSame.InstallDir != vol {
			t.Fatalf("volume guid 大小写不同卷根同目录不应误报 split-manual: %+v", resSame)
		}

		// DetectTopology: 负例对照，桌面位于子目录时应识别为 split-manual
		evalSplit, statSplit, readBISplit := makeVirtualFS(map[string]string{
			vol + `\displaykvmd.exe`:        "github.com/orzlee/displayKvm",
			vol + `\desktop\displaykvm.exe`: desktopMainModulePath,
		})
		resSplit := DetectTopology(DetectOptions{
			SelfExe:               vol + `\displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalSplit,
			StatFunc:              statSplit,
			ReadBuildInfoFunc:     readBISplit,
			LastDesktopInstallDir: vol + `\desktop`,
		})
		if resSplit.Topology != TopologySplitManual || resSplit.DiagnosticCode != DiagSplitInstallLayout {
			t.Fatalf("volume guid 卷根与子目录分目录安装应判 split-manual: %+v", resSplit)
		}
	})

	t.Run("detect_topology_windows_forward_slash_and_case_insensitive_same_dir", func(t *testing.T) {
		// 1) SelfExe 位于小写路径且同目录无大小写精确匹配的 displaykvm.exe（不会在 isDesktopBinary 短路），
		//    LastDesktopInstallDir 指向大写拼写的同一目录且虚拟 FS 中存在该大写键的 displaykvm.exe；
		//    必须真正走入 hasExternalLiveDesktop 的 topoSameDir/EqualFold 分支并判定为同目录（core-only，而非误报 split-manual）。
		evalCase, statCase, readBICase := makeVirtualFS(map[string]string{
			`c:\program files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
			`C:\PROGRAM FILES\DISPLAYKVM\displaykvm.exe`:  desktopMainModulePath,
		})
		res := DetectTopology(DetectOptions{
			SelfExe:               `c:/program files/DisplayKVM/displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalCase,
			StatFunc:              statCase,
			ReadBuildInfoFunc:     readBICase,
			LastDesktopInstallDir: `C:\PROGRAM FILES\DISPLAYKVM`,
		})
		if res.Topology != TopologyCoreOnly || res.InstallDir != `c:\program files\DisplayKVM` {
			t.Fatalf("windows 大小写不同同目录应通过 hasExternalLiveDesktop/topoSameDir 判定为 core-only: %+v", res)
		}

		// 2) SelfExe 为混合大小写正斜杠路径，LastDesktopInstallDir 为全小写带尾斜杠同一目录，
		//    虚拟 FS 仅放入全小写键 displaykvm.exe（确保不短路 isDesktopBinary），验证真正走入 hasExternalLiveDesktop 大小写无关匹配。
		evalExact, statExact, readBIExact := makeVirtualFS(map[string]string{
			`C:\Program Files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
			`c:\program files\displaykvm\displaykvm.exe`:  desktopMainModulePath,
		})
		resExact := DetectTopology(DetectOptions{
			SelfExe:               `C:/Program Files/DisplayKVM/displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalExact,
			StatFunc:              statExact,
			ReadBuildInfoFunc:     readBIExact,
			LastDesktopInstallDir: `c:\program files\displaykvm\`,
		})
		if resExact.Topology != TopologyCoreOnly || resExact.InstallDir != `C:\Program Files\DisplayKVM` {
			t.Fatalf("windows resExact 应走入 hasExternalLiveDesktop 并经 EqualFold 判同目录(core-only): %+v", resExact)
		}

		// 3) 扩展长度路径 \\?\C:\... 与常规 C:\... 同一目录同样经 topoSameDir 视为同目录，不误报 split-manual。
		evalExt, statExt, readBIExt := makeVirtualFS(map[string]string{
			`\\?\C:\Program Files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
			`C:\Program Files\DisplayKVM\displaykvm.exe`:      desktopMainModulePath,
		})
		resExt := DetectTopology(DetectOptions{
			SelfExe:               `\\?\C:\Program Files\DisplayKVM\displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalExt,
			StatFunc:              statExt,
			ReadBuildInfoFunc:     readBIExt,
			LastDesktopInstallDir: `C:\Program Files\DisplayKVM`,
		})
		if resExt.Topology != TopologyCoreOnly || resExt.InstallDir != `\\?\C:\Program Files\DisplayKVM` {
			t.Fatalf("windows 扩展长度路径与普通盘符同目录不得误报 split-manual: %+v", resExt)
		}

		// 4) 负例对照：当外部 LastDesktopInstallDir 确实指向不同目录且存在 displaykvm.exe 时，必须识别为 split-manual。
		evalSplit, statSplit, readBISplit := makeVirtualFS(map[string]string{
			`C:\Program Files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
			`D:\Other\DisplayKVM\displaykvm.exe`:          desktopMainModulePath,
		})
		resSplit := DetectTopology(DetectOptions{
			SelfExe:               `C:/Program Files/DisplayKVM/displaykvmd.exe`,
			GOOS:                  "windows",
			GOARCH:                "amd64",
			EvalSymlinksFunc:      evalSplit,
			StatFunc:              statSplit,
			ReadBuildInfoFunc:     readBISplit,
			LastDesktopInstallDir: `D:\Other\DisplayKVM`,
		})
		if resSplit.Topology != TopologySplitManual || resSplit.DiagnosticCode != DiagSplitInstallLayout {
			t.Fatalf("windows 真正分目录安装应识别为 split-manual: %+v", resSplit)
		}

		// 5) 正斜杠输入且同目录键精确匹配 displaykvm.exe 时，应规范化为反斜杠并识别为 windows-desktop。
		evalDesktop, statDesktop, readBIDesktop := makeVirtualFS(map[string]string{
			`C:\Program Files\DisplayKVM\displaykvm.exe`:  desktopMainModulePath,
			`C:\Program Files\DisplayKVM\displaykvmd.exe`: "github.com/orzlee/displayKvm",
		})
		resDesktop := DetectTopology(DetectOptions{
			SelfExe:           `C:/Program Files/DisplayKVM/displaykvmd.exe`,
			GOOS:              "windows",
			GOARCH:            "amd64",
			EvalSymlinksFunc:  evalDesktop,
			StatFunc:          statDesktop,
			ReadBuildInfoFunc: readBIDesktop,
		})
		if resDesktop.Topology != TopologyWindowsDesktop || resDesktop.InstallDir != `C:\Program Files\DisplayKVM` {
			t.Fatalf("windows 正斜杠同目录桌面应识别为 windows-desktop: %+v", resDesktop)
		}
	})
}
