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
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const (
	historyIndexVersion = 1
	historyIndexName    = "index.json"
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
		if _, err := s.Prune(ctx, canonical, 0); err != nil {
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

	bucketDir, err := ensurePrivateHistoryDir(s.configDir, historyPathHash(canonical))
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

	idx := s.readIndexTolerantLocked(bucketDir, canonical)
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
		s.removeSnapshotFileLocked(bucketDir, old.File)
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

// List 返回指定配置文件的历史快照元数据列表（最新在前），对损坏索引或非法条目安全容错。
func (s *HistoryStore) List(targetPath string) ([]HistoryEntry, error) {
	canonical, err := canonicalHistoryTargetPath(targetPath)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketDir := s.bucketDir(canonical)
	idx := s.readIndexTolerantLocked(bucketDir, canonical)
	entries := make([]HistoryEntry, 0, len(idx.Entries))
	for _, rec := range idx.Entries {
		entries = append(entries, rec.toEntry())
	}
	return entries, nil
}

// Load 读取并严格校验指定快照 ID 的完整配置文档；快照不存在返回 CodeNotFound，损坏返回 CodeInvalidConfig。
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

	bucketDir := s.bucketDir(canonical)
	idx := s.readIndexTolerantLocked(bucketDir, canonical)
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
	if !validSnapshotFileName(matched.ID, matched.File) {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidConfig, "历史快照索引记录损坏", nil)
	}
	snapshotPath := filepath.Join(bucketDir, matched.File)
	raw, exists, err := ReadManagedFile(snapshotPath)
	if err != nil {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidConfig, "读取历史快照文件失败", err)
	}
	if !exists {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "历史快照正文文件缺失", nil)
	}
	doc, err := Load(bytes.NewReader(raw))
	if err != nil {
		return HistorySnapshot{}, model.NewError(model.CodeInvalidConfig, "历史快照内容损坏或校验未通过", err)
	}
	return HistorySnapshot{
		Entry:    matched.toEntry(),
		Document: doc,
		Raw:      raw,
	}, nil
}

