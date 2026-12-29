package update

import (
	"debug/buildinfo"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
)

// Topology 描述当前 DisplayKVM 的确定性磁盘安装拓扑形态。
type Topology string

const (
	TopologyMacOSApp       Topology = "macos-app"
	TopologyWindowsDesktop Topology = "windows-desktop"
	TopologyLinuxMerged    Topology = "linux-merged"
	TopologyCoreOnly       Topology = "core-only"
	TopologySplitManual    Topology = "split-manual"

	DiagLinuxSplitInstallLayout     = "linux_split_install_layout"
	DiagSplitInstallLayout          = "split_install_layout"
	DiagMacOSDarwinAMD64Unsupported = "macos_darwin_amd64_unsupported"

	desktopMainModulePath = "github.com/orzlee/displayKvm/desktop"
)

// DetectOptions 允许注入全部文件系统与磁盘构建信息探测依赖，实现 100% 确定性跨平台单测。
type DetectOptions struct {
	SelfExe               string
	GOOS, GOARCH          string
	EvalSymlinksFunc      func(string) (string, error)
	StatFunc              func(string) (os.FileInfo, error)
	ReadBuildInfoFunc     func(path string) (*debug.BuildInfo, error)
	AutostartDesktopExe   string // 来源 A：loginstart 桌面自启路径
	LastDesktopInstallDir string // 来源 B：update-state.json 中 last_desktop_install_dir
}

// TopologyResult 汇总拓扑判定结果、规范安装目录与诊断信息。
type TopologyResult struct {
	Topology       Topology `json:"topology"`
	InstallDir     string   `json:"install_dir"`
	AppBundleDir   string   `json:"app_bundle_dir,omitempty"`
	DiagnosticCode string   `json:"diagnostic_code,omitempty"`
	ManualOnly     bool     `json:"manual_only,omitempty"`
	Reason         string   `json:"reason,omitempty"`
}

// DetectTopology 基于磁盘真实布局与目标二进制 debug/buildinfo.ReadFile 确定性探测安装拓扑，
// 严禁通过运行进程自身的 runtime/debug.ReadBuildInfo() 猜测包形态。
func DetectTopology(opts DetectOptions) TopologyResult {
	goos, goarch := opts.GOOS, opts.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	selfExe := opts.SelfExe
	if selfExe == "" {
		selfExe, _ = os.Executable()
	}
	evalSymlinks, statFn, readBI := opts.EvalSymlinksFunc, opts.StatFunc, opts.ReadBuildInfoFunc
	if evalSymlinks == nil {
		evalSymlinks = filepath.EvalSymlinks
	}
	if statFn == nil {
		statFn = os.Stat
	}
	if readBI == nil {
		readBI = buildinfo.ReadFile
	}

	installDir := topoDir(goos, resolveCleanPath(goos, selfExe, evalSymlinks))
	if goos == "darwin" {
		if res, ok := detectMacOSBundle(installDir, goarch, statFn, readBI); ok {
			return res
		}
	}
	if isDesktopBinary(topoJoin(goos, installDir, desktopBinaryName(goos)), statFn, readBI) {
		switch goos {
		case "windows":
			return TopologyResult{Topology: TopologyWindowsDesktop, InstallDir: installDir}
		case "linux":
			return TopologyResult{Topology: TopologyLinuxMerged, InstallDir: installDir}
		case "darwin":
			res := TopologyResult{
				Topology: TopologySplitManual, InstallDir: installDir,
				DiagnosticCode: DiagSplitInstallLayout, ManualOnly: true,
				Reason: "macOS 桌面二进制未位于 .app 包结构内，请手动更新",
			}
			if goarch == "amd64" {
				res.DiagnosticCode, res.Reason = DiagMacOSDarwinAMD64Unsupported, "macOS Intel (darwin/amd64) 桌面端不受支持，请手动更新"
			}
			return res
		}
	}
	if hasExternalLiveDesktop(goos, installDir, opts.AutostartDesktopExe, true, evalSymlinks, statFn, readBI) ||
		hasExternalLiveDesktop(goos, installDir, opts.LastDesktopInstallDir, false, evalSymlinks, statFn, readBI) {
		diag := DiagSplitInstallLayout
		if goos == "linux" {
			diag = DiagLinuxSplitInstallLayout
		}
		return TopologyResult{
			Topology: TopologySplitManual, InstallDir: installDir,
			DiagnosticCode: diag, ManualOnly: true,
			Reason: "检测到桌面端与核心服务分目录安装，自动覆盖已禁用，请手动更新",
		}
	}
	return TopologyResult{Topology: TopologyCoreOnly, InstallDir: installDir}
}

