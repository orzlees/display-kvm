package tray_test

import (
	"context"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/tray"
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

func findEntry(entries []tray.Entry, kind, label string) (tray.Entry, bool) {
	for _, e := range entries {
		if e.Kind == kind && (label == "" || e.Label == label) {
			return e, true
		}
	}
	return tray.Entry{}, false
}

func TestGroupedTrayMenuStructureAndActions(t *testing.T) {
	svc, fc := connectedService(t, true)
	shown, quit, settingsOpened := 0, 0, 0
	ctrl := tray.NewWithLanguage(svc, func() { shown++ }, func() { quit++ }, svc.Language())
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
	if err := ctrl.Activate(context.Background(), tray.Entry{Kind: "show"}); err != nil || shown != 1 {
		t.Fatalf("打开主窗口动作失败：shown=%d err=%v", shown, err)
	}
	if err := ctrl.Activate(context.Background(), tray.Entry{Kind: "startup"}); err != nil || settingsOpened != 1 {
		t.Fatalf("打开设置动作失败：opened=%d err=%v", settingsOpened, err)
	}
	if err := ctrl.Activate(context.Background(), tray.Entry{Kind: "quit"}); err != nil || quit != 1 {
		t.Fatalf("退出动作失败：quit=%d err=%v", quit, err)
	}
	if err := ctrl.Activate(context.Background(), tray.Entry{Kind: "submenu"}); err == nil {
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
	ctrl := tray.NewWithLanguage(svc, nil, nil, svc.Language())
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
	offline := tray.New(nil, nil, nil)
	if len(offline.Menu()) == 0 || len(offline.Entries()) == 0 {
		t.Fatal("离线托盘控制器必须安全返回基础菜单项")
	}
}
