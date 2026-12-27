package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func historyRealTempDir(t *testing.T) string {
	t.Helper()
	// macOS 下 t.TempDir() 通常位于 /var/folders/...（/var 为系统软链），
	// 先解析为真实目录，对齐 lock_unix_test.go 的安全祖先核验前提。
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("解析临时目录真实路径失败: %v", err)
	}
	return dir
}

func TestHistoryMaxStepsBackwardCompatAndValidation(t *testing.T) {
	// 旧版不含 history_max_steps 的 settings.json 必须无感加载并默认 10 步。
	const legacy = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},"desktop":{"language":"zh-CN"}}`
	loaded, err := Load(strings.NewReader(legacy))
	if err != nil {
		t.Fatalf("旧版无 history_max_steps 文档加载失败: %v", err)
	}
	if got := loaded.EffectiveHistoryMaxSteps(); got != DefaultHistoryMaxSteps {
		t.Fatalf("旧版文档默认历史步数应为 %d，实际 %d", DefaultHistoryMaxSteps, got)
	}

	// 合法边界值 0 / 1 / 10 / 50 往返保真。
	for _, steps := range []int{0, 1, 10, 50} {
		t.Run(fmt.Sprintf("steps_%d", steps), func(t *testing.T) {
			doc := NewDocument()
			doc.SetHistoryMaxSteps(steps)
			var buf bytes.Buffer
			if err := Encode(&buf, doc); err != nil {
				t.Fatalf("编码 steps=%d 失败: %v", steps, err)
			}
			got, err := Load(&buf)
			if err != nil || !reflect.DeepEqual(got, doc) {
				t.Fatalf("往返不一致: got=%+v want=%+v err=%v", got, doc, err)
			}
			if got.EffectiveHistoryMaxSteps() != steps {
				t.Fatalf("解析步数不匹配: got=%d want=%d", got.EffectiveHistoryMaxSteps(), steps)
			}
		})
	}

	// 内存草稿未填 HistoryMaxSteps（nil）应在 Validate 放行并在 Encode 补齐默认 10，不污染调用者草稿。
	draft := NewDocument()
	draft.HistoryMaxSteps = nil
	if err := draft.Validate(); err != nil {
		t.Fatalf("nil HistoryMaxSteps 内存草稿应放行: %v", err)
	}
	var encoded bytes.Buffer
	if err := Encode(&encoded, draft); err != nil {
		t.Fatalf("编码 nil HistoryMaxSteps 草稿失败: %v", err)
	}
	if draft.HistoryMaxSteps != nil {
		t.Fatal("Encode 不得修改调用者持有的草稿指针")
	}
	decoded, err := Load(&encoded)
	if err != nil || decoded.EffectiveHistoryMaxSteps() != DefaultHistoryMaxSteps {
		t.Fatalf("Encode 后应默认 10 步: got=%d err=%v", decoded.EffectiveHistoryMaxSteps(), err)
	}

	// 非法 JSON 与越界值严格拒绝。
	const prefix = `{"kind":"displaykvm-settings","version":1,"configuration":{"version":3,"displays":[],"input_schemes":[],"targets":[],"groups":[]},"rules":[],"schedules":[],"runtime":{"tool_path":""},`
	for name, tail := range map[string]string{
		"negative":    `"history_max_steps":-1}`,
		"exceed_max":  `"history_max_steps":51}`,
		"null_value":  `"history_max_steps":null}`,
		"string_type": `"history_max_steps":"10"}`,
		"float_type":  `"history_max_steps":10.5}`,
		"case_alias":  `"History_Max_Steps":10}`,
		"duplicate":   `"history_max_steps":10,"history_max_steps":20}`,
	} {
		t.Run("reject_"+name, func(t *testing.T) {
			_, err := Load(strings.NewReader(prefix + tail))
			var verr *model.Error
			if !errors.As(err, &verr) || verr.Code != model.CodeInvalidConfig {
				t.Fatalf("非法 history_max_steps 未被拒绝: err=%v", err)
			}
		})
	}

	for _, bad := range []int{-10, -1, 51, 100} {
		doc := NewDocument()
		doc.SetHistoryMaxSteps(bad)
		if err := doc.Validate(); model.CodeOf(err) != model.CodeInvalidConfig {
			t.Fatalf("Validate 未拒绝非法步数 %d: err=%v", bad, err)
		}
	}
}

func TestHistoryStorePersistenceRestartSummaryAndIsolation(t *testing.T) {
	ctx := context.Background()
	configDir := historyRealTempDir(t)
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir, Now: clock})
	if err != nil {
		t.Fatal(err)
	}

	settingsPathA := filepath.Join(historyRealTempDir(t), "settings.json")
	settingsPathB := filepath.Join(historyRealTempDir(t), "other-settings.json")

	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Configuration.Displays = append(append([]model.Display(nil), doc0.Configuration.Displays...), model.Display{ID: "right", Name: "Right"})
	doc1.Rules = []automation.Rule{
		{ID: "dock", Enabled: false, When: automation.Condition{Kind: model.EventCustom, Name: "dock"}, Action: model.SwitchRequest{TargetID: "work"}},
		{ID: "undock", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "undock"}, Action: model.SwitchRequest{TargetID: "work"}},
	}
	doc1.Logging.Level = logging.LevelDebug

	entry1, recorded, err := store.Record(ctx, settingsPathA, doc0, doc1, "config", 10)
	if err != nil || !recorded || entry1 == nil {
		t.Fatalf("首次记录快照失败: entry=%+v recorded=%v err=%v", entry1, recorded, err)
	}
	for _, want := range []string{"修改显示器与端口", "更新 2 条事件规则", "调整日志配置"} {
		if !strings.Contains(entry1.Summary, want) {
			t.Fatalf("改动摘要缺少 %q: got=%q", want, entry1.Summary)
		}
	}
	if entry1.CreatedAt.IsZero() || entry1.Source != "config" || !model.ValidID(entry1.ID) {
		t.Fatalf("快照元数据不完整: %+v", entry1)
	}

	// 验证私有目录 0700 与文件 0600 权限（Unix 平台）。
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		bucketDir, err := store.HistoryDir(settingsPathA)
		if err != nil {
			t.Fatal(err)
		}
		dirInfo, err := os.Lstat(bucketDir)
		if err != nil || dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("历史目录权限应为 0700: info=%v err=%v", dirInfo, err)
		}
		idxInfo, err := os.Lstat(filepath.Join(bucketDir, historyIndexName))
		if err != nil || idxInfo.Mode().Perm() != 0o600 {
			t.Fatalf("历史索引权限应为 0600: info=%v err=%v", idxInfo, err)
		}
		snapInfo, err := os.Lstat(filepath.Join(bucketDir, entry1.ID+".json"))
		if err != nil || snapInfo.Mode().Perm() != 0o600 {
			t.Fatalf("快照文件权限应为 0600: info=%v err=%v", snapInfo, err)
		}
	}

	// 另一份配置文件路径必须按路径哈希完全隔离。
	listB, err := store.List(settingsPathB)
	if err != nil || len(listB) != 0 {
		t.Fatalf("不同配置文件路径的历史未隔离: %+v %v", listB, err)
	}

	// 模拟进程重启：重新构造全新 HistoryStore 实例，历史列表与快照正文必须完整保留。
	restarted, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	listA, err := restarted.List(settingsPathA)
	if err != nil || len(listA) != 1 || listA[0].ID != entry1.ID || listA[0].Summary != entry1.Summary {
		t.Fatalf("重启后历史列表未完整保留: %+v %v", listA, err)
	}
	snap, err := restarted.Load(settingsPathA, entry1.ID)
	if err != nil || !reflect.DeepEqual(snap.Document, doc0) {
		t.Fatalf("重启后读取快照正文不一致: got=%+v want=%+v err=%v", snap.Document, doc0, err)
	}
}

func TestHistoryStoreDedupBoundariesAndPrune(t *testing.T) {
	ctx := context.Background()
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")

	// 1. 内容无实质变化时不重复生成空快照。
	doc := unifiedFixture(t)
	sameDoc := doc
	sameDoc.HistoryMaxSteps = nil // 编码后与默认 10 等价
	if entry, recorded, err := store.Record(ctx, settingsPath, doc, sameDoc, "desktop", 10); err != nil || recorded || entry != nil {
		t.Fatalf("无实质变化不应生成快照: entry=%+v recorded=%v err=%v", entry, recorded, err)
	}

	// 2. 边界 maxSteps=1：仅保留最新 1 步，旧文件被清理。
	doc1 := doc
	doc1.Desktop.Theme = "light"
	doc2 := doc1
	doc2.Desktop.Theme = "dark"
	e1, ok1, err := store.Record(ctx, settingsPath, doc, doc1, "desktop", 1)
	if err != nil || !ok1 {
		t.Fatalf("记录第 1 步失败: %v", err)
	}
	e2, ok2, err := store.Record(ctx, settingsPath, doc1, doc2, "desktop", 1)
	if err != nil || !ok2 {
		t.Fatalf("记录第 2 步失败: %v", err)
	}
	items, err := store.List(settingsPath)
	if err != nil || len(items) != 1 || items[0].ID != e2.ID {
		t.Fatalf("maxSteps=1 应淘汰最旧快照: %+v %v", items, err)
	}
	bucketDir, _ := store.HistoryDir(settingsPath)
	if _, err := os.Lstat(filepath.Join(bucketDir, e1.ID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("被淘汰快照文件未清理: %v", err)
	}

	// 3. 边界 maxSteps=50：写入 55 步应精确保留最新 50 步（最旧先出）。
	cur := doc2
	var ids []string
	for i := 0; i < 55; i++ {
		next := cur
		next.Schedules = []scheduler.Schedule{{ID: fmt.Sprintf("sched-%02d", i), Enabled: true, Time: "09:00", Timezone: "UTC"}}
		entry, ok, err := store.Record(ctx, settingsPath, cur, next, "schedules", MaxHistoryMaxSteps)
		if err != nil || !ok {
			t.Fatalf("第 %d 步记录失败: %v", i, err)
		}
		ids = append(ids, entry.ID)
		cur = next
	}
	items, err = store.List(settingsPath)
	if err != nil || len(items) != MaxHistoryMaxSteps {
		t.Fatalf("maxSteps=50 应保留 50 步，实际 %d (err=%v)", len(items), err)
	}
	if items[0].ID != ids[len(ids)-1] || items[len(items)-1].ID != ids[5] {
		t.Fatalf("最旧先出顺序错误: newest=%s oldest=%s", items[0].ID, items[len(items)-1].ID)
	}

	// 4. Prune 裁剪到 10 步。
	removed, err := store.Prune(ctx, settingsPath, 10)
	if err != nil || removed != 40 {
		t.Fatalf("Prune(10) 应裁剪 40 步: removed=%d err=%v", removed, err)
	}
	items, _ = store.List(settingsPath)
	if len(items) != 10 {
		t.Fatalf("Prune(10) 后应余 10 步，实际 %d", len(items))
	}

	// 5. maxSteps=0 禁用并清空所有历史快照。
	nextAfterZero := cur
	nextAfterZero.Desktop.Language = "en"
	if entry, recorded, err := store.Record(ctx, settingsPath, cur, nextAfterZero, "desktop", 0); err != nil || recorded || entry != nil {
		t.Fatalf("maxSteps=0 不应留存新快照: entry=%+v recorded=%v err=%v", entry, recorded, err)
	}
	items, err = store.List(settingsPath)
	if err != nil || len(items) != 0 {
		t.Fatalf("maxSteps=0 后历史列表应清空: %+v %v", items, err)
	}

	// 6. 非法 maxSteps 拒绝。
	if _, _, err := store.Record(ctx, settingsPath, cur, nextAfterZero, "desktop", -1); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("负数 maxSteps 未被拒绝: %v", err)
	}
	if _, _, err := store.Record(ctx, settingsPath, cur, nextAfterZero, "desktop", 51); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("超限 maxSteps=51 未被拒绝: %v", err)
	}
	if _, err := store.Prune(ctx, settingsPath, 51); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("Prune(51) 未被拒绝: %v", err)
	}
}

func TestHistoryStoreCorruptionToleranceAndErrors(t *testing.T) {
	ctx := context.Background()
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")

	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Desktop.Theme = "light"
	doc2 := doc1
	doc2.Desktop.Theme = "dark"

	e1, _, err := store.Record(ctx, settingsPath, doc0, doc1, "desktop", 10)
	if err != nil {
		t.Fatal(err)
	}
	e2, _, err := store.Record(ctx, settingsPath, doc1, doc2, "desktop", 10)
	if err != nil {
		t.Fatal(err)
	}

	bucketDir, err := store.HistoryDir(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 单条快照文件损坏：Load 该快照报清晰 CodeInvalidConfig，兄弟快照不受影响仍可正常恢复。
	if err := os.WriteFile(filepath.Join(bucketDir, e2.ID+".json"), []byte("{corrupted json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(settingsPath, e2.ID); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("损坏快照应报 CodeInvalidConfig: err=%v", err)
	}
	goodSnap, err := store.Load(settingsPath, e1.ID)
	if err != nil || !reflect.DeepEqual(goodSnap.Document, doc0) {
		t.Fatalf("兄弟快照不应受单条损坏影响: %v", err)
	}

	// 2. 不存在与非法 ID 错误语义清晰。
	if _, err := store.Load(settingsPath, "snap-missing-1"); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("不存在快照应报 CodeNotFound: err=%v", err)
	}
	if _, err := store.Load(settingsPath, "../escape"); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("非法路径穿越 ID 应报 CodeInvalidRequest: err=%v", err)
	}

	// 3. 索引文件整体损坏：List 安全容错为空，后续新 Record 自动重建有效索引。
	if err := os.WriteFile(filepath.Join(bucketDir, historyIndexName), []byte("not-json!!!"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := store.List(settingsPath)
	if err != nil || len(list) != 0 {
		t.Fatalf("索引损坏时 List 应容错返回空列表: list=%+v err=%v", list, err)
	}
	doc3 := doc2
	doc3.Desktop.Language = "en"
	e3, ok, err := store.Record(ctx, settingsPath, doc2, doc3, "desktop", 10)
	if err != nil || !ok {
		t.Fatalf("索引损坏后再次 Record 应自动重建索引: %v", err)
	}
	list, err = store.List(settingsPath)
	if err != nil || len(list) != 1 || list[0].ID != e3.ID {
		t.Fatalf("重建索引后列表异常: %+v %v", list, err)
	}
}

func TestHistoryStoreConcurrentAccessAndLatestNoTOCTOU(t *testing.T) {
	ctx := context.Background()
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")
	baseDoc := unifiedFixture(t)

	// 预置若干快照，随后并发执行 Record/List/Latest/Load/Delete/Prune，验证 -race 无竞态且无 TOCTOU 撕裂。
	for i := 0; i < 4; i++ {
		next := baseDoc
		next.Schedules = []scheduler.Schedule{{ID: fmt.Sprintf("init-%d", i), Enabled: true, Time: "09:00", Timezone: "UTC"}}
		if _, _, err := store.Record(ctx, settingsPath, baseDoc, next, "init", 20); err != nil {
			t.Fatal(err)
		}
		baseDoc = next
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for g := 0; g < 4; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				before := unifiedFixture(t)
				before.Schedules = []scheduler.Schedule{{ID: fmt.Sprintf("before-%d-%d", g, i), Enabled: true, Time: "09:00", Timezone: "UTC"}}
				after := before
				after.Schedules = []scheduler.Schedule{{ID: fmt.Sprintf("after-%d-%d", g, i), Enabled: true, Time: "10:00", Timezone: "UTC"}}
				entry, ok, recErr := store.Record(ctx, settingsPath, before, after, "worker", 10)
				if recErr != nil {
					errCh <- fmt.Errorf("Record g=%d i=%d: %w", g, i, recErr)
					return
				}
				if ok && entry != nil && i%3 == 0 {
					if delErr := store.Delete(ctx, settingsPath, entry.ID); delErr != nil {
						errCh <- fmt.Errorf("Delete g=%d i=%d: %w", g, i, delErr)
						return
					}
				}
			}
		}()
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				snap, latErr := store.Latest(settingsPath)
				if latErr != nil {
					if model.CodeOf(latErr) == model.CodeNotFound {
						continue
					}
					errCh <- fmt.Errorf("Latest i=%d: %w", i, latErr)
					return
				}
				if snap.Entry.Revision != "" && revisionOf(snap.Raw) != snap.Entry.Revision {
					errCh <- fmt.Errorf("Latest 返回修订不匹配的撕裂快照: entry=%s raw=%s", snap.Entry.Revision, revisionOf(snap.Raw))
					return
				}
				items, listErr := store.List(settingsPath)
				if listErr != nil {
					errCh <- fmt.Errorf("List i=%d: %w", i, listErr)
					return
				}
				if len(items) > 0 {
					loaded, loadErr := store.Load(settingsPath, items[0].ID)
					if loadErr != nil && model.CodeOf(loadErr) != model.CodeNotFound {
						errCh <- fmt.Errorf("Load i=%d: %w", i, loadErr)
						return
					}
					if loadErr == nil && loaded.Entry.Revision != "" && revisionOf(loaded.Raw) != loaded.Entry.Revision {
						errCh <- fmt.Errorf("Load 返回修订不匹配的快照")
						return
					}
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 8; i++ {
			if _, pruneErr := store.Prune(ctx, settingsPath, 3); pruneErr != nil {
				errCh <- fmt.Errorf("Prune i=%d: %w", i, pruneErr)
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
}

func TestHistoryStoreIndexErrorsNotSwallowed(t *testing.T) {
	ctx := context.Background()
	configDir := historyRealTempDir(t)
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")
	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Desktop.Theme = "dark"
	entry, ok, err := store.Record(ctx, settingsPath, doc0, doc1, "desktop", 10)
	if err != nil || !ok {
		t.Fatalf("预置快照失败: %v", err)
	}
	bucketDir, err := store.HistoryDir(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(bucketDir, historyIndexName)
	snapPath := filepath.Join(bucketDir, entry.ID+".json")

	assertNotSwallowed := func(t *testing.T, wantCode model.ErrorCode) {
		t.Helper()
		if _, err := store.List(settingsPath); model.CodeOf(err) != wantCode {
			t.Fatalf("List 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		if _, err := store.Load(settingsPath, entry.ID); model.CodeOf(err) != wantCode {
			t.Fatalf("Load 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		if _, err := store.Latest(settingsPath); model.CodeOf(err) != wantCode {
			t.Fatalf("Latest 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		doc2 := doc1
		doc2.Desktop.Theme = "light"
		if _, _, err := store.Record(ctx, settingsPath, doc1, doc2, "desktop", 10); model.CodeOf(err) != wantCode {
			t.Fatalf("Record 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		if err := store.Delete(ctx, settingsPath, entry.ID); model.CodeOf(err) != wantCode {
			t.Fatalf("Delete 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		if _, err := store.Prune(ctx, settingsPath, 0); model.CodeOf(err) != wantCode {
			t.Fatalf("Prune 应上抛 %s，实际 %s (%v)", wantCode, model.CodeOf(err), err)
		}
		// 严禁伪装空列表或清扫历史快照。
		if _, err := os.Lstat(snapPath); err != nil {
			t.Fatalf("非损坏类错误不得删除已有快照: %v", err)
		}
	}

	origIndex, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("oversized_index", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("a"), model.MaxMessageBytes+1)
		if err := os.WriteFile(indexPath, oversized, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.WriteFile(indexPath, origIndex, 0o600) })
		assertNotSwallowed(t, model.CodeMessageTooLarge)
	})

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Run("symlink_index", func(t *testing.T) {
			victim := filepath.Join(historyRealTempDir(t), "real-index.json")
			if err := os.WriteFile(victim, origIndex, 0o600); err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(indexPath)
			if err := os.Symlink(victim, indexPath); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = os.Remove(indexPath)
				_ = os.WriteFile(indexPath, origIndex, 0o600)
			})
			assertNotSwallowed(t, model.CodePermissionDenied)
		})

		t.Run("hardlink_index", func(t *testing.T) {
			hardlink := filepath.Join(historyRealTempDir(t), "hardlink-index.json")
			if err := os.Link(indexPath, hardlink); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(hardlink) })
			assertNotSwallowed(t, model.CodePermissionDenied)
		})

		if os.Geteuid() != 0 {
			t.Run("unreadable_index", func(t *testing.T) {
				if err := os.Chmod(indexPath, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(indexPath, 0o600) })
				assertNotSwallowed(t, model.CodePermissionDenied)
			})
		}
	}
}

func TestHistoryStoreCorruptIndexRebuildsAndSweepsOnlyRegularSnapshots(t *testing.T) {
	ctx := context.Background()
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")
	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Desktop.Theme = "light"
	if _, _, err := store.Record(ctx, settingsPath, doc0, doc1, "desktop", 10); err != nil {
		t.Fatal(err)
	}
	bucketDir, err := store.HistoryDir(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	for name, payload := range map[string]string{
		"bad_json":    "{not-valid-json",
		"bad_version": `{"version":999,"settings_path":"","entries":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			orphanPath := filepath.Join(bucketDir, "snap-orphan-1.json")
			if err := os.WriteFile(orphanPath, []byte(`{"orphan":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(historyRealTempDir(t), "outside.json")
			if err := os.WriteFile(outside, []byte("keep-outside"), 0o600); err != nil {
				t.Fatal(err)
			}
			symlinkPath := filepath.Join(bucketDir, "snap-symlink-1.json")
			_ = os.Remove(symlinkPath)
			hasSymlink := true
			if err := os.Symlink(outside, symlinkPath); err != nil {
				// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时仅跳过软链断言；Windows CI 与 Unix 强制实跑。
				if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
					(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
					hasSymlink = false
					t.Logf("当前非 CI Windows 环境无创建符号链接权限，跳过软链断言: %v", err)
				} else {
					t.Fatalf("创建符号链接失败: %v", err)
				}
			} else {
				t.Cleanup(func() { _ = os.Remove(symlinkPath) })
			}

			subdirPath := filepath.Join(bucketDir, "snap-subdir-1.json")
			if err := os.MkdirAll(subdirPath, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(subdirPath) })

			notesPath := filepath.Join(bucketDir, "notes.txt")
			if err := os.WriteFile(notesPath, []byte("keep-notes"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(notesPath) })

			if err := os.WriteFile(filepath.Join(bucketDir, historyIndexName), []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			list, err := store.List(settingsPath)
			if err != nil || len(list) != 0 {
				t.Fatalf("索引损坏应容错返回空列表: list=%+v err=%v", list, err)
			}
			if _, err := os.Lstat(orphanPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("合法命名的孤儿普通快照应被清扫: err=%v", err)
			}
			if hasSymlink {
				if _, err := os.Lstat(symlinkPath); err != nil {
					t.Fatalf("清扫孤儿快照不得删除软链: %v", err)
				}
				if data, err := os.ReadFile(outside); err != nil || string(data) != "keep-outside" {
					t.Fatalf("软链目标文件不得受影响: data=%q err=%v", data, err)
				}
			}
			if _, err := os.Lstat(subdirPath); err != nil {
				t.Fatalf("清扫孤儿快照不得删除子目录: %v", err)
			}
			if _, err := os.Lstat(notesPath); err != nil {
				t.Fatalf("清扫孤儿快照不得删除无关文件: %v", err)
			}

			doc2 := doc1
			doc2.Desktop.Theme = "dark"
			rebuilt, ok, err := store.Record(ctx, settingsPath, doc1, doc2, "rebuild", 10)
			if err != nil || !ok {
				t.Fatalf("索引损坏后 Record 应重建索引: %v", err)
			}
			loaded, err := store.Load(settingsPath, rebuilt.ID)
			if err != nil || !reflect.DeepEqual(loaded.Document, doc1) {
				t.Fatalf("重建后快照读取不一致: err=%v", err)
			}
		})
	}
}

func TestHistoryStoreIndexEntryValidationAndRevisionCompat(t *testing.T) {
	configDir := historyRealTempDir(t)
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")
	doc0 := unifiedFixture(t)
	raw0, err := CanonicalEncode(doc0)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalHistoryTargetPath(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	bucketDir, err := ensurePrivateHistoryDir(configDir, historyPathHash(canonical))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	writeSnap := func(id string, data []byte) {
		if err := os.WriteFile(filepath.Join(bucketDir, id+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSnap("snap-zero-time", raw0)
	writeSnap("snap-legacy-norev", raw0)
	writeSnap("snap-trimmed", raw0)

	tamperedDoc := doc0
	if tamperedDoc.Desktop.Theme == "dark" {
		tamperedDoc.Desktop.Theme = "light"
	} else {
		tamperedDoc.Desktop.Theme = "dark"
	}
	tamperedRaw, err := CanonicalEncode(tamperedDoc)
	if err != nil {
		t.Fatal(err)
	}
	writeSnap("snap-tampered", tamperedRaw)

	idx := historyIndex{
		Version:      historyIndexVersion,
		SettingsPath: canonical,
		Entries: []historyIndexRecord{
			{ID: "snap-zero-time", CreatedAt: time.Time{}, Source: "cfg", Summary: "zero", Revision: revisionOf(raw0), File: "snap-zero-time.json"},
			{ID: "snap-legacy-norev", CreatedAt: now, Source: "  legacy  ", Summary: "   \t  ", Revision: "", File: "snap-legacy-norev.json"},
			{ID: "snap-trimmed", CreatedAt: now.Add(time.Second), Source: "  ", Summary: "  自定义摘要  ", Revision: revisionOf(raw0), File: "snap-trimmed.json"},
			{ID: "snap-tampered", CreatedAt: now.Add(2 * time.Second), Source: "cfg", Summary: "bad", Revision: revisionOf(raw0), File: "snap-tampered.json"},
		},
	}
	rawIdx, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bucketDir, historyIndexName), rawIdx, 0o600); err != nil {
		t.Fatal(err)
	}

	items, err := store.List(settingsPath)
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("零值 CreatedAt 应被过滤，预期 3 条，实际 %d: %+v", len(items), items)
	}
	if items[0].Summary != "更新配置文档" || items[0].Source != "legacy" {
		t.Fatalf("空白摘要兜底或来源裁剪错误: %+v", items[0])
	}
	if items[1].Summary != "自定义摘要" || items[1].Source != "settings" {
		t.Fatalf("摘要裁剪或空白来源兜底错误: %+v", items[1])
	}

	// 旧索引 Revision=="" 必须兼容放行。
	legacySnap, err := store.Load(settingsPath, "snap-legacy-norev")
	if err != nil || !reflect.DeepEqual(legacySnap.Document, doc0) {
		t.Fatalf("旧索引 Revision=\"\" 应兼容加载: err=%v", err)
	}
	// 被篡改的快照正文必须因 Revision 不匹配被拒绝。
	if _, err := store.Load(settingsPath, "snap-tampered"); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("篡改快照应报 CodeInvalidConfig: err=%v", err)
	}

	// Load 必须保留底层读取错误码（超限 / 权限拒绝 / 硬链），不得强转 CodeInvalidConfig。
	oversized := bytes.Repeat([]byte("x"), model.MaxMessageBytes+1)
	writeSnap("snap-trimmed", oversized)
	if _, err := store.Load(settingsPath, "snap-trimmed"); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超限快照应保留 CodeMessageTooLarge: got=%s err=%v", model.CodeOf(err), err)
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		writeSnap("snap-trimmed", raw0)
		hardlink := filepath.Join(historyRealTempDir(t), "snap-hardlink.json")
		if err := os.Link(filepath.Join(bucketDir, "snap-trimmed.json"), hardlink); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(hardlink) })
		if _, err := store.Load(settingsPath, "snap-trimmed"); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("硬链快照应保留 CodePermissionDenied: got=%s err=%v", model.CodeOf(err), err)
		}
		_ = os.Remove(hardlink)

		if os.Geteuid() != 0 {
			snapPath := filepath.Join(bucketDir, "snap-trimmed.json")
			if err := os.Chmod(snapPath, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(snapPath, 0o600) })
			if _, err := store.Load(settingsPath, "snap-trimmed"); model.CodeOf(err) != model.CodePermissionDenied {
				t.Fatalf("不可读快照应保留 CodePermissionDenied: got=%s err=%v", model.CodeOf(err), err)
			}
		}
	}
}

func TestSummarizeChangeEmptySliceNormalizationAndGenericHelper(t *testing.T) {
	before := NewDocument()
	before.Configuration.Displays = nil
	before.Configuration.InputSchemes = nil
	before.Configuration.Calibrations = nil
	before.Configuration.Targets = nil
	before.Configuration.Groups = nil
	before.Rules = nil
	before.Schedules = nil
	before.Desktop.Hotkeys = nil

	after := before
	after.Configuration.Displays = []model.Display{}
	after.Configuration.InputSchemes = []model.InputScheme{}
	after.Configuration.Calibrations = []config.CalibrationMetadata{}
	after.Configuration.Targets = []model.Target{}
	after.Configuration.Groups = []model.Group{}
	after.Rules = []automation.Rule{}
	after.Schedules = []scheduler.Schedule{}
	after.Desktop.Hotkeys = []HotkeyBinding{}

	if got := SummarizeChange(before, after); got != "更新配置文档" {
		t.Fatalf("nil 与空切片归一化后不应误报变更: got=%q", got)
	}

	r1 := automation.Rule{ID: "r1", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "a"}, Action: model.SwitchRequest{TargetID: "t1"}}
	r2 := automation.Rule{ID: "r2", Enabled: true, When: automation.Condition{Kind: model.EventCustom, Name: "b"}, Action: model.SwitchRequest{TargetID: "t1"}}
	s1 := scheduler.Schedule{ID: "s1", Enabled: true, Time: "09:00", Timezone: "UTC"}
	s2 := scheduler.Schedule{ID: "s2", Enabled: true, Time: "10:00", Timezone: "UTC"}

	if got := summarizeItemsChange([]automation.Rule{r1}, []automation.Rule{r1, r2}, func(r automation.Rule) string { return r.ID }, "事件规则"); got != "新增 1 条事件规则" {
		t.Fatalf("新增规则摘要错误: %q", got)
	}
	if got := summarizeItemsChange([]scheduler.Schedule{s1, s2}, []scheduler.Schedule{s1}, func(s scheduler.Schedule) string { return s.ID }, "定时日程"); got != "删除 1 条定时日程" {
		t.Fatalf("删除日程摘要错误: %q", got)
	}
	if got := summarizeItemsChange([]automation.Rule{r1, r2}, []automation.Rule{r2, r1}, func(r automation.Rule) string { return r.ID }, "事件规则"); got != "调整 2 条事件规则顺序" {
		t.Fatalf("重排规则摘要错误: %q", got)
	}
	s1Mod := s1
	s1Mod.Time = "11:00"
	if got := summarizeItemsChange([]scheduler.Schedule{s1}, []scheduler.Schedule{s1Mod}, func(s scheduler.Schedule) string { return s.ID }, "定时日程"); got != "更新 1 条定时日程" {
		t.Fatalf("修改日程摘要错误: %q", got)
	}
}

func TestHistoryStoreSecurityBaselineAndReadOnlyNoCreate(t *testing.T) {
	ctx := context.Background()
	configDir := historyRealTempDir(t)
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")

	// 1. 只读路径与 Delete/Prune 在目录缺失时严禁创建任何历史目录。
	if list, err := store.List(settingsPath); err != nil || len(list) != 0 {
		t.Fatalf("缺失目录 List 应返回空且无错: %+v %v", list, err)
	}
	if _, err := store.Load(settingsPath, "snap-missing-1"); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("缺失目录 Load 应返回 CodeNotFound: %v", err)
	}
	if _, err := store.Latest(settingsPath); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("缺失目录 Latest 应返回 CodeNotFound: %v", err)
	}
	if err := store.Delete(ctx, settingsPath, "snap-missing-1"); err != nil {
		t.Fatalf("缺失目录 Delete 应无错: %v", err)
	}
	if n, err := store.Prune(ctx, settingsPath, 5); err != nil || n != 0 {
		t.Fatalf("缺失目录 Prune 应返回 0 且无错: n=%d err=%v", n, err)
	}
	if _, err := os.Lstat(filepath.Join(configDir, "DisplayKVM")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("只读/缺失路径严禁创建 DisplayKVM 目录: err=%v", err)
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}

	// 2. 弱权限桶目录必须被拒绝且不得自动 chmod，错误信息不露宿主路径。
	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Desktop.Theme = "dark"
	if _, _, err := store.Record(ctx, settingsPath, doc0, doc1, "desktop", 10); err != nil {
		t.Fatal(err)
	}
	bucketDir, err := store.HistoryDir(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bucketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bucketDir, 0o700) })

	for name, op := range map[string]func() error{
		"List":   func() error { _, e := store.List(settingsPath); return e },
		"Load":   func() error { _, e := store.Load(settingsPath, "snap-any-1"); return e },
		"Latest": func() error { _, e := store.Latest(settingsPath); return e },
		"Record": func() error { _, _, e := store.Record(ctx, settingsPath, doc1, doc0, "desktop", 10); return e },
		"Delete": func() error { return store.Delete(ctx, settingsPath, "snap-any-1") },
		"Prune":  func() error { _, e := store.Prune(ctx, settingsPath, 1); return e },
	} {
		err := op()
		var verr *model.Error
		if !errors.As(err, &verr) || verr.Code != model.CodePermissionDenied {
			t.Fatalf("%s 对弱权限桶目录应返回 CodePermissionDenied: %v", name, err)
		}
		if strings.Contains(verr.Message, bucketDir) || strings.Contains(verr.Message, configDir) {
			t.Fatalf("%s 错误 Message 不得暴露宿主路径: %q", name, verr.Message)
		}
	}
	info, err := os.Lstat(bucketDir)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("不得自动 chmod 弱权限历史目录: info=%v err=%v", info, err)
	}

	// 3. 符号链接 ConfigDir 与不安全祖先必须被拒绝，且 cause 中 level >= 3（与私有目录 0..2 区分）。
	realTarget := filepath.Join(historyRealTempDir(t), "real-cfg")
	if err := os.Mkdir(realTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	linkCfg := filepath.Join(historyRealTempDir(t), "link-cfg")
	if err := os.Symlink(realTarget, linkCfg); err != nil {
		t.Fatal(err)
	}
	linkStore, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: linkCfg})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = linkStore.Record(ctx, settingsPath, doc0, doc1, "desktop", 10)
	var linkErr *model.Error
	if !errors.As(err, &linkErr) || linkErr.Code != model.CodePermissionDenied {
		t.Fatalf("软链 ConfigDir 应被拒绝: %v", err)
	}
	if strings.Contains(linkErr.Message, linkCfg) || strings.Contains(linkErr.Message, realTarget) {
		t.Fatalf("软链 ConfigDir 错误 Message 不得暴露宿主路径: %q", linkErr.Message)
	}
	if cause := errors.Unwrap(linkErr); cause == nil || !strings.Contains(cause.Error(), "level=3") {
		t.Fatalf("ConfigDir 拒绝 cause 应记录 level=3（与私有目录 0..2 区分）: %v", cause)
	}
	// 验证 verifyPrivateHistoryDirUnix 与 ensurePrivateHistoryDir 对 ConfigDir 父祖先均报 level=4。
	unsafeAncestorRoot := historyRealTempDir(t)
	unsafeAncestor := filepath.Join(unsafeAncestorRoot, "unsafe-ancestor")
	if err := os.Mkdir(unsafeAncestor, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafeAncestor, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unsafeAncestor, 0o700) })
	nestedCfg := filepath.Join(unsafeAncestor, "cfg")
	ancestorStore, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: nestedCfg})
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func() error{
		"List":   func() error { _, e := ancestorStore.List(settingsPath); return e },
		"Record": func() error { _, _, e := ancestorStore.Record(ctx, settingsPath, doc0, doc1, "desktop", 10); return e },
	} {
		opErr := op()
		var verr *model.Error
		if !errors.As(opErr, &verr) || verr.Code != model.CodePermissionDenied {
			t.Fatalf("%s 对不安全祖先应返回 CodePermissionDenied: %v", name, opErr)
		}
		if strings.Contains(verr.Message, unsafeAncestor) || strings.Contains(verr.Message, nestedCfg) {
			t.Fatalf("%s 错误 Message 不得暴露宿主路径: %q", name, verr.Message)
		}
		if cause := errors.Unwrap(verr); cause == nil || !strings.Contains(cause.Error(), "level=4") {
			t.Fatalf("%s 对 ConfigDir 父祖先拒绝 cause 应记录 level=4: %v", name, cause)
		}
	}

	// 4. 原子写目标为软链或硬链时必须拒绝且不篡改目标文件。
	safeDir := filepath.Join(historyRealTempDir(t), "safe-write")
	if err := os.Mkdir(safeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(historyRealTempDir(t), "victim.json")
	if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	symDst := filepath.Join(safeDir, "sym.json")
	if err := os.Symlink(victim, symDst); err != nil {
		t.Fatal(err)
	}
	if err := atomicWritePrivateFile(ctx, symDst, []byte("evil")); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("原子写软链目标应报 CodePermissionDenied: %v", err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "untouched" {
		t.Fatalf("软链目标不得被修改: %q", got)
	}
	hardDst := filepath.Join(safeDir, "hard.json")
	if err := os.Link(victim, hardDst); err != nil {
		t.Fatal(err)
	}
	if err := atomicWritePrivateFile(ctx, hardDst, []byte("evil")); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("原子写硬链目标应报 CodePermissionDenied: %v", err)
	}
}

func TestCanonicalHistoryTargetPathAndDarwinAPFSAliases(t *testing.T) {
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	root := historyRealTempDir(t)
	realParent := filepath.Join(root, "real-parent")
	if err := os.Mkdir(realParent, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. 未创建的中间子目录：创建前后桶键必须完全一致。
	uncreatedPath := filepath.Join(realParent, "nested", "deeper", "settings.json")
	dirBefore, err := store.HistoryDir(uncreatedPath)
	if err != nil {
		t.Fatalf("未建子目录桶键解析失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(uncreatedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	dirAfter, err := store.HistoryDir(uncreatedPath)
	if err != nil {
		t.Fatalf("创建后桶键解析失败: %v", err)
	}
	if dirBefore != dirAfter {
		t.Fatalf("未建目录创建前后桶键应稳定一致: before=%s after=%s", dirBefore, dirAfter)
	}

	// 2. 软链父目录 + 未建子目录稳定一致。
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		linkParent := filepath.Join(root, "link-parent")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatal(err)
		}
		viaLink, err := store.HistoryDir(filepath.Join(linkParent, "nested", "deeper", "settings.json"))
		if err != nil {
			t.Fatalf("软链父目录桶键解析失败: %v", err)
		}
		if viaLink != dirAfter {
			t.Fatalf("软链父目录与真实父目录桶键应一致: viaLink=%s real=%s", viaLink, dirAfter)
		}
		// 末级为软链时绝不跟随至目标桶键。
		otherTarget := filepath.Join(root, "other-settings.json")
		if err := os.WriteFile(otherTarget, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		leafLink := filepath.Join(realParent, "leaf-link.json")
		if err := os.Symlink(otherTarget, leafLink); err != nil {
			t.Fatal(err)
		}
		leafDir, err := store.HistoryDir(leafLink)
		if err != nil {
			t.Fatal(err)
		}
		otherDir, err := store.HistoryDir(otherTarget)
		if err != nil {
			t.Fatal(err)
		}
		if leafDir == otherDir {
			t.Fatalf("末级软链不得被解引用至目标文件桶键: %s", leafDir)
		}

		// 3. Darwin APFS 零依赖大小写折叠（不写失真的非软链 NFC/NFD 断言）。
		if runtime.GOOS == "darwin" {
			lowerKey, err := store.HistoryDir(filepath.Join(realParent, "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			upperKey, err := store.HistoryDir(filepath.Join(strings.ToUpper(realParent), "SETTINGS.JSON"))
			if err != nil {
				t.Fatal(err)
			}
			if lowerKey != upperKey {
				t.Fatalf("Darwin 大小写别名应折叠为同一桶键: lower=%s upper=%s", lowerKey, upperKey)
			}
		}

		// 4. 失效软链父目录、软链循环、不可读祖先均须显式上抛错误不得吞掉。
		danglingParent := filepath.Join(root, "dangling-parent")
		if err := os.Symlink(filepath.Join(root, "nonexistent-target"), danglingParent); err != nil {
			t.Fatal(err)
		}
		if _, err := store.HistoryDir(filepath.Join(danglingParent, "sub", "settings.json")); model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("失效软链父目录应报 CodePermissionDenied: %v", err)
		}

		loopA := filepath.Join(root, "loop-a")
		loopB := filepath.Join(root, "loop-b")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}
		if _, err := store.HistoryDir(filepath.Join(loopA, "settings.json")); model.CodeOf(err) == "" {
			t.Fatalf("软链循环父目录应返回 *model.Error: %v", err)
		}

		if os.Geteuid() != 0 {
			lockedParent := filepath.Join(root, "locked-parent")
			if err := os.Mkdir(lockedParent, 0o700); err != nil {
				t.Fatal(err)
			}
			sub := filepath.Join(lockedParent, "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(lockedParent, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o700) })
			if _, err := store.HistoryDir(filepath.Join(sub, "settings.json")); model.CodeOf(err) != model.CodePermissionDenied {
				t.Fatalf("不可读父目录应报 CodePermissionDenied: %v", err)
			}
		}
	}

	// 5. 父路径为普通文件时必须报 CodePermissionDenied 且 Message 不露宿主路径。
	regularParent := filepath.Join(root, "parent-is-file")
	if err := os.WriteFile(regularParent, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, fileParentErr := store.HistoryDir(filepath.Join(regularParent, "settings.json"))
	var fpErr *model.Error
	if !errors.As(fileParentErr, &fpErr) || fpErr.Code != model.CodePermissionDenied {
		t.Fatalf("父路径为普通文件应报 CodePermissionDenied: %v", fileParentErr)
	}
	if strings.Contains(fpErr.Message, root) || strings.Contains(fpErr.Message, regularParent) {
		t.Fatalf("父路径为普通文件错误 Message 不得暴露宿主路径: %q", fpErr.Message)
	}
	if errors.Unwrap(fpErr) == nil {
		t.Fatalf("父路径为普通文件应保留进程内 cause: %v", fileParentErr)
	}

	// 6. 空路径与控制字符拒绝。
	for _, bad := range []string{"", "   ", filepath.Join(root, "a\x00b.json"), filepath.Join(root, "a\nb.json")} {
		if _, err := store.HistoryDir(bad); model.CodeOf(err) != model.CodeInvalidRequest {
			t.Fatalf("非法路径 %q 应报 CodeInvalidRequest: %v", bad, err)
		}
	}
}

func TestHistoryStoreRecordZeroMaxStepsSingleCanonicalization(t *testing.T) {
	ctx := context.Background()
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: historyRealTempDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")

	origFn := canonicalHistoryPlatformPathFn
	t.Cleanup(func() { canonicalHistoryPlatformPathFn = origFn })

	const sentinelKey = `\\?\VOLUME{TEST}\displaykvm\settings.json`
	calls := 0
	rejectRepeat := false
	canonicalHistoryPlatformPathFn = func(canonical string) (string, error) {
		calls++
		if rejectRepeat && calls > 1 {
			return "", model.NewError(model.CodeUnsupportedOperation, "严禁二次规范化", nil)
		}
		return sentinelKey, nil
	}

	doc0 := unifiedFixture(t)
	doc1 := doc0
	doc1.Desktop.Theme = "dark"
	if _, recorded, err := store.Record(ctx, settingsPath, doc0, doc1, "desktop", 10); err != nil || !recorded {
		t.Fatalf("预置快照失败: recorded=%v err=%v", recorded, err)
	}

	// 断言 Record(..., maxSteps=0) 仅调用规范化钩子 1 次，且不将 Windows 风格规范键回灌。
	calls = 0
	rejectRepeat = true
	doc2 := doc1
	doc2.Desktop.Language = "en"
	if entry, recorded, err := store.Record(ctx, settingsPath, doc1, doc2, "desktop", 0); err != nil || recorded || entry != nil {
		t.Fatalf("Record(maxSteps=0) 应清空历史且不报错: entry=%+v recorded=%v err=%v", entry, recorded, err)
	}
	if calls != 1 {
		t.Fatalf("Record(maxSteps=0) 应仅触发 1 次规范化，实际 %d 次", calls)
	}

	rejectRepeat = false
	items, err := store.List(settingsPath)
	if err != nil || len(items) != 0 {
		t.Fatalf("Record(maxSteps=0) 后历史列表应已清空: items=%+v err=%v", items, err)
	}
}

func TestHistoryStoreCrossProcessLockConcurrencyAndReadOnlyNoCreate(t *testing.T) {
	ctx := context.Background()
	configDir := historyRealTempDir(t)
	settingsPath := filepath.Join(historyRealTempDir(t), "settings.json")

	storeA, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}
	storeB, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir})
	if err != nil {
		t.Fatal(err)
	}

	baseDoc := unifiedFixture(t)
	// 1. 双 HistoryStore 实例并发 Record/List/Delete/Prune（-race 下零损坏、零丢失索引格式）。
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			store := storeA
			if id%2 == 1 {
				store = storeB
			}
			for i := 0; i < 6; i++ {
				before := baseDoc
				after := baseDoc
				if (id+i)%2 == 0 {
					after.Desktop.Theme = "dark"
				} else {
					after.Desktop.Language = "en"
				}
				entry, recorded, recErr := store.Record(ctx, settingsPath, before, after, fmt.Sprintf("worker-%d", id), 10)
				if recErr != nil {
					errCh <- recErr
					return
				}
				if _, listErr := store.List(settingsPath); listErr != nil {
					errCh <- listErr
					return
				}
				if recorded && entry != nil && i == 2 {
					if delErr := store.Delete(ctx, settingsPath, entry.ID); delErr != nil {
						errCh <- delErr
						return
					}
				}
				if i == 5 {
					if _, pruneErr := store.Prune(ctx, settingsPath, 5); pruneErr != nil {
						errCh <- pruneErr
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("双实例并发操作历史仓库失败: %v", e)
	}

	bucketDir, err := storeA.HistoryDir(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(bucketDir, historyLockName)
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf("写操作后应存在跨进程锁文件 %s: %v", lockPath, err)
	}

	// 2. 移除 .history.lock 后模拟“已有只读桶无锁文件”，List/Load/Latest 成功且零创建 .history.lock。
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	items, err := storeA.List(settingsPath)
	if err != nil || len(items) == 0 {
		t.Fatalf("无锁文件只读 List 应成功: items=%+v err=%v", items, err)
	}
	if _, err := storeA.Load(settingsPath, items[0].ID); err != nil {
		t.Fatalf("无锁文件只读 Load 应成功: %v", err)
	}
	if _, err := storeA.Latest(settingsPath); err != nil {
		t.Fatalf("无锁文件只读 Latest 应成功: %v", err)
	}
	if _, err := os.Lstat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("只读方法 List/Load/Latest 不得创建 .history.lock: err=%v", err)
	}

	// 3. 索引损坏清扫孤儿快照时仅清 *.json，绝不误删 .history.lock。
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	orphanPath := filepath.Join(bucketDir, "snap-1700000000000-abcdef123456.json")
	if err := os.WriteFile(orphanPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bucketDir, historyIndexName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if swept, err := storeA.List(settingsPath); err != nil || len(swept) != 0 {
		t.Fatalf("损坏索引重建 List 应成功并返回空: items=%+v err=%v", swept, err)
	}
	if _, err := os.Lstat(orphanPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("孤儿 *.json 快照应已被清扫: err=%v", err)
	}
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf(".history.lock 不得被孤儿清扫误删: %v", err)
	}

	// 4. 锁持续繁忙且 ctx 已取消时应在 <50ms 内快速返回 context.Canceled。
	origTryLock := tryLockHistoryFileFn
	t.Cleanup(func() { tryLockHistoryFileFn = origTryLock })
	tryLockHistoryFileFn = func(_, _, _ string, _ bool) (func(), bool, error) {
		return nil, true, nil
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	docDark := baseDoc
	docDark.Desktop.Theme = "dark"
	_, _, lockErr := storeA.Record(canceledCtx, settingsPath, baseDoc, docDark, "cancel-test", 10)
	elapsed := time.Since(start)
	if !errors.Is(lockErr, context.Canceled) {
		t.Fatalf("已取消 ctx 应返回 context.Canceled: got=%v", lockErr)
	}
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("已取消 ctx 应在 <50ms 内返回，实际 %v", elapsed)
	}

	// 5. 持锁繁忙时通过退避等待，锁释放后可正常返回。
	var attempts int
	tryLockHistoryFileFn = func(c, h, b string, cr bool) (func(), bool, error) {
		attempts++
		if attempts < 3 {
			return nil, true, nil
		}
		return origTryLock(c, h, b, cr)
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if _, recorded, err := storeA.Record(waitCtx, settingsPath, baseDoc, docDark, "retry-test", 10); err != nil || !recorded {
		t.Fatalf("退避重试后应成功加锁并记录快照: recorded=%v attempts=%d err=%v", recorded, attempts, err)
	}
	if attempts < 3 {
		t.Fatalf("应触发退避重试: attempts=%d", attempts)
	}
}