// TargetAssets 按冻结的 11 份官方发布归档命名规则返回目标资产文件名列表；
// linux-merged 返回 [desktopArchive, coreArchive] 两份归档。
func TargetAssets(topology Topology, goos, goarch, version string) ([]string, error) {
	if _, err := ParseVersion(version); err != nil || !isValidAssetName(version) {
		return nil, fmt.Errorf("无效目标版本号 %q", version)
	}
	validArch := goarch == "amd64" || goarch == "arm64"
	switch topology {
	case TopologyCoreOnly:
		if !validArch {
			return nil, fmt.Errorf("不支持的目标架构: %s/%s", goos, goarch)
		}
		switch goos {
		case "darwin", "linux":
			return []string{fmt.Sprintf("displaykvm-%s-%s-%s.tar.gz", version, goos, goarch)}, nil
		case "windows":
			return []string{fmt.Sprintf("displaykvm-%s-windows-%s.zip", version, goarch)}, nil
		default:
			return nil, fmt.Errorf("不支持的目标平台: %s/%s", goos, goarch)
		}
	case TopologyMacOSApp:
		if goos == "darwin" && goarch == "amd64" {
			return nil, fmt.Errorf("%s: macOS Intel (darwin/amd64) 不提供桌面更新归档", DiagMacOSDarwinAMD64Unsupported)
		}
		if goos != "darwin" || goarch != "arm64" {
			return nil, fmt.Errorf("macos-app 仅支持 darwin/arm64，收到 %s/%s", goos, goarch)
		}
		return []string{fmt.Sprintf("displaykvm-desktop-%s-darwin-arm64.tar.gz", version)}, nil
	case TopologyWindowsDesktop:
		if goos != "windows" || !validArch {
			return nil, fmt.Errorf("windows-desktop 仅支持 windows/amd64 或 windows/arm64，收到 %s/%s", goos, goarch)
		}
		return []string{fmt.Sprintf("displaykvm-desktop-%s-windows-%s.zip", version, goarch)}, nil
	case TopologyLinuxMerged:
		if goos != "linux" || !validArch {
			return nil, fmt.Errorf("linux-merged 仅支持 linux/amd64 或 linux/arm64，收到 %s/%s", goos, goarch)
		}
		return []string{
			fmt.Sprintf("displaykvm-desktop-%s-linux-%s.tar.gz", version, goarch),
			fmt.Sprintf("displaykvm-%s-linux-%s.tar.gz", version, goarch),
		}, nil
	case TopologySplitManual:
		return nil, fmt.Errorf("%s: 分目录安装仅支持手动更新", DiagSplitInstallLayout)
	default:
		return nil, fmt.Errorf("未知安装拓扑: %q", topology)
	}
}

