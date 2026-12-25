package host

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/orzlee/displayKvm/desktop/tray"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestThemeManagerSyncsBackgroundAndPreventsLightFlash(t *testing.T) {
	mgr := NewThemeManager("")
	if mgr.Theme() != ThemeSystem {
		t.Fatalf("空初始主题应规范化为 system：got=%q", mgr.Theme())
	}
	if mgr.BackgroundColour() != LightSurfaceColour {
		t.Fatalf("默认浅色系统态应使用浅色底色防止闪黑：got=%+v want=%+v", mgr.BackgroundColour(), LightSurfaceColour)
	}

	var applied []application.RGBA
	var emitted []ThemeState
	mgr.bind(
		func(c application.RGBA) { applied = append(applied, c) },
		func(s ThemeState) { emitted = append(emitted, s) },
	)

	// 启动首次同步：系统处于深色模式
	state := mgr.SyncSystemTheme(true, true)
	if state.Theme != ThemeSystem || state.Preference != ThemeSystem || state.Effective != ThemeDark || len(applied) != 1 || applied[0] != DarkSurfaceColour || len(emitted) != 1 {
		t.Fatalf("启动同步深色失败：state=%+v applied=%+v emitted=%+v", state, applied, emitted)
	}
	rawJSON, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("序列化 ThemeState 失败：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		t.Fatalf("反序列化 ThemeState 失败：%v", err)
	}
	if payload["theme"] != ThemeSystem || payload["preference"] != ThemeSystem || payload["effective"] != ThemeDark || payload["systemDark"] != true {
		t.Fatalf("ThemeState JSON 必须完整包含 theme/preference/effective/systemDark 四字段：%s", string(rawJSON))
	}

	// 用户显式切换为浅色模式：立即切换浅底色并广播
	if err := mgr.SetTheme("light"); err != nil {
		t.Fatal(err)
	}
	if mgr.Theme() != ThemeLight || applied[len(applied)-1] != LightSurfaceColour || emitted[len(emitted)-1].Effective != ThemeLight || emitted[len(emitted)-1].Theme != ThemeLight {
		t.Fatalf("显式切换浅色失败：theme=%q applied=%+v emitted=%+v", mgr.Theme(), applied, emitted)
	}

	// 系统外观变化时，用户显式浅色偏好仍须保持浅色底色
	beforeCount := len(applied)
	mgr.SyncSystemTheme(false, false)
	if len(applied) != beforeCount+1 || applied[len(applied)-1] != LightSurfaceColour {
		t.Fatalf("显式浅色偏好下系统变更不得闪黑：applied=%+v", applied)
	}

	// 切回跟随系统并切换系统为深色
	if err := mgr.SetTheme("SYSTEM"); err != nil {
		t.Fatal(err)
	}
	if mgr.Theme() != ThemeSystem || applied[len(applied)-1] != LightSurfaceColour {
		t.Fatalf("切回 system 且当前系统为浅色应保持浅底色：applied=%+v", applied)
	}
	mgr.SyncSystemTheme(true, false)
	if applied[len(applied)-1] != DarkSurfaceColour || emitted[len(emitted)-1].Effective != ThemeDark {
		t.Fatalf("system 模式下系统切换深色应同步深色底色：applied=%+v emitted=%+v", applied, emitted)
	}

	// 非法主题值必须拒绝且不破坏现有状态
	if err := mgr.SetTheme("sepia"); err == nil {
		t.Fatal("非法主题枚举必须返回错误")
	}
	if mgr.Theme() != ThemeSystem {
		t.Fatalf("非法更新不得改写已有主题：%q", mgr.Theme())
	}
}

func TestLaunchOptionsPlatformWindowDefaults(t *testing.T) {
	darkTheme := NewThemeManager(ThemeDark)
	lightTheme := NewThemeManager(ThemeLight)

	_, macWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "darwin", lightTheme)
	if macWin.Width != 1080 || macWin.Height != 720 || macWin.MinWidth != 860 || macWin.MinHeight != 580 {
		t.Fatalf("窗口默认与最小尺寸不符合计划：%+v", macWin)
	}
	if macWin.Mac.TitleBar != application.MacTitleBarHiddenInset || macWin.Mac.InvisibleTitleBarHeight != 52 {
		t.Fatalf("macOS 必须启用公开 API MacTitleBarHiddenInset：%+v", macWin.Mac)
	}
	if macWin.BackgroundType != application.BackgroundTypeSolid || macWin.BackgroundColour != LightSurfaceColour {
		t.Fatalf("macOS 应保持公开实底色并匹配浅色令牌：type=%v colour=%+v", macWin.BackgroundType, macWin.BackgroundColour)
	}

	_, winWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "windows", darkTheme)
	if winWin.Windows.Theme != application.Dark || winWin.Windows.BackdropType != application.Mica {
		t.Fatalf("Windows 深色偏好必须映射 application.Dark 并保持 Mica 背景：%+v", winWin.Windows)
	}
	if winWin.BackgroundType != application.BackgroundTypeTranslucent || winWin.BackgroundColour != DarkSurfaceColour {
		t.Fatalf("Windows Mica 需开启 BackgroundTypeTranslucent 并同步深色底色：type=%v colour=%+v", winWin.BackgroundType, winWin.BackgroundColour)
	}

	_, winLightWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "windows", lightTheme)
	if winLightWin.Windows.Theme != application.Light || winLightWin.Windows.BackdropType != application.Mica || winLightWin.BackgroundType != application.BackgroundTypeTranslucent || winLightWin.BackgroundColour != LightSurfaceColour {
		t.Fatalf("Windows 浅色偏好必须映射 application.Light 并保持 Mica + Translucent + 浅色底色：win=%+v type=%v colour=%+v", winLightWin.Windows, winLightWin.BackgroundType, winLightWin.BackgroundColour)
	}

	systemTheme := NewThemeManager(ThemeSystem)
	_, winSystemWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "windows", systemTheme)
	if winSystemWin.Windows.Theme != application.SystemDefault || winSystemWin.Windows.BackdropType != application.Mica {
		t.Fatalf("Windows system 偏好必须映射 application.SystemDefault 并保持 Mica：%+v", winSystemWin.Windows)
	}
	_, winNilThemeWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "windows", nil)
	if winNilThemeWin.Windows.Theme != application.SystemDefault {
		t.Fatalf("未提供 ThemeManager 时 Windows 应回退 application.SystemDefault：%+v", winNilThemeWin.Windows)
	}
	if got := windowsThemeForPreference("invalid"); got != application.SystemDefault {
		t.Fatalf("非法主题偏好映射应回退 application.SystemDefault：got=%v", got)
	}

	_, linuxWin := launchOptionsForPlatform([]string{"DisplayKVM"}, func() {}, "linux", lightTheme)
	if linuxWin.BackgroundType != application.BackgroundTypeSolid || linuxWin.BackgroundColour != LightSurfaceColour {
		t.Fatalf("Linux 应使用实底色并匹配当前主题底色：type=%v colour=%+v", linuxWin.BackgroundType, linuxWin.BackgroundColour)
	}
}

