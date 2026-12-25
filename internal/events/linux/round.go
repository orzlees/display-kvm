package linux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/model"
)

type observation struct {
	usb    *udevRecord
	signal logindSignal
	at     time.Time
}

type eventRound struct {
	source        *Source
	ctx           context.Context
	cancel        context.CancelFunc
	subscriptions []subscription
	barriers      []chan chan struct{}
	queue         chan observation
	errors        chan error
	wg            sync.WaitGroup
	usb           bool
	identity      *logindIdentity
}

func (r *eventRound) fail(err error) {
	select {
	case r.errors <- err:
	default:
	}
	r.cancel()
}

func (r *eventRound) enqueue(value observation) error {
	select {
	case <-r.ctx.Done():
		return r.ctx.Err()
	default:
	}
	select {
	case r.queue <- value:
		return nil
	default:
		return model.NewError(model.CodeMessageTooLarge, "启动或消费期间通知超过256项缓存，不能静默丢弃", nil)
	}
}

func (r *eventRound) close() error {
	// 先取消所有发送与扫描，再回收每个真实子进程，最后等待读取协程。
	// 不关闭调用者的输出通道；未完全回收前不得启动下一轮订阅。
	r.cancel()
	var failures []error
	for _, sub := range r.subscriptions {
		if err := sub.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	r.wg.Wait()
	return errors.Join(failures...)
}

func waitReady(ctx context.Context, sub subscription) error {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-sub.Ready():
		if err != nil {
			return err
		}
		select {
		case <-sub.Done():
			if err := sub.Err(); err != nil {
				return err
			}
			return model.NewError(model.CodeTransport, "订阅在就绪期间退出", nil)
		default:
			return nil
		}
	case <-sub.Done():
		if err := sub.Err(); err != nil {
			return err
		}
		return model.NewError(model.CodeTransport, "订阅在就绪前退出", nil)
	case <-timer.C:
		return model.NewError(model.CodeTimeout, "真实事件订阅未在时限内确认监听就绪", context.DeadlineExceeded)
	}
}

func (r *eventRound) pump(sub subscription, consume func(string) error) {
	barrier := make(chan chan struct{})
	r.subscriptions = append(r.subscriptions, sub)
	r.barriers = append(r.barriers, barrier)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		read := func(line string, ok bool) error {
			if !ok {
				if err := sub.Err(); err != nil {
					return err
				}
				return model.NewError(model.CodeTransport, "事件订阅输出意外关闭", nil)
			}
			return consume(line)
		}
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-sub.Done():
				err := sub.Err()
				if err == nil {
					err = model.NewError(model.CodeTransport, "事件订阅已断开", nil)
				}
				r.fail(err)
				return
			case line, ok := <-sub.Lines():
				if err := read(line, ok); err != nil {
					r.fail(err)
					return
				}
			case ack := <-barrier:
				// 初扫结束后先读完当前已排队的通知，防止调度延迟把扫描期间的 USB 变化
				// 错当成初始新增。边界后的真实变化继续增量发送，不宣称硬件事务原子性。
				for {
					select {
					case <-r.ctx.Done():
						return
					case line, ok := <-sub.Lines():
						if err := read(line, ok); err != nil {
							r.fail(err)
							return
						}
					default:
						close(ack)
						goto drained
					}
				}
			drained:
			}
		}
	}()
}

func (r *eventRound) attachUdev(sub subscription) {
	fields := make(map[string]string)
	started := false
	r.pump(sub, func(line string) error {
		if line == "" {
			if !started {
				return nil
			}
			record, err := parseUdevRecord(fields)
			fields, started = make(map[string]string), false
			if err != nil {
				return err
			}
			if record != nil {
				return r.enqueue(observation{usb: record, at: time.Now()})
			}
			return nil
		}
		if strings.HasPrefix(line, "UDEV ") {
			if started {
				return model.NewError(model.CodeUnsupportedProtocol, "udev通知缺少记录结束边界", nil)
			}
			started = true
			return nil
		}
		key, value, ok := strings.Cut(line, "=")
		if !started || !ok || key == "" {
			return model.NewError(model.CodeUnsupportedProtocol, "udev通知属性格式无效", nil)
		}
		if len(fields) >= 128 || len(value) > 4096 {
			return model.NewError(model.CodeMessageTooLarge, "udev通知属性超过容量限制", nil)
		}
		if previous, exists := fields[key]; exists && previous != value {
			return model.NewError(model.CodeUnsupportedProtocol, "udev通知含冲突的重复属性", nil)
		}
		fields[key] = value
		return nil
	})
}

