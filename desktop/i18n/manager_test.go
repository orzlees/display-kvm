package i18n

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
)

func TestI18nPreferenceAndSystemPriority(t *testing.T) {
	for _, tc := range []struct {
		name, preference string
		preferred        []string
		locale           string
	}{
		{"默认回退", "system", nil, "en"},
		{"中文覆盖", "zh-CN", []string{"en-US"}, "zh-CN"},
		{"英文覆盖", "en", []string{"zh-TW"}, "en"},
		{"跳过不支持语言", "system", []string{"fr-FR", "zh-Hant-TW", "en"}, "zh-CN"},
		{"优先英文", "system", []string{"en-GB", "zh-CN"}, "en"},
		{"系统下划线及大小写", "system", []string{"ZH_CN.UTF-8"}, "zh-CN"},
		{"系统不支持", "system", []string{"ja-JP", "de-DE"}, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := New(tc.preference, tc.preferred)
			if err != nil {
				t.Fatal(err)
			}
			catalog := manager.Snapshot()
			if catalog.Preference != tc.preference || catalog.Locale != tc.locale || catalog.Revision == 0 || len(catalog.Messages) == 0 {
				t.Fatalf("语言解析或词典缺失: %+v", catalog)
			}
		})
	}
	for _, invalid := range []string{"", "zh", "EN", "fr", " system "} {
		if _, err := New(invalid, nil); err == nil {
			t.Errorf("非法偏好应拒绝: %q", invalid)
		}
	}
}

func TestI18nSnapshotsAndInstancesAreIndependent(t *testing.T) {
	preferred := []string{"zh-CN"}
	first, err := New("system", preferred)
	if err != nil {
		t.Fatal(err)
	}
	second, err := New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	preferred[0] = "en"
	before := first.Snapshot()
	for key := range before.Messages {
		before.Messages[key] = "被外部覆盖"
		break
	}
	before.Messages["outside"] = "outside"
	if err := second.SetPreference("zh-CN"); err != nil {
		t.Fatal(err)
	}
	after := first.Snapshot()
	if after.Locale != "zh-CN" || after.Preference != "system" || after.Revision != before.Revision || after.Messages["outside"] != "" {
		t.Fatal("实例、系统语言输入或快照消息表被外部改写")
	}
	for _, text := range after.Messages {
		if text == "被外部覆盖" {
			t.Fatal("快照消息表不是独立副本")
		}
	}
}

func TestI18nRevisionAndCoalescedChanges(t *testing.T) {
	manager, err := New("system", nil)
	if err != nil {
		t.Fatal(err)
	}
	before := manager.Snapshot()
	if err := manager.SetPreference("en"); err != nil {
		t.Fatal(err)
	}
	// system与en虽解析为相同语言，偏好本身仍是可见状态，必须同步推进版本。
	after := manager.Snapshot()
	if after.Preference != "en" || after.Revision != before.Revision+1 {
		t.Fatal("更新返回前未同步提交偏好与版本")
	}
	select {
	case <-manager.Changes():
	default:
		t.Fatal("缺少语言变更通知")
	}
	for _, preference := range []string{"en", "invalid"} {
		err := manager.SetPreference(preference)
		if (preference == "invalid") != (err != nil) {
			t.Fatal("偏好校验不正确")
		}
	}
	if manager.Snapshot().Revision != after.Revision {
		t.Fatal("无变化或非法偏好推进了版本")
	}
	select {
	case <-manager.Changes():
		t.Fatal("无变化或非法偏好不应通知")
	default:
	}
	for _, preference := range []string{"zh-CN", "en", "system"} {
		if err := manager.SetPreference(preference); err != nil {
			t.Fatal(err)
		}
	}
	if got := manager.Snapshot(); got.Preference != "system" || got.Revision != after.Revision+3 {
		t.Fatal("未消费通知阻塞了同步状态更新")
	}
}

func TestI18nConcurrentPreferenceAndSnapshot(t *testing.T) {
	manager, err := New("system", []string{"zh-CN"})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	failures := make(chan string, 8)
	for worker := 0; worker < 8; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			for index := 0; index < 80; index++ {
				if err := manager.SetPreference([]string{"system", "zh-CN", "en"}[(worker+index)%3]); err != nil {
					failures <- err.Error()
					return
				}
				catalog := manager.Snapshot()
				if catalog.Locale != "en" && catalog.Locale != "zh-CN" || catalog.Preference == "en" && catalog.Locale != "en" || catalog.Preference != "en" && catalog.Locale != "zh-CN" {
					failures <- fmt.Sprintf("非原子语言快照: %+v", catalog)
					return
				}
				catalog.Messages["outside"] = "outside"
			}
		}(worker)
	}
	group.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
	if manager.Snapshot().Messages["outside"] != "" {
		t.Fatal("并发快照改写共享消息表")
	}
}

