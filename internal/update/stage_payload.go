package update

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"
)

func assembleAndVerifyPayload(
	ctx context.Context,
	stageDir string,
	extractedDirs []string,
	req StageRequest,
	goos, goarch string,
	opts StageOptions,
) (StagedReadyMeta, error) {
	payloadDir := filepath.Join(stageDir, stagePayloadDir)
	meta := StagedReadyMeta{
		SchemaVersion: StateSchemaVersion,
		Version:       req.Manifest.Version,
		Topology:      req.Topology.Topology,
		InstallDir:    filepath.Clean(req.InstallDir),
		AppBundleDir:  req.Topology.AppBundleDir,
		StagedDir:     stageDir,
		AssetNames:    make([]string, 0, len(req.Assets)),
		ChecksumFiles: map[string]string{},
		CreatedAt:     opts.Now().UTC().Format(time.RFC3339),
	}
	for _, a := range req.Assets {
		meta.AssetNames = append(meta.AssetNames, a.Name)
	}

	var err error
	switch req.Topology.Topology {
	case TopologyMacOSApp:
		err = prepareMacOSAppPayload(ctx, extractedDirs[0], payloadDir, &meta, goarch, opts)
	case TopologyLinuxMerged:
		if len(extractedDirs) != 2 {
			return meta, errors.New("linux-merged 必须同时提供桌面包与核心包两份归档")
		}
		err = prepareLinuxMergedPayload(extractedDirs[0], extractedDirs[1], payloadDir, &meta, goarch, opts)
	case TopologyWindowsDesktop:
		err = prepareSingleDirPayload(extractedDirs[0], payloadDir, &meta, goos, goarch, true, opts)
	case TopologyCoreOnly:
		err = prepareSingleDirPayload(extractedDirs[0], payloadDir, &meta, goos, goarch, false, opts)
	default:
		return meta, fmt.Errorf("不支持暂存的安装拓扑: %s", req.Topology.Topology)
	}
	if err != nil {
		return meta, err
	}
	relayFull := filepath.Join(stageDir, filepath.FromSlash(meta.RelayRelPath))
	relaySHA, _, err := hashFileSHA256(relayFull)
	if err != nil {
		return meta, fmt.Errorf("计算接力助手 SHA-256 失败: %w", err)
	}
	meta.RelaySHA256 = relaySHA
	if err := finalizeStagePermissionsAndSync(payloadDir, req.Topology.Topology == TopologyMacOSApp); err != nil {
		return meta, err
	}
	return meta, nil
}

