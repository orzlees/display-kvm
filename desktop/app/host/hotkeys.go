package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	defaultHotkeyDispatchTimeout = 10 * time.Second
	defaultHotkeyPauseTTL        = 120 * time.Second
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

// HotkeyManager 管理跨平台全局快捷键的差量同步、录制期暂挂、单飞有界派发与三层安全冲突防护。
// 外部同步操作由 opMu 串行化，避免在持有 stateMu 时调用 Wails InvokeSync 导致主线程互锁。
type HotkeyManager struct {
	opMu    sync.Mutex
	stateMu sync.RWMutex

	goos            string
	ctx             context.Context
	cancel          context.CancelFunc
	registrar       globalShortcutRegistrar
	dispatch        HotkeyDispatcher
	dispatchSem     chan struct{} // 容量为 1 的非阻塞单飞信号量，防止高频热键堆积无界 goroutine
	dispatchTimeout time.Duration
	pauseTTL        time.Duration
	afterFunc       func(time.Duration, func()) *time.Timer
	onStatusChange  func([]HotkeyStatus)
	onAutoResume    func()

	closed                 bool
	unregisteredAfterClose bool
	paused                 bool
	pauseGen               uint64
	pauseTimer             *time.Timer
	desired                []settings.HotkeyBinding
	registered             map[string]registeredHotkey // key: normalized accelerator
	statuses               []HotkeyStatus
}

// NewHotkeyManager 创建全局快捷键管理器；生产环境在 ApplicationStarted 后再绑定原生 GlobalShortcutManager。
func NewHotkeyManager(dispatch HotkeyDispatcher) *HotkeyManager {
	return newHotkeyManager(runtime.GOOS, context.Background(), nil, dispatch)
}