func TestI18nTextUsesLiteralSinglePassTokens(t *testing.T) {
	catalog := Catalog{Messages: map[string]string{"message": "Hello {name}; {missing}; {name}; {script}"}}
	values := map[string]string{"name": "{script}", "script": "<script>$1</script>"}
	if got := catalog.Text("message", values); got != "Hello {script}; {missing}; {script}; <script>$1</script>" {
		t.Fatalf("插值不能递归解释参数或运行模板: %q", got)
	}
	if values["name"] != "{script}" || len(values) != 2 || catalog.Messages["message"] != "Hello {name}; {missing}; {name}; {script}" {
		t.Fatal("插值修改调用方值或词典")
	}
	if catalog.Text("missing.key", values) != "missing.key" || catalog.Text("", nil) != "" {
		t.Fatal("缺失消息键必须保留可诊断标识")
	}
}

func extractPlaceholderNames(text string) []string {
	var names []string
	seen := make(map[string]struct{})
	rest := text
	for len(rest) > 0 {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			break
		}
		rest = rest[start+1:]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			break
		}
		name := rest[:end]
		if name != "" && !strings.ContainsAny(name, " \t\r\n{}") {
			if _, ok := seen[name]; !ok {
				seen[name] = struct{}{}
				names = append(names, name)
			}
		}
		rest = rest[end+1:]
	}
	sort.Strings(names)
	return names
}

func TestLocaleCatalogKeysAreSymmetricAndComplete(t *testing.T) {
	zhMgr, err := New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	enMgr, err := New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	zh := zhMgr.Snapshot().Messages
	en := enMgr.Snapshot().Messages

	var missingInEn []string
	for key, zhVal := range zh {
		if strings.TrimSpace(zhVal) == "" {
			t.Errorf("zh-CN 存在空词条: %s", key)
		}
		enVal, ok := en[key]
		if !ok {
			missingInEn = append(missingInEn, key)
			continue
		}
		zhPlaceholders := extractPlaceholderNames(zhVal)
		enPlaceholders := extractPlaceholderNames(enVal)
		if strings.Join(zhPlaceholders, ",") != strings.Join(enPlaceholders, ",") {
			t.Errorf("词条 %s 插值占位符不一致: zh-CN=%v en=%v", key, zhPlaceholders, enPlaceholders)
		}
	}

	var missingInZh []string
	for key, enVal := range en {
		if strings.TrimSpace(enVal) == "" {
			t.Errorf("en 存在空词条: %s", key)
		}
		if _, ok := zh[key]; !ok {
			missingInZh = append(missingInZh, key)
		}
	}

	sort.Strings(missingInEn)
	sort.Strings(missingInZh)
	if len(missingInEn) > 0 {
		t.Errorf("en.json 缺失 %d 个键: %v", len(missingInEn), missingInEn)
	}
	if len(missingInZh) > 0 {
		t.Errorf("zh-CN.json 缺失 %d 个键: %v", len(missingInZh), missingInZh)
	}

	// 校验前置预留的日志目录对话框及关键交互双语键已补全
	for _, requiredKey := range []string{
		"host.dialog.open.log_dir.title",
		"host.dialog.open.log_dir.message",
		"guard.unsaved.stay",
		"settings.ui.tool_path_windows_hint",
	} {
		if strings.TrimSpace(zh[requiredKey]) == "" || strings.TrimSpace(en[requiredKey]) == "" {
			t.Errorf("必须补全双语键 %s: zh=%q en=%q", requiredKey, zh[requiredKey], en[requiredKey])
		}
	}
}

func TestI18nSubscribeChangesMulticastAndIdempotentCancel(t *testing.T) {
	manager, err := New("system", []string{"zh-CN"})
	if err != nil {
		t.Fatal(err)
	}
	sub1, cancel1 := manager.SubscribeChanges()
	defer cancel1()
	sub2, cancel2 := manager.SubscribeChanges()
	defer cancel2()
	legacy := manager.Changes()

	// 1. 首次切换：原有 Changes() 与全部活跃订阅者均须收到通知。
	if err := manager.SetPreference("en"); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]<-chan struct{}{"legacy": legacy, "sub1": sub1, "sub2": sub2} {
		select {
		case <-ch:
		default:
			t.Fatalf("%s 未收到首次语言变更通知", name)
		}
	}

	// 2. 幂等重复取消 sub1 不得 panic 且不得关闭通道，后续变更不再向 sub1 投递。
	cancel1()
	cancel1()
	select {
	case _, ok := <-sub1:
		if !ok {
			t.Fatal("取消订阅不得关闭订阅通道")
		}
		t.Fatal("取消后不应产生额外通知")
	default:
	}

	if err := manager.SetPreference("zh-CN"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-sub1:
		if !ok {
			t.Fatal("已取消订阅通道被意外关闭")
		}
		t.Fatal("已取消订阅者不应继续收到变更通知")
	default:
	}
	for name, ch := range map[string]<-chan struct{}{"legacy": legacy, "sub2": sub2} {
		select {
		case <-ch:
		default:
			t.Fatalf("活跃订阅者 %s 在其他订阅取消后未收到通知", name)
		}
	}

	// 3. 并发高频订阅/重复取消/切换语言，-race 下无数据竞争或死锁。
	var wg sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			prefs := []string{"system", "zh-CN", "en"}
			for i := 0; i < 60; i++ {
				ch, cancel := manager.SubscribeChanges()
				_ = manager.SetPreference(prefs[(id+i)%len(prefs)])
				select {
				case <-ch:
				default:
				}
				cancel()
				cancel()
			}
		}(worker)
	}
	wg.Wait()
}