func detectMacOSBundle(installDir, goarch string, statFn func(string) (os.FileInfo, error), readBI func(string) (*debug.BuildInfo, error)) (TopologyResult, bool) {
	if topoBase("darwin", installDir) != "MacOS" {
		return TopologyResult{}, false
	}
	contentsDir := topoDir("darwin", installDir)
	appDir := topoDir("darwin", contentsDir)
	if topoBase("darwin", contentsDir) != "Contents" || !strings.HasSuffix(topoBase("darwin", appDir), ".app") {
		return TopologyResult{}, false
	}
	if info, err := statFn(topoJoin("darwin", contentsDir, "Info.plist")); err != nil || info.IsDir() {
		return TopologyResult{}, false
	}
	if !isDesktopBinary(topoJoin("darwin", installDir, "displaykvm"), statFn, readBI) {
		return TopologyResult{}, false
	}
	res := TopologyResult{Topology: TopologyMacOSApp, InstallDir: installDir, AppBundleDir: appDir}
	if goarch == "amd64" {
		res.DiagnosticCode, res.ManualOnly = DiagMacOSDarwinAMD64Unsupported, true
		res.Reason = "macOS Intel (darwin/amd64) 桌面端不受支持，仅提供手动更新指引"
	}
	return res, true
}

func hasExternalLiveDesktop(goos, installDir, candidate string, isExe bool, evalSymlinks func(string) (string, error), statFn func(string) (os.FileInfo, error), readBI func(string) (*debug.BuildInfo, error)) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	resolved := resolveCleanPath(goos, candidate, evalSymlinks)
	var exePath, extDir string
	if goos == "darwin" && strings.HasSuffix(topoBase("darwin", resolved), ".app") {
		extDir = topoJoin("darwin", resolved, "Contents", "MacOS")
		exePath = topoJoin("darwin", extDir, "displaykvm")
	} else if isExe {
		exePath, extDir = resolved, topoDir(goos, resolved)
	} else {
		extDir, exePath = resolved, topoJoin(goos, resolved, desktopBinaryName(goos))
	}
	return !topoSameDir(goos, extDir, installDir) && isDesktopBinary(exePath, statFn, readBI)
}

func isDesktopBinary(exePath string, statFn func(string) (os.FileInfo, error), readBI func(string) (*debug.BuildInfo, error)) bool {
	if exePath == "" {
		return false
	}
	if info, err := statFn(exePath); err != nil || info.IsDir() {
		return false
	}
	bi, err := readBI(exePath)
	return err == nil && bi != nil && bi.Main.Path == desktopMainModulePath
}

func desktopBinaryName(goos string) string {
	if goos == "windows" {
		return "displaykvm.exe"
	}
	return "displaykvm"
}

func resolveCleanPath(goos, raw string, evalSymlinks func(string) (string, error)) string {
	if resolved, err := evalSymlinks(raw); raw != "" && err == nil && resolved != "" {
		return topoClean(goos, resolved)
	}
	return topoClean(goos, raw)
}

func topoClean(goos, p string) string {
	if goos == "windows" && strings.Contains(p, `\`) {
		return strings.ReplaceAll(path.Clean(strings.ReplaceAll(p, `\`, "/")), "/", `\`)
	}
	return filepath.Clean(p)
}
func topoDir(goos, p string) string {
	if goos == "windows" && strings.Contains(p, `\`) {
		return strings.ReplaceAll(path.Dir(strings.ReplaceAll(p, `\`, "/")), "/", `\`)
	}
	return filepath.Dir(p)
}
func topoBase(goos, p string) string {
	if goos == "windows" && strings.Contains(p, `\`) {
		return path.Base(strings.ReplaceAll(p, `\`, "/"))
	}
	return filepath.Base(p)
}
func topoJoin(goos string, elem ...string) string {
	if goos == "windows" && len(elem) > 0 && strings.Contains(elem[0], `\`) {
		parts := make([]string, len(elem))
		for i, e := range elem {
			parts[i] = strings.ReplaceAll(e, `\`, "/")
		}
		return strings.ReplaceAll(path.Join(parts...), "/", `\`)
	}
	return filepath.Join(elem...)
}
func topoSameDir(goos, a, b string) bool {
	ca, cb := topoClean(goos, a), topoClean(goos, b)
	return ca == cb || ((goos == "windows" || goos == "darwin") && strings.EqualFold(ca, cb))
}
