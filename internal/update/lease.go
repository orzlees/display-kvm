package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ReasonRecoveredFromStaleLease = "recovered_from_stale_lease"

var (
	currentStartOnce     sync.Once
	currentStartUnixNano int64
	// queryProcessStartTime 供跨进程存活核验与单测注入 PID 复用场景使用。
	queryProcessStartTime = platformProcessStartTime
)

func currentProcessStartTime() int64 {
	currentStartOnce.Do(func() {
		if ts, ok := platformProcessStartTime(os.Getpid()); ok && ts > 0 {
			currentStartUnixNano = ts
			return
		}
		currentStartUnixNano = time.Now().UTC().UnixNano()
	})
	return currentStartUnixNano
}

// CurrentProcessLease 返回当前进程的租约凭证（PID + 启动时间戳 + 角色）。
func CurrentProcessLease(role string) HolderLease {
	return HolderLease{
		PID:               os.Getpid(),
		StartedAtUnixNano: currentProcessStartTime(),
		Role:              role,
	}
}

// IsHolderAlive 核验租约对应的进程是否仍存活且启动时间戳完全匹配（防止 PID 复用误判）。
func IsHolderAlive(holder HolderLease) bool {
	if holder.PID <= 0 || holder.StartedAtUnixNano <= 0 {
		return false
	}
	if holder.PID == os.Getpid() {
		return holder.StartedAtUnixNano == currentProcessStartTime()
	}
	actual, ok := queryProcessStartTime(holder.PID)
	return ok && actual > 0 && actual == holder.StartedAtUnixNano
}

// RecoverStaleLease 在已持有 update.lock 时检查并修复遗留活跃状态：
// 若原持锁进程已死亡，则清扫孤儿 .displaykvm-stage-* 目录；若存在校验完好的 staged-ready.json，
// 则保留暂存并收敛为 staged_pending_restart，否则收敛为 idle 并标记 recovered_from_stale_lease。
func RecoverStaleLease(stateDir, installDir string, st *State) (bool, error) {
	if st == nil || !IsActiveStatus(st.Status) {
		return false, nil
	}
	if st.Holder != nil && IsHolderAlive(*st.Holder) {
		return false, nil
	}

	meta, digest, readyErr := ReadAndVerifyStagedReady(stateDir, installDir, st.StagedMetaSHA256)
	keepDir := ""
	if readyErr == nil && meta != nil {
		keepDir = filepath.Clean(meta.StagedDir)
	}
	sweepErr := CleanupOrphanStageDirs(stageCandidateRoots(stateDir, installDir), keepDir)

	if readyErr == nil && meta != nil {
		st.Status = StatusStagedPendingRestart
		st.Reason = ReasonRecoveredFromStaleLease
		st.StagedDir = meta.StagedDir
		st.StagedMetaSHA256 = digest
		if meta.Version != "" {
			st.TargetVersion = meta.Version
		}
		if len(meta.AssetNames) > 0 {
			st.AssetNames = append([]string(nil), meta.AssetNames...)
		}
		st.Holder = nil
		return true, sweepErr
	}

	removeStagedReadyIfRegular(StagedReadyPath(stateDir))
	st.Status = StatusIdle
	st.Reason = ReasonRecoveredFromStaleLease
	st.StagedDir = ""
	st.StagedMetaSHA256 = ""
	st.Holder = nil
	return true, sweepErr
}

// ReadAndVerifyStagedReady 安全读取并校验 staged-ready.json 及其指向的暂存目录完整性。
func ReadAndVerifyStagedReady(stateDir, installDir, expectedSHA256 string) (*StagedReadyMeta, string, error) {
	raw, err := readPrivateStateFile(StagedReadyPath(stateDir), MaxStateBytes)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && digest != expectedSHA256 {
		return nil, "", fmt.Errorf("staged-ready.json 摘要不匹配: got=%s want=%s", digest, expectedSHA256)
	}
	var meta StagedReadyMeta
	if err := json.Unmarshal(bytes.TrimSpace(raw), &meta); err != nil {
		return nil, "", fmt.Errorf("解析 staged-ready.json 失败: %w", err)
	}
	if meta.SchemaVersion != StateSchemaVersion || meta.StagedDir == "" {
		return nil, "", errors.New("staged-ready.json 模式版本或暂存目录无效")
	}
	if _, err := ParseVersion(meta.Version); err != nil {
		return nil, "", fmt.Errorf("staged-ready.json 版本无效: %w", err)
	}
	cleanStage := filepath.Clean(meta.StagedDir)
	if !isAllowedStageDirLocation(cleanStage, stateDir, installDir) {
		return nil, "", errors.New("staged-ready.json 指向非受控暂存目录")
	}
	info, err := os.Lstat(cleanStage)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, "", errors.New("staged-ready.json 指向的暂存目录缺失或为符号链接")
	}
	return &meta, digest, nil
}

// CleanupOrphanStageDirs 清理候选根目录下的孤儿 .displaykvm-stage-* 真目录（绝不跟随符号链接），
// 保留 keepDir（若非空）。
func CleanupOrphanStageDirs(roots []string, keepDir string) error {
	var allErr error
	seen := make(map[string]struct{}, len(roots))
	cleanKeep := ""
	if keepDir != "" {
		cleanKeep = filepath.Clean(keepDir)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		cleanRoot := filepath.Clean(root)
		if _, dup := seen[cleanRoot]; dup {
			continue
		}
		seen[cleanRoot] = struct{}{}
		entries, err := os.ReadDir(cleanRoot)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				allErr = errors.Join(allErr, err)
			}
			continue
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), StageDirPrefix) {
				continue
			}
			full := filepath.Join(cleanRoot, entry.Name())
			if cleanKeep != "" && full == cleanKeep {
				continue
			}
			info, err := os.Lstat(full)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := os.RemoveAll(full); err != nil {
				allErr = errors.Join(allErr, err)
			}
		}
	}
	return allErr
}

func macOSAppParentDir(installDir string) string {
	if installDir == "" {
		return ""
	}
	clean := filepath.Clean(installDir)
	if filepath.Base(clean) != "MacOS" {
		return ""
	}
	contents := filepath.Dir(clean)
	if filepath.Base(contents) != "Contents" {
		return ""
	}
	appDir := filepath.Dir(contents)
	if !strings.HasSuffix(filepath.Base(appDir), ".app") {
		return ""
	}
	return filepath.Dir(appDir)
}

func stageCandidateRoots(stateDir, installDir string) []string {
	roots := []string{stateDir, installDir}
	if appParent := macOSAppParentDir(installDir); appParent != "" {
		roots = append(roots, appParent)
	}
	return roots
}

func isAllowedStageDirLocation(stageDir, stateDir, installDir string) bool {
	if !filepath.IsAbs(stageDir) {
		return false
	}
	base := filepath.Base(stageDir)
	if !strings.HasPrefix(base, StageDirPrefix) {
		return false
	}
	parent := filepath.Dir(stageDir)
	for _, root := range stageCandidateRoots(stateDir, installDir) {
		if root != "" && parent == filepath.Clean(root) {
			return true
		}
	}
	return false
}

func removeStagedReadyIfRegular(path string) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	_ = os.Remove(path)
}
