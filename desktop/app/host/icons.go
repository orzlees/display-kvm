package host

import _ "embed"

// 平台托盘图标通过 //go:embed 直接打包进客户端二进制，替代旧版运行时像素拼接：
// - macOS 使用单色带透明通道 Template PNG，由系统菜单栏按壁纸明暗自动反色；
// - Windows 分别提供浅色/深色任务栏双版 ICO，配合 Wails SetIcon + SetDarkModeIcon 随系统主题切换；
// - Linux 提供高对比度 PNG，确保在浅色/深色面板下均清晰可辨。
var (
	//go:embed icons/tray_darwin_template.png
	trayDarwinTemplateIcon []byte

	//go:embed icons/tray_windows_light.ico
	trayWindowsLightIcon []byte

	//go:embed icons/tray_windows_dark.ico
	trayWindowsDarkIcon []byte

	//go:embed icons/tray_linux.png
	trayLinuxIcon []byte
)

// trayIconTarget 抽象 Wails SystemTray 的图标设置方法，便于无 GUI 单测核验各平台装配路径。
type trayIconTarget interface {
	SetTemplateIcon(icon []byte)
	SetIcon(icon []byte)
	SetDarkModeIcon(icon []byte)
}

type trayIconSet struct {
	Template bool
	Light    []byte
	Dark     []byte
}

func trayIconsForPlatform(goos string) trayIconSet {
	switch goos {
	case "darwin":
		return trayIconSet{
			Template: true,
			Light:    trayDarwinTemplateIcon,
		}
	case "windows":
		return trayIconSet{
			Light: trayWindowsLightIcon,
			Dark:  trayWindowsDarkIcon,
		}
	default:
		return trayIconSet{
			Light: trayLinuxIcon,
		}
	}
}

func applyTrayIcons(target trayIconTarget, goos string) {
	if target == nil {
		return
	}
	assets := trayIconsForPlatform(goos)
	if assets.Template {
		target.SetTemplateIcon(assets.Light)
		return
	}
	target.SetIcon(assets.Light)
	if len(assets.Dark) > 0 {
		// Windows 托盘在 Wails v3 内部监听 SystemThemeChanged 并自动切换浅/深双版 HICON。
		target.SetDarkModeIcon(assets.Dark)
	}
}
