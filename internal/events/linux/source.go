// Package linux 提供登录后用户会话中的真实 udev/logind 事件来源。
// 外部工具由调用者显式配置，不搜索 PATH、不安装依赖、不修改权限或系统配置。
package linux

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/events"
	"github.com/orzlee/displayKvm/internal/model"
)

type Config struct {
	BusctlPath  string
	UdevadmPath string
	// SessionID 为空时优先使用登录环境的 XDG_SESSION_ID，再按当前进程 PID 查询。
	// 环境值只作目标选择，必须再由 logind 核查所属 UID，不能作为权限证明。
	SessionID string
}

// Snapshot 与其他平台使用同形匿名别名，使调用方可复用返回类型而不改共享契约。
// USBKnown 区分确认无设备与来源未知；SessionPresent=nil 表示未知或不支持。
type Snapshot = struct {
	ObservedAt     time.Time
	USBDevices     []model.USBDevice
	USBKnown       bool
	SessionPresent *bool
}

type Source struct {
	config            Config
	runner            commandRunner
	platform          string
	uid, pid          int
	infrastructure    func() error
	pause             func(context.Context, time.Duration) error
	mu                sync.Mutex
	started           bool
	active, connected bool
	changed           chan struct{}
	baseline          *Snapshot
	lastErr           error
	sequence          uint64
	lastObservedAt    time.Time
}

var _ events.EventSource = (*Source)(nil)

func NewSource(config Config) *Source {
	if config.SessionID == "" {
		config.SessionID = os.Getenv("XDG_SESSION_ID")
	}
	return &Source{
		config:         config,
		runner:         execRunner{},
		platform:       runtime.GOOS,
		uid:            os.Getuid(),
		pid:            os.Getpid(),
		infrastructure: udevInfrastructure,
		pause:          pause,
		changed:        make(chan struct{}),
	}
}

func (*Source) Name() string { return "linux" }

func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func capabilitySet(usbErr, sessionErr error) []model.EventCapability {
	capability := func(kind model.EventKind, err error, fields []string) model.EventCapability {
		c := model.EventCapability{Kind: kind, Available: err == nil, FilterFields: fields}
		if err != nil {
			c.Reason = err.Error()
		}
		return c
	}
	// 筛选字段须携带统一命名空间前缀（source / usb.* / attributes.*），与规则校验及 macOS/Windows 来源对齐，
	// 避免桌面端与规则校验将合法的 Linux USB/会话筛选条件误拒为不支持字段。
	usbFields := []string{"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"}
	caps := []model.EventCapability{
		capability(model.EventUSBAdded, usbErr, append([]string(nil), usbFields...)),
		capability(model.EventUSBRemoved, usbErr, append([]string(nil), usbFields...)),
		capability(model.EventSessionStarted, sessionErr, []string{"source", "attributes.session_id"}),
		capability(model.EventResume, sessionErr, []string{"source"}),
		{Kind: model.EventCustom, Reason: "本来源不支持自定义、锁屏、解锁或显示热插拔事件；不会用USB或会话事件替代"},
		{Kind: model.EventTimer, Reason: "定时事件由调度器提供，Linux通知来源不产生此事件"},
	}
	if sessionErr == nil {
		caps[2].Reason = "仅系统总线中核验同UID的目标会话；不含锁屏或解锁"
		caps[3].Reason = "仅logind PrepareForSleep(false)；不含桌面用户总线事件"
	}
	return caps
}

