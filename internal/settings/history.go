package settings

import (
	"bytes"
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
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const (
	historyIndexVersion       = 1
	historyIndexName          = "index.json"
	historyLockName           = ".history.lock"
	historyLockTimeout        = 3 * time.Second
	historyReadLockTimeout    = 2 * time.Second
	historyLockInitialBackoff = 10 * time.Millisecond
	historyLockMaxBackoff     = 50 * time.Millisecond
)

var (
	// 平台安全校验与规范桶键实现由 history_unix.go / history_windows.go 在 init() 注册；
	// 保留默认实现以兼容只读冻结的 history_unsupported.go（!darwin && !linux && !windows）。
	verifyPrivateHistoryDirFn = func(string, string) (string, bool, error) {
		return "", false, model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有配置历史目录", nil)
	}
	canonicalHistoryPlatformPathFn = func(canonical string) (string, error) {
		return canonical, nil
	}
	tryLockHistoryFileFn = tryLockHistoryFile
)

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

// HistoryEntry 描述单条持久化配置历史快照的元数据（按最新在前排序）。
type HistoryEntry struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Summary   string    `json:"summary"`
	Revision  Revision  `json:"revision"`
}

// HistorySnapshot 聚合历史快照元数据及其经严格校验还原的完整 settings.Document。
type HistorySnapshot struct {
	Entry    HistoryEntry
	Document Document
	Raw      []byte
}

// HistoryStoreOptions 控制持久化历史快照仓库的根目录与时钟（便于测试注入隔离目录）。
type HistoryStoreOptions struct {
	ConfigDir string
	Now       func() time.Time
}

type historyIndexRecord struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	Summary   string    `json:"summary"`
	Revision  Revision  `json:"revision"`
	File      string    `json:"file"`
}

type historyIndex struct {
	Version      int                  `json:"version"`
	SettingsPath string               `json:"settings_path"`
	Entries      []historyIndexRecord `json:"entries"`
}

// HistoryStore 将完整 settings.json 改动历史持久化到本机私有应用数据目录，
// 按配置文件规范路径哈希隔离索引，采用原子写回防止索引与快照损坏。
type HistoryStore struct {
	mu        sync.Mutex
	configDir string
	now       func() time.Time
}

