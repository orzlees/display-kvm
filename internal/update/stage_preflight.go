package update

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	MinFreeDiskBytes               uint64 = 1 << 30 // 1 GiB
	DiagInsufficientDiskSpace             = "insufficient_disk_space"
	DiagMacOSReadOnlyDMG                  = "macos_readonly_dmg"
	DiagMacOSAppTranslocation             = "macos_app_translocation"
	DiagMacOSRootApplicationsPerm         = "macos_root_applications_perm"
	DiagInstallDirNotWritable             = "install_dir_not_writable"
	DiagWindowsUnsupportedDrive           = "windows_unsupported_drive"
	DiagMacOSQuarantineClearFailed        = "macos_quarantine_clear_failed"
	DiagMacOSCodesignInvalid              = "macos_codesign_invalid"
)

// DiagnosticError 携带冻结的诊断码，便于上层映射 manual_only、UI 指引或结构化报错。
type DiagnosticError struct {
	Code    string
	Message string
	Cause   error
}

func (e *DiagnosticError) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s (%v)", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *DiagnosticError) Unwrap() error { return e.Cause }

// DiagnosticCodeOf 提取错误链中的结构化诊断码，无则返回空串。
func DiagnosticCodeOf(err error) string {
	var diag *DiagnosticError
	if errors.As(err, &diag) && diag != nil {
		return diag.Code
	}
	return ""
}

// PreflightOptions 允许单测注入磁盘空间与写权限探针依赖，默认走真实系统调用。
type PreflightOptions struct {
	AvailableDiskBytesFn func(string) (uint64, bool, error)
	WriteProbeFn         func(string) error
}

// CheckDiskSpace 校验目标卷可用空间满足 max(1 GiB, 3 * totalArchiveBytes)，不足返回 insufficient_disk_space。
func CheckDiskSpace(dir string, totalArchiveBytes int64) error {
	return checkDiskSpaceWith(dir, totalArchiveBytes, AvailableDiskBytes)
}

func checkDiskSpaceWith(dir string, totalArchiveBytes int64, availFn func(string) (uint64, bool, error)) error {
	if availFn == nil {
		availFn = AvailableDiskBytes
	}
	if totalArchiveBytes < 0 {
		totalArchiveBytes = 0
	}
	avail, _, err := availFn(dir)
	if err != nil {
		return err
	}
	need := MinFreeDiskBytes
	uBytes := uint64(totalArchiveBytes)
	if uBytes > math.MaxUint64/3 {
		need = math.MaxUint64
	} else if triple := uBytes * 3; triple > need {
		need = triple
	}
	if avail < need {
		return &DiagnosticError{
			Code:    DiagInsufficientDiskSpace,
			Message: fmt.Sprintf("目标卷可用磁盘空间不足 (可用 %d 字节, 至少需要 %d 字节)", avail, need),
		}
	}
	return nil
}

// PreflightInstallDir 对目标安装环境执行平台特化前置诊断（不含归档大小估算时仅核验最小 1 GiB 空间）。
func PreflightInstallDir(topo TopologyResult, goos, goarch string) error {
	return preflightInstallDirWith(topo, goos, goarch, 0, PreflightOptions{})
}

func preflightInstallDirWith(topo TopologyResult, goos, goarch string, totalArchiveBytes int64, opts PreflightOptions) error {
	goos, goarch = firstNonEmpty(goos, runtime.GOOS), firstNonEmpty(goarch, runtime.GOARCH)
	availFn, writeProbe := opts.AvailableDiskBytesFn, opts.WriteProbeFn
	if availFn == nil {
		availFn = AvailableDiskBytes
	}
	if writeProbe == nil {
		writeProbe = probeDirWritable
	}
	if topo.Topology == TopologySplitManual {
		code := firstNonEmpty(topo.DiagnosticCode, DiagSplitInstallLayout)
		if goos == "linux" && code == DiagSplitInstallLayout {
			code = DiagLinuxSplitInstallLayout
		}
		return &DiagnosticError{Code: code, Message: firstNonEmpty(topo.Reason, "检测到分目录安装布局，自动更新已禁用，请手动更新")}
	}
	probeDir := stageParentDir(topo)
	if probeDir == "" {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: "安装目录为空"}
	}
	var err error
	switch goos {
	case "darwin":
		err = preflightMacOS(topo, goarch, probeDir, availFn, writeProbe)
	case "linux":
		err = preflightLinux(probeDir, availFn, writeProbe)
	case "windows":
		err = preflightWindows(probeDir, availFn, writeProbe)
	default:
		err = &DiagnosticError{Code: DiagInstallDirNotWritable, Message: fmt.Sprintf("不支持的目标平台: %s/%s", goos, goarch)}
	}
	if err != nil {
		return err
	}
	return checkDiskSpaceWith(probeDir, totalArchiveBytes, availFn)
}

