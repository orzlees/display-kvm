package settings

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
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
	return s.writeSnapshotAndIndexLocked(ctx, canonical, beforeDoc, afterDoc, beforeRaw, source, maxSteps)
}

func (s *HistoryStore) writeSnapshotAndIndexLocked(
	ctx context.Context,
	canonical string,
	beforeDoc, afterDoc Document,
	beforeRaw []byte,
	source string,
	maxSteps int,
) (*HistoryEntry, bool, error) {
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
	record := buildHistoryIndexRecord(id, now, source, beforeDoc, afterDoc, beforeRaw)
	snapshotPath := filepath.Join(bucketDir, record.File)
	// 先原子落盘快照正文，再原子替换索引，避免中断导致索引指向缺失文件。
	if err := atomicWritePrivateFile(ctx, snapshotPath, beforeRaw); err != nil {
		return nil, false, err
	}

	updated, evicted := prependAndTrimRecords(idx.Entries, record, maxSteps)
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
	for i := range idx.Entries {
		if idx.Entries[i].ID == snapshotID {
			return s.loadRecordLocked(bucketDir, idx.Entries[i])
		}
	}
	return HistorySnapshot{}, model.NewError(model.CodeNotFound, "指定的配置历史快照不存在", nil)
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
