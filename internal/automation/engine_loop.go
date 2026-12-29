package automation

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/model"
)

// engineLoop 仅由 Run 单 goroutine 拥有，避免将循环态字段散落至 Engine 或引入额外同步锁。
type engineLoop struct {
	engine         *Engine
	life           context.Context
	workers        *sync.WaitGroup
	scanned        chan scanOutcome
	completed      chan struct{}
	sourceSignals  <-chan daemon.SourceSignal
	scanSeq        uint64
	sourceDegraded bool
}

// Run 只运行一次，返回前取消并等待自己创建的全部工作，不关闭后台拥有的通道。
// 冷却在调用 Switch 前占位，既覆盖 switcher 队列中的排队时间，也覆盖提交后结果不确定的窗口。
func (e *Engine) Run(ctx context.Context) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return model.NewError(model.CodeInvalidRequest, "同一自动化实例只能Run一次", nil)
	}
	e.started = true
	ruleCount := len(e.rules)
	e.mu.Unlock()
	slog.Info("自动化规则引擎已启动", "rules", ruleCount)

	life, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
		e.mu.Lock()
		for _, pending := range e.pending {
			e.recordCandidate(pending, "canceled", model.SwitchRequest{}, nil, nil)
		}
		clear(e.pending)
		clear(e.buffered)
		e.scanning, e.buffered = false, nil
		e.mu.Unlock()
		slog.Info("自动化规则引擎已停止", "rules", ruleCount)
	}()

	loop := &engineLoop{
		engine:        e,
		life:          life,
		workers:       &workers,
		scanned:       make(chan scanOutcome, 1),
		completed:     make(chan struct{}, 1),
		sourceSignals: e.runtime.SourceSignals,
	}
	e.mu.Lock()
	if life.Err() == nil {
		loop.startScanLocked()
	}
	e.mu.Unlock()

	for {
		if err := life.Err(); err != nil {
			return err
		}
		jobs, timer, timerC := loop.drainExpiredDelays()
		loop.dispatchPendingJobs(jobs)
		result := loop.stepCycle(timerC)
		if timer != nil {
			timer.Stop()
		}
		if result != nil {
			return result
		}
	}
}

// startScanLocked 仅在主循环持有 e.mu 时调用。外部补扫在独立协程执行，期间继续消费长期
// 来源；有界缓存溢出或再次唤醒时废弃该轮结果，再取新基线，不能重播旧快照。
func (l *engineLoop) startScanLocked() {
	seq := l.scanSeq
	e := l.engine
	e.scanning = true
	e.invalidateUSB()
	e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_started"}})
	slog.Debug("自动化规则引擎启动USB基线补扫")
	l.workers.Add(1)
	go func() {
		defer l.workers.Done()
		baseline, err := e.runtime.Rescan(l.life)
		if err != nil && l.life.Err() != nil {
			// 退出仍须保留来源回收错误的本地根因；主循环可能已选择取消分支，
			// 不能要求它继续消费补扫结果才能留下诊断证据。
			e.mu.Lock()
			e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_failed"}, Error: operationError(err, "退出时补扫或来源回收失败")})
			e.mu.Unlock()
		}
		// Baseline 可能包含来源持有的切片，回到状态循环前先取得自己的副本。
		baseline.USBDevices = append([]model.USBDevice(nil), baseline.USBDevices...)
		if baseline.SessionPresent != nil {
			present := *baseline.SessionPresent
			baseline.SessionPresent = &present
		}
		l.scanned <- scanOutcome{seq: seq, baseline: baseline, err: err}
	}()
}

func (l *engineLoop) drainExpiredDelays() ([]switchJob, engineTimer, <-chan time.Time) {
	e := l.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.clock.Now()
	jobs, next := e.ready(now)
	var timer engineTimer
	var timerC <-chan time.Time
	if next >= 0 {
		timer = e.clock.NewTimer(next - e.clock.Now().Sub(now))
		timerC = timer.C()
	}
	return jobs, timer, timerC
}

func (l *engineLoop) dispatchPendingJobs(jobs []switchJob) {
	for _, job := range jobs {
		l.workers.Add(1)
		go func(job switchJob) {
			defer l.workers.Done()
			l.engine.switchOne(l.life, job)
			select {
			case l.completed <- struct{}{}:
			default:
			}
		}(job)
	}
}

