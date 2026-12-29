package settings

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

type historyIndexRecord struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Summary   string    `json:"summary"`
	Revision  Revision  `json:"revision"`
	File      string    `json:"file"`
}

func (r historyIndexRecord) toEntry() HistoryEntry {
	return HistoryEntry{
		ID:        r.ID,
		CreatedAt: r.CreatedAt.UTC(),
		Source:    r.Source,
		Summary:   r.Summary,
		Revision:  r.Revision,
	}
}

type historyIndex struct {
	Version      int                  `json:"version"`
	SettingsPath string               `json:"settings_path"`
	Entries      []historyIndexRecord `json:"entries"`
}

func buildHistoryIndexRecord(id string, now time.Time, source string, beforeDoc, afterDoc Document, beforeRaw []byte) historyIndexRecord {
	normalizedSource := strings.TrimSpace(source)
	if normalizedSource == "" {
		normalizedSource = "settings"
	}
	return historyIndexRecord{
		ID:        id,
		CreatedAt: now,
		Source:    normalizedSource,
		Summary:   SummarizeChange(beforeDoc, afterDoc),
		Revision:  revisionOf(beforeRaw),
		File:      id + ".json",
	}
}

func prependAndTrimRecords(existing []historyIndexRecord, rec historyIndexRecord, maxSteps int) (updated, evicted []historyIndexRecord) {
	updated = make([]historyIndexRecord, 0, len(existing)+1)
	updated = append(updated, rec)
	updated = append(updated, existing...)
	if len(updated) > maxSteps {
		evicted = append(evicted, updated[maxSteps:]...)
		updated = updated[:maxSteps]
	}
	return updated, evicted
}

// acquireBucketLock 对目标历史桶目录内的 .history.lock 执行非阻塞指数退避排他加锁（10ms→50ms）。
// 写路径传 create=true（受 caller ctx 及 3s 上限约束）；只读路径传 create=false（2s 上限且零建文件）。
func (s *HistoryStore) acquireBucketLock(ctx context.Context, bucketHash, bucketDir string, create bool) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	timeout := historyReadLockTimeout
	if create {
		timeout = historyLockTimeout
	}
	lockCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	wait := historyLockInitialBackoff
	for {
		unlock, busy, err := tryLockHistoryFileFn(s.configDir, bucketHash, bucketDir, create)
		if err != nil {
			return nil, err
		}
		if !busy {
			return unlock, nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-lockCtx.Done():
			timer.Stop()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, model.NewError(model.CodeTimeout, "等待配置历史跨进程锁超时", lockCtx.Err())
		case <-timer.C:
		}
		wait *= 2
		if wait > historyLockMaxBackoff {
			wait = historyLockMaxBackoff
		}
	}
}

func (s *HistoryStore) bucketDir(canonicalPath string) string {
	return filepath.Join(s.configDir, "DisplayKVM", "history", historyPathHash(canonicalPath))
}