func prepareMacOSAppPayload(ctx context.Context, srcDir, payloadDir string, meta *StagedReadyMeta, goarch string, opts StageOptions) error {
	if err := os.Rename(srcDir, payloadDir); err != nil {
		return fmt.Errorf("归位 macOS 暂存载荷失败: %w", err)
	}
	stagedAppName, err := findUniqueStagedAppBundle(payloadDir)
	if err != nil {
		return err
	}
	stagedApp := filepath.Join(payloadDir, stagedAppName)
	macOSBinDir := filepath.Join(stagedApp, "Contents", "MacOS")
	if err := verifyGoBinaryBuildInfo(filepath.Join(macOSBinDir, "displaykvm"), desktopMainModulePath, "darwin", goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	if err := verifyGoBinaryBuildInfo(filepath.Join(macOSBinDir, "displaykvmd"), coreMainModulePath, "darwin", goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	if cliPath := filepath.Join(macOSBinDir, "displaykvm-cli"); fileExistsRegular(cliPath) {
		if err := verifyGoBinaryBuildInfo(cliPath, coreMainModulePath, "darwin", goarch, opts.ReadBuildInfoFn); err != nil {
			return err
		}
	}
	if err := opts.ClearQuarantineFn(ctx, stagedApp); err != nil {
		return &DiagnosticError{Code: DiagMacOSQuarantineClearFailed, Message: "清理 macOS 隔离属性失败", Cause: err}
	}
	if err := opts.VerifyCodesignFn(ctx, stagedApp); err != nil {
		return &DiagnosticError{Code: DiagMacOSCodesignInvalid, Message: "暂存 macOS .app 代码签名校验失败", Cause: err}
	}
	sumsHash, _, err := hashFileSHA256(filepath.Join(payloadDir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	meta.ChecksumFiles[stagePayloadDir+"/SHA256SUMS"] = sumsHash
	meta.RelayRelPath = filepath.ToSlash(filepath.Join(stagePayloadDir, stagedAppName, "Contents", "MacOS", "displaykvmd"))
	return nil
}

// findUniqueStagedAppBundle 定位暂存载荷内唯一的顶层 *.app 真目录，防止用户重命名本地 .app 后定位失败或误匹配多包。
func findUniqueStagedAppBundle(payloadDir string) (string, error) {
	entries, err := os.ReadDir(payloadDir)
	if err != nil {
		return "", fmt.Errorf("扫描暂存 macOS 载荷目录失败: %w", err)
	}
	var found string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".app") {
			continue
		}
		info, err := os.Lstat(filepath.Join(payloadDir, e.Name()))
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("暂存 macOS 载荷存在多个 .app 应用包 (%s, %s)", found, e.Name())
		}
		found = e.Name()
	}
	if found == "" {
		return "", errors.New("暂存 macOS 载荷缺少顶层 .app 应用包")
	}
	return found, nil
}

// Linux 同目录合装的文件重命名映射（暂存合装与提交前全树校验单源共享，防止路径映射漂移）。
var (
	linuxMergedDesktopRenameMap = map[string]string{
		"manifest.json": "manifest.desktop.json",
		"SHA256SUMS":    "SHA256SUMS.desktop",
	}
	linuxMergedCoreRenameMap = map[string]string{
		"displaykvm":    "displaykvm-cli", // 核心 CLI 显式映射为 displaykvm-cli，绝不覆写桌面 GUI displaykvm
		"manifest.json": "manifest.core.json",
		"SHA256SUMS":    "SHA256SUMS.core",
	}
)

func prepareLinuxMergedPayload(desktopDir, coreDir, payloadDir string, meta *StagedReadyMeta, goarch string, opts StageOptions) error {
	if err := verifyGoBinaryBuildInfo(filepath.Join(desktopDir, "displaykvm"), desktopMainModulePath, "linux", goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	if err := verifyGoBinaryBuildInfo(filepath.Join(coreDir, "displaykvmd"), coreMainModulePath, "linux", goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	if err := verifyGoBinaryBuildInfo(filepath.Join(coreDir, "displaykvm"), coreMainModulePath, "linux", goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	if err := os.MkdirAll(payloadDir, 0o755); err != nil {
		return err
	}
	if err := mergeExtractedTree(desktopDir, payloadDir, linuxMergedDesktopRenameMap); err != nil {
		return err
	}
	if err := mergeExtractedTree(coreDir, payloadDir, linuxMergedCoreRenameMap); err != nil {
		return err
	}
	_ = os.RemoveAll(desktopDir)
	_ = os.RemoveAll(coreDir)

	for _, name := range []string{"SHA256SUMS.desktop", "SHA256SUMS.core"} {
		h, _, err := hashFileSHA256(filepath.Join(payloadDir, name))
		if err != nil {
			return err
		}
		meta.ChecksumFiles[stagePayloadDir+"/"+name] = h
	}
	meta.NativeToolsChanged = detectLinuxNativeToolsChanged(meta.InstallDir, payloadDir)
	meta.RelayRelPath = stagePayloadDir + "/displaykvmd"
	files, err := collectPayloadFileEntries(payloadDir, true)
	meta.Files = files
	return err
}

func prepareSingleDirPayload(srcDir, payloadDir string, meta *StagedReadyMeta, goos, goarch string, isDesktop bool, opts StageOptions) error {
	if err := os.Rename(srcDir, payloadDir); err != nil {
		return fmt.Errorf("归位暂存载荷失败: %w", err)
	}
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	if isDesktop {
		if err := verifyGoBinaryBuildInfo(filepath.Join(payloadDir, "displaykvm"+ext), desktopMainModulePath, goos, goarch, opts.ReadBuildInfoFn); err != nil {
			return err
		}
		if cliPath := filepath.Join(payloadDir, "displaykvm-cli"+ext); fileExistsRegular(cliPath) {
			if err := verifyGoBinaryBuildInfo(cliPath, coreMainModulePath, goos, goarch, opts.ReadBuildInfoFn); err != nil {
				return err
			}
		}
	} else if cliPath := filepath.Join(payloadDir, "displaykvm"+ext); fileExistsRegular(cliPath) {
		if err := verifyGoBinaryBuildInfo(cliPath, coreMainModulePath, goos, goarch, opts.ReadBuildInfoFn); err != nil {
			return err
		}
	}
	if err := verifyGoBinaryBuildInfo(filepath.Join(payloadDir, "displaykvmd"+ext), coreMainModulePath, goos, goarch, opts.ReadBuildInfoFn); err != nil {
		return err
	}
	sumsHash, _, err := hashFileSHA256(filepath.Join(payloadDir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	meta.ChecksumFiles[stagePayloadDir+"/SHA256SUMS"] = sumsHash
	if goos == "linux" {
		meta.NativeToolsChanged = detectLinuxNativeToolsChanged(meta.InstallDir, payloadDir)
	}
	meta.RelayRelPath = stagePayloadDir + "/displaykvmd" + ext
	files, err := collectPayloadFileEntries(payloadDir, goos == "linux")
	meta.Files = files
	return err
}

func verifyGoBinaryBuildInfo(binPath, expectedMain, expectedGOOS, expectedGOARCH string, readBI func(string) (*debug.BuildInfo, error)) error {
	bi, err := readBI(binPath)
	if err != nil || bi == nil {
		return fmt.Errorf("读取 Go 二进制 BuildInfo 失败 (%s): %w", filepath.Base(binPath), err)
	}
	if bi.Main.Path != expectedMain {
		return fmt.Errorf("二进制模块身份不匹配 (%s: got=%q want=%q)", filepath.Base(binPath), bi.Main.Path, expectedMain)
	}
	var gotGOOS, gotGOARCH string
	for _, s := range bi.Settings {
		if s.Key == "GOOS" {
			gotGOOS = s.Value
		} else if s.Key == "GOARCH" {
			gotGOARCH = s.Value
		}
	}
	if gotGOOS != expectedGOOS || gotGOARCH != expectedGOARCH {
		return fmt.Errorf("二进制目标架构不匹配 (%s: got=%s/%s want=%s/%s)", filepath.Base(binPath), gotGOOS, gotGOARCH, expectedGOOS, expectedGOARCH)
	}
	return nil
}

func mergeExtractedTree(srcDir, dstDir string, renameMap map[string]string) error {
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || p == srcDir {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if mapped, ok := renameMap[relSlash]; ok {
			relSlash = mapped
		}
		dst := filepath.Join(dstDir, filepath.FromSlash(relSlash))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if _, err := os.Lstat(dst); err == nil {
			h1, _, e1 := hashFileSHA256(p)
			h2, _, e2 := hashFileSHA256(dst)
			if e1 == nil && e2 == nil && h1 == h2 {
				return nil
			}
			return fmt.Errorf("合装目录存在冲突文件: %s", relSlash)
		}
		return os.Rename(p, dst)
	})
}

func detectLinuxNativeToolsChanged(liveDir, payloadDir string) bool {
	stagedBT := filepath.Join(payloadDir, "bundled-tools.json")
	if !fileExistsRegular(stagedBT) {
		return false
	}
	liveBT := filepath.Join(liveDir, "bundled-tools.json")
	if !fileExistsRegular(liveBT) {
		return true
	}
	if _, err := os.Stat(filepath.Join(liveDir, "lib")); err != nil {
		return true
	}
	hStaged, _, err1 := hashFileSHA256(stagedBT)
	hLive, _, err2 := hashFileSHA256(liveBT)
	return err1 != nil || err2 != nil || hStaged != hLive
}

// collectPayloadFileEntries 记录顶层核心文件的摘要元数据；
// lib/、sources/、licenses/ 及全部顶层/深层条目的完整性统一由停机提交前 SHA256SUMS* 全树双向校验覆盖。
func collectPayloadFileEntries(payloadDir string, isLinux bool) ([]StagedFileEntry, error) {
	var entries []StagedFileEntry
	err := filepath.WalkDir(payloadDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || p == payloadDir || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(payloadDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, "lib/") || strings.HasPrefix(relSlash, "sources/") || strings.HasPrefix(relSlash, "licenses/") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		digest, _, err := hashFileSHA256(p)
		if err != nil {
			return err
		}
		entries = append(entries, StagedFileEntry{
			RelPath: stagePayloadDir + "/" + relSlash, TargetPath: relSlash,
			SHA256: digest, Executable: info.Mode().Perm()&0o111 != 0,
			Category: classifyPayloadFile(relSlash, isLinux),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].TargetPath < entries[j].TargetPath })
	return entries, nil
}

func classifyPayloadFile(relSlash string, isLinux bool) string {
	switch relSlash {
	case "displaykvm", "displaykvmd", "displaykvm-cli", "displaykvm.exe", "displaykvmd.exe", "displaykvm-cli.exe":
		return "binary"
	case "ddcutil", "busctl", "udevadm", "bundled-tools.json":
		if isLinux {
			return "tool"
		}
		return "meta"
	default:
		return "meta"
	}
}

func finalizeStagePermissionsAndSync(payloadDir string, preserveAppPerms bool) error {
	return filepath.WalkDir(payloadDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if runtime.GOOS != "windows" && !preserveAppPerms {
				return os.Chmod(p, 0o755)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if runtime.GOOS != "windows" && !preserveAppPerms {
			info, err := d.Info()
			if err != nil {
				return err
			}
			perm := fs.FileMode(0o644)
			if info.Mode().Perm()&0o111 != 0 {
				perm = 0o755
			}
			if err := os.Chmod(p, perm); err != nil {
				return err
			}
		}
		if runtime.GOOS == "windows" {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		return errors.Join(f.Sync(), f.Close())
	})
}

func clearMacOSQuarantine(ctx context.Context, appPath string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/xattr", "-dr", "com.apple.quarantine", appPath)
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "No such xattr") {
		return fmt.Errorf("xattr 清理失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func verifyMacOSCodesign(ctx context.Context, appPath string) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", appPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("codesign 校验失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
