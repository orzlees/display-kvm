package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

const maxScanPollWait = 32 * time.Millisecond

var defaultProvidedKinds = []model.EventKind{
	model.EventUSBAdded,
	model.EventUSBRemoved,
	model.EventSessionStarted,
	model.EventResume,
}

// rescan串行执行临时来源轮次，防止同一来源同时打开多轮原生通知。任一来源失败
// 都返回未知基线与错误，不把旧设备、零值或已知空列表冒充本次成功观测。
func (d *Daemon) rescan(ctx context.Context) (Baseline, error) {
	d.mu.Lock()
	factories := append([]SourceFactory(nil), d.sources...)
	life, draining := d.life, d.draining
	if life != nil && life.Err() != nil {
		d.mu.Unlock()
		return Baseline{}, life.Err()
	}
	if draining {
		d.mu.Unlock()
		return Baseline{}, model.NewError(model.CodeBackendUnavailable, "后台正在排空，未执行补扫", nil)
	}
	d.active.Add(1)
	d.mu.Unlock()
	defer d.active.Done()
	operation, cancel := context.WithTimeout(ctx, model.DefaultRequestTimeout)
	defer cancel()
	if life != nil {
		stop := context.AfterFunc(life, cancel)
		defer stop()
	}
	select {
	case d.scanGate <- struct{}{}:
		defer func() { <-d.scanGate }()
	case <-operation.Done():
		return Baseline{}, operation.Err()
	}
	if err := operation.Err(); err != nil {
		return Baseline{}, err
	}
	if len(factories) == 0 {
		return Baseline{}, model.NewError(model.CodeBackendUnavailable, "未注册可补扫的事件来源", nil)
	}
	var baseline Baseline
	var minUSBAt, maxAnyAt time.Time
	for _, factory := range factories {
		source := factory()
		if source == nil {
			return Baseline{}, model.NewError(model.CodeBackendUnavailable, "补扫工厂返回空来源", nil)
		}
		value, err := scanRound(operation, source)
		if err != nil {
			slog.Warn("事件来源补扫失败", "source", source.Name(), "error", ipc.PublicError(err))
			return Baseline{}, err
		}
		if value.ObservedAt.After(maxAnyAt) {
			maxAnyAt = value.ObservedAt
		}
		if value.USBKnown {
			// 多源并存时仅以含 USB 能力的来源最早观测时间作基线水位，
			// 避免后序无 USB 能力的来源抬高水位导致窗口内 USB 事件被误判 stale。
			if minUSBAt.IsZero() || value.ObservedAt.Before(minUSBAt) {
				minUSBAt = value.ObservedAt
			}
			baseline.USBKnown = true
			baseline.USBDevices = append(baseline.USBDevices, value.USBDevices...)
		}
		if value.SessionPresent != nil {
			if baseline.SessionPresent != nil && *baseline.SessionPresent != *value.SessionPresent {
				return Baseline{}, model.NewError(model.CodeBackendUnavailable, "来源的会话观测冲突，保留未知", nil)
			}
			present := *value.SessionPresent
			baseline.SessionPresent = &present
		}
	}
	if baseline.USBKnown {
		baseline.ObservedAt = minUSBAt
	} else {
		baseline.ObservedAt = maxAnyAt
	}
	slog.Debug("事件来源补扫完成",
		"sources", len(factories),
		"usb_known", baseline.USBKnown,
		"usb_devices", len(baseline.USBDevices),
	)
	return baseline, nil
}