// Latest 返回最新一条历史快照；无历史记录时返回 CodeNotFound。
func (s *HistoryStore) Latest(targetPath string) (HistorySnapshot, error) {
	entries, err := s.List(targetPath)
	if err != nil {
		return HistorySnapshot{}, err
	}
	if len(entries) == 0 {
		return HistorySnapshot{}, model.NewError(model.CodeNotFound, "没有可撤销的配置历史记录", nil)
	}
	return s.Load(targetPath, entries[0].ID)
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

	bucketDir := s.bucketDir(canonical)
	if _, err := os.Lstat(filepath.Join(bucketDir, historyIndexName)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	idx := s.readIndexTolerantLocked(bucketDir, canonical)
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
		s.removeSnapshotFileLocked(bucketDir, rec.File)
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
	s.mu.Lock()
	defer s.mu.Unlock()

	bucketDir := s.bucketDir(canonical)
	if _, err := os.Lstat(filepath.Join(bucketDir, historyIndexName)); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	idx := s.readIndexTolerantLocked(bucketDir, canonical)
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
		s.removeSnapshotFileLocked(bucketDir, rec.File)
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

func (s *HistoryStore) readIndexTolerantLocked(bucketDir, canonicalPath string) historyIndex {
	empty := historyIndex{
		Version:      historyIndexVersion,
		SettingsPath: canonicalPath,
		Entries:      []historyIndexRecord{},
	}
	indexPath := filepath.Join(bucketDir, historyIndexName)
	data, exists, err := ReadManagedFile(indexPath)
	if err != nil {
		slog.Warn("读取配置历史索引失败，已安全容错为空列表", "index_path", indexPath, "error", err)
		return empty
	}
	if !exists {
		return empty
	}
	var parsed historyIndex
	if err := json.Unmarshal(data, &parsed); err != nil {
		slog.Warn("配置历史索引 JSON 损坏，已安全容错为空列表", "index_path", indexPath, "error", err)
		return empty
	}
	if parsed.Version != historyIndexVersion {
		slog.Warn("配置历史索引版本不受支持，已安全容错为空列表", "index_path", indexPath, "version", parsed.Version)
		return empty
	}
	seen := make(map[string]bool, len(parsed.Entries))
	valid := make([]historyIndexRecord, 0, len(parsed.Entries))
	for _, rec := range parsed.Entries {
		if !model.ValidID(rec.ID) || seen[rec.ID] || !validSnapshotFileName(rec.ID, rec.File) {
			slog.Warn("跳过损坏或非法的配置历史索引条目", "snapshot_id", rec.ID, "file", rec.File)
			continue
		}
		// 仅跳过已完全不存在或为符号链接的幽灵文件；正文 JSON 损坏保留由 Load 显式报告清晰错误。
		info, statErr := os.Lstat(filepath.Join(bucketDir, rec.File))
		if statErr != nil || !info.Mode().IsRegular() {
			slog.Warn("跳过缺失或非普通文件的配置历史快照条目", "snapshot_id", rec.ID, "file", rec.File, "error", statErr)
			continue
		}
		if rec.Summary == "" {
			rec.Summary = "更新配置文档"
		}
		if rec.Source == "" {
			rec.Source = "settings"
		}
		seen[rec.ID] = true
		valid = append(valid, rec)
	}
	parsed.SettingsPath = canonicalPath
	parsed.Entries = valid
	return parsed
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

func (s *HistoryStore) removeSnapshotFileLocked(bucketDir, fileName string) {
	if fileName == "" || filepath.Base(fileName) != fileName || strings.ContainsAny(fileName, `/\`) {
		return
	}
	if err := os.Remove(filepath.Join(bucketDir, fileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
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
	parent := filepath.Dir(abs)
	if resolved, evalErr := filepath.EvalSymlinks(parent); evalErr == nil && resolved != "" {
		parent = resolved
	}
	canonical := filepath.Join(parent, filepath.Base(abs))
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	return canonical, nil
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

// SummarizeChange 对比变更前后的完整配置文档，生成面向用户的人类可读中文改动摘要。
func SummarizeChange(before, after Document) string {
	var parts []string

	displaysChanged := !reflect.DeepEqual(before.Configuration.Displays, after.Configuration.Displays)
	schemesChanged := !reflect.DeepEqual(before.Configuration.InputSchemes, after.Configuration.InputSchemes)
	calibrationsChanged := !reflect.DeepEqual(before.Configuration.Calibrations, after.Configuration.Calibrations)
	if displaysChanged || schemesChanged {
		parts = append(parts, "修改显示器与端口")
	} else if calibrationsChanged {
		parts = append(parts, "更新显示器输入校准")
	}

	targetsChanged := !reflect.DeepEqual(before.Configuration.Targets, after.Configuration.Targets)
	groupsChanged := !reflect.DeepEqual(before.Configuration.Groups, after.Configuration.Groups)
	switch {
	case targetsChanged && groupsChanged:
		parts = append(parts, "调整目标主机与分组")
	case targetsChanged:
		parts = append(parts, "修改目标主机配置")
	case groupsChanged:
		parts = append(parts, "修改显示器分组")
	}

	if ruleSummary := summarizeRulesChange(before.Rules, after.Rules); ruleSummary != "" {
		parts = append(parts, ruleSummary)
	}
	if scheduleSummary := summarizeSchedulesChange(before.Schedules, after.Schedules); scheduleSummary != "" {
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
	if !reflect.DeepEqual(before.Desktop.Hotkeys, after.Desktop.Hotkeys) {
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

func summarizeRulesChange(before, after []automation.Rule) string {
	if len(before) == 0 && len(after) == 0 {
		return ""
	}
	if reflect.DeepEqual(before, after) {
		return ""
	}
	beforeMap := make(map[string]automation.Rule, len(before))
	for _, r := range before {
		beforeMap[r.ID] = r
	}
	afterMap := make(map[string]automation.Rule, len(after))
	for _, r := range after {
		afterMap[r.ID] = r
	}
	added, modified, removed := 0, 0, 0
	for id, ar := range afterMap {
		br, ok := beforeMap[id]
		if !ok {
			added++
		} else if !reflect.DeepEqual(br, ar) {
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
		return fmt.Sprintf("调整 %d 条事件规则顺序", total)
	}
	switch {
	case added > 0 && modified == 0 && removed == 0:
		return fmt.Sprintf("新增 %d 条事件规则", added)
	case removed > 0 && added == 0 && modified == 0:
		return fmt.Sprintf("删除 %d 条事件规则", removed)
	default:
		return fmt.Sprintf("更新 %d 条事件规则", total)
	}
}

func summarizeSchedulesChange(before, after []scheduler.Schedule) string {
	if len(before) == 0 && len(after) == 0 {
		return ""
	}
	if reflect.DeepEqual(before, after) {
		return ""
	}
	beforeMap := make(map[string]scheduler.Schedule, len(before))
	for _, s := range before {
		beforeMap[s.ID] = s
	}
	afterMap := make(map[string]scheduler.Schedule, len(after))
	for _, s := range after {
		afterMap[s.ID] = s
	}
	added, modified, removed := 0, 0, 0
	for id, as := range afterMap {
		bs, ok := beforeMap[id]
		if !ok {
			added++
		} else if !reflect.DeepEqual(bs, as) {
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
		return fmt.Sprintf("调整 %d 条定时日程顺序", total)
	}
	switch {
	case added > 0 && modified == 0 && removed == 0:
		return fmt.Sprintf("新增 %d 条定时日程", added)
	case removed > 0 && added == 0 && modified == 0:
		return fmt.Sprintf("删除 %d 条定时日程", removed)
	default:
		return fmt.Sprintf("更新 %d 条定时日程", total)
	}
}
