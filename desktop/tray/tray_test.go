package tray

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type fakeClient struct {
	mu       sync.Mutex
	cfg      config.Config
	devices  []model.Device
	enums    int
	switches []model.SwitchRequest
}

func (f *fakeClient) Configuration() (config.Config, error) { return f.cfg, nil }
func (f *fakeClient) Enumerate(context.Context) ([]model.Device, error) {
	f.mu.Lock()
	f.enums++
	f.mu.Unlock()
	return f.devices, nil
}
func (f *fakeClient) Switch(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
	f.mu.Lock()
	f.switches = append(f.switches, req)
	f.mu.Unlock()
	return model.SwitchResult{RequestID: req.ID, Displays: []model.DisplayResult{{DisplayID: "d1", State: model.StateConfirmed}}}, nil
}

func connectedService(t *testing.T, withGroups bool) (*app.Service, *fakeClient) {
	t.Helper()
	lang, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{ID: "d1", Name: "主屏", Binding: &model.Binding{Path: "path-d1"}},
			{ID: "d2", Name: "副屏", Binding: &model.Binding{Path: "path-d2"}},
		},
		InputSchemes: []model.InputScheme{
			{ID: "dp1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15},
			{ID: "hdmi1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
		},
		Targets: []model.Target{
			{ID: "mac", Name: "Mac Studio", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "dp1"}, {DisplayID: "d2", SchemeID: "dp1"}}},
			{ID: "win", Name: "Windows PC", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "hdmi1"}}},
		},
	}
	if withGroups {
		cfg.Groups = []model.Group{
			{ID: "desk", Name: "双屏工作台", DisplayIDs: []model.DisplayID{"d1", "d2"}},
		}
	}
	fc := &fakeClient{
		cfg: cfg,
		devices: []model.Device{
			{BackendID: "b1", Identity: model.IdentityHints{Path: "path-d1"}},
			{BackendID: "b2", Identity: model.IdentityHints{Path: "path-d2"}},
		},
	}
	svc := app.NewWithLanguage(func() (app.Client, error) { return fc, nil }, lang)
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return svc, fc
}

func findEntry(entries []Entry, kind, label string) (Entry, bool) {
	for _, e := range entries {
		if e.Kind == kind && (label == "" || e.Label == label) {
			return e, true
		}
	}
	return Entry{}, false
}

func TestGroupedTrayMenuStructureAndActions(t *testing.T) {
	svc, fc := connectedService(t, true)
	shown, quit, settingsOpened := 0, 0, 0
	ctrl := NewWithLanguage(svc, func() { shown++ }, func() { quit++ }, svc.Language())
	ctrl.SetStartupAction(func() { settingsOpened++ })

	menu := ctrl.Menu()
	if len(menu) == 0 || menu[0].Kind != "status" || menu[0].Enabled {
		t.Fatalf("托盘菜单首项必须为禁用的状态头：%+v", menu)
	}

	// 顶层快速项优先展示可用的屏组切屏
	quickFound := false
	for _, e := range menu {
		if e.Kind == "switch" && e.Selection.Kind == "group" && e.Selection.TargetID == "mac" && e.Enabled {
			quickFound = true
		}
	}
	if !quickFound {
		t.Fatalf("顶层快速切屏应包含可用的屏组切屏项：%+v", menu)
	}

	// 「屏组」子菜单 -> 双屏工作台 -> Mac Studio（可用） & Windows PC（因 d2 未映射而不可用）
	groupsSub, ok := findEntry(menu, "submenu", "屏组")
	if !ok || len(groupsSub.Children) != 1 || groupsSub.Children[0].Label != "双屏工作台" {
		t.Fatalf("缺少「屏组」分层子菜单：%+v", groupsSub)
	}
	groupTargets := groupsSub.Children[0].Children
	if len(groupTargets) != 2 || !groupTargets[0].Enabled || groupTargets[1].Enabled {
		t.Fatalf("屏组子菜单目标可用性投影错误：%+v", groupTargets)
	}

	// 「显示器」子菜单 -> 主屏 / 副屏 -> 目标动作
	displaysSub, ok := findEntry(menu, "submenu", "显示器")
	if !ok || len(displaysSub.Children) != 2 {
		t.Fatalf("缺少「显示器」分层子菜单：%+v", displaysSub)
	}
	if len(displaysSub.Children[0].Children) != 2 || len(displaysSub.Children[1].Children) != 2 {
		t.Fatalf("每台显示器子菜单应列出目标主机动作：%+v", displaysSub.Children)
	}

	// 已连接时展示刷新动作并可正常执行 Refresh
	refreshItem, ok := findEntry(menu, "refresh", "")
	if !ok || !refreshItem.Enabled {
		t.Fatalf("已连接状态应提供可用刷新项：%+v", menu)
	}
	beforeEnums := fc.enums
	if err := ctrl.Activate(context.Background(), refreshItem); err != nil {
		t.Fatalf("执行托盘刷新失败：%v", err)
	}
	if fc.enums <= beforeEnums {
		t.Fatal("托盘刷新动作必须调用服务刷新显示器")
	}

	// 校验主窗口、设置、退出与拒绝非动作项
	if err := ctrl.Activate(context.Background(), Entry{Kind: "show"}); err != nil || shown != 1 {
		t.Fatalf("打开主窗口动作失败：shown=%d err=%v", shown, err)
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "startup"}); err != nil || settingsOpened != 1 {
		t.Fatalf("打开设置动作失败：opened=%d err=%v", settingsOpened, err)
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "quit"}); err != nil || quit != 1 {
		t.Fatalf("退出动作失败：quit=%d err=%v", quit, err)
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "submenu"}); err == nil {
		t.Fatal("非叶节点 submenu 不得被当作可执行动作")
	}

	// 切换语言后分组子菜单标题同步翻译
	if err := svc.Language().SetPreference("en"); err != nil {
		t.Fatal(err)
	}
	enMenu := ctrl.Menu()
	if _, ok := findEntry(enMenu, "submenu", "Display groups"); !ok {
		t.Fatalf("切至英文后屏组子菜单标题未更新：%+v", enMenu)
	}
	if _, ok := findEntry(enMenu, "submenu", "Displays"); !ok {
		t.Fatalf("切至英文后显示器子菜单标题未更新：%+v", enMenu)
	}
}