func (r *eventRound) attachLogind(sub subscription) {
	r.pump(sub, func(line string) error {
		if line == "" {
			return nil
		}
		signal, err := parseLogindSignal(line, r.identity.owner)
		if err != nil {
			return err
		}
		if signal.session != "" && signal.session != r.identity.session {
			return nil
		}
		if signal.kind != "" || signal.removed {
			return r.enqueue(observation{signal: signal, at: time.Now()})
		}
		return nil
	})
}

type baselineState struct {
	devices  map[string]model.USBDevice
	usbKnown bool
	present  *bool
}

type scanResult struct {
	state baselineState
	err   error
}

func (s *Source) scan(r *eventRound) (baselineState, error) {
	state := baselineState{devices: make(map[string]model.USBDevice), usbKnown: r.usb}
	if r.usb {
		var devices map[string]model.USBDevice
		err := s.runner.runStream(r.ctx, s.config.UdevadmPath, []string{"info", "--export-db"}, func(reader io.Reader) error {
			var parseErr error
			devices, parseErr = parseUSBDatabaseStream(reader)
			return parseErr
		})
		if err != nil {
			return state, err
		}
		state.devices = devices
	}
	if r.identity != nil {
		present, err := s.sessionSnapshot(r.ctx, r.identity)
		if err != nil {
			return state, err
		}
		state.present = &present
	}
	return state, nil
}

func (s *Source) baselineScan(ctx context.Context, r *eventRound) (baselineState, []observation, time.Time, error) {
	done := make(chan scanResult, 1)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		state, err := s.scan(r)
		done <- scanResult{state: state, err: err}
	}()
	buffer := make([]observation, 0)
	appendObservation := func(value observation) error {
		if len(buffer) >= 256 {
			return model.NewError(model.CodeMessageTooLarge, "初扫期间通知超过256项缓存", nil)
		}
		buffer = append(buffer, value)
		return nil
	}
	var state baselineState
	for {
		select {
		case <-ctx.Done():
			return state, nil, time.Time{}, ctx.Err()
		case err := <-r.errors:
			return state, nil, time.Time{}, err
		case value := <-r.queue:
			if err := appendObservation(value); err != nil {
				return state, nil, time.Time{}, err
			}
		case result := <-done:
			if result.err != nil {
				return state, nil, time.Time{}, result.err
			}
			state = result.state
			goto scanned
		}
	}
scanned:
	for _, barrier := range r.barriers {
		ack := make(chan struct{})
		select {
		case barrier <- ack:
		case <-ctx.Done():
			return state, nil, time.Time{}, ctx.Err()
		case err := <-r.errors:
			return state, nil, time.Time{}, err
		}
		for {
			select {
			case <-ack:
				goto next
			case <-ctx.Done():
				return state, nil, time.Time{}, ctx.Err()
			case err := <-r.errors:
				return state, nil, time.Time{}, err
			case value := <-r.queue:
				if err := appendObservation(value); err != nil {
					return state, nil, time.Time{}, err
				}
			}
		}
	next:
	}
	for {
		select {
		case err := <-r.errors:
			return state, nil, time.Time{}, err
		case value := <-r.queue:
			if err := appendObservation(value); err != nil {
				return state, nil, time.Time{}, err
			}
		default:
			goto reconciled
		}
	}
reconciled:
	// 锚定队列排空时刻作为重连差分基准时间，避免后续慢消费者阻塞期间采样的新时间
	// 越过已提前入队的实时事件，导致下游 automation 按 stale 静默丢弃真实变化。
	reconciledAt := time.Now()
	resumes := make([]observation, 0)
	for _, value := range buffer {
		if value.usb != nil && value.usb.kind == model.EventUSBRemoved {
			// 设备可能在扫描读到它之前已移除，因而既不在数据库也没有完整移除身份。
			// 基线只需确认该路径缺席，不发送事件，所以不能套用增量的身份补全要求。
			delete(state.devices, value.usb.device.Path)
			continue
		}
		if _, err := s.apply(r, state, value); err != nil {
			return state, nil, time.Time{}, err
		}
		if value.signal.kind == model.EventResume {
			resumes = append(resumes, value)
		}
	}
	return state, resumes, reconciledAt, nil
}

