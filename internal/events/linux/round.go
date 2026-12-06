package linux

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
		data, err := s.runner.run(r.ctx, s.config.UdevadmPath, "info", "--export-db")
		if err != nil {
			return state, err
		}
		state.devices, err = parseUSBDatabase(data)
		if err != nil {
			return state, err
		}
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

func (s *Source) baselineScan(ctx context.Context, r *eventRound) (baselineState, []observation, error) {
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
			return state, nil, ctx.Err()
		case err := <-r.errors:
			return state, nil, err
		case value := <-r.queue:
			if err := appendObservation(value); err != nil {
				return state, nil, err
			}
		case result := <-done:
			if result.err != nil {
				return state, nil, result.err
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
			return state, nil, ctx.Err()
		case err := <-r.errors:
			return state, nil, err
		}
		for {
			select {
			case <-ack:
				goto next
			case <-ctx.Done():
				return state, nil, ctx.Err()
			case err := <-r.errors:
				return state, nil, err
			case value := <-r.queue:
				if err := appendObservation(value); err != nil {
					return state, nil, err
				}
			}
		}
	next:
	}
	for {
		select {
		case err := <-r.errors:
			return state, nil, err
		case value := <-r.queue:
			if err := appendObservation(value); err != nil {
				return state, nil, err
			}
		default:
			goto reconciled
		}
	}
reconciled:
	resumes := make([]observation, 0)
	for _, value := range buffer {
		if value.usb != nil && value.usb.kind == model.EventUSBRemoved {
			// 设备可能在扫描读到它之前已移除，因而既不在数据库也没有完整移除身份。
			// 基线只需确认该路径缺席，不发送事件，所以不能套用增量的身份补全要求。
			delete(state.devices, value.usb.device.Path)
			continue
		}
		if _, err := s.apply(r, state, value); err != nil {
			return state, nil, err
		}
		if value.signal.kind == model.EventResume {
			resumes = append(resumes, value)
		}
	}
	return state, resumes, nil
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

func (s *Source) consumeRound(ctx context.Context, r *eventRound, out chan<- model.Event) (error, bool) {
	state, pending, err := s.baselineScan(ctx, r)
	if err != nil {
		return err, false
	}
	s.publish(state)
	for {
		var value observation
		if len(pending) > 0 {
			value, pending = pending[0], pending[1:]
		} else {
			select {
			case <-ctx.Done():
				return ctx.Err(), false
			case err := <-r.errors:
				return err, true
			case value = <-r.queue:
			}
		}
		event, err := s.apply(r, state, value)
		if err != nil {
			return err, false
		}
		if event == nil {
			continue
		}
		slog.Debug("Linux事件来源投递系统事件",
			"source", s.Name(),
			"event_id", event.ID,
			"kind", event.Kind,
		)
		select {
		case <-ctx.Done():
			return ctx.Err(), false
		case err := <-r.errors:
			return err, true
		case out <- *event:
		}
	}
}
