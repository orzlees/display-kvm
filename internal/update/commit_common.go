package update

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	backupAppPrefix  = ".displaykvm-backup-"
	backupAppSuffix  = ".bak"
	backupPrevPrefix = ".displaykvm-prev-"
	relayCopyPrefix  = ".displaykvm-relay-"
	relayCopySuffix  = ".exe"
)

var (
	// ErrTransientShareViolation 标记 Windows 共享/占用冲突，用于触发 3 次退避重试与单测注入。
	ErrTransientShareViolation = errors.New("目标文件短暂被占用")
	winCommitRetryBackoffs     = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond}
)

// CommitOptions 配置阶段 2 停机窗口原子提交与回滚的执行参数及测试注入钩子。
type CommitOptions struct {
	StateDir           string
	RunID              string
	ExpectedMetaSHA256 string
	GOOS               string
	SameVolumeFn       func(string, string) (bool, error)
	DarwinSwapFn       func(stagedApp, liveApp string) error
	LinuxExchangeFn    func(stagedLib, liveLib string) error
	RenameFn           func(oldpath, newpath string) error
	WinMoveFn          func(src, dst string, replace bool) error
	SleepFn            func(time.Duration)
}

// CommitStagedUpdate 在停机窗口内复验暂存完整性与同卷属性，执行平台原子提交并在任一步失败时严格逆序全量回滚。
// 提交成功后清理已消费的 <stageDir> 与状态目录 staged-ready.json，保留备份供新进程首次健康启动后清理。
func CommitStagedUpdate(meta StagedReadyMeta, opts CommitOptions) error {
	goos := firstNonEmpty(opts.GOOS, runtime.GOOS)
	runID := opts.RunID
	if runID == "" {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		runID = hex.EncodeToString(rnd[:])
	}
	fillCommitOptionDefaults(&opts)
	if err := verifyStagedBeforeCommit(meta, opts); err != nil {
		return err
	}

	var commitErr error
	switch {
	case meta.Topology == TopologyMacOSApp:
		commitErr = commitMacOSAppLayout(meta, runID, opts)
	case goos == "linux":
		commitErr = commitLinuxLayout(meta, runID, opts)
	case goos == "windows":
		commitErr = commitWindowsLayout(meta, runID, opts)
	default:
		commitErr = commitCoreUnixLayout(meta, runID, opts)
	}
	if commitErr != nil {
		return commitErr
	}

	_ = os.RemoveAll(meta.StagedDir)
	if opts.StateDir != "" {
		removeStagedReadyIfRegular(StagedReadyPath(opts.StateDir))
	}
	return nil
}

func fillCommitOptionDefaults(opts *CommitOptions) {
	if opts.SameVolumeFn == nil {
		opts.SameVolumeFn = isSameVolume
	}
	if opts.RenameFn == nil {
		opts.RenameFn = os.Rename
	}
	if opts.DarwinSwapFn == nil {
		opts.DarwinSwapFn = platformDarwinSwap
	}
	if opts.LinuxExchangeFn == nil {
		opts.LinuxExchangeFn = platformLinuxExchange
	}
	if opts.WinMoveFn == nil {
		opts.WinMoveFn = platformWinMoveFileEx
	}
	if opts.SleepFn == nil {
		opts.SleepFn = time.Sleep
	}
}