func (s *HistoryStore) readIndexTolerantLocked(bucketDir, canonicalPath string) (historyIndex, error) {
	empty := historyIndex{
		Version:      historyIndexVersion,
		SettingsPath: canonicalPath,
		Entries:      []historyIndexRecord{},
	}
	indexPath := filepath.Join(bucketDir, historyIndexName)
	data, exists, err := ReadManagedFile(indexPath)
	if err != nil {
		// 严禁吞掉 CodeIO / CodePermissionDenied / CodeMessageTooLarge 等非损坏类错误，防止伪装空列表覆盖历史。
		return historyIndex{}, preserveModelError(model.CodeIO, "读取配置历史索引失败", err)
	}
	if !exists {
		return empty, nil
	}
	var parsed historyIndex
	if err := json.Unmarshal(data, &parsed); err != nil {
		slog.Warn("配置历史索引 JSON 损坏，已容错重建并清扫孤儿快照", "error", err)
		if sweepErr := s.sweepOrphanSnapshotsLocked(bucketDir, canonicalPath); sweepErr != nil {
			return historyIndex{}, sweepErr
		}
		return empty, nil
	}
	if parsed.Version != historyIndexVersion {
		slog.Warn("配置历史索引版本不受支持，已容错重建并清扫孤儿快照", "version", parsed.Version)
		if sweepErr := s.sweepOrphanSnapshotsLocked(bucketDir, canonicalPath); sweepErr != nil {
			return historyIndex{}, sweepErr
		}
		return empty, nil
	}
	seen := make(map[string]bool, len(parsed.Entries))
	valid := make([]historyIndexRecord, 0, len(parsed.Entries))
	for _, rec := range parsed.Entries {
		if !model.ValidID(rec.ID) || seen[rec.ID] || !validSnapshotFileName(rec.ID, rec.File) || rec.CreatedAt.IsZero() {
			slog.Warn("跳过损坏、非法或缺少时间戳的配置历史索引条目", "snapshot_id", rec.ID, "file", rec.File)
			continue
		}
		// 仅吞掉 os.ErrNotExist；非 ErrNotExist 的 stat 错误必须上抛，避免误判为缺失条目。
		info, statErr := os.Lstat(filepath.Join(bucketDir, rec.File))
		if errors.Is(statErr, os.ErrNotExist) {
			slog.Warn("跳过缺失的配置历史快照条目", "snapshot_id", rec.ID, "file", rec.File)
			continue
		}
		if statErr != nil {
			return historyIndex{}, wrapManagedError("检查配置历史快照文件状态失败", statErr)
		}
		if !info.Mode().IsRegular() {
			slog.Warn("跳过非普通文件的配置历史快照条目", "snapshot_id", rec.ID, "file", rec.File, "mode", info.Mode().String())
			continue
		}
		rec.Summary = strings.TrimSpace(rec.Summary)
		if rec.Summary == "" {
			rec.Summary = "更新配置文档"
		}
		rec.Source = strings.TrimSpace(rec.Source)
		if rec.Source == "" {
			rec.Source = "settings"
		}
		seen[rec.ID] = true
		valid = append(valid, rec)
	}
	parsed.SettingsPath = canonicalPath
	parsed.Entries = valid
	return parsed, nil
}

// sweepOrphanSnapshotsLocked 在索引损坏重建时清扫孤儿快照：
// 必须先复核桶目录满足私有安全基线，再逐项仅删除匹配 validSnapshotFileName 且 Lstat 为普通文件的条目，
// 跳过符号链接、子目录与无关文件；非 ErrNotExist 错误向上返回不吞。
func (s *HistoryStore) sweepOrphanSnapshotsLocked(bucketDir, canonicalPath string) error {
	verifiedDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, historyPathHash(canonicalPath))
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if filepath.Clean(verifiedDir) != filepath.Clean(bucketDir) {
		return model.NewError(model.CodePermissionDenied, "配置历史桶目录身份不一致，拒绝清扫孤儿快照", nil)
	}
	entries, err := os.ReadDir(bucketDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return wrapManagedError("读取配置历史目录失败", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == historyIndexName || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !model.ValidID(id) || !validSnapshotFileName(id, name) {
			continue
		}
		path := filepath.Join(bucketDir, name)
		info, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return wrapManagedError("检查孤儿配置历史快照状态失败", statErr)
		}
		if !info.Mode().IsRegular() {
			slog.Warn("跳过清扫非普通文件的孤儿配置历史快照条目", "file", name, "mode", info.Mode().String())
			continue
		}
		if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return wrapManagedError("清理孤儿配置历史快照失败", rmErr)
		}
	}
	return nil
}

func (s *HistoryStore) writeIndexLocked(ctx context.Context, bucketDir string, idx historyIndex) error {
	if idx.Entries == nil {
		idx.Entries = []historyIndexRecord{}
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return model.NewError(model.CodeInternal, "编码配置历史索引失败", err)
	}
	raw = append(raw, '\n')
	if len(raw) > MaxBytes {
		return model.NewError(model.CodeMessageTooLarge, "配置历史索引超过大小限制", nil)
	}
	return atomicWritePrivateFile(ctx, filepath.Join(bucketDir, historyIndexName), raw)
}

