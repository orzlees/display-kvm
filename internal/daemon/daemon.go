// Package daemon 统一拥有队列、事件来源、自动化与请求生命周期。它不访问后端，
// 生产环境必须传入 switcher.Queue 的唯一实例；配置重建须先等待本后台 Run 退出及旧队列 Close。
package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/events"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

// Queue仅暴露后台使用的串行操作，生产实现为switcher.Queue，不向来源或客户端
// 交付Backend。Close必须等待在途操作结束，否则退出后可能仍有显示器写入者。
type Queue interface {
	Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error)
	Enumerate(context.Context) ([]model.Device, error)
	Close() error
}

// Baseline与三平台Snapshot的匿名别名同形，保持未知、已知空集合和原观测时间。
type Baseline = struct {
	ObservedAt     time.Time
	USBDevices     []model.USBDevice
	USBKnown       bool
	SessionPresent *bool
}

type Source interface {
	events.EventSource
	Snapshot(context.Context) (Baseline, error)
}

// SourceFactory每次必须构造全新来源。来源Snapshot仅属于该次Run的固定启动基线，
// 唤醒补扫不能复用长期监听实例的旧Snapshot，也不能并发重启同一个来源对象。
type SourceFactory func() Source

// SourceSignal 表示事件源监督状态边沿变化，供自动化层失效缓存或触发重扫。
type SourceSignal uint8

const (
	SourceDegraded  SourceSignal = 1
	SourceRecovered SourceSignal = 2
)

const (
	defaultSourceRetryBase = 500 * time.Millisecond
	defaultSourceRetryMax  = 30 * time.Second
	invalidEventLogWindow  = time.Minute
	invalidEventLogBurst   = 3
)

type AutomationRuntime struct {
	Events        <-chan model.Event
	SourceSignals <-chan SourceSignal
	Switch        func(context.Context, model.SwitchRequest) (model.SwitchResult, error)
	Rescan        func(context.Context) (Baseline, error)
}

type Automation interface {
	// Run必须响应ctx，返回前等待其创建的工作结束；不得关闭后台拥有的Events。
	Run(context.Context) error
}

// AutomationFactory仅构造实例，不启动工作；实际生命周期统一由后台调用Run管理。
type AutomationFactory func(AutomationRuntime) (Automation, error)

type responseDrain struct {
	done   chan struct{}
	err    error
	closed bool
}

type invalidEventLogLimiter struct {
	windowStart  time.Time
	windowLogged int
	suppressed   int
	totalDropped int
}

func (l *invalidEventLogLimiter) record(now time.Time, event model.Event, err error) {
	if l.windowStart.IsZero() || now.Sub(l.windowStart) >= invalidEventLogWindow {
		if l.suppressed > 0 {
			slog.Error("事件转发防线上一时间窗汇总丢弃非法事件",
				"suppressed", l.suppressed,
				"dropped_total", l.totalDropped,
			)
		}
		l.windowStart = now
		l.windowLogged = 0
		l.suppressed = 0
	}
	l.totalDropped++
	if l.windowLogged < invalidEventLogBurst {
		l.windowLogged++
		slog.Error("事件转发防线拦截并丢弃非法越界事件",
			"source", event.Source,
			"kind", event.Kind,
			"dropped_total", l.totalDropped,
			"error", ipc.PublicError(err),
		)
		return
	}
	l.suppressed++
}

func (l *invalidEventLogLimiter) flush() {
	if l.suppressed > 0 {
		slog.Error("事件转发防线退出前汇总丢弃非法事件",
			"suppressed", l.suppressed,
			"dropped_total", l.totalDropped,
		)
		l.suppressed = 0
	}
}