func TestPopulateNativeMenuBuildsGroupedSubmenus(t *testing.T) {
	menu := application.NewMenu()
	entries := []tray.Entry{
		{Kind: "status", Label: "已连接", Enabled: false},
		{Kind: "separator"},
		{
			Kind:    "submenu",
			Label:   "屏组",
			Enabled: true,
			Children: []tray.Entry{
				{
					Kind:    "submenu",
					Label:   "工作台",
					Enabled: true,
					Children: []tray.Entry{
						{Kind: "switch", Label: "Mac Studio", Enabled: true},
					},
				},
			},
		},
		{Kind: "separator"},
		{Kind: "show", Label: "打开主窗口", Enabled: true},
		{Kind: "quit", Label: "退出", Enabled: true},
	}

	var clicked []string
	populateNativeMenu(menu, entries, func(e tray.Entry) {
		clicked = append(clicked, e.Kind+":"+e.Label)
	})

	statusItem := menu.FindByLabel("已连接")
	if statusItem == nil || statusItem.Enabled() {
		t.Fatalf("状态头应作为禁用项挂载：%v", statusItem)
	}
	groupsItem := menu.FindByLabel("屏组")
	if groupsItem == nil || !groupsItem.IsSubmenu() {
		t.Fatalf("分组项必须作为原生子菜单挂载：%v", groupsItem)
	}
	showItem := menu.FindByLabel("打开主窗口")
	if showItem == nil || !showItem.Enabled() {
		t.Fatalf("打开主窗口动作应保持可用：%v", showItem)
	}
	if len(clicked) != 0 {
		t.Fatalf("构造菜单期间不得触发点击回调：%v", clicked)
	}
}

func TestThemeManagerHostDispatchPrefersOnThemeChange(t *testing.T) {
	state := ThemeState{
		Theme:      ThemeDark,
		Preference: ThemeDark,
		Effective:  ThemeDark,
		SystemDark: true,
	}

	t.Run("设置OnThemeChange后立即返回不重复触发nativeEmit", func(t *testing.T) {
		var onChangeCalls []ThemeState
		nativeCalls := 0
		dispatchHostThemeChange(
			context.Background(),
			state,
			func(s ThemeState) { onChangeCalls = append(onChangeCalls, s) },
			func(string, any) { nativeCalls++ },
		)
		if len(onChangeCalls) != 1 || onChangeCalls[0] != state || nativeCalls != 0 {
			t.Fatalf("注入 OnThemeChange 时应精确调用一次且不再触发 native.Event.Emit：onChange=%+v nativeCalls=%d", onChangeCalls, nativeCalls)
		}
	})

	t.Run("未设置OnThemeChange时回退nativeEmit", func(t *testing.T) {
		var gotName string
		var gotPayload any
		dispatchHostThemeChange(
			context.Background(),
			state,
			nil,
			func(name string, payload any) {
				gotName = name
				gotPayload = payload
			},
		)
		if gotName != EventDesktopTheme || gotPayload != state {
			t.Fatalf("无 OnThemeChange 时应回退发出 desktop:theme：name=%q payload=%+v", gotName, gotPayload)
		}
	})

	t.Run("上下文取消后不派发任何主题事件", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		onChangeCalls, nativeCalls := 0, 0
		dispatchHostThemeChange(
			ctx,
			state,
			func(ThemeState) { onChangeCalls++ },
			func(string, any) { nativeCalls++ },
		)
		if onChangeCalls != 0 || nativeCalls != 0 {
			t.Fatalf("上下文已取消后不得派发主题事件：onChange=%d native=%d", onChangeCalls, nativeCalls)
		}
	})
}