func (l *engineLoop) stepCycle(timerC <-chan time.Time) error {
	select {
	case <-l.life.Done():
		return l.life.Err()
	case <-timerC:
		return nil
	case <-l.completed:
		return nil
	case <-l.engine.wake:
		return nil
	case sig, ok := <-l.sourceSignals:
		l.handleSourceSignal(sig, ok)
		return nil
	case event, open := <-l.engine.runtime.Events:
		return l.handleEvent(event, open)
	case outcome := <-l.scanned:
		l.handleScanOutcome(outcome)
		return nil
	}
}

func (l *engineLoop) handleSourceSignal(sig daemon.SourceSignal, ok bool) {
	if !ok {
		// 通道关闭后置 nil，防止 select 空转。
		l.sourceSignals = nil
		return
	}
	e := l.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	switch sig {
	case daemon.SourceDegraded:
		l.sourceDegraded = true
		l.scanSeq++
		e.scanAgain = false
		clear(e.buffered)
		e.buffered = nil
		e.invalidateUSB()
		slog.Info("自动化规则引擎收到事件源降级信号，已失效USB状态并等待恢复", "scan_seq", l.scanSeq)
	case daemon.SourceRecovered:
		l.sourceDegraded = false
		slog.Info("自动化规则引擎收到事件源恢复信号，准备重新补扫USB基线", "scanning", e.scanning)
		if e.scanning {
			e.scanAgain = true
		} else {
			l.startScanLocked()
		}
	}
}

func (l *engineLoop) handleEvent(event model.Event, open bool) error {
	if !open {
		return model.NewError(model.CodeBackendUnavailable, "后台事件通道已关闭", nil)
	}
	if err := event.Validate(); err != nil {
		return model.NewError(model.CodeInvalidRequest, "自动化收到非法事件", err)
	}
	e := l.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	needScan := e.observe(*cloneEvent(&event), true)
	if needScan && !l.sourceDegraded {
		if e.scanning {
			e.scanAgain = true
		} else {
			l.startScanLocked()
		}
	}
	return nil
}

func (l *engineLoop) handleScanOutcome(outcome scanOutcome) {
	e := l.engine
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scanning = false
	if e.scanAgain {
		e.scanAgain = false
		if l.sourceDegraded {
			clear(e.buffered)
			e.buffered = nil
			e.invalidateUSB()
			slog.Info("自动化基线补扫结果因事件源降级被丢弃，等待恢复后补扫", "outcome_seq", outcome.seq, "scan_seq", l.scanSeq)
			e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "事件源降级前补扫轮次已丢弃")})
			return
		}
		slog.Debug("自动化基线补扫结果被新一轮补扫取代")
		e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "被新补扫取代的轮次失败")})
		l.startScanLocked()
		return
	}
	if l.sourceDegraded || outcome.seq != l.scanSeq {
		// 降级或序号过期时严禁调 e.state.baseline，防止旧基线覆写 known=true 或重播脏缓冲。
		clear(e.buffered)
		e.buffered = nil
		e.invalidateUSB()
		slog.Info("自动化基线补扫结果因事件源降级或序号过期被丢弃", "outcome_seq", outcome.seq, "scan_seq", l.scanSeq, "source_degraded", l.sourceDegraded)
		e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_superseded"}, Error: operationError(outcome.err, "事件源降级前的过期补扫轮次已丢弃")})
		return
	}
	l.finishScanBaselineLocked(outcome)
}

func (l *engineLoop) finishScanBaselineLocked(outcome scanOutcome) {
	e := l.engine
	if outcome.err == nil {
		outcome.err = e.state.baseline(outcome.baseline)
	}
	if outcome.err != nil {
		e.invalidateUSB()
		clear(e.buffered)
		e.buffered = nil
		slog.Warn("自动化USB基线补扫失败，状态保持未知", "code", model.CodeOf(outcome.err), "error", outcome.err)
		e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_failed"}, Error: operationError(outcome.err, "新轮次补扫失败，USB状态保持未知")})
		return
	}
	slog.Debug("自动化USB基线补扫完成",
		"usb_known", outcome.baseline.USBKnown,
		"usb_devices", len(outcome.baseline.USBDevices),
		"buffered_events", len(e.buffered),
	)
	e.evaluate(nil, "baseline", true)
	buffered := e.buffered
	e.buffered = nil
	needScan := false
	for _, event := range buffered {
		if e.observe(event, false) {
			needScan = true
		}
	}
	e.addRecord(Record{Trigger: "rescan", Decision: Decision{Reason: "rescan_completed"}})
	if needScan {
		l.startScanLocked()
	}
}
