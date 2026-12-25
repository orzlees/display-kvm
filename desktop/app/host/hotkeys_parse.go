package host

import (
	"errors"
	"fmt"
	"strings"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type parsedHotkey struct {
	normalized string // 平台生效后的规范化键位（用于去重与高危检测）
	wailsAccel string // Wails v3 parseAccelerator 严格兼容字符串
}

// parseAndValidateHotkey 完成三层防护中的第一层（格式、裸单键与高危系统快捷键拦截），
// 并同时生成查重规范串与 Wails v3.1.0 parseAccelerator 兼容串。
func parseAndValidateHotkey(raw, goos string) (parsedHotkey, error) {
	if strings.TrimSpace(raw) == "" {
		return parsedHotkey{}, errors.New("快捷键不能为空")
	}
	if strings.ContainsAny(raw, "\x00\r\n\t") {
		return parsedHotkey{}, errors.New("快捷键不能包含控制字符")
	}
	parts := strings.Split(raw, "+")
	mods := make(map[string]bool, 4)
	var key string

	for _, seg := range parts {
		part := strings.TrimSpace(seg)
		if part == "" {
			return parsedHotkey{}, errors.New("快捷键包含空键位片段")
		}
		if strings.ContainsAny(part, " \v\f") {
			return parsedHotkey{}, errors.New("快捷键键位不能包含空白字符")
		}
		token := strings.ToLower(part)
		mod, isMod, modErr := canonicalHotkeyModifier(token, goos)
		if modErr != nil {
			return parsedHotkey{}, modErr
		}
		if isMod {
			if mods[mod] {
				return parsedHotkey{}, fmt.Errorf("快捷键包含重复修饰键：%s", part)
			}
			mods[mod] = true
			continue
		}
		if key != "" {
			return parsedHotkey{}, errors.New("快捷键只能包含一个主键")
		}
		canonical, valid := canonicalHotkeyKey(token)
		if !valid {
			return parsedHotkey{}, fmt.Errorf("不支持的快捷键主键：%s", part)
		}
		key = canonical
	}
	if key == "" {
		return parsedHotkey{}, errors.New("快捷键必须包含主键")
	}
	if len(mods) == 0 {
		return parsedHotkey{}, errors.New("禁止绑定无修饰键的裸单键，请至少包含一个修饰键")
	}

	// 规范化顺序与去重：统一修饰键顺序保证 Ctrl+Alt+1 与 alt+control+1 归为同一键位。
	order := []string{"cmd", "ctrl", "alt", "super", "shift"}
	normParts := make([]string, 0, len(mods)+1)
	wailsParts := make([]string, 0, len(mods)+1)
	for _, mod := range order {
		if !mods[mod] {
			continue
		}
		normParts = append(normParts, mod)
		wailsParts = append(wailsParts, wailsModifierToken(mod, goos))
	}
	normParts = append(normParts, key)
	wailsParts = append(wailsParts, wailsKeyToken(key))

	normalized := strings.Join(normParts, "+")
	if reason := dangerousHotkeyReason(normalized); reason != "" {
		return parsedHotkey{}, fmt.Errorf("禁止绑定高危系统快捷键（%s）：%s", raw, reason)
	}
	return parsedHotkey{
		normalized: normalized,
		wailsAccel: strings.Join(wailsParts, "+"),
	}, nil
}

// canonicalHotkeyModifier 按当前操作系统物理键位折叠修饰键别名，避免别名绕过黑名单与查重：
// - darwin：CmdOrCtrl/Cmd/Command/Super/Meta 均折叠为 "cmd"，并显式拒绝无对应物理键的 "win"；
// - 非 darwin：CmdOrCtrl 折叠为 "ctrl"，Cmd/Command/Super/Meta/Win 均折叠为 "super"。
func canonicalHotkeyModifier(token, goos string) (string, bool, error) {
	switch token {
	case "cmdorctrl", "commandorcontrol":
		if goos == "darwin" {
			return "cmd", true, nil
		}
		return "ctrl", true, nil
	case "cmd", "command":
		if goos == "darwin" {
			return "cmd", true, nil
		}
		return "super", true, nil
	case "ctrl", "control":
		return "ctrl", true, nil
	case "alt", "option", "opt", "optionoralt":
		return "alt", true, nil
	case "shift":
		return "shift", true, nil
	case "super", "meta":
		if goos == "darwin" {
			return "cmd", true, nil
		}
		return "super", true, nil
	case "win":
		if goos == "darwin" {
			return "", false, errors.New("macOS 不支持 Win 修饰键")
		}
		return "super", true, nil
	default:
		return "", false, nil
	}
}

// wailsModifierToken 转换为 Wails v3.1.0 keys.go modifierMap 严格接受的修饰键名称。
func wailsModifierToken(mod, goos string) string {
	switch mod {
	case "cmd":
		if goos == "darwin" {
			return "Cmd"
		}
		return "Super"
	case "ctrl":
		return "Ctrl"
	case "alt":
		if goos == "darwin" {
			return "Option"
		}
		return "Alt"
	case "shift":
		return "Shift"
	case "super":
		return "Super"
	default:
		return mod
	}
}

var allowedNamedHotkeyKeys = map[string]string{
	"backspace": "backspace",
	"tab":       "tab",
	"return":    "enter",
	"enter":     "enter",
	"esc":       "escape",
	"escape":    "escape",
	"left":      "left",
	"right":     "right",
	"up":        "up",
	"down":      "down",
	"space":     "space",
	"spacebar":  "space",
	"del":       "delete",
	"delete":    "delete",
	"home":      "home",
	"end":       "end",
	"pageup":    "page up",
	"pagedown":  "page down",
	// plus 与 "=" 在 Wails macOS（键码 24）及 Windows（0xBB）均映射为同一物理键，折叠至 "=" 防止查重绕过。
	"plus": "=",
	"f1":   "f1", "f2": "f2", "f3": "f3", "f4": "f4",
	"f5": "f5", "f6": "f6", "f7": "f7", "f8": "f8",
	"f9": "f9", "f10": "f10", "f11": "f11", "f12": "f12",
	"f13": "f13", "f14": "f14", "f15": "f15", "f16": "f16",
	"f17": "f17", "f18": "f18", "f19": "f19", "f20": "f20",
}

func canonicalHotkeyKey(token string) (string, bool) {
	token = strings.ToLower(token)
	if mapped, ok := allowedNamedHotkeyKeys[token]; ok {
		return mapped, true
	}
	if len(token) == 1 && isAllowedSingleHotkeyChar(token[0]) {
		return token, true
	}
	return "", false
}

// isAllowedSingleHotkeyChar 收敛单字符主键至 Wails 三端（macOS/Windows/Linux X11）均映射支持的物理键位，
// 拒绝 !/@/# 等无独立物理键码的 Shift 符号字符。
func isAllowedSingleHotkeyChar(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '`', '-', '=', '[', ']', '\\', ';', '\'', ',', '.', '/':
		return true
	default:
		return false
	}
}