func (s *Source) Capabilities(ctx context.Context) ([]model.EventCapability, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, caps, _ := s.open(ctx)
	if r != nil {
		if err := r.close(); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return caps, nil
}

func cloneSnapshot(value Snapshot) Snapshot {
	value.USBDevices = append([]model.USBDevice{}, value.USBDevices...)
	if value.SessionPresent != nil {
		present := *value.SessionPresent
		value.SessionPresent = &present
	}
	return value
}

func (s *Source) notifyLocked() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

func (s *Source) Snapshot(ctx context.Context) (Snapshot, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		s.mu.Lock()
		if !s.active {
			if !s.started {
				// 首次 Run 启动前阻塞等待，避免上层启动期 1ms 忙轮询；Run 结束后仍立即返错。
				changed := s.changed
				s.mu.Unlock()
				select {
				case <-ctx.Done():
					return Snapshot{}, ctx.Err()
				case <-changed:
					continue
				}
			}
			err := s.lastErr
			if err == nil {
				err = model.NewError(model.CodeBackendUnavailable, "Linux事件来源尚未运行或已经退出", nil)
			}
			s.mu.Unlock()
			return Snapshot{}, err
		}
		if s.connected && s.baseline != nil {
			value := cloneSnapshot(*s.baseline)
			s.mu.Unlock()
			return value, nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-changed:
		}
	}
}

func (s *Source) open(ctx context.Context) (*eventRound, []model.EventCapability, error) {
	childCtx, cancel := context.WithCancel(ctx)
	r := &eventRound{source: s, ctx: childCtx, cancel: cancel, queue: make(chan observation, 256), errors: make(chan error, 1)}
	if s.platform != "linux" {
		err := model.NewError(model.CodeUnsupportedOperation, "真实Linux事件来源仅能在Linux运行", nil)
		r.close()
		return nil, capabilitySet(err, err), err
	}
	usbErr := model.NewError(model.CodeBackendUnavailable, "未配置udevadm绝对路径", nil)
	var uerr error = usbErr
	if s.config.UdevadmPath != "" {
		uerr = validCommandPath(s.config.UdevadmPath)
		if uerr == nil {
			uerr = s.infrastructure()
		}
		if uerr == nil {
			var version []byte
			version, uerr = s.runner.run(childCtx, s.config.UdevadmPath, "--version")
			if uerr == nil {
				uerr = checkUdevVersion(version)
			}
		}
		if uerr == nil {
			var sub subscription
			sub, uerr = s.runner.start(childCtx, s.config.UdevadmPath, []string{"monitor", "--udev", "--property", "--subsystem-match=usb/usb_device"}, readyUdev)
			if uerr == nil {
				uerr = waitReady(childCtx, sub)
			}
			if uerr != nil && sub != nil {
				uerr = errors.Join(uerr, sub.Close())
			}
			if uerr == nil {
				r.usb = true
				r.attachUdev(sub)
			}
		}
	}
	var serr error = model.NewError(model.CodeBackendUnavailable, "未配置busctl绝对路径", nil)
	if s.config.BusctlPath != "" {
		var id *logindIdentity
		id, serr = s.probeLogind(childCtx)
		if serr == nil {
			var sub subscription
			sub, serr = s.runner.start(childCtx, s.config.BusctlPath, logindArguments(id.owner), readyNotify)
			if serr == nil {
				serr = waitReady(childCtx, sub)
			}
			if serr != nil && sub != nil {
				serr = errors.Join(serr, sub.Close())
			}
			if serr == nil {
				r.identity = id
				r.attachLogind(sub)
			}
		}
	}
	caps := capabilitySet(uerr, serr)
	if ctx.Err() != nil {
		cleanupErr := r.close()
		return nil, caps, errors.Join(ctx.Err(), cleanupErr)
	}
	if !r.usb && r.identity == nil {
		code := model.CodeBackendUnavailable
		for _, err := range []error{uerr, serr} {
			current := model.CodeOf(err)
			if current == model.CodePermissionDenied {
				code = model.CodePermissionDenied
				break
			}
			if code == model.CodeBackendUnavailable && current != model.CodeBackendUnavailable && current != model.CodeNotFound {
				code = current
			}
		}
		err := model.NewError(code, "没有可用的真实Linux事件来源: "+uerr.Error()+"; "+serr.Error(), errors.Join(uerr, serr))
		r.close()
		return nil, caps, err
	}
	return r, caps, nil
}

