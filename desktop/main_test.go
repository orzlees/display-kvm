package main

import (
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app/host"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestHostAndHotkeyBridgeAdapters(t *testing.T) {
	theme := host.NewThemeManager(host.ThemeLight)
	events := host.NewEventBridge()
	hAdapter := hostBridgeAdapter{theme: theme, events: events}

	if err := hAdapter.SetTheme(host.ThemeDark); err != nil {
		t.Fatalf("SetTheme 失败：%v", err)
	}
	if theme.Theme() != host.ThemeDark {
		t.Fatalf("ThemeManager 未同步更新：%q", theme.Theme())
	}
	if err := hAdapter.SetTheme("invalid"); err == nil {
		t.Fatal("非法主题枚举必须报错")
	}
	// 未绑定原生事件总线前 EmitEvent 必须安全空转，不得 panic。
	hAdapter.EmitEvent(host.EventDesktopState, map[string]any{"ok": true})
	hAdapter.EmitEvent(host.EventDesktopLanguage, map[string]any{"skip": true})
	hAdapter.EmitEvent(host.EventDesktopTheme, map[string]any{"skip": true})

	hkMgr := host.NewHotkeyManager(nil)
	hkAdapter := hotkeyBridgeAdapter{manager: hkMgr}

	bindings := []settings.HotkeyBinding{
		{
			ID:          "hk-1",
			Enabled:     true,
			Accelerator: "Ctrl+Alt+1",
			Action:      model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		},
		{
			ID:          "hk-dup",
			Enabled:     true,
			Accelerator: "Alt+Ctrl+1",
			Action:      model.SwitchRequest{TargetID: "pc", GroupID: "desk"},
		},
		{
			ID:          "hk-off",
			Enabled:     false,
			Accelerator: "Ctrl+Alt+2",
			Action:      model.SwitchRequest{TargetID: "pc", GroupID: "desk"},
		},
	}
	statuses := hkAdapter.Sync(bindings)
	if len(statuses) != 3 {
		t.Fatalf("热键状态数量错误：%d", len(statuses))
	}
	if statuses[1].State != api.HotkeyStatusConflict || statuses[1].Reason == "" {
		t.Fatalf("规范化重复热键必须映射为 conflict 状态并保留原因：%+v", statuses[1])
	}
	if statuses[2].State != api.HotkeyStatusDisabled {
		t.Fatalf("停用热键必须映射为 disabled 状态：%+v", statuses[2])
	}
	if err := hkAdapter.Pause(); err != nil || !hkAdapter.Paused() {
		t.Fatalf("Pause 应进入暂挂态：err=%v paused=%v", err, hkAdapter.Paused())
	}
	if err := hkAdapter.Resume(); err != nil || hkAdapter.Paused() {
		t.Fatalf("Resume 应解除暂挂态：err=%v paused=%v", err, hkAdapter.Paused())
	}
}