func scanRound(ctx context.Context, source Source) (baseline Baseline, result error) {
	life, cancel := context.WithCancel(ctx)
	output := make(chan model.Event, 64)
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for range output {
			// 临时补扫轮次只取基线，不重播监听事件，避免与长期来源重复触发规则。
		}
	}()
	runDone := make(chan struct{})
	var runError error
	go func() {
		defer close(runDone)
		runError = source.Run(life, output)
	}()
	defer func() {
		cancel()
		<-runDone
		close(output)
		<-drainDone
		// 取消后的context错误属于正常回收，真实清理错误仍须反馈，不能发布假成功。
		if remaining := nonCancellation(runError); remaining != nil {
			baseline = Baseline{}
			result = errors.Join(result, remaining)
		}
	}()
	value, err := waitSourceSnapshot(life, source, runDone)
	if err != nil {
		select {
		case <-runDone:
			if runError != nil {
				return Baseline{}, errors.Join(err, runError)
			}
		default:
		}
		return Baseline{}, err
	}
	return value, nil
}

// waitSourceSnapshot 在 Run 协程并行启动后短退避等待 Snapshot 就绪（1ms 指数倍增封顶 32ms）。
// 仅在 CodeBackendUnavailable 时重试，避免重连或补扫在来源尚未 active 时死锁或空转。
func waitSourceSnapshot(ctx context.Context, source Source, runDone <-chan struct{}) (Baseline, error) {
	wait := time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return Baseline{}, err
		}
		value, err := source.Snapshot(ctx)
		if err == nil {
			if err := ctx.Err(); err != nil {
				return Baseline{}, err
			}
			select {
			case <-runDone:
				return Baseline{}, model.NewError(model.CodeBackendUnavailable, "补扫来源已停止，基线不可用", nil)
			default:
			}
			if value.ObservedAt.IsZero() {
				return Baseline{}, model.NewError(model.CodeBackendUnavailable, "补扫缺少原始观测时间", nil)
			}
			value.USBDevices = append([]model.USBDevice(nil), value.USBDevices...)
			if value.SessionPresent != nil {
				present := *value.SessionPresent
				value.SessionPresent = &present
			}
			return value, nil
		}
		// Run在新协程开始，Snapshot可能先看到尚未active。只等待同一新轮次启动；
		// 已运行来源的Snapshot固定不刷新，成功后绝不重复调用它作为后续补扫。
		if model.CodeOf(err) != model.CodeBackendUnavailable {
			return Baseline{}, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Baseline{}, ctx.Err()
		case <-runDone:
			timer.Stop()
			return Baseline{}, err
		case <-timer.C:
		}
		if wait < maxScanPollWait {
			wait *= 2
			if wait > maxScanPollWait {
				wait = maxScanPollWait
			}
		}
	}
}

