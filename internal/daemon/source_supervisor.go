package daemon

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

type initialSourceState struct {
	source Source
	failed bool
}

func (d *Daemon) probeInitialSources(life context.Context, factories []SourceFactory) []initialSourceState {
	initial := make([]initialSourceState, len(factories))
	for index, factory := range factories {
		source := factory()
		if source == nil {
			d.sourceFailed(index, model.NewError(model.CodeBackendUnavailable, "事件来源工厂返回空实例", nil))
			initial[index].failed = true
			continue
		}
		probe, finish := context.WithTimeout(life, model.DefaultRequestTimeout)
		caps, err := source.Capabilities(probe)
		finish()
		if err == nil {
			for _, capability := range caps {
				if err = capability.Validate(); err != nil {
					break
				}
			}
		}
		if err != nil {
			d.sourceFailed(index, err)
			initial[index].failed = true
			continue
		}
		d.mu.Lock()
		d.caps[index] = cloneCapabilities(caps)
		d.provided[index] = providedFromCaps(caps, nil)
		d.mu.Unlock()
		initial[index].source = source
	}
	return initial
}

func (d *Daemon) startSourceSupervisors(
	life context.Context,
	factories []SourceFactory,
	initial []initialSourceState,
	workers *sync.WaitGroup,
	cleanupFailures chan<- error,
) {
	for index, factory := range factories {
		state := initial[index]
		workers.Add(1)
		go func() {
			defer workers.Done()
			d.superviseSource(life, index, factory, state.source, state.failed, cleanupFailures)
		}()
	}
}

func (d *Daemon) emit(ctx context.Context, event model.Event) error {
	d.mu.Lock()
	life, input, consumers, draining := d.life, d.input, d.consumers, d.draining
	if life == nil || consumers == 0 || life.Err() != nil || draining {
		d.mu.Unlock()
		return model.NewError(model.CodeBackendUnavailable, "后台尚未接入自动化消费者，未接受自定义事件", nil)
	}
	// 与 switchRequest/rescan 对称登记 active，确保 stopRuntime 在 close(d.input) 前排空在途 emit。
	d.active.Add(1)
	d.mu.Unlock()
	defer d.active.Done()
	if event.Kind != model.EventCustom {
		return model.NewError(model.CodeInvalidRequest, "外部入口只接受自定义事件", nil)
	}
	if err := event.Validate(); err != nil {
		return err
	}
	select {
	case <-life.Done():
		return life.Err()
	case <-ctx.Done():
		return ctx.Err()
	case input <- cloneEvent(event):
		return nil
	}
}

// sendLatestSignal 在单槽信号通道上抽旧写新，保证不阻塞且不丢失最新状态边沿。
// 调用方须持有 d.mu 且保证 ch 在 workers.Wait() 之前不会被关闭。
func sendLatestSignal(ch chan SourceSignal, sig SourceSignal) {
	if ch == nil {
		return
	}
	for {
		select {
		case ch <- sig:
			return
		default:
		}
		select {
		case <-ch:
		default:
		}
	}
}

func (d *Daemon) broadcastSignalLocked(sig SourceSignal) {
	for _, ch := range d.signalOutputs {
		sendLatestSignal(ch, sig)
	}
}

func (d *Daemon) allSourcesHealthyLocked() bool {
	for _, err := range d.sourceErrs {
		if err != nil {
			return false
		}
	}
	return true
}

func (d *Daemon) sourceRecovered(index int, caps []model.EventCapability, aborted *atomic.Bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if aborted != nil && aborted.Load() {
		return false
	}
	d.caps[index] = cloneCapabilities(caps)
	d.provided[index] = providedFromCaps(caps, nil)
	wasErr := d.sourceErrs[index] != nil
	d.sourceErrs[index] = nil
	if wasErr && d.allSourcesHealthyLocked() {
		d.broadcastSignalLocked(SourceRecovered)
	}
	return true
}

func (d *Daemon) nextSourceBackoff(round int) time.Duration {
	d.mu.Lock()
	fn := d.sourceBackoff
	base, max := d.retryBase, d.retryMax
	d.mu.Unlock()
	if fn != nil {
		return fn(round)
	}
	if base <= 0 {
		base = defaultSourceRetryBase
	}
	if max <= 0 {
		max = defaultSourceRetryMax
	}
	if max < base {
		max = base
	}
	delay := base
	for i := 1; i < round && delay < max; i++ {
		if delay > max/2 {
			delay = max
			break
		}
		delay *= 2
	}
	// ±20% 抖动避免多事件源同步重连产生惊群。
	jittered := time.Duration(float64(delay) * (0.8 + rand.Float64()*0.4))
	if jittered <= 0 {
		return time.Millisecond
	}
	return jittered
}

func (d *Daemon) superviseSource(life context.Context, index int, factory SourceFactory, initialSource Source, initialFailed bool, cleanupFailures chan<- error) {
	round := 0
	if initialFailed {
		round = 1
	}
	for {
		if life.Err() != nil {
			return
		}
		source, caps, ok, stopped := d.acquireSupervisedSource(life, index, round, factory, initialSource)
		if stopped {
			return
		}
		if !ok {
			round++
			continue
		}
		connectedAt, stopped := d.runSourceSession(life, index, round, source, caps, cleanupFailures)
		if stopped {
			return
		}
		if !connectedAt.IsZero() && time.Since(connectedAt) >= defaultSourceRetryMax {
			round = 1
		} else {
			round++
		}
	}
}

