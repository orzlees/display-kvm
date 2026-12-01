package host

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// HotkeyState 表示单条全局快捷键的实时注册状态。
type HotkeyState string

const (
	HotkeyStatusActive      HotkeyState = "active"
	HotkeyStatusConflict    HotkeyState = "conflict"
	HotkeyStatusUnsupported HotkeyState = "unsupported"
	HotkeyStatusDisabled    HotkeyState = "disabled"
)

// HotkeyStatus 汇总单条热键的配置信息与系统级注册结果，供 API 与 desktop:hotkeys 事件使用。
type HotkeyStatus struct {
	ID          string      `json:"id"`
	Accelerator string      `json:"accelerator"`
	Normalized  string      `json:"normalized,omitempty"`
	Enabled     bool        `json:"enabled"`
	Status      HotkeyState `json:"status"`
	Message     string      `json:"message,omitempty"`
}

// HotkeyDispatcher 异步执行被触发的切屏动作。
type HotkeyDispatcher func(ctx context.Context, action model.SwitchRequest) error

// globalShortcutRegistrar 抽象 Wails v3.1.0 GlobalShortcutManager，便于无 GUI 完整单测。
type globalShortcutRegistrar interface {
	Register(accelerator string, callback func()) error
	Unregister(accelerator string) error
	UnregisterAll() error
}

type registeredHotkey struct {
	id          string
	accelerator string
	wailsAccel  string
	normalized  string
	action      model.SwitchRequest
}

// HotkeyManager 管理跨平台全局快捷键的差量同步、录制期暂挂与三层安全冲突防护。
// 外部同步操作由 opMu 串行化，避免在持有 stateMu 时调用 Wails InvokeSync 导致主线程互锁。
type HotkeyManager struct {
	opMu    sync.Mutex
	stateMu sync.RWMutex

	goos           string
	ctx            context.Context
	registrar      globalShortcutRegistrar
	dispatch       HotkeyDispatcher
	onStatusChange func([]HotkeyStatus)

	paused     bool
	desired    []settings.HotkeyBinding
	registered map[string]registeredHotkey // key: normalized accelerator
	statuses   []HotkeyStatus
}

// NewHotkeyManager 创建全局快捷键管理器；生产环境在 ApplicationStarted 后再绑定原生 GlobalShortcutManager。
func NewHotkeyManager(dispatch HotkeyDispatcher) *HotkeyManager {
	return newHotkeyManager(runtime.GOOS, context.Background(), nil, dispatch)
}

func newHotkeyManager(goos string, ctx context.Context, registrar globalShortcutRegistrar, dispatch HotkeyDispatcher) *HotkeyManager {
	if ctx == nil {
		ctx = context.Background()
	}
	return &HotkeyManager{
		goos:       goos,
		ctx:        ctx,
		registrar:  registrar,
		dispatch:   dispatch,
		registered: make(map[string]registeredHotkey),
		statuses:   []HotkeyStatus{},
	}
}

// ServiceHotkeyDispatcher 将热键动作翻译为共享 *app.Service 的切屏调用，复用既有代际与忙碌门禁。
func ServiceHotkeyDispatcher(service *app.Service) HotkeyDispatcher {
	return func(_ context.Context, action model.SwitchRequest) error {
		if service == nil {
			return errors.New("桌面切换服务尚未初始化")
		}
		snap := service.Snapshot()
		choice := app.Selection{
			TargetID:   action.TargetID,
			Generation: snap.Generation,
		}
		switch {
		case action.GroupID != "":
			choice.Kind = "group"
			choice.GroupID = action.GroupID
		case len(action.DisplayIDs) == 1:
			choice.Kind = "display"
			choice.DisplayID = action.DisplayIDs[0]
		case len(action.DisplayIDs) == 0 && len(snap.Displays) == 1:
			// 单屏环境下省略 display_ids 与 group_id 无歧义，直接绑定唯一显示器。
			choice.Kind = "display"
			choice.DisplayID = snap.Displays[0].ID
		default:
			return errors.New("快捷键切屏动作必须明确指定屏组或单台显示器")
		}
		return service.BeginSwitch(choice)
	}
}

// SetDispatcher 在宿主初始化出 *app.Service 后注入实际切屏派发器。
func (m *HotkeyManager) SetDispatcher(dispatch HotkeyDispatcher) {
	m.stateMu.Lock()
	m.dispatch = dispatch
	m.stateMu.Unlock()
}

// SetOnStatusChange 注册热键状态变化回调，用于在宿主层广播 desktop:hotkeys 事件。
func (m *HotkeyManager) SetOnStatusChange(fn func([]HotkeyStatus)) {
	m.stateMu.Lock()
	m.onStatusChange = fn
	m.stateMu.Unlock()
}

// Bind 绑定 Wails 原生 GlobalShortcutManager，并立即同步此前已提交的期望配置。
func (m *HotkeyManager) Bind(ctx context.Context, registrar *application.GlobalShortcutManager) []HotkeyStatus {
	var iface globalShortcutRegistrar
	if registrar != nil {
		iface = registrar
	}
	return m.bindRegistrar(ctx, iface)
}