func TestGroupedTrayMenuFallbackQuickDisplaysAndOfflineSafety(t *testing.T) {
	svc, _ := connectedService(t, false)
	ctrl := NewWithLanguage(svc, nil, nil, svc.Language())
	menu := ctrl.Menu()

	quickDisplay := 0
	for _, e := range menu {
		if e.Kind == "switch" && e.Selection.Kind == "display" && e.Enabled {
			quickDisplay++
		}
	}
	if quickDisplay == 0 || quickDisplay > 4 {
		t.Fatalf("无屏组时顶层快速切屏应回退展示1~4个可用单屏项：got=%d", quickDisplay)
	}
	if _, hasGroups := findEntry(menu, "submenu", "屏组"); hasGroups {
		t.Fatal("未配置屏组时不应显示空的屏组子菜单")
	}

	// 离线/无服务控制器构造 Menu 和 Entries 均不崩溃
	offline := New(nil, nil, nil)
	if len(offline.Menu()) == 0 || len(offline.Entries()) == 0 {
		t.Fatal("离线托盘控制器必须安全返回基础菜单项")
	}
}

func TestTrayDaemonStartStopMenuEntriesAndActions(t *testing.T) {
	t.Run("在线态在刷新下方显示停止后台服务并可执行", func(t *testing.T) {
		svc, _ := connectedService(t, false)
		ctrl := NewWithLanguage(svc, nil, nil, svc.Language())
		started, stopped := 0, 0
		ctrl.SetDaemonActions(
			func(context.Context) error { started++; return nil },
			func(context.Context) error { stopped++; return nil },
		)

		menu := ctrl.Menu()
		refreshIdx, stopIdx := -1, -1
		for i, e := range menu {
			if e.Kind == "refresh" {
				refreshIdx = i
			}
			if e.Kind == "stop_daemon" {
				stopIdx = i
			}
			if e.Kind == "start_daemon" {
				t.Fatalf("在线态菜单不应出现启动后台服务项：%+v", menu)
			}
		}
		if refreshIdx < 0 || stopIdx != refreshIdx+1 {
			t.Fatalf("在线态停止后台服务必须紧跟在刷新项下方：refreshIdx=%d stopIdx=%d menu=%+v", refreshIdx, stopIdx, menu)
		}
		if !menu[stopIdx].Enabled || menu[stopIdx].Label == "" || menu[stopIdx].Label == "tray.stop_daemon" {
			t.Fatalf("停止后台服务项应启用且具备有效文案（含中文回退）：%+v", menu[stopIdx])
		}
		if err := ctrl.Activate(context.Background(), menu[stopIdx]); err != nil || stopped != 1 || started != 0 {
			t.Fatalf("激活停止后台服务失败：started=%d stopped=%d err=%v", started, stopped, err)
		}
	})

	t.Run("离线态在重新连接上方显示启动后台服务并可执行", func(t *testing.T) {
		lang, err := i18n.New("zh-CN", nil)
		if err != nil {
			t.Fatal(err)
		}
		svc := app.NewWithLanguage(nil, lang)
		defer svc.Close()
		ctrl := NewWithLanguage(svc, nil, nil, lang)
		started, stopped := 0, 0
		ctrl.SetDaemonActions(
			func(context.Context) error { started++; return nil },
			func(context.Context) error { stopped++; return nil },
		)

		menu := ctrl.Menu()
		startIdx, connectIdx := -1, -1
		for i, e := range menu {
			if e.Kind == "start_daemon" {
				startIdx = i
			}
			if e.Kind == "connect" {
				connectIdx = i
			}
			if e.Kind == "stop_daemon" {
				t.Fatalf("离线态菜单不应出现停止后台服务项：%+v", menu)
			}
		}
		if connectIdx < 0 || startIdx != connectIdx-1 {
			t.Fatalf("离线态启动后台服务必须紧贴在重新连接后台上方：startIdx=%d connectIdx=%d menu=%+v", startIdx, connectIdx, menu)
		}
		if !menu[startIdx].Enabled || menu[startIdx].Label == "" || menu[startIdx].Label == "tray.start_daemon" {
			t.Fatalf("启动后台服务项应启用且具备有效文案（含中文回退）：%+v", menu[startIdx])
		}
		if err := ctrl.Activate(context.Background(), menu[startIdx]); err != nil || started != 1 || stopped != 0 {
			t.Fatalf("激活启动后台服务失败：started=%d stopped=%d err=%v", started, stopped, err)
		}

		// 未注入回调时直接激活返回错误。
		unwired := NewWithLanguage(svc, nil, nil, lang)
		if err := unwired.Activate(context.Background(), Entry{Kind: "start_daemon"}); err == nil {
			t.Fatal("未注入 startDaemon 时不应静默成功")
		}
		if err := unwired.Activate(context.Background(), Entry{Kind: "stop_daemon"}); err == nil {
			t.Fatal("未注入 stopDaemon 时不应静默成功")
		}
	})
}

type trayLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []slog.Record
}

func (h *trayLogHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.min }
func (h *trayLogHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, rec.Clone())
	h.mu.Unlock()
	return nil
}
func (h *trayLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *trayLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *trayLogHandler) snapshot() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]slog.Record, len(h.records))
	copy(out, h.records)
	return out
}

// TestTrayActivateStructuredLoggingLevels 验证托盘动作日志分级：
// 默认 warn 级别下常规 show/refresh/quit 零噪音；失败路径输出结构化 slog.Warn。
func TestTrayActivateStructuredLoggingLevels(t *testing.T) {
	handler := &trayLogHandler{min: slog.LevelWarn}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	svc, _ := connectedService(t, false)
	ctrl := NewWithLanguage(svc, func() {}, func() {}, svc.Language())
	ctrl.SetDaemonActions(func(context.Context) error {
		return errors.New("start daemon failed")
	}, nil)

	if err := ctrl.Activate(context.Background(), Entry{Kind: "show"}); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "refresh"}); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "quit"}); err != nil {
		t.Fatal(err)
	}
	if got := len(handler.snapshot()); got != 0 {
		t.Fatalf("默认 warn 级别下常规托盘动作不应产生日志噪音，实际=%d", got)
	}

	if err := ctrl.Activate(context.Background(), Entry{Kind: "start_daemon"}); err == nil {
		t.Fatal("start_daemon 失败应返回错误")
	}
	if err := ctrl.Activate(context.Background(), Entry{Kind: "unknown_kind"}); err == nil {
		t.Fatal("未知托盘动作应返回错误")
	}

	recs := handler.snapshot()
	if len(recs) != 2 {
		t.Fatalf("期望 2 条托盘失败 Warn 日志，实际=%d", len(recs))
	}
	for _, r := range recs {
		if r.Level != slog.LevelWarn || !strings.Contains(r.Message, "系统托盘动作执行失败") {
			t.Fatalf("托盘失败日志级别或消息不符: level=%v msg=%q", r.Level, r.Message)
		}
	}
}