func (s *Source) apply(r *eventRound, state baselineState, value observation) (*model.Event, error) {
	event := &model.Event{Source: s.Name(), ObservedAt: value.at}
	if value.usb != nil {
		record := value.usb
		device := record.device
		previous, known := state.devices[device.Path]
		if record.kind == model.EventUSBRemoved {
			// remove 可缺少旧数据库已删除的身份字段；只沿同一 DEVPATH 复用已确认身份。
			// 未知设备不能凭零 VID/PID 或空序列号猜测，必须显式失败。
			if !record.identified {
				if !known {
					return nil, model.NewError(model.CodeIdentityAmbiguous, "USB移除缺少身份且本轮没有对应基线", nil)
				}
				device = previous
			} else if known && device.VendorID == previous.VendorID && device.ProductID == previous.ProductID && device.Serial == "" {
				device.Serial = previous.Serial
			}
			delete(state.devices, device.Path)
		} else {
			state.devices[device.Path] = device
		}
		event.Kind, event.USB = record.kind, &device
	} else {
		signal := value.signal
		if signal.session != "" {
			if signal.session != r.identity.session {
				return nil, nil
			}
			if signal.removed {
				if state.present != nil {
					*state.present = false
				}
				return nil, nil
			}
			if err := s.verifySession(r.ctx, signal.path, signal.session); err != nil {
				return nil, err
			}
			if state.present != nil {
				*state.present = true
			}
			event.Attributes = map[string]string{"session_id": signal.session}
		}
		event.Kind = signal.kind
	}
	if event.Kind == "" {
		return nil, nil
	}
	s.sequence++
	event.ID = fmt.Sprintf("linux-%d-%d", event.ObservedAt.UnixNano(), s.sequence)
	if err := event.Validate(); err != nil {
		return nil, err
	}
	return event, nil
}

func cloneBaselineState(state baselineState) *baselineState {
	copied := baselineState{
		devices:  make(map[string]model.USBDevice, len(state.devices)),
		usbKnown: state.usbKnown,
	}
	for k, v := range state.devices {
		copied.devices[k] = v
	}
	if state.present != nil {
		present := *state.present
		copied.present = &present
	}
	return &copied
}

type reconnectDelta struct {
	kind      model.EventKind
	device    model.USBDevice
	sessionID string
	isSession bool
}

func buildReconnectDeltas(prev, curr baselineState, identity *logindIdentity) []reconnectDelta {
	var deltas []reconnectDelta
	// 仅在双轮都确认 USB 可用时补发差分，避免能力单侧切换时伪造移除或新增。
	if prev.usbKnown && curr.usbKnown {
		prevPaths := make([]string, 0, len(prev.devices))
		for p := range prev.devices {
			prevPaths = append(prevPaths, p)
		}
		sort.Strings(prevPaths)
		for _, p := range prevPaths {
			oldDev := prev.devices[p]
			newDev, ok := curr.devices[p]
			if !ok || newDev != oldDev {
				deltas = append(deltas, reconnectDelta{kind: model.EventUSBRemoved, device: oldDev})
			}
		}
		currPaths := make([]string, 0, len(curr.devices))
		for p := range curr.devices {
			currPaths = append(currPaths, p)
		}
		sort.Strings(currPaths)
		for _, p := range currPaths {
			newDev := curr.devices[p]
			oldDev, ok := prev.devices[p]
			if !ok || newDev != oldDev {
				deltas = append(deltas, reconnectDelta{kind: model.EventUSBAdded, device: newDev})
			}
		}
	}
	// 会话启动补发严格限定 false -> true 且携带 session_id，避免重复触发已有会话。
	if prev.present != nil && !*prev.present && curr.present != nil && *curr.present && identity != nil {
		deltas = append(deltas, reconnectDelta{
			kind:      model.EventSessionStarted,
			sessionID: identity.session,
			isSession: true,
		})
	}
	return deltas
}

func applyDeltaToDelivered(delivered *baselineState, delta reconnectDelta) {
	if delta.isSession {
		present := true
		delivered.present = &present
		return
	}
	if delta.kind == model.EventUSBRemoved {
		delete(delivered.devices, delta.device.Path)
		return
	}
	if delta.kind == model.EventUSBAdded {
		delivered.devices[delta.device.Path] = delta.device
	}
}