func (m *HotkeyManager) bindRegistrar(ctx context.Context, registrar globalShortcutRegistrar) []HotkeyStatus {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	m.stateMu.Lock()
	m.ctx = ctx
	m.registrar = registrar
	desired := cloneHotkeyBindings(m.desired)
	m.stateMu.Unlock()

	return m.syncLocked(desired)
}

// Sync 按最新配置执行差量同步：仅注销失效项、保留未变项、注册新增项，并回传逐条状态。
func (m *HotkeyManager) Sync(bindings []settings.HotkeyBinding) []HotkeyStatus {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	copied := cloneHotkeyBindings(bindings)
	m.stateMu.Lock()
	m.desired = copied
	m.stateMu.Unlock()

	return m.syncLocked(copied)
}

// Pause 在前端录制快捷键前暂挂全局监听，主动释放 OS 注册以防录制组合键被系统截获误切。
func (m *HotkeyManager) Pause() {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.Lock()
	if m.paused {
		m.stateMu.Unlock()
		return
	}
	m.paused = true
	registrar := m.registrar
	toUnregister := make([]registeredHotkey, 0, len(m.registered))
	for _, entry := range m.registered {
		toUnregister = append(toUnregister, entry)
	}
	m.registered = make(map[string]registeredHotkey)
	m.stateMu.Unlock()

	if registrar != nil {
		for _, entry := range toUnregister {
			if err := registrar.Unregister(entry.wailsAccel); err != nil {
				log.Printf("暂挂全局快捷键 %q 注销失败：%v", entry.wailsAccel, err)
			}
		}
	}
}

// Resume 结束前端录制并重新按期望配置注册全部有效热键。
func (m *HotkeyManager) Resume() []HotkeyStatus {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.Lock()
	m.paused = false
	desired := cloneHotkeyBindings(m.desired)
	m.stateMu.Unlock()

	return m.syncLocked(desired)
}

// IsPaused 返回当前是否处于快捷键录制暂挂态。
func (m *HotkeyManager) IsPaused() bool {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.paused
}

// Statuses 返回当前各热键绑定状态的独立副本。
func (m *HotkeyManager) Statuses() []HotkeyStatus {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return cloneHotkeyStatuses(m.statuses)
}

// Close 在应用退出时释放全部操作系统级全局快捷键。
func (m *HotkeyManager) Close() {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.Lock()
	registrar := m.registrar
	m.registered = make(map[string]registeredHotkey)
	m.stateMu.Unlock()

	if registrar != nil {
		if err := registrar.UnregisterAll(); err != nil {
			log.Printf("退出释放全局快捷键失败：%v", err)
		}
	}
}

type desiredHotkeyPlan struct {
	index      int
	binding    settings.HotkeyBinding
	normalized string
	wailsAccel string
}

