package host

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// 窗口原生底色与前端浅/深表面色令牌保持一致（浅色 #F5F5F7 / 深色 #141518），
// 在 WebView 首帧渲染前与系统主题切换时立即同步，避免浅色模式下出现深色底闪烁。
var (
	LightSurfaceColour = application.NewRGB(245, 245, 247)
	DarkSurfaceColour  = application.NewRGB(20, 21, 24)
)

// ThemeState 描述当前主题偏好与实际生效外观，通过桌面事件 desktop:theme 推送至前端。
// Theme 与 Preference 保持同值，兼顾前端 ThemeEventPayload 对 theme/preference 双字段口径。
type ThemeState struct {
	Theme      string `json:"theme"`
	Preference string `json:"preference"`
	Effective  string `json:"effective"`
	SystemDark bool   `json:"systemDark"`
}

// ThemeManager 维护桌面主题偏好、系统深浅外观同步与原生窗口底色应用。
type ThemeManager struct {
	mu            sync.RWMutex
	preference    string
	systemDark    bool
	setBackground func(application.RGBA)
	emit          func(ThemeState)
}

func NewThemeManager(initial string) *ThemeManager {
	pref, err := normalizeThemePreference(initial)
	if err != nil {
		pref = ThemeSystem
	}
	return &ThemeManager{preference: pref}
}

func normalizeThemePreference(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ThemeSystem:
		return ThemeSystem, nil
	case ThemeLight:
		return ThemeLight, nil
	case ThemeDark:
		return ThemeDark, nil
	default:
		return "", fmt.Errorf("不支持的主题偏好 %q（仅允许 system、light 或 dark）", raw)
	}
}

func (m *ThemeManager) bind(setBackground func(application.RGBA), emit func(ThemeState)) {
	m.mu.Lock()
	m.setBackground = setBackground
	m.emit = emit
	m.mu.Unlock()
}

// Theme 返回当前已保存的主题偏好（"system"、"light" 或 "dark"）。
func (m *ThemeManager) Theme() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.preference == "" {
		return ThemeSystem
	}
	return m.preference
}

// State 返回包含偏好与生效深浅状态的完整主题快照。
func (m *ThemeManager) State() ThemeState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.stateLocked()
}

func (m *ThemeManager) stateLocked() ThemeState {
	pref := m.preference
	if pref == "" {
		pref = ThemeSystem
	}
	effective := pref
	if pref == ThemeSystem {
		if m.systemDark {
			effective = ThemeDark
		} else {
			effective = ThemeLight
		}
	}
	return ThemeState{
		Theme:      pref,
		Preference: pref,
		Effective:  effective,
		SystemDark: m.systemDark,
	}
}

// BackgroundColour 按当前主题偏好和系统深浅状态返回原生窗口底色。
func (m *ThemeManager) BackgroundColour() application.RGBA {
	return themeBackgroundColour(m.State().Effective)
}

func themeBackgroundColour(effective string) application.RGBA {
	if effective == ThemeDark {
		return DarkSurfaceColour
	}
	return LightSurfaceColour
}

// SetTheme 更新用户主题偏好，立即同步窗口底色并广播 desktop:theme 事件。
func (m *ThemeManager) SetTheme(theme string) error {
	pref, err := normalizeThemePreference(theme)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.preference = pref
	state := m.stateLocked()
	setBackground := m.setBackground
	emit := m.emit
	m.mu.Unlock()

	if setBackground != nil {
		setBackground(themeBackgroundColour(state.Effective))
	}
	if emit != nil {
		emit(state)
	}
	slog.Debug("已更新桌面主题偏好", "preference", state.Preference, "effective", state.Effective)
	return nil
}

// SyncSystemTheme 在应用启动及收到系统 ThemeChanged / WindowFocus 兜底同步时调用。
// 仅在系统深浅状态变化或强制首次同步时应用窗口底色与广播，避免无意义重复刷新。
func (m *ThemeManager) SyncSystemTheme(systemDark bool, force bool) ThemeState {
	m.mu.Lock()
	changed := m.systemDark != systemDark
	m.systemDark = systemDark
	state := m.stateLocked()
	setBackground := m.setBackground
	emit := m.emit
	m.mu.Unlock()

	if force || changed {
		if setBackground != nil {
			setBackground(themeBackgroundColour(state.Effective))
		}
		if emit != nil {
			emit(state)
		}
		slog.Debug("已同步系统深浅主题状态", "system_dark", systemDark, "effective", state.Effective, "force", force)
	}
	return state
}