func preflightMacOS(topo TopologyResult, goarch, probeDir string, availFn func(string) (uint64, bool, error), writeProbe func(string) error) error {
	if goarch == "amd64" || topo.DiagnosticCode == DiagMacOSDarwinAMD64Unsupported {
		return &DiagnosticError{Code: DiagMacOSDarwinAMD64Unsupported, Message: "macOS Intel (darwin/amd64) 不支持应用内自动更新"}
	}
	if strings.Contains(topo.AppBundleDir, "/AppTranslocation/") || strings.Contains(topo.InstallDir, "/AppTranslocation/") {
		return &DiagnosticError{Code: DiagMacOSAppTranslocation, Message: "应用正从 App Translocation 隔离路径运行，请先移至 Applications"}
	}
	_, readOnly, err := availFn(probeDir)
	if err != nil {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: "探测 macOS 安装卷属性失败", Cause: err}
	}
	if readOnly {
		return &DiagnosticError{Code: DiagMacOSReadOnlyDMG, Message: "应用位于只读卷（如 DMG 映像）内，无法自动更新"}
	}
	if err := writeProbe(probeDir); err != nil {
		code := DiagInstallDirNotWritable
		if topo.Topology == TopologyMacOSApp {
			code = DiagMacOSRootApplicationsPerm
		}
		return &DiagnosticError{Code: code, Message: fmt.Sprintf("安装目录 %s 当前用户无写权限", probeDir), Cause: err}
	}
	return nil
}

func preflightLinux(probeDir string, availFn func(string) (uint64, bool, error), writeProbe func(string) error) error {
	_, readOnly, err := availFn(probeDir)
	if err != nil {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: "探测 Linux 安装卷属性失败", Cause: err}
	}
	if readOnly {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: "安装目录所在文件系统为只读挂载"}
	}
	if err := writeProbe(probeDir); err != nil {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: fmt.Sprintf("Linux 安装目录 %s 不可写", probeDir), Cause: err}
	}
	return nil
}

func preflightWindows(probeDir string, availFn func(string) (uint64, bool, error), writeProbe func(string) error) error {
	if _, _, err := availFn(probeDir); err != nil {
		if strings.Contains(err.Error(), DiagWindowsUnsupportedDrive) {
			return &DiagnosticError{Code: DiagWindowsUnsupportedDrive, Message: "Windows 更新仅支持本地固定磁盘非重解析目录", Cause: err}
		}
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: "探测 Windows 安装目录失败", Cause: err}
	}
	if err := writeProbe(probeDir); err != nil {
		return &DiagnosticError{Code: DiagInstallDirNotWritable, Message: fmt.Sprintf("Windows 安装目录 %s 不可写", probeDir), Cause: err}
	}
	return nil
}

// stageParentDir 返回阶段 1 同卷隐藏暂存目录应落盘的父目录：
// macOS .app 返回 .app 所在父目录（不侵入活体 .app 且支持原子 RENAME_SWAP）；其他拓扑返回 InstallDir。
func stageParentDir(topo TopologyResult) string {
	if topo.Topology == TopologyMacOSApp && topo.AppBundleDir != "" {
		return filepath.Dir(filepath.Clean(topo.AppBundleDir))
	}
	if topo.InstallDir == "" {
		return ""
	}
	return filepath.Clean(topo.InstallDir)
}

// probeDirWritable 以独占创建-立即删除临时探针文件方式验证目录真实写权限，确保零残留探针文件。
func probeDirWritable(dir string) error {
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	probePath := filepath.Join(dir, ".displaykvm-write-probe-"+hex.EncodeToString(rnd[:]))
	f, err := os.OpenFile(probePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(probePath))
}