// NewHistoryStore 创建配置改动历史持久化仓库；ConfigDir 为空时默认使用 os.UserConfigDir()。
func NewHistoryStore(opts HistoryStoreOptions) (*HistoryStore, error) {
	dir := strings.TrimSpace(opts.ConfigDir)
	if dir == "" {
		var err error
		dir, err = os.UserConfigDir()
		if err != nil || dir == "" {
			return nil, model.NewError(model.CodePermissionDenied, "无法确定当前用户应用数据目录", err)
		}
	}
	if !filepath.IsAbs(dir) {
		return nil, model.NewError(model.CodeInvalidRequest, "配置历史根目录必须是绝对路径", nil)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &HistoryStore{
		configDir: filepath.Clean(dir),
		now:       nowFn,
	}, nil
}

// CanonicalEncode 将 Document 按统一编码边界规范化编码，供无变化判定与快照落盘共用。
func CanonicalEncode(doc Document) ([]byte, error) {
	var buf bytes.Buffer
	if err := Encode(&buf, doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DocumentEqual 按统一规范编码比较两份完整配置文档是否存在实质内容差异。
func DocumentEqual(a, b Document) (bool, error) {
	rawA, err := CanonicalEncode(a)
	if err != nil {
		return false, err
	}
	rawB, err := CanonicalEncode(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(rawA, rawB), nil
}

// HistoryDir 返回指定配置文件对应的隔离历史目录路径（不创建目录）。
func (s *HistoryStore) HistoryDir(targetPath string) (string, error) {
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return "", err
	}
	return s.bucketDir(canonical), nil
}

// Record 在保存新配置前持久化记录旧完整配置文档快照，按 maxSteps（0–50）执行最旧先出裁剪。
// 当 beforeDoc 与 afterDoc 规范编码完全一致时跳过记录（返回 recorded=false）；
// 当 maxSteps==0 时清空已有快照并禁用留存（返回 recorded=false）。
func (s *HistoryStore) Record(ctx context.Context, targetPath string, beforeDoc, afterDoc Document, source string, maxSteps int) (*HistoryEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := ValidateHistoryMaxSteps(maxSteps); err != nil {
		return nil, false, err
	}
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return nil, false, err
	}
	if maxSteps == 0 {
		// 复用已计算的规范键，避免把平台规范路径（如 Windows \\?\VOLUME{...}）二次回灌给 canonicalHistoryTargetPath。
		if _, err := s.pruneCanonical(ctx, canonical, 0); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	beforeRaw, err := CanonicalEncode(beforeDoc)
	if err != nil {
		return nil, false, err
	}
	afterRaw, err := CanonicalEncode(afterDoc)
	if err != nil {
		return nil, false, err
	}
	if bytes.Equal(beforeRaw, afterRaw) {
		return nil, false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, err := ensurePrivateHistoryDir(s.configDir, bucketHash)
	if err != nil {
		return nil, false, err
	}
	unlock, err := s.acquireBucketLock(ctx, bucketHash, bucketDir, true)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	// 先读取并校验现有索引，再落盘新快照：
	// 1. 索引权限/超限/I/O 错误可直接中止，避免遗留孤儿快照；
	// 2. 索引损坏清扫孤儿快照时不会误删本次待记录的新快照文件。
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return nil, false, err
	}
	now := s.now().UTC()
	id, err := newHistorySnapshotID(now)
	if err != nil {
		return nil, false, err
	}
	fileName := id + ".json"
	snapshotPath := filepath.Join(bucketDir, fileName)
	// 先原子落盘快照正文，再原子替换索引，避免中断导致索引指向缺失文件。
	if err := atomicWritePrivateFile(ctx, snapshotPath, beforeRaw); err != nil {
		return nil, false, err
	}

	normalizedSource := strings.TrimSpace(source)
	if normalizedSource == "" {
		normalizedSource = "settings"
	}
	record := historyIndexRecord{
		ID:        id,
		CreatedAt: now,
		Source:    normalizedSource,
		Summary:   SummarizeChange(beforeDoc, afterDoc),
		Revision:  revisionOf(beforeRaw),
		File:      fileName,
	}
	updated := make([]historyIndexRecord, 0, len(idx.Entries)+1)
	updated = append(updated, record)
	updated = append(updated, idx.Entries...)

	var evicted []historyIndexRecord
	if len(updated) > maxSteps {
		evicted = append(evicted, updated[maxSteps:]...)
		updated = updated[:maxSteps]
	}
	idx.Version = historyIndexVersion
	idx.SettingsPath = canonical
	idx.Entries = updated

	if err := s.writeIndexLocked(ctx, bucketDir, idx); err != nil {
		_ = os.Remove(snapshotPath)
		return nil, false, err
	}
	for _, old := range evicted {
		s.removeSnapshotFileLocked(bucketDir, old.ID, old.File)
	}

	entry := record.toEntry()
	slog.Info("已记录配置变更前历史快照",
		"snapshot_id", entry.ID,
		"source", entry.Source,
		"summary", entry.Summary,
		"retained", len(updated),
		"max_steps", maxSteps,
		"evicted", len(evicted),
	)
	return &entry, true, nil
}

// List 返回指定配置文件的历史快照元数据列表（最新在前）；只读路径不创建目录，不吞系统错误。
func (s *HistoryStore) List(targetPath string) ([]HistoryEntry, error) {
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, bucketHash)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []HistoryEntry{}, nil
	}
	unlock, err := s.acquireBucketLock(context.Background(), bucketHash, bucketDir, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return nil, err
	}
	entries := make([]HistoryEntry, 0, len(idx.Entries))
	for _, rec := range idx.Entries {
		entries = append(entries, rec.toEntry())
	}
	return entries, nil
}

// Load 读取并严格校验指定快照 ID 的完整配置文档；快照不存在返回 CodeNotFound，损坏返回 CodeInvalidConfig，
// 读取底层权限/超限/I/O 错误时保留原始错误码。
func (s *HistoryStore) Load(targetPath, snapshotID string) (HistorySnapshot, error) {
	if !model.ValidID(snapshotID) {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidRequest, "历史快照ID无效", nil)
	}
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return HistorySnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, bucketHash)
	if err != nil {
		return HistorySnapshot{}, err
	}
	if !exists {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "指定的配置历史快照不存在", nil)
	}
	unlock, err := s.acquireBucketLock(context.Background(), bucketHash, bucketDir, false)
	if err != nil {
		return HistorySnapshot{}, err
	}
	defer unlock()
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return HistorySnapshot{}, err
	}
	var matched *historyIndexRecord
	for i := range idx.Entries {
		if idx.Entries[i].ID == snapshotID {
			rec := idx.Entries[i]
			matched = &rec
			break
		}
	}
	if matched == nil {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "指定的配置历史快照不存在", nil)
	}
	return s.loadRecordLocked(bucketDir, *matched)
}