func (d *Daemon) acquireSupervisedSource(
	life context.Context,
	index int,
	round int,
	factory SourceFactory,
	initialSource Source,
) (Source, []model.EventCapability, bool, bool) {
	if round == 0 {
		// 首轮探测已同步成功，直接复用已构造实例以保持轮次计数一致。
		return initialSource, nil, true, false
	}
	timer := time.NewTimer(d.nextSourceBackoff(round))
	select {
	case <-life.Done():
		timer.Stop()
		return nil, nil, false, true
	case <-timer.C:
	}
	source := factory()
	if source == nil {
		d.sourceFailed(index, model.NewError(model.CodeBackendUnavailable, "事件来源工厂返回空实例", nil))
		return nil, nil, false, false
	}
	probe, finish := context.WithTimeout(life, model.DefaultRequestTimeout)
	caps, err := source.Capabilities(probe)
	finish()
	if err == nil {
		for _, capability := range caps {
			if err = capability.Validate(); err != nil {
				break
			}
		}
	}
	if err != nil {
		if life.Err() != nil {
			return nil, nil, false, true
		}
		d.sourceFailed(index, err)
		return nil, nil, false, false
	}
	return source, caps, true, false
}

func (d *Daemon) runSourceSession(
	life context.Context,
	index int,
	round int,
	source Source,
	caps []model.EventCapability,
	cleanupFailures chan<- error,
) (time.Time, bool) {
	sourceCtx, cancelSource := context.WithCancel(life)
	srcOut := make(chan model.Event, 64)
	runDone := make(chan struct{})
	var runErr error
	go func() {
		defer close(runDone)
		runErr = source.Run(sourceCtx, srcOut)
	}()
	var aborted atomic.Bool
	forwardSrcDone := make(chan struct{})
	go func() {
		defer close(forwardSrcDone)
		d.forwardSourceEvents(sourceCtx, cancelSource, index, srcOut, runDone, &aborted)
	}()

	connectedAt, ok, stopped := d.confirmSourceConnected(life, sourceCtx, cancelSource, index, round, source, caps, srcOut, runDone, forwardSrcDone, &runErr, &aborted, cleanupFailures)
	if stopped {
		return time.Time{}, true
	}
	if !ok {
		return time.Time{}, false
	}

	<-runDone
	cancelSource()
	close(srcOut)
	<-forwardSrcDone
	if d.reportSourceShutdown(life, index, runErr, cleanupFailures) {
		return time.Time{}, true
	}
	if !aborted.Load() {
		if runErr == nil {
			runErr = model.NewError(model.CodeBackendUnavailable, "事件来源意外停止", nil)
		}
		d.sourceFailed(index, runErr)
	}
	return connectedAt, false
}

func (d *Daemon) confirmSourceConnected(
	life context.Context,
	sourceCtx context.Context,
	cancelSource context.CancelFunc,
	index int,
	round int,
	source Source,
	caps []model.EventCapability,
	srcOut chan model.Event,
	runDone <-chan struct{},
	forwardSrcDone <-chan struct{},
	runErr *error,
	aborted *atomic.Bool,
	cleanupFailures chan<- error,
) (time.Time, bool, bool) {
	if round < 1 {
		return time.Now(), true, false
	}
	// 重连轮次必须先并发起 Run 与 srcOut 转发，再短退避探 Snapshot，防止先调 Snapshot 死锁。
	probe, finish := context.WithTimeout(sourceCtx, model.DefaultRequestTimeout)
	_, snapErr := waitSourceSnapshot(probe, source, runDone)
	finish()
	if snapErr == nil && !aborted.Load() {
		if d.sourceRecovered(index, caps, aborted) {
			return time.Now(), true, false
		}
		return time.Time{}, true, false
	}
	cancelSource()
	<-runDone
	close(srcOut)
	<-forwardSrcDone
	if d.reportSourceShutdown(life, index, *runErr, cleanupFailures) {
		return time.Time{}, false, true
	}
	if !aborted.Load() {
		failErr := snapErr
		if remaining := nonCancellation(*runErr); remaining != nil {
			failErr = errors.Join(failErr, remaining)
		}
		if failErr == nil {
			failErr = model.NewError(model.CodeBackendUnavailable, "事件来源重连探测失败", nil)
		}
		d.sourceFailed(index, failErr)
	}
	return time.Time{}, false, false
}

func (d *Daemon) forwardSourceEvents(
	sourceCtx context.Context,
	cancelSource context.CancelFunc,
	index int,
	srcOut <-chan model.Event,
	runDone <-chan struct{},
	aborted *atomic.Bool,
) {
	for {
		select {
		case <-sourceCtx.Done():
			return
		case event, ok := <-srcOut:
			if !ok {
				return
			}
			if err := event.Validate(); err != nil {
				// 单源畸形事件仅隔离该来源并进退避重连，严禁取消守护进程主 life。
				slog.Error("事件来源产生非法事件，仅隔离该来源并进入退避重连",
					"source_index", index,
					"source", event.Source,
					"kind", event.Kind,
					"error", ipc.PublicError(err),
				)
				aborted.Store(true)
				d.sourceFailed(index, model.NewError(model.CodeInvalidRequest, "事件来源产生非法事件，已隔离等待重连", err))
				cancelSource()
				// 排空缓冲直至 Run 退出，防止来源在响应取消前阻塞写 srcOut。
				for {
					select {
					case <-runDone:
						return
					case <-srcOut:
					}
				}
			}
			select {
			case d.input <- cloneEvent(event):
			case <-sourceCtx.Done():
				return
			}
		}
	}
}

func (d *Daemon) reportSourceShutdown(life context.Context, index int, runErr error, cleanupFailures chan<- error) bool {
	if life.Err() == nil {
		return false
	}
	if remaining := nonCancellation(runErr); remaining != nil {
		d.sourceFailed(index, remaining)
		cleanupFailures <- remaining
	}
	return true
}