func (s *HistoryStore) removeSnapshotFileLocked(bucketDir, id, fileName string) {
	if !validSnapshotFileName(id, fileName) {
		return
	}
	path := filepath.Join(bucketDir, fileName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		slog.Warn("检查待清理配置历史快照文件状态失败", "file", fileName, "error", err)
		return
	}
	if !info.Mode().IsRegular() {
		slog.Warn("跳过清理非普通配置历史快照文件", "file", fileName, "mode", info.Mode().String())
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("清理过期配置历史快照文件失败", "file", fileName, "error", err)
	}
}

func validSnapshotFileName(id, fileName string) bool {
	return fileName != "" && fileName == id+".json" && filepath.Base(fileName) == fileName && !strings.ContainsAny(fileName, `/\`)
}

func canonicalHistoryTargetPath(targetPath string) (string, error) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", model.NewError(model.CodeInvalidRequest, "配置文件路径不能为空", nil)
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", model.NewError(model.CodeInvalidRequest, "无法规范化配置文件路径", err)
	}
	abs = filepath.Clean(abs)
	parent := filepath.Dir(abs)
	leaf := filepath.Base(abs)

	var canonical string
	if parent == abs {
		canonical = abs
	} else {
		// 严禁对末级 leaf 调用 EvalSymlinks，防止末级软链被跟随至目标文件桶键。
		resolvedParent, resolveErr := resolveHistoryParentPath(parent)
		if resolveErr != nil {
			return "", resolveErr
		}
		canonical = filepath.Join(resolvedParent, leaf)
	}
	return canonicalHistoryPlatformPathFn(canonical)
}

// resolveHistoryParentPath 仅在路径真实不存在（EvalSymlinks 与 Lstat 均报 ErrNotExist）时
// 向上回溯至最深已存在祖先执行 EvalSymlinks，再拼回未创建中间目录段；
// 失效符号链接、权限拒绝、软链循环及其他 I/O 错误一律包装 *model.Error 上抛不吞。
func resolveHistoryParentPath(parent string) (string, error) {
	cur := filepath.Clean(parent)
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			info, statErr := os.Stat(resolved)
			if statErr != nil {
				return "", wrapManagedError("读取配置历史父目录状态失败", statErr)
			}
			if !info.IsDir() {
				return "", model.NewError(model.CodePermissionDenied, "配置历史父路径必须是目录", fmt.Errorf("path=%q mode=%s", resolved, info.Mode()))
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", wrapManagedError("解析配置文件父目录失败", err)
		}
		info, lstatErr := os.Lstat(cur)
		if lstatErr == nil {
			// Lstat 成功但 EvalSymlinks 报 ErrNotExist，说明当前目录项是失效符号链接，不得跳过继续回溯。
			if info.Mode()&os.ModeSymlink != 0 {
				return "", model.NewError(model.CodePermissionDenied, "配置文件父目录包含失效符号链接", err)
			}
			return "", wrapManagedError("解析配置文件父目录失败", err)
		}
		if !errors.Is(lstatErr, fs.ErrNotExist) {
			return "", wrapManagedError("检查配置文件父目录状态失败", lstatErr)
		}
		next := filepath.Dir(cur)
		if next == cur {
			return "", wrapManagedError("配置文件父目录根路径不存在", err)
		}
		missing = append(missing, filepath.Base(cur))
		cur = next
	}
}

func historyPathHash(canonicalPath string) string {
	sum := sha256.Sum256([]byte(canonicalPath))
	return hex.EncodeToString(sum[:])
}

func newHistorySnapshotID(now time.Time) (string, error) {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", model.NewError(model.CodeInternal, "无法生成历史快照ID", err)
	}
	return fmt.Sprintf("snap-%d-%s", now.UTC().UnixMilli(), hex.EncodeToString(raw[:])), nil
}