func verifyStagedBeforeCommit(meta StagedReadyMeta, opts CommitOptions) error {
	if meta.SchemaVersion != StateSchemaVersion || meta.StagedDir == "" || meta.InstallDir == "" {
		return errors.New("暂存提交元数据缺少必填字段")
	}
	if _, err := ParseVersion(meta.Version); err != nil {
		return fmt.Errorf("暂存提交版本无效: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(meta.StagedDir, StagedReadyFileName))
	if err != nil {
		return fmt.Errorf("读取暂存目录 staged-ready.json 失败: %w", err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if opts.ExpectedMetaSHA256 != "" && digest != opts.ExpectedMetaSHA256 {
		return fmt.Errorf("staged-ready.json 摘要不匹配: got=%s want=%s", digest, opts.ExpectedMetaSHA256)
	}
	var diskMeta StagedReadyMeta
	if err := json.Unmarshal(raw, &diskMeta); err != nil || diskMeta.Version != meta.Version || filepath.Clean(diskMeta.StagedDir) != filepath.Clean(meta.StagedDir) {
		return errors.New("暂存目录 staged-ready.json 与提交请求不一致")
	}
	liveParent := stageParentDir(TopologyResult{Topology: meta.Topology, InstallDir: meta.InstallDir, AppBundleDir: meta.AppBundleDir})
	if same, err := opts.SameVolumeFn(meta.StagedDir, liveParent); err != nil || !same {
		return fmt.Errorf("提交前同卷核验失败: %w", err)
	}
	for rel, want := range meta.ChecksumFiles {
		if err := verifyStagedSingleFile(meta.StagedDir, rel, want); err != nil {
			return err
		}
	}
	for _, entry := range meta.Files {
		if err := verifyStagedSingleFile(meta.StagedDir, entry.RelPath, entry.SHA256); err != nil {
			return err
		}
	}
	if meta.RelayRelPath != "" && meta.RelaySHA256 != "" {
		if err := verifyStagedSingleFile(meta.StagedDir, meta.RelayRelPath, meta.RelaySHA256); err != nil {
			return err
		}
	}
	payloadDir := filepath.Join(meta.StagedDir, stagePayloadDir)
	return verifyStagedPayloadTree(meta, payloadDir)
}

// verifyStagedPayloadTree 在停机提交窗口执行全拓扑双向整树校验，确保 payloadDir 磁盘文件
// 与经签名校验的 SHA256SUMS* 严格一一对应，拦截 licenses/、sources/ 篡改及任意未登记文件或符号链接。
func verifyStagedPayloadTree(meta StagedReadyMeta, payloadDir string) error {
	switch meta.Topology {
	case TopologyMacOSApp, TopologyWindowsDesktop, TopologyCoreOnly:
		if _, ok := meta.ChecksumFiles[stagePayloadDir+"/SHA256SUMS"]; !ok {
			return errors.New("暂存提交元数据缺少 SHA256SUMS 校验锚点")
		}
		return VerifyExtractedSHA256SUMS(payloadDir)
	case TopologyLinuxMerged:
		if _, ok := meta.ChecksumFiles[stagePayloadDir+"/SHA256SUMS.desktop"]; !ok {
			return errors.New("暂存提交元数据缺少 SHA256SUMS.desktop 校验锚点")
		}
		if _, ok := meta.ChecksumFiles[stagePayloadDir+"/SHA256SUMS.core"]; !ok {
			return errors.New("暂存提交元数据缺少 SHA256SUMS.core 校验锚点")
		}
		return verifyLinuxMergedPayloadSums(payloadDir)
	default:
		return fmt.Errorf("不支持提交的安装拓扑: %s", meta.Topology)
	}
}

func verifyLinuxMergedPayloadSums(payloadDir string) error {
	desktopSums, err := parseSHA256SUMSFile(filepath.Join(payloadDir, "SHA256SUMS.desktop"))
	if err != nil {
		return fmt.Errorf("解析 SHA256SUMS.desktop 失败: %w", err)
	}
	coreSums, err := parseSHA256SUMSFile(filepath.Join(payloadDir, "SHA256SUMS.core"))
	if err != nil {
		return fmt.Errorf("解析 SHA256SUMS.core 失败: %w", err)
	}
	expected := make(map[string]string, len(desktopSums)+len(coreSums))
	if err := mergeMappedSums(expected, desktopSums, linuxMergedDesktopRenameMap); err != nil {
		return err
	}
	if err := mergeMappedSums(expected, coreSums, linuxMergedCoreRenameMap); err != nil {
		return err
	}
	return verifyExpectedSumsTree(payloadDir, expected, map[string]bool{
		"SHA256SUMS.desktop": true,
		"SHA256SUMS.core":    true,
	})
}

func mergeMappedSums(dst, src, renameMap map[string]string) error {
	for rel, digest := range src {
		target := rel
		if mapped, ok := renameMap[rel]; ok {
			target = mapped
		}
		if prev, exists := dst[target]; exists && prev != digest {
			return fmt.Errorf("Linux 合装清单存在哈希冲突条目: %s", target)
		}
		dst[target] = digest
	}
	return nil
}

func verifyStagedSingleFile(stageDir, relPath, wantSHA string) error {
	if err := validateSafeRelPath(relPath); err != nil {
		return err
	}
	full := filepath.Join(stageDir, filepath.FromSlash(relPath))
	if !fileExistsRegular(full) {
		return fmt.Errorf("暂存文件缺失或非普通文件: %s", relPath)
	}
	got, _, err := hashFileSHA256(full)
	if err != nil {
		return fmt.Errorf("复验暂存文件失败 (%s): %w", relPath, err)
	}
	if got != wantSHA {
		return fmt.Errorf("暂存文件 SHA-256 被篡改 (%s)", relPath)
	}
	return nil
}

func isExchangeFallbackErr(err error) bool {
	return errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOTSUP)
}

func isTransientShareErr(err error) bool {
	return errors.Is(err, ErrTransientShareViolation) || isPlatformTransientShareErr(err)
}

// CleanupPostUpdateBackups 最佳努力清理已完成升级后遗留的备份与临时接力副本（绝不跟随符号链接）。
func CleanupPostUpdateBackups(dirs ...string) error {
	selfExe, _ := os.Executable()
	selfClean := ""
	if selfExe != "" {
		selfClean = filepath.Clean(selfExe)
	}
	seen := make(map[string]struct{}, len(dirs))
	var allErr error
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if _, dup := seen[cleanDir]; dup {
			continue
		}
		seen[cleanDir] = struct{}{}
		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				allErr = errors.Join(allErr, err)
			}
			continue
		}
		for _, e := range entries {
			if !isPostUpdateBackupName(e.Name()) {
				continue
			}
			full := filepath.Join(cleanDir, e.Name())
			if selfClean != "" && full == selfClean {
				continue
			}
			info, err := os.Lstat(full)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := os.RemoveAll(full); err != nil {
				allErr = errors.Join(allErr, err)
			}
		}
	}
	return allErr
}

func hasAnyPostUpdateBackup(dirs ...string) bool {
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if _, dup := seen[cleanDir]; dup {
			continue
		}
		seen[cleanDir] = struct{}{}
		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if isPostUpdateBackupName(e.Name()) {
				return true
			}
		}
	}
	return false
}

func isPostUpdateBackupName(name string) bool {
	if (strings.HasPrefix(name, backupAppPrefix) && strings.HasSuffix(name, backupAppSuffix)) ||
		strings.HasPrefix(name, backupPrevPrefix) ||
		(strings.HasPrefix(name, relayCopyPrefix) && strings.HasSuffix(name, relayCopySuffix)) {
		return true
	}
	if idx := strings.LastIndex(name, ".old."); idx > 0 {
		suffix := name[idx+len(".old."):]
		return len(suffix) >= 8 && isLowerHex(suffix, len(suffix))
	}
	return false
}