type Daemon struct {
	queue Queue
	mu    sync.Mutex
	// 注册表在Run前冻结；started不会复位，防止已关闭队列被同一后台再次使用。
	started            bool
	sources            []SourceFactory
	automations        []AutomationFactory
	caps               [][]model.EventCapability
	provided           []map[model.EventKind]bool
	sourceErrs         []error
	signalOutputs      []chan SourceSignal
	life               context.Context
	ready              chan struct{}
	input              chan model.Event
	consumers          int
	scanGate           chan struct{}
	active             sync.WaitGroup
	management         ManagementHandler
	capabilityOverlay  func([]model.EventCapability) []model.EventCapability
	draining           bool
	responses          int
	automationInFlight int
	drain              *responseDrain
	// 未导出退避钩子：单测可注入毫秒级确定性退避，零值时使用默认 500ms..30s 与 ±20% 抖动。
	retryBase     time.Duration
	retryMax      time.Duration
	sourceBackoff func(round int) time.Duration
}

func New(queue Queue) (*Daemon, error) {
	if queue == nil {
		return nil, model.NewError(model.CodeBackendUnavailable, "后台必须拥有唯一切换队列", nil)
	}
	return &Daemon{queue: queue, ready: make(chan struct{}), scanGate: make(chan struct{}, 1)}, nil
}

// Ready在后台完成自动化构造、事件转发协程与事件来源能力探测后关闭，
// 供嵌入式运行管理器确认新运行代已可对外提供服务再开放请求屏障。
func (d *Daemon) Ready() <-chan struct{} {
	return d.ready
}

// Handle暴露请求处理入口，供常驻IPC监听器跨运行代直接分发，与Run内部处理完全一致。
func (d *Daemon) Handle(ctx context.Context, request model.Request) model.Response {
	return d.handle(ctx, request)
}

func (d *Daemon) RegisterEventSource(factory SourceFactory) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started || factory == nil {
		return model.NewError(model.CodeInvalidRequest, "事件来源只能在Run之前注册且工厂不能为空", nil)
	}
	d.sources = append(d.sources, factory)
	return nil
}

func (d *Daemon) RegisterAutomation(factory AutomationFactory) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started || factory == nil {
		return model.NewError(model.CodeInvalidRequest, "自动化只能在Run之前注册且工厂不能为空", nil)
	}
	d.automations = append(d.automations, factory)
	return nil
}

// Run接管监听器与队列，阻塞到取消或失败。调用者须先通过ipc.Acquire持有系统锁，
// 监听127.0.0.1:0并发布私有端点，系统锁只能在Run返回以后释放。
func (d *Daemon) Run(ctx context.Context, listener net.Listener, token string) error {
	return d.runLifecycle(ctx, listener, token, true)
}

// RunEmbedded仅运行自动化、事件来源、转发与队列回收生命周期，不接管或关闭任何IPC监听器；
// 供常驻IPC进程在同一回环端口与认证令牌下无缝热重载运行代，并严格维持唯一队列与Drain屏障。
func (d *Daemon) RunEmbedded(ctx context.Context) error {
	return d.runLifecycle(ctx, nil, "", false)
}

