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