// Latest 在单次持有 s.mu 内读取最新一条历史快照，消除 List 与 Load 之间的 TOCTOU 窗口；无记录时返回 CodeNotFound。
func (s *HistoryStore) Latest(targetPath string) (HistorySnapshot, error) {
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return HistorySnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, bucketHash)
	if err != nil {
		return HistorySnapshot{}, err
	}
	if !exists {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "没有可撤销的配置历史记录", nil)
	}
	unlock, err := s.acquireBucketLock(context.Background(), bucketHash, bucketDir, false)
	if err != nil {
		return HistorySnapshot{}, err
	}
	defer unlock()
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return HistorySnapshot{}, err
	}
	if len(idx.Entries) == 0 {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "没有可撤销的配置历史记录", nil)
	}
	return s.loadRecordLocked(bucketDir, idx.Entries[0])
}

func (s *HistoryStore) loadRecordLocked(bucketDir string, matched historyIndexRecord) (HistorySnapshot, error) {
	if !validSnapshotFileName(matched.ID, matched.File) {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidConfig, "历史快照索引记录损坏", nil)
	}
	snapshotPath := filepath.Join(bucketDir, matched.File)
	raw, exists, err := ReadManagedFile(snapshotPath)
	if err != nil {
		// 保留底层错误码（如 CodePermissionDenied、CodeMessageTooLarge、CodeIO），不强转为 CodeInvalidConfig。
		return HistorySnapshot{}, preserveModelError(model.CodeIO, "读取历史快照文件失败", err)
	}
	if !exists {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "历史快照正文文件缺失", nil)
	}
	// 兼容旧索引缺失 Revision 的历史记录（matched.Revision=="" 不强制校验）。
	if matched.Revision != "" && revisionOf(raw) != matched.Revision {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidConfig, "历史快照内容校验失败（修订摘要不匹配）", nil)
	}
	doc, err := Load(bytes.NewReader(raw))
	if err != nil {
		return HistorySnapshot{}, preserveModelError(model.CodeInvalidConfig, "历史快照内容损坏或校验未通过", err)
	}
	return HistorySnapshot{
		Entry:    matched.toEntry(),
		Document: doc,
		Raw:      raw,
	}, nil
}

// Delete 从索引中移除指定快照并删除对应快照文件（用于消费已撤销步或失败回滚）。
func (s *HistoryStore) Delete(ctx context.Context, targetPath, snapshotID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !model.ValidID(snapshotID) {
		return model.NewError(model.CodeInvalidRequest, "历史快照ID无效", nil)
	}
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, bucketHash)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	unlock, err := s.acquireBucketLock(ctx, bucketHash, bucketDir, true)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Lstat(filepath.Join(bucketDir, historyIndexName)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return wrapManagedError("检查配置历史索引状态失败", err)
	}
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return err
	}
	remaining := make([]historyIndexRecord, 0, len(idx.Entries))
	var removed []historyIndexRecord
	for _, rec := range idx.Entries {
		if rec.ID == snapshotID {
			removed = append(removed, rec)
			continue
		}
		remaining = append(remaining, rec)
	}
	if len(removed) == 0 {
		return nil
	}
	idx.Version = historyIndexVersion
	idx.SettingsPath = canonical
	idx.Entries = remaining
	if err := s.writeIndexLocked(ctx, bucketDir, idx); err != nil {
		return err
	}
	for _, rec := range removed {
		s.removeSnapshotFileLocked(bucketDir, rec.ID, rec.File)
	}
	return nil
}

// Prune 按 maxSteps（0–50）裁剪已有历史快照（最旧先出）；maxSteps==0 时清空所有历史快照。
func (s *HistoryStore) Prune(ctx context.Context, targetPath string, maxSteps int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := ValidateHistoryMaxSteps(maxSteps); err != nil {
		return 0, err
	}
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return 0, err
	}
	return s.pruneCanonical(ctx, canonical, maxSteps)
}

func (s *HistoryStore) pruneCanonical(ctx context.Context, canonical string, maxSteps int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketHash := historyPathHash(canonical)
	bucketDir, exists, err := verifyPrivateHistoryDirFn(s.configDir, bucketHash)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	unlock, err := s.acquireBucketLock(ctx, bucketHash, bucketDir, true)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if _, err := os.Lstat(filepath.Join(bucketDir, historyIndexName)); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, wrapManagedError("检查配置历史索引状态失败", err)
	}
	idx, err := s.readIndexTolerantLocked(bucketDir, canonical)
	if err != nil {
		return 0, err
	}
	if len(idx.Entries) <= maxSteps {
		return 0, nil
	}
	evicted := append([]historyIndexRecord(nil), idx.Entries[maxSteps:]...)
	idx.Version = historyIndexVersion
	idx.SettingsPath = canonical
	idx.Entries = append([]historyIndexRecord{}, idx.Entries[:maxSteps]...)
	if err := s.writeIndexLocked(ctx, bucketDir, idx); err != nil {
		return 0, err
	}
	for _, rec := range evicted {
		s.removeSnapshotFileLocked(bucketDir, rec.ID, rec.File)
	}
	slog.Info("已按保留步数裁剪配置历史快照",
		"max_steps", maxSteps,
		"removed", len(evicted),
		"retained", len(idx.Entries),
	)
	return len(evicted), nil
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