func (d *Daemon) runLifecycle(ctx context.Context, listener net.Listener, token string, serveIPC bool) (result error) {
	life, cancel, factories, automationFactories, err := d.beginLifecycle(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	defer func() {
		if closeErr := d.queue.Close(); closeErr != nil {
			result = errors.Join(result, closeErr)
		}
	}()
	defer d.stopRuntime(cancel)
	if serveIPC {
		if listener == nil {
			return model.NewError(model.CodeInvalidRequest, "后台监听器不能为空", nil)
		}
		defer listener.Close()
		if err := ipc.ValidateListener(listener, token); err != nil {
			return err
		}
	}

	automations, outputs, signalOutputs, err := d.initAutomations(automationFactories)
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	failures := make(chan error, len(automations)+1)
	cleanupFailures := make(chan error, len(automations)+len(factories))
	// 通道始终由后台创建与关闭。退出先取消全部生产者并等待，再关闭输入；转发者
	// 结束后才关闭每个消费者通道，不会与来源或IPC发送并发关闭同一通道。
	forwardDone := d.startForwarder(life, outputs)
	d.startAutomations(life, cancel, automations, &workers, failures, cleanupFailures)
	initial := d.probeInitialSources(life, factories)
	d.startSourceSupervisors(life, factories, initial, &workers, cleanupFailures)
	if d.ready != nil {
		close(d.ready)
	}
	slog.Info("守护进程生命周期已就绪",
		"serve_ipc", serveIPC,
		"event_sources", len(factories),
		"automations", len(automations),
	)
	result = d.serveOrWaitLifecycle(life, cancel, listener, token, serveIPC)
	return d.awaitShutdown(ctx, cancel, &workers, forwardDone, outputs, signalOutputs, failures, cleanupFailures, serveIPC, result)
}

func (d *Daemon) beginLifecycle(ctx context.Context) (context.Context, context.CancelFunc, []SourceFactory, []AutomationFactory, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return nil, nil, nil, nil, model.NewError(model.CodeInvalidRequest, "同一后台只能Run一次", nil)
	}
	d.started = true
	life, cancel := context.WithCancel(ctx)
	d.life, d.input, d.consumers = life, make(chan model.Event, 64), len(d.automations)
	factories := append([]SourceFactory(nil), d.sources...)
	automationFactories := append([]AutomationFactory(nil), d.automations...)
	d.caps = make([][]model.EventCapability, len(factories))
	d.provided = make([]map[model.EventKind]bool, len(factories))
	d.sourceErrs = make([]error, len(factories))
	return life, cancel, factories, automationFactories, nil
}

func (d *Daemon) initAutomations(automationFactories []AutomationFactory) ([]Automation, []chan model.Event, []chan SourceSignal, error) {
	outputs := make([]chan model.Event, len(automationFactories))
	signalOutputs := make([]chan SourceSignal, len(automationFactories))
	automations := make([]Automation, len(automationFactories))
	for index, factory := range automationFactories {
		outputs[index] = make(chan model.Event, 64)
		signalOutputs[index] = make(chan SourceSignal, 1)
		runtime := AutomationRuntime{
			Events:        outputs[index],
			SourceSignals: signalOutputs[index],
			Switch:        d.switchRequest,
			Rescan:        d.rescan,
		}
		automation, err := factory(runtime)
		if err != nil {
			return nil, nil, nil, err
		}
		if automation == nil {
			return nil, nil, nil, model.NewError(model.CodeInvalidRequest, "自动化工厂返回空实例", nil)
		}
		automations[index] = automation
	}
	d.mu.Lock()
	d.signalOutputs = signalOutputs
	d.mu.Unlock()
	return automations, outputs, signalOutputs, nil
}

func (d *Daemon) startForwarder(life context.Context, outputs []chan model.Event) <-chan struct{} {
	forwardDone := make(chan struct{})
	go func() {
		defer close(forwardDone)
		var limiter invalidEventLogLimiter
		defer limiter.flush()
		for {
			select {
			case <-life.Done():
				return
			case event := <-d.input:
				if err := event.Validate(); err != nil {
					// superviseSource 与 emit 已前置拦截非法事件；此处作为最后防线仅限频记错并丢弃越界畸形事件，
					// 绝不写入 failures 或调用 cancel() 误杀整个主进程生命周期。
					limiter.record(time.Now(), event, err)
					continue
				}
				// outputs 为每个自动化消费者维护 64 槽有界缓冲；若单个慢消费者塞满其通道，
				// 扇出将在此背压直至消费者取走或 life 取消，避免无界内存增长。
				for _, output := range outputs {
					select {
					case output <- cloneEvent(event):
					case <-life.Done():
						return
					}
				}
			}
		}
	}()
	return forwardDone
}

func (d *Daemon) startAutomations(
	life context.Context,
	cancel context.CancelFunc,
	automations []Automation,
	workers *sync.WaitGroup,
	failures chan<- error,
	cleanupFailures chan<- error,
) {
	for _, automation := range automations {
		workers.Add(1)
		go func() {
			defer workers.Done()
			err := automation.Run(life)
			if life.Err() == nil {
				if err == nil {
					err = model.NewError(model.CodeBackendUnavailable, "自动化意外停止", nil)
				}
				slog.Error("自动化运行协程意外退出，后台即将停止", "error", ipc.PublicError(err))
				failures <- err
				cancel()
			} else if remaining := nonCancellation(err); remaining != nil {
				slog.Warn("自动化退出清理阶段返回错误", "error", ipc.PublicError(remaining))
				cleanupFailures <- remaining
			}
		}()
	}
}