func (m *HotkeyManager) syncLocked(bindings []settings.HotkeyBinding) []HotkeyStatus {
	m.stateMu.RLock()
	goos := m.goos
	paused := m.paused
	registrar := m.registrar
	existing := make(map[string]registeredHotkey, len(m.registered))
	for k, v := range m.registered {
		existing[k] = v
	}
	m.stateMu.RUnlock()

	statuses := make([]HotkeyStatus, len(bindings))
	seenNormalized := make(map[string]string, len(bindings))
	plans := make([]desiredHotkeyPlan, 0, len(bindings))
	desiredSet := make(map[string]bool, len(bindings))

	for i, binding := range bindings {
		status := HotkeyStatus{
			ID:          binding.ID,
			Accelerator: binding.Accelerator,
			Enabled:     binding.Enabled,
		}
		if !binding.Enabled {
			if parsed, err := parseAndValidateHotkey(binding.Accelerator, goos); err == nil {
				status.Normalized = parsed.normalized
			}
			status.Status = HotkeyStatusDisabled
			statuses[i] = status
			continue
		}

		// 第一层防护：拒绝空/非法格式、无修饰键裸单键与高危 OS 系统快捷键。
		parsed, err := parseAndValidateHotkey(binding.Accelerator, goos)
		if err != nil {
			status.Status = HotkeyStatusConflict
			status.Message = err.Error()
			statuses[i] = status
			continue
		}
		status.Normalized = parsed.normalized

		// 第二层防护：配置内按规范化键位（忽略大小写、修饰键顺序与同义别名）查重。
		if ownerID, dup := seenNormalized[parsed.normalized]; dup {
			status.Status = HotkeyStatusConflict
			if ownerID != "" {
				status.Message = fmt.Sprintf("快捷键与绑定 %s 冲突", ownerID)
			} else {
				status.Message = "快捷键与其他已启用绑定重复"
			}
			statuses[i] = status
			continue
		}
		seenNormalized[parsed.normalized] = binding.ID
		desiredSet[parsed.normalized] = true
		plans = append(plans, desiredHotkeyPlan{
			index:      i,
			binding:    binding,
			normalized: parsed.normalized,
			wailsAccel: parsed.wailsAccel,
		})
		statuses[i] = status
	}

	// 差量注销：移除已停用、被删改或暂挂状态下不再需要持有的 OS 绑定。
	nextRegistered := make(map[string]registeredHotkey, len(plans))
	for norm, entry := range existing {
		if paused || !desiredSet[norm] {
			if registrar != nil {
				if err := registrar.Unregister(entry.wailsAccel); err != nil {
					log.Printf("注销旧全局快捷键 %q 失败：%v", entry.wailsAccel, err)
				}
			}
			continue
		}
		nextRegistered[norm] = entry
	}

	// 差量注册：已注册且键位未变的仅刷新 action；新增项调用 Wails 注册并捕获第三层 OS 冲突。
	for _, plan := range plans {
		if paused {
			statuses[plan.index].Status = HotkeyStatusActive
			statuses[plan.index].Message = "快捷键录制中，已临时暂停触发"
			continue
		}
		if existingEntry, ok := nextRegistered[plan.normalized]; ok {
			existingEntry.id = plan.binding.ID
			existingEntry.accelerator = plan.binding.Accelerator
			existingEntry.action = cloneSwitchRequest(plan.binding.Action)
			nextRegistered[plan.normalized] = existingEntry
			statuses[plan.index].Status = HotkeyStatusActive
			continue
		}
		if registrar == nil {
			statuses[plan.index].Status = HotkeyStatusUnsupported
			statuses[plan.index].Message = "当前环境未提供原生全局快捷键支持"
			continue
		}
		if err := registrar.Register(plan.wailsAccel, m.makeCallback(plan.normalized)); err != nil {
			// 第三层防护：捕获 OS 注册错误并按冲突/不支持分类标记，不影响其余热键。
			statuses[plan.index].Status = classifyHotkeyRegistrationError(err)
			statuses[plan.index].Message = err.Error()
			continue
		}
		nextRegistered[plan.normalized] = registeredHotkey{
			id:          plan.binding.ID,
			accelerator: plan.binding.Accelerator,
			wailsAccel:  plan.wailsAccel,
			normalized:  plan.normalized,
			action:      cloneSwitchRequest(plan.binding.Action),
		}
		statuses[plan.index].Status = HotkeyStatusActive
	}

	m.stateMu.Lock()
	m.registered = nextRegistered
	m.statuses = cloneHotkeyStatuses(statuses)
	onChange := m.onStatusChange
	m.stateMu.Unlock()

	result := cloneHotkeyStatuses(statuses)
	if onChange != nil {
		onChange(cloneHotkeyStatuses(statuses))
	}
	return result
}

func (m *HotkeyManager) makeCallback(normalized string) func() {
	return func() {
		m.stateMu.RLock()
		paused := m.paused
		entry, ok := m.registered[normalized]
		dispatch := m.dispatch
		ctx := m.ctx
		m.stateMu.RUnlock()

		// 即使 OS 回调在 Pause/Sync 注销瞬间晚到，也必须由本地状态兜底拦截，杜绝误切。
		if paused || !ok || dispatch == nil {
			return
		}
		if ctx != nil && ctx.Err() != nil {
			return
		}
		action := cloneSwitchRequest(entry.action)
		// 异步派发切屏请求，避免阻塞 Wails Carbon/Win32/X11 热键回调线程。
		go func() {
			if err := dispatch(ctx, action); err != nil {
				log.Printf("全局快捷键 %q（%s）触发切屏失败：%v", entry.accelerator, entry.id, err)
			}
		}()
	}
}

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
		if mod, ok := canonicalHotkeyModifier(token, goos); ok {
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

// canonicalHotkeyModifier 按当前操作系统解析 CmdOrCtrl 及别名，确保 macOS 下 CmdOrCtrl+Shift+1 与 Cmd+Shift+1 识别为重复。
func canonicalHotkeyModifier(token, goos string) (string, bool) {
	switch token {
	case "cmdorctrl", "commandorcontrol":
		if goos == "darwin" {
			return "cmd", true
		}
		return "ctrl", true
	case "cmd", "command":
		return "cmd", true
	case "ctrl", "control":
		return "ctrl", true
	case "alt", "option", "opt", "optionoralt":
		return "alt", true
	case "shift":
		return "shift", true
	case "super", "meta", "win":
		return "super", true
	default:
		return "", false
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
	"f1":        "f1", "f2": "f2", "f3": "f3", "f4": "f4",
	"f5": "f5", "f6": "f6", "f7": "f7", "f8": "f8",
	"f9": "f9", "f10": "f10", "f11": "f11", "f12": "f12",
	"f13": "f13", "f14": "f14", "f15": "f15", "f16": "f16",
	"f17": "f17", "f18": "f18", "f19": "f19", "f20": "f20",
}

func canonicalHotkeyKey(token string) (string, bool) {
	if mapped, ok := allowedNamedHotkeyKeys[token]; ok {
		return mapped, true
	}
	if len(token) == 1 && token[0] >= 0x21 && token[0] <= 0x7e {
		return token, true
	}
	return "", false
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