func newHotkeyManager(goos string, ctx context.Context, registrar globalShortcutRegistrar, dispatch HotkeyDispatcher) *HotkeyManager {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(ctx)
	return &HotkeyManager{
		goos:            goos,
		ctx:             runCtx,
		cancel:          runCancel,
		registrar:       registrar,
		dispatch:        dispatch,
		dispatchSem:     make(chan struct{}, 1),
		dispatchTimeout: defaultHotkeyDispatchTimeout,
		pauseTTL:        defaultHotkeyPauseTTL,
		afterFunc:       time.AfterFunc,
		registered:      make(map[string]registeredHotkey),
		statuses:        []HotkeyStatus{},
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
			err := errors.New("快捷键切屏动作必须明确指定屏组或单台显示器")
			slog.Warn("快捷键切屏动作缺少明确屏组或单台显示器，已本地拦截",
				"target_id", action.TargetID,
				"group_id", action.GroupID,
				"display_ids", action.DisplayIDs,
				"display_id_count", len(action.DisplayIDs),
				"snapshot_display_count", len(snap.Displays),
				"connected", snap.Connected,
				"error", err,
			)
			return err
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

// SetOnAutoResume 注册暂挂 TTL 到期自动恢复完成后的锁外回调，用于宿主层广播 desktop:hotkeys 与 desktop:hotkeys:paused。
func (m *HotkeyManager) SetOnAutoResume(fn func()) {
	m.stateMu.Lock()
	m.onAutoResume = fn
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
	defer m.unlockOp()

	// 若在绑定前已 Close()，严禁新建 context.WithCancel 或覆写 m.cancel/m.registrar，
	// 防止极早期关闭竞态导致取消函数泄漏或关闭后重新注册。
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return []HotkeyStatus{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(ctx)
	prevCancel := m.cancel
	m.ctx = runCtx
	m.cancel = runCancel
	m.registrar = registrar
	desired := cloneHotkeyBindings(m.desired)
	m.stateMu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}

	slog.Debug("已绑定全局快捷键原生注册器", "desired_count", len(desired), "has_registrar", registrar != nil)
	return m.syncLocked(desired)
}

// Sync 按最新配置执行差量同步：仅注销失效项、保留未变项、注册新增项，并回传逐条状态。
func (m *HotkeyManager) Sync(bindings []settings.HotkeyBinding) []HotkeyStatus {
	m.opMu.Lock()
	defer m.unlockOp()

	copied := cloneHotkeyBindings(bindings)
	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return []HotkeyStatus{}
	}
	m.desired = copied
	m.stateMu.Unlock()

	return m.syncLocked(copied)
}

// Pause 在前端录制快捷键前暂挂全局监听，主动释放 OS 注册以防录制组合键被系统截获误切。
// 重入调用时递增 pauseGen 并重置 120s TTL 定时器（跳过重复 OS Unregister），避免连续录制多条热键时被提前自动恢复。
func (m *HotkeyManager) Pause() {
	m.opMu.Lock()
	defer m.unlockOp()

	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return
	}
	m.pauseGen++
	gen := m.pauseGen
	if m.pauseTimer != nil {
		m.pauseTimer.Stop()
		m.pauseTimer = nil
	}
	if m.pauseTTL > 0 && m.afterFunc != nil {
		m.pauseTimer = m.afterFunc(m.pauseTTL, func() {
			m.handlePauseTimeout(gen)
		})
	}
	if m.paused {
		m.stateMu.Unlock()
		slog.Debug("续期全局快捷键录制暂挂 TTL", "pause_gen", gen, "ttl", m.pauseTTL)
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

	slog.Debug("暂挂全局快捷键监听", "unregister_count", len(toUnregister), "pause_gen", gen, "ttl", m.pauseTTL)
	if registrar != nil {
		for _, entry := range toUnregister {
			if m.isClosed() {
				break
			}
			if err := registrar.Unregister(entry.wailsAccel); err != nil {
				slog.Warn("暂挂全局快捷键注销失败",
					"hotkey_id", entry.id,
					"accelerator", entry.wailsAccel,
					"error", err,
				)
			}
		}
	}
}

// handlePauseTimeout 在暂挂 TTL 到期时自动恢复全局快捷键监听。
// 严格通过内层闭包收口 opMu 生命周期，待完全释放所有锁后再调用 onAutoResume，
// 避免宿主回调反调 Statuses()/IsPaused()/Pause() 时触发 AB-BA 死锁。
func (m *HotkeyManager) handlePauseTimeout(expectedGen uint64) {
	var onAutoResume func()
	resumed := func() bool {
		m.opMu.Lock()
		defer m.unlockOp()

		m.stateMu.Lock()
		if m.closed || !m.paused || m.pauseGen != expectedGen {
			m.stateMu.Unlock()
			return false
		}
		m.paused = false
		m.pauseTimer = nil
		desired := cloneHotkeyBindings(m.desired)
		onAutoResume = m.onAutoResume
		m.stateMu.Unlock()

		slog.Warn("全局快捷键录制暂挂超时，已自动恢复系统热键监听", "pause_gen", expectedGen, "desired_count", len(desired))
		m.syncLocked(desired)
		return true
	}()

	if resumed && onAutoResume != nil && !m.isClosed() {
		onAutoResume()
	}
}

// Resume 结束前端录制并重新按期望配置注册全部有效热键。
func (m *HotkeyManager) Resume() []HotkeyStatus {
	m.opMu.Lock()
	defer m.unlockOp()

	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return []HotkeyStatus{}
	}
	m.pauseGen++
	if m.pauseTimer != nil {
		m.pauseTimer.Stop()
		m.pauseTimer = nil
	}
	m.paused = false
	desired := cloneHotkeyBindings(m.desired)
	m.stateMu.Unlock()

	slog.Debug("恢复全局快捷键监听", "desired_count", len(desired))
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

// Close 在应用退出时取消在途热键派发上下文并释放全部操作系统级全局快捷键。
// Close 可能运行在 Wails OnShutdown 主线程回调中，严禁阻塞争抢 opMu（否则会与持有 opMu 并调用
// Wails InvokeSync 的 Register/Unregister 形成 AB-BA 死锁），也严禁持 stateMu 调用 registrar.*；
// 当 opMu 正被在途同步占用时，由在途操作在释放 opMu 时复核 m.closed 兜底执行 UnregisterAll。
func (m *HotkeyManager) Close() {
	m.stateMu.Lock()
	m.closed = true
	m.pauseGen++
	if m.pauseTimer != nil {
		m.pauseTimer.Stop()
		m.pauseTimer = nil
	}
	cancel := m.cancel
	m.cancel = nil
	m.registered = make(map[string]registeredHotkey)
	m.statuses = []HotkeyStatus{}
	m.stateMu.Unlock()

	if cancel != nil {
		cancel()
	}
	slog.Debug("开始释放全部全局快捷键")
	if m.opMu.TryLock() {
		defer m.opMu.Unlock()
		m.cleanupIfClosedLocked()
	}
}

func (m *HotkeyManager) isClosed() bool {
	m.stateMu.RLock()
	closed := m.closed
	m.stateMu.RUnlock()
	return closed
}

// cleanupIfClosedLocked 要求调用方已持有 opMu（且未持有 stateMu）。
// 若已关闭则确保状态清空并至多执行一次 registrar.UnregisterAll()。
func (m *HotkeyManager) cleanupIfClosedLocked() bool {
	m.stateMu.Lock()
	if !m.closed {
		m.stateMu.Unlock()
		return false
	}
	m.registered = make(map[string]registeredHotkey)
	m.statuses = []HotkeyStatus{}
	if m.unregisteredAfterClose {
		m.stateMu.Unlock()
		return true
	}
	m.unregisteredAfterClose = true
	registrar := m.registrar
	m.stateMu.Unlock()

	if registrar != nil {
		if err := registrar.UnregisterAll(); err != nil {
			slog.Warn("退出释放全局快捷键失败", "error", err)
		}
	}
	return true
}

// unlockOp 在释放 opMu 前后复核 m.closed，消除 Close() 在清理检查与 opMu.Unlock() 之间进入的竞态窗口。
func (m *HotkeyManager) unlockOp() {
	cleaned := m.cleanupIfClosedLocked()
	m.opMu.Unlock()
	if cleaned {
		return
	}
	if m.isClosed() && m.opMu.TryLock() {
		defer m.opMu.Unlock()
		m.cleanupIfClosedLocked()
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
			slog.Debug("全局快捷键配置校验未通过",
				"hotkey_id", binding.ID,
				"accelerator", binding.Accelerator,
				"reason", err.Error(),
			)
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
			slog.Debug("全局快捷键配置内重复冲突",
				"hotkey_id", binding.ID,
				"conflict_with", ownerID,
				"normalized", parsed.normalized,
			)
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
		if m.isClosed() {
			break
		}
		if paused || !desiredSet[norm] {
			if registrar != nil {
				if err := registrar.Unregister(entry.wailsAccel); err != nil {
					slog.Warn("注销旧全局快捷键失败",
						"hotkey_id", entry.id,
						"accelerator", entry.wailsAccel,
						"error", err,
					)
				}
			}
			continue
		}
		nextRegistered[norm] = entry
	}

	// 差量注册：已注册且键位未变的仅刷新 action；新增项调用 Wails 注册并捕获第三层 OS 冲突。
	for _, plan := range plans {
		if m.isClosed() {
			break
		}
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
			state := classifyHotkeyRegistrationError(err)
			statuses[plan.index].Status = state
			statuses[plan.index].Message = err.Error()
			slog.Warn("注册操作系统全局快捷键失败",
				"hotkey_id", plan.binding.ID,
				"accelerator", plan.wailsAccel,
				"status", state,
				"error", err,
			)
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
		slog.Debug("已注册操作系统全局快捷键",
			"hotkey_id", plan.binding.ID,
			"accelerator", plan.wailsAccel,
			"normalized", plan.normalized,
		)
	}

	m.stateMu.Lock()
	if m.closed {
		// 若同步期间已 Close()，严禁覆写已清空的注册表/状态或向宿主误发晚到 onStatusChange；
		// 外层 defer unlockOp() 将在持 opMu 状态兜底调用 registrar.UnregisterAll()。
		m.registered = make(map[string]registeredHotkey)
		m.statuses = []HotkeyStatus{}
		m.stateMu.Unlock()
		return []HotkeyStatus{}
	}
	m.registered = nextRegistered
	m.statuses = cloneHotkeyStatuses(statuses)
	onChange := m.onStatusChange
	m.stateMu.Unlock()

	slog.Debug("全局快捷键差量同步完成",
		"total", len(bindings),
		"active", len(nextRegistered),
		"paused", paused,
	)

	result := cloneHotkeyStatuses(statuses)
	if onChange != nil && !m.isClosed() {
		onChange(cloneHotkeyStatuses(statuses))
	}
	return result
}

func (m *HotkeyManager) makeCallback(normalized string) func() {
	return func() {
		m.stateMu.RLock()
		closed := m.closed
		paused := m.paused
		entry, ok := m.registered[normalized]
		dispatch := m.dispatch
		ctx := m.ctx
		timeout := m.dispatchTimeout
		m.stateMu.RUnlock()

		// 即使 OS 回调在 Pause/Sync/Close 注销瞬间晚到，也必须由本地状态兜底拦截，杜绝误切。
		if closed || paused || !ok || dispatch == nil {
			return
		}
		if ctx != nil && ctx.Err() != nil {
			return
		}
		// 单飞有界并发控制：非阻塞占用容量为 1 的信号量，既保证 OS 热键回调线程绝不阻塞、
		// 正常按键保持低延迟响应，也彻底消除高频连按或慢派发时的无界 goroutine 堆积。
		select {
		case m.dispatchSem <- struct{}{}:
		default:
			slog.Debug("全局快捷键派发忙碌，已拦截并发堆积触发",
				"hotkey_id", entry.id,
				"accelerator", entry.accelerator,
				"normalized", normalized,
			)
			return
		}
		action := cloneSwitchRequest(entry.action)
		go func() {
			defer func() { <-m.dispatchSem }()
			dispatchCtx := ctx
			var cancel context.CancelFunc
			if timeout > 0 {
				dispatchCtx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}
			slog.Debug("触发全局快捷键切屏动作",
				"hotkey_id", entry.id,
				"accelerator", entry.accelerator,
				"target_id", action.TargetID,
				"group_id", action.GroupID,
				"display_ids", action.DisplayIDs,
			)
			if err := dispatch(dispatchCtx, action); err != nil {
				slog.Warn("全局快捷键触发切屏失败",
					"hotkey_id", entry.id,
					"accelerator", entry.accelerator,
					"target_id", action.TargetID,
					"group_id", action.GroupID,
					"display_ids", action.DisplayIDs,
					"error", err,
				)
			}
		}()
	}
}