func (d *Daemon) serveOrWaitLifecycle(life context.Context, cancel context.CancelFunc, listener net.Listener, token string, serveIPC bool) error {
	if !serveIPC {
		<-life.Done()
		cancel()
		return life.Err()
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- ipc.Serve(life, listener, token, d.handle) }()
	select {
	case result := <-serverDone:
		cancel()
		return result
	case <-life.Done():
		cancel()
		return <-serverDone
	}
}

func (d *Daemon) awaitShutdown(
	ctx context.Context,
	cancel context.CancelFunc,
	workers *sync.WaitGroup,
	forwardDone <-chan struct{},
	outputs []chan model.Event,
	signalOutputs []chan SourceSignal,
	failures <-chan error,
	cleanupFailures chan error,
	serveIPC bool,
	result error,
) error {
	// Serve（若启用）已经关闭并等待全部连接处理器；来源及自动化都响应同一个取消 context。
	// rescan 自身等待临时来源回收，queue.Close 最后等待所有后端工作，不遗留第二写入者。
	workers.Wait()
	d.stopRuntime(cancel)
	<-forwardDone
	close(d.input)
	for _, output := range outputs {
		close(output)
	}
	d.mu.Lock()
	d.signalOutputs = nil
	d.mu.Unlock()
	for _, signalOutput := range signalOutputs {
		close(signalOutput)
	}
	close(cleanupFailures)
	var cleanupError error
	for err := range cleanupFailures {
		cleanupError = errors.Join(cleanupError, err)
	}
	slog.Info("守护进程生命周期已停止", "serve_ipc", serveIPC, "has_cleanup_error", cleanupError != nil)
	select {
	case err := <-failures:
		return errors.Join(err, cleanupError)
	default:
		if cleanupError != nil {
			return errors.Join(result, cleanupError)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return result
	}
}

func (d *Daemon) switchRequest(ctx context.Context, request model.SwitchRequest) (model.SwitchResult, error) {
	d.mu.Lock()
	life := d.life
	if life == nil || life.Err() != nil || d.draining {
		d.mu.Unlock()
		return model.SwitchResult{}, model.NewError(model.CodeBackendUnavailable, "后台尚未运行、正在排空或已经停止", nil)
	}
	d.active.Add(1)
	d.automationInFlight++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.automationInFlight--
		// 仅在排空计数归零时关闭完成通道，严禁将自动化切屏业务错误并入 d.drain.err 阻断热重载。
		if d.drain != nil && !d.drain.closed && d.responses+d.automationInFlight == 0 {
			d.drain.closed = true
			close(d.drain.done)
		}
		d.mu.Unlock()
		d.active.Done()
	}()
	operation, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	defer stop()
	defer cancel()
	return d.queue.Switch(operation, request)
}

func (d *Daemon) stopRuntime(cancel context.CancelFunc) {
	cancel()
	// Runtime可被消费者保留或在其工作协程调用。取消后通过同一注册锁建立屏障，
	// 新调用已不能登记；随后等待全部已登记Switch/Rescan，避免与Wait并发新增计数。
	d.mu.Lock()
	d.mu.Unlock() //nolint:staticcheck // SA2001: 锁屏障确保取消后无新增 active 登记
	d.active.Wait()
}

func cloneEvent(event model.Event) model.Event {
	if event.USB != nil {
		usb := *event.USB
		event.USB = &usb
	}
	if event.Attributes != nil {
		attributes := make(map[string]string, len(event.Attributes))
		for key, value := range event.Attributes {
			attributes[key] = value
		}
		event.Attributes = attributes
	}
	return event
}