func TestMenuCachesPreviewPerSelectionAndEntriesOrder(t *testing.T) {
	t.Run("含屏组时单次 Menu 对同一 Selection 仅调用 1 次 Preview 且不跨调用缓存", func(t *testing.T) {
		svc, _ := connectedService(t, true)
		ctrl := NewWithLanguage(svc, func() {}, func() {}, svc.Language())
		calls := make(map[app.Selection]int)
		ctrl.previewFn = func(choice app.Selection) string {
			calls[choice]++
			return svc.Preview(choice)
		}

		_ = ctrl.Menu()
		if len(calls) != 6 {
			t.Fatalf("期望 6 个不同 Selection（2 屏组目标 + 4 单屏目标），实际=%d: %+v", len(calls), calls)
		}
		for choice, count := range calls {
			if count != 1 {
				t.Fatalf("单次 Menu 对 Selection %+v 应仅调用 1 次 Preview，实际=%d", choice, count)
			}
		}

		// 第二次 Menu 不复用旧缓存，避免状态变化后显示陈旧可用性。
		_ = ctrl.Menu()
		for choice, count := range calls {
			if count != 2 {
				t.Fatalf("第二次 Menu 后 Selection %+v 应累计调用 2 次 Preview，实际=%d", choice, count)
			}
		}
	})

	t.Run("无屏组回退快速项时单次 Menu 同样仅调用 1 次 Preview", func(t *testing.T) {
		svc, _ := connectedService(t, false)
		ctrl := NewWithLanguage(svc, func() {}, func() {}, svc.Language())
		calls := make(map[app.Selection]int)
		ctrl.previewFn = func(choice app.Selection) string {
			calls[choice]++
			return svc.Preview(choice)
		}

		_ = ctrl.Menu()
		if len(calls) != 4 {
			t.Fatalf("期望 4 个不同单屏 Selection，实际=%d: %+v", len(calls), calls)
		}
		for choice, count := range calls {
			if count != 1 {
				t.Fatalf("单次 Menu（单屏回退）对 Selection %+v 应仅调用 1 次 Preview，实际=%d", choice, count)
			}
		}
	})

	t.Run("Entries 保持兼容签名、首项顺序及去重缓存", func(t *testing.T) {
		svc, _ := connectedService(t, true)
		ctrl := NewWithLanguage(svc, func() {}, func() {}, svc.Language())
		ctrl.SetStartupAction(func() {})
		calls := make(map[app.Selection]int)
		ctrl.previewFn = func(choice app.Selection) string {
			calls[choice]++
			return svc.Preview(choice)
		}

		entries := ctrl.Entries()
		// 期望顺序：show, status, 4 个 display switch, 2 个 group switch, connect, startup, quit。
		wantKinds := []string{
			"show", "status",
			"switch", "switch", "switch", "switch",
			"switch", "switch",
			"connect", "startup", "quit",
		}
		if len(entries) != len(wantKinds) {
			t.Fatalf("Entries 项数不符：want=%d got=%d entries=%+v", len(wantKinds), len(entries), entries)
		}
		for i, want := range wantKinds {
			if entries[i].Kind != want {
				t.Fatalf("Entries[%d].Kind 不符：want=%q got=%q", i, want, entries[i].Kind)
			}
		}
		if entries[0].Label == "" || !entries[0].Enabled {
			t.Fatalf("Entries[0] 必须为启用的主窗口入口：%+v", entries[0])
		}
		for i := 2; i <= 5; i++ {
			if entries[i].Selection.Kind != "display" {
				t.Fatalf("Entries[%d] 应为 display 项：%+v", i, entries[i])
			}
		}
		for i := 6; i <= 7; i++ {
			if entries[i].Selection.Kind != "group" {
				t.Fatalf("Entries[%d] 应为 group 项：%+v", i, entries[i])
			}
		}
		for choice, count := range calls {
			if count != 1 {
				t.Fatalf("单次 Entries 对 Selection %+v 应仅调用 1 次 Preview，实际=%d", choice, count)
			}
		}
	})
}