func wailsKeyToken(key string) string {
	if len(key) == 1 {
		return strings.ToUpper(key)
	}
	return key
}

// dangerousHotkeyReason 拦截覆盖系统级关键操作（退出、关窗、切应用、锁屏、剪贴板、任务管理器等）的高危组合键。
func dangerousHotkeyReason(normalized string) string {
	switch normalized {
	case "cmd+q", "ctrl+q":
		return "系统退出应用快捷键"
	case "cmd+w", "ctrl+w":
		return "系统关闭窗口快捷键"
	case "cmd+tab", "alt+tab", "super+tab":
		return "系统切换应用/窗口快捷键"
	case "cmd+space":
		return "macOS Spotlight 系统搜索快捷键"
	case "cmd+h", "cmd+m":
		return "macOS 隐藏/最小化窗口快捷键"
	case "cmd+alt+escape":
		return "macOS 强制退出快捷键"
	case "cmd+ctrl+q", "cmd+shift+q", "super+l":
		return "系统锁屏或注销快捷键"
	case "alt+f4":
		return "系统关闭窗口快捷键"
	case "ctrl+alt+delete":
		return "系统安全选项快捷键"
	case "ctrl+shift+escape":
		return "Windows 任务管理器快捷键"
	case "cmd+c", "cmd+v", "cmd+x", "cmd+a", "cmd+z", "cmd+s",
		"ctrl+c", "ctrl+v", "ctrl+x", "ctrl+a", "ctrl+z", "ctrl+s":
		return "系统通用编辑/剪贴板快捷键"
	default:
		return ""
	}
}

func classifyHotkeyRegistrationError(err error) HotkeyState {
	if err == nil {
		return HotkeyStatusActive
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return HotkeyStatusUnsupported
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"not supported",
		"unsupported",
		"not available",
		"cannot open display",
		"no display",
		"portal",
		"wayland",
	} {
		if strings.Contains(msg, marker) {
			return HotkeyStatusUnsupported
		}
	}
	return HotkeyStatusConflict
}

func cloneHotkeyBindings(src []settings.HotkeyBinding) []settings.HotkeyBinding {
	if len(src) == 0 {
		return nil
	}
	out := make([]settings.HotkeyBinding, len(src))
	for i, item := range src {
		item.Action = cloneSwitchRequest(item.Action)
		out[i] = item
	}
	return out
}

func cloneSwitchRequest(req model.SwitchRequest) model.SwitchRequest {
	req.DisplayIDs = append([]model.DisplayID(nil), req.DisplayIDs...)
	return req
}

func cloneHotkeyStatuses(src []HotkeyStatus) []HotkeyStatus {
	if len(src) == 0 {
		return []HotkeyStatus{}
	}
	out := make([]HotkeyStatus, len(src))
	copy(out, src)
	return out
}
