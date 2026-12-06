package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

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
	configDir := t.TempDir()
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: configDir, Now: clock})
	if err != nil {
		t.Fatal(err)
	}

	settingsPathA := filepath.Join(t.TempDir(), "settings.json")
	settingsPathB := filepath.Join(t.TempDir(), "other-settings.json")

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
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(t.TempDir(), "settings.json")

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
	store, err := NewHistoryStore(HistoryStoreOptions{ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(t.TempDir(), "settings.json")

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