func (s *Source) publish(state baselineState) {
	value := Snapshot{ObservedAt: time.Now(), USBKnown: state.usbKnown, SessionPresent: state.present, USBDevices: make([]model.USBDevice, 0, len(state.devices))}
	for _, device := range state.devices {
		value.USBDevices = append(value.USBDevices, device)
	}
	sort.Slice(value.USBDevices, func(i, j int) bool { return value.USBDevices[i].Path < value.USBDevices[j].Path })
	s.mu.Lock()
	// 每次重连都先重新订阅并扫描内部状态，不能把旧基线当作新连接就绪凭据。
	// 对外快照仍固定为本 Run 首次成功启动的深副本；新 Run 会显式清空该基线。
	if s.baseline == nil {
		cloned := cloneSnapshot(value)
		s.baseline = &cloned
		if value.ObservedAt.After(s.lastObservedAt) {
			s.lastObservedAt = value.ObservedAt
		}
	}
	s.connected = true
	s.notifyLocked()
	s.mu.Unlock()
	slog.Debug("Linux事件来源已发布启动基线",
		"source", s.Name(),
		"usb_known", value.USBKnown,
		"usb_devices", len(value.USBDevices),
		"session_known", value.SessionPresent != nil,
	)
}

func (s *Source) Run(ctx context.Context, out chan<- model.Event) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if out == nil {
		return model.NewError(model.CodeInvalidRequest, "事件输出通道不能为空", nil)
	}
	s.mu.Lock()
	if s.active {
		s.mu.Unlock()
		return model.NewError(model.CodeInvalidRequest, "同一Linux来源不能并发运行", nil)
	}
	s.started, s.active, s.connected, s.baseline, s.lastErr = true, true, false, nil, nil
	s.notifyLocked()
	s.mu.Unlock()
	slog.Debug("Linux事件来源开始运行", "source", s.Name())
	defer func() {
		s.mu.Lock()
		s.active, s.connected, s.lastErr = false, false, result
		s.notifyLocked()
		s.mu.Unlock()
		slog.Debug("Linux事件来源已结束运行", "source", s.Name(), "has_error", result != nil)
	}()
	var delivered *baselineState
	for attempt := 0; attempt < 3; attempt++ {
		r, _, err := s.open(ctx)
		// 已经发生过真实断线时，重建连接的暂时缺席也计入同一个有限重试预算。
		retry := attempt > 0 && err != nil
		if err == nil {
			delivered, err, retry = s.consumeRound(ctx, r, out, delivered, attempt > 0)
			if ctx.Err() == nil && errors.Is(err, context.Canceled) {
				// 读取协程会因原始协议/容量错误取消本轮扫描，扫描返回的 Canceled
				// 不能覆盖真正根因，否则调用方会把数据丢失误判成正常退出。
				select {
				case original := <-r.errors:
					err = original
				default:
				}
			}
			s.mu.Lock()
			s.connected = false
			s.notifyLocked()
			s.mu.Unlock()
			if cleanupErr := r.close(); cleanupErr != nil {
				return errors.Join(err, cleanupErr)
			}
		}
		if ctx.Err() != nil {
			return model.NewError(model.CodeCanceled, "Linux事件来源已取消", errors.Join(ctx.Err(), err))
		}
		if !retry || (model.CodeOf(err) != model.CodeTransport && model.CodeOf(err) != model.CodeIO && model.CodeOf(err) != model.CodeBackendUnavailable) || attempt == 2 {
			slog.Warn("Linux事件来源停止且不再重试",
				"source", s.Name(),
				"attempt", attempt+1,
				"code", model.CodeOf(err),
				"error", err,
			)
			return err
		}
		// 最多三轮，且旧轮已全部释放；权限、协议、初扫与容量错误不可用无限重试掩盖。
		backoff := time.Duration(100*(1<<attempt)) * time.Millisecond
		slog.Warn("Linux事件来源订阅断开，准备退避重连",
			"source", s.Name(),
			"attempt", attempt+1,
			"backoff_ms", backoff.Milliseconds(),
			"error", err,
		)
		if err := s.pause(ctx, backoff); err != nil {
			return model.NewError(model.CodeCanceled, "等待重连已取消", err)
		}
	}
	return model.NewError(model.CodeInternal, "Linux事件来源未完成订阅", nil)
}