func (r historyIndexRecord) toEntry() HistoryEntry {
	return HistoryEntry{
		ID:        r.ID,
		CreatedAt: r.CreatedAt.UTC(),
		Source:    r.Source,
		Summary:   r.Summary,
		Revision:  r.Revision,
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

func sliceEqual[T any](a, b []T) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// SummarizeChange 对比变更前后的完整配置文档，生成面向用户的人类可读中文改动摘要。
func SummarizeChange(before, after Document) string {
	var parts []string

	displaysChanged := !sliceEqual(before.Configuration.Displays, after.Configuration.Displays)
	schemesChanged := !sliceEqual(before.Configuration.InputSchemes, after.Configuration.InputSchemes)
	calibrationsChanged := !sliceEqual(before.Configuration.Calibrations, after.Configuration.Calibrations)
	if displaysChanged || schemesChanged {
		parts = append(parts, "修改显示器与端口")
	} else if calibrationsChanged {
		parts = append(parts, "更新显示器输入校准")
	}

	targetsChanged := !sliceEqual(before.Configuration.Targets, after.Configuration.Targets)
	groupsChanged := !sliceEqual(before.Configuration.Groups, after.Configuration.Groups)
	switch {
	case targetsChanged && groupsChanged:
		parts = append(parts, "调整目标主机与分组")
	case targetsChanged:
		parts = append(parts, "修改目标主机配置")
	case groupsChanged:
		parts = append(parts, "修改显示器分组")
	}

	if ruleSummary := summarizeItemsChange(before.Rules, after.Rules, func(r automation.Rule) string { return r.ID }, "事件规则"); ruleSummary != "" {
		parts = append(parts, ruleSummary)
	}
	if scheduleSummary := summarizeItemsChange(before.Schedules, after.Schedules, func(s scheduler.Schedule) string { return s.ID }, "定时日程"); scheduleSummary != "" {
		parts = append(parts, scheduleSummary)
	}
	if before.Logging.Effective() != after.Logging.Effective() {
		parts = append(parts, "调整日志配置")
	}

	beforeLang := before.Desktop.Language
	if beforeLang == "" {
		beforeLang = "system"
	}
	afterLang := after.Desktop.Language
	if afterLang == "" {
		afterLang = "system"
	}
	if beforeLang != afterLang {
		parts = append(parts, "切换桌面语言")
	}
	if before.Desktop.Theme != after.Desktop.Theme {
		parts = append(parts, "切换外观主题")
	}
	if !sliceEqual(before.Desktop.Hotkeys, after.Desktop.Hotkeys) {
		parts = append(parts, fmt.Sprintf("更新全局快捷键（%d 项）", len(after.Desktop.Hotkeys)))
	}
	if before.Runtime != after.Runtime {
		parts = append(parts, "修改运行工具路径")
	}
	if before.EffectiveHistoryMaxSteps() != after.EffectiveHistoryMaxSteps() {
		parts = append(parts, fmt.Sprintf("调整历史保存步数（%d 步）", after.EffectiveHistoryMaxSteps()))
	}

	if len(parts) == 0 {
		return "更新配置文档"
	}
	return strings.Join(parts, " / ")
}

func summarizeItemsChange[T any](before, after []T, idOf func(T) string, label string) string {
	if sliceEqual(before, after) {
		return ""
	}
	beforeMap := make(map[string]T, len(before))
	for _, item := range before {
		beforeMap[idOf(item)] = item
	}
	afterMap := make(map[string]T, len(after))
	for _, item := range after {
		afterMap[idOf(item)] = item
	}
	added, modified, removed := 0, 0, 0
	for id, afterItem := range afterMap {
		beforeItem, ok := beforeMap[id]
		if !ok {
			added++
		} else if !reflect.DeepEqual(beforeItem, afterItem) {
			modified++
		}
	}
	for id := range beforeMap {
		if _, ok := afterMap[id]; !ok {
			removed++
		}
	}
	total := added + modified + removed
	if total == 0 {
		total = len(after)
		if total == 0 {
			total = 1
		}
		return fmt.Sprintf("调整 %d 条%s顺序", total, label)
	}
	switch {
	case added > 0 && modified == 0 && removed == 0:
		return fmt.Sprintf("新增 %d 条%s", added, label)
	case removed > 0 && added == 0 && modified == 0:
		return fmt.Sprintf("删除 %d 条%s", removed, label)
	default:
		return fmt.Sprintf("更新 %d 条%s", total, label)
	}
}