// 取消常与原生关闭错误通过errors.Join一起返回。只移除纯context分支，不能因为
// errors.Is(err, context.Canceled)为true就吞掉同一错误树中的资源回收失败。
func nonCancellation(err error) error {
	if err == nil || err == context.Canceled || err == context.DeadlineExceeded {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var remaining error
		for _, child := range joined.Unwrap() {
			remaining = errors.Join(remaining, nonCancellation(child))
		}
		return remaining
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok && wrapped.Unwrap() != nil {
		remaining := nonCancellation(wrapped.Unwrap())
		if remaining == nil {
			return nil
		}
		if model.CodeOf(err) == model.CodeCanceled || model.CodeOf(err) == model.CodeTimeout {
			return remaining
		}
	}
	return err
}

// providedFromCaps 识别事件来源实际提供的事件种类，排除 EventCustom/EventTimer。
// 三端来源在子系统故障但 Capabilities 返回 err==nil 时仍会携带非空 FilterFields，
// 静态不支持的种类则 Available==false 且 FilterFields 为空。若结果为空则兜底 4 类默认事件。
func providedFromCaps(caps []model.EventCapability, probeErr error) map[model.EventKind]bool {
	provided := make(map[model.EventKind]bool)
	for _, capability := range caps {
		if capability.Kind == model.EventCustom || capability.Kind == model.EventTimer {
			continue
		}
		if capability.Available || len(capability.FilterFields) > 0 {
			provided[capability.Kind] = true
		}
	}
	if len(provided) == 0 {
		for _, kind := range defaultProvidedKinds {
			provided[kind] = true
		}
	}
	return provided
}

func (d *Daemon) sourceFailed(index int, err error) {
	slog.Warn("事件来源进入降级不可用状态", "source_index", index, "error", ipc.PublicError(err))
	d.mu.Lock()
	defer d.mu.Unlock()
	wasErr := d.sourceErrs[index] != nil
	d.sourceErrs[index] = err
	if len(d.provided) <= index {
		grown := make([]map[model.EventKind]bool, index+1)
		copy(grown, d.provided)
		d.provided = grown
	}
	if len(d.caps[index]) == 0 {
		provided := providedFromCaps(nil, err)
		d.provided[index] = provided
		for _, kind := range defaultProvidedKinds {
			if provided[kind] {
				d.caps[index] = append(d.caps[index], model.EventCapability{Kind: kind})
			}
		}
	} else if len(d.provided[index]) == 0 {
		d.provided[index] = providedFromCaps(d.caps[index], err)
	}
	provided := d.provided[index]
	reason := "事件来源不可用：" + ipc.PublicError(err).Error()
	for i := range d.caps[index] {
		// 仅改写该来源实际提供的能力项，保留静态不支持项的原始说明。
		if !provided[d.caps[index][i].Kind] {
			continue
		}
		d.caps[index][i].Available = false
		d.caps[index][i].Reason = reason
	}
	if !wasErr {
		d.broadcastSignalLocked(SourceDegraded)
	}
}

// SourceErrors保留来源的真实本地根因用于诊断，网络只发送有界能力说明。
func (d *Daemon) SourceErrors() []error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]error(nil), d.sourceErrs...)
}

func (d *Daemon) eventCapabilities() []model.EventCapability {
	d.mu.Lock()
	defer d.mu.Unlock()
	kinds := []model.EventKind{model.EventUSBAdded, model.EventUSBRemoved, model.EventSessionStarted, model.EventResume, model.EventCustom, model.EventTimer}
	merged := make(map[model.EventKind]model.EventCapability, len(kinds))
	// 优先级：0=默认未注册，1=静态不支持，2=来源提供但故障/不可用，3=可用。
	// 保证后序静态不支持项不会覆写前序来源的真实故障根因。
	rank := make(map[model.EventKind]int, len(kinds))
	for _, kind := range kinds {
		merged[kind] = model.EventCapability{Kind: kind, Reason: "未注册提供此能力的事件来源"}
	}
	for sourceIndex, caps := range d.caps {
		var provided map[model.EventKind]bool
		if sourceIndex < len(d.provided) {
			provided = d.provided[sourceIndex]
		}
		for _, capability := range caps {
			if capability.Validate() != nil {
				continue
			}
			candidateRank := 1
			if capability.Available {
				candidateRank = 3
			} else if provided[capability.Kind] || len(capability.FilterFields) > 0 {
				candidateRank = 2
			}
			if candidateRank > rank[capability.Kind] {
				merged[capability.Kind] = capability
				rank[capability.Kind] = candidateRank
			}
		}
	}
	// 自定义入口的可用性取决于实际消费者；仅注册来源不代表自动化已经装配。
	custom := model.EventCapability{Kind: model.EventCustom, Available: d.consumers > 0, Reason: "仅接受custom事件；接受不表示已切换", FilterFields: []string{"name", "source"}}
	if d.consumers == 0 {
		custom.Reason = "尚未接入自动化消费者"
	}
	merged[model.EventCustom] = custom
	var output []model.EventCapability
	for _, kind := range kinds {
		output = append(output, merged[kind])
	}
	return cloneCapabilities(output)
}

func cloneCapabilities(caps []model.EventCapability) []model.EventCapability {
	copy := append([]model.EventCapability(nil), caps...)
	for index := range copy {
		copy[index].FilterFields = append([]string(nil), copy[index].FilterFields...)
	}
	return copy
}