func applyEventToDelivered(delivered *baselineState, event *model.Event) {
	switch event.Kind {
	case model.EventUSBRemoved:
		if event.USB != nil {
			delete(delivered.devices, event.USB.Path)
		}
	case model.EventUSBAdded:
		if event.USB != nil {
			delivered.devices[event.USB.Path] = *event.USB
		}
	case model.EventSessionStarted:
		if delivered.present != nil {
			*delivered.present = true
		}
	}
}

func (s *Source) advanceObservedAt(at time.Time) time.Time {
	if at.IsZero() {
		at = time.Now()
	}
	// 保持单调递增（不调用 .UTC() 剥离单调时钟），防重连差分与已入队实时事件交界
	// 触发下游 automation stale 丢事件或同刻 rescan_required。
	if !s.lastObservedAt.IsZero() && !at.After(s.lastObservedAt) {
		at = s.lastObservedAt.Add(time.Nanosecond)
	}
	s.lastObservedAt = at
	return at
}

func (s *Source) consumeRound(ctx context.Context, r *eventRound, out chan<- model.Event, delivered *baselineState, allowScanRetry bool) (*baselineState, error, bool) {
	state, pending, reconciledAt, err := s.baselineScan(ctx, r)
	if err != nil {
		return delivered, err, allowScanRetry
	}
	// 先发布新连接就绪状态再发送重连差分，防止慢消费者或无缓冲通道阻塞 Snapshot。
	s.publish(state)
	if delivered == nil {
		delivered = cloneBaselineState(state)
	} else {
		if !(delivered.usbKnown && state.usbKnown) {
			delivered.usbKnown = state.usbKnown
			clear(delivered.devices)
			for k, v := range state.devices {
				delivered.devices[k] = v
			}
		}
		if !(delivered.present != nil && !*delivered.present && state.present != nil && *state.present && r.identity != nil) {
			if state.present != nil {
				present := *state.present
				delivered.present = &present
			} else {
				delivered.present = nil
			}
		}
		deltas := buildReconnectDeltas(*delivered, state, r.identity)
		for _, delta := range deltas {
			event := model.Event{
				Source:     s.Name(),
				ObservedAt: s.advanceObservedAt(reconciledAt),
				Kind:       delta.kind,
			}
			if delta.isSession {
				event.Attributes = map[string]string{"session_id": delta.sessionID}
			} else {
				device := delta.device
				event.USB = &device
			}
			s.sequence++
			event.ID = fmt.Sprintf("linux-%d-%d", event.ObservedAt.UnixNano(), s.sequence)
			if err := event.Validate(); err != nil {
				return delivered, err, false
			}
			slog.Debug("Linux事件来源补发重连差分事件",
				"source", s.Name(),
				"event_id", event.ID,
				"kind", event.Kind,
			)
			select {
			case <-ctx.Done():
				return delivered, ctx.Err(), false
			case err := <-r.errors:
				return delivered, err, true
			case out <- event:
				applyDeltaToDelivered(delivered, delta)
			}
		}
	}
	for {
		var value observation
		if len(pending) > 0 {
			value, pending = pending[0], pending[1:]
		} else {
			select {
			case <-ctx.Done():
				return delivered, ctx.Err(), false
			case err := <-r.errors:
				return delivered, err, true
			case value = <-r.queue:
			}
		}
		event, err := s.apply(r, state, value)
		if err != nil {
			return delivered, err, false
		}
		if event == nil {
			if value.usb == nil && value.signal.removed && r.identity != nil && value.signal.session == r.identity.session && delivered.present != nil {
				// SessionRemoved 静默更新状态不发事件，必须同步演进 delivered 以便重连后能识别 false->true。
				*delivered.present = false
			}
			continue
		}
		event.ObservedAt = s.advanceObservedAt(event.ObservedAt)
		event.ID = fmt.Sprintf("linux-%d-%d", event.ObservedAt.UnixNano(), s.sequence)
		slog.Debug("Linux事件来源投递系统事件",
			"source", s.Name(),
			"event_id", event.ID,
			"kind", event.Kind,
		)
		select {
		case <-ctx.Done():
			return delivered, ctx.Err(), false
		case err := <-r.errors:
			return delivered, err, true
		case out <- *event:
			applyEventToDelivered(delivered, event)
		}
	}
}
