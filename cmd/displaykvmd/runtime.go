package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/backend"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/daemon"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/switcher"
	"github.com/orzlee/displayKvm/internal/update"
)

const managementLifetime = 15 * time.Minute

type runtimeRound struct {
	generation model.RuntimeGeneration
	cfg        config.Config
	rules      []automation.Rule
	schedules  []scheduler.Schedule
	service    *daemon.Daemon
	queue      *switcher.Queue
	diagnostic *diagnostics.Service
	engine     *scheduler.Scheduler
	life       context.Context
	cancel     context.CancelFunc
	done       chan error
	// closing、activePreview 及 latestPreview 均由 runtimeManager.mu 保护。
	// 关闭受理与 previewWG.Add 必须同锁排序，避免在 Wait 返回后再登记旧轮次后台任务。
	closing       bool
	previewWG     sync.WaitGroup
	activePreview string
	latestPreview string
}

type managedSession struct {
	view        model.CalibrationSession
	calibration *diagnostics.Calibration
	trial       *diagnostics.Trial
	preview     *model.InputPreviewStatus
}

type managedCommit struct {
	status       model.CommitStatus
	expires      time.Time
	cfg          config.Config
	rules        []automation.Rule
	schedules    []scheduler.Schedule
	calibration  *diagnostics.Calibration
	doc          *settings.Document
	historyEntry *settings.HistoryEntry
	isUndo       bool
	round        *runtimeRound
}

// runtimeManager 贯穿全部运行代，拥有提交表及唯一的 Apply 执行通道。
// 提交表仅在本进程内有效；容量耗尽时明确拒绝新提交，不淘汰旧 ID，防止客户端重发被误判为全新保存。
type runtimeManager struct {
	mu               sync.Mutex
	opts             options
	instance         *ipc.Instance
	selected         backend.Backend
	schedules        []scheduler.Schedule
	current          *runtimeRound
	reloadDone       chan struct{}
	sessions         map[string]*managedSession
	commits          map[model.RequestID]*managedCommit
	applying         bool
	shuttingDown     bool
	shutdownCh       chan struct{}
	operations       sync.WaitGroup
	requests         chan *managedCommit
	drain            func(context.Context, *daemon.Daemon) error
	registerSources  func(*daemon.Daemon, options) error
	settingsMu       sync.Mutex
	settingsWriter   *settings.Writer
	settingsSnapshot settings.Snapshot
	saveSettings     func(context.Context, settings.Document, settings.Revision) (settings.SaveResult, error)
	historyStore          *settings.HistoryStore
	logManager            *logging.Manager
	updateMu               sync.Mutex
	updateManager          *update.Manager
	updateCancel           context.CancelFunc
	updateTriggerWake      chan struct{}
	updatePendingTrigger   *update.TriggerRequest
	updateTriggerSeq       uint64
	updateCompletedSeq     uint64
	updateLastTriggerCode  string
	updateLastTriggerError string
	updateTopology         update.Topology
	updateStarted          bool
	updateTriggerInFlight  bool
	updateTriggerMode      update.TriggerMode
	updateWorkerWG         sync.WaitGroup
}

func newRuntimeManager(opts options, instance *ipc.Instance, selected backend.Backend, schedules []scheduler.Schedule) *runtimeManager {
	return &runtimeManager{
		opts:            opts,
		instance:        instance,
		selected:        selected,
		schedules:       cloneSchedules(schedules),
		sessions:        make(map[string]*managedSession),
		commits:         make(map[model.RequestID]*managedCommit),
		shutdownCh:      make(chan struct{}, 1),
		requests:        make(chan *managedCommit, 1),
		registerSources: registerPlatformSources,
		drain:           func(ctx context.Context, service *daemon.Daemon) error { return service.Drain(ctx) },
	}
}

// cloneSchedules 深拷贝日程及其可选直连动作指针，防止跨运行代或提交草稿共享同一 SwitchRequest 内存。
func cloneSchedules(schedules []scheduler.Schedule) []scheduler.Schedule {
	if schedules == nil {
		return nil
	}
	copied := make([]scheduler.Schedule, len(schedules))
	for i, schedule := range schedules {
		if schedule.Action != nil {
			action := *schedule.Action
			action.DisplayIDs = append([]model.DisplayID(nil), action.DisplayIDs...)
			schedule.Action = &action
		}
		copied[i] = schedule
	}
	return copied
}

func runtimeID(prefix string) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", model.NewError(model.CodeInternal, "无法生成管理身份", err)
	}
	return prefix + hex.EncodeToString(random[:]), nil
}

// dispatch 为常驻 IPC 监听器提供跨运行代热重载分发屏障：
// 常态下直接路由到当前运行代的 Daemon.Handle；换代期间（closeRound 至新轮次与配置发布就绪）
// 挂起新请求等待 reloadDone（受 ctx.Done 约束），随后无缝转发至新运行代，避免 connection refused 与端口抖动。
func (m *runtimeManager) dispatch(ctx context.Context, req model.Request) model.Response {
	for {
		m.mu.Lock()
		wait := m.reloadDone
		round := m.current
		m.mu.Unlock()
		if wait != nil {
			slog.Debug("IPC请求等待热重载屏障释放", "request_id", req.ID, "operation", req.Operation)
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return model.Response{
					Version:   model.ProtocolVersion,
					ID:        req.ID,
					Operation: req.Operation,
					Error:     ipc.PublicError(ctx.Err()),
				}
			}
		}
		if round == nil {
			slog.Warn("IPC请求被拒绝：当前没有可用运行代", "request_id", req.ID, "operation", req.Operation)
			return model.Response{
				Version:   model.ProtocolVersion,
				ID:        req.ID,
				Operation: req.Operation,
				Error:     model.NewError(model.CodeBackendUnavailable, "后台运行代不可用", nil),
			}
		}
		return round.service.Handle(ctx, req)
	}
}

func (m *runtimeManager) startRound(ctx context.Context, cfg config.Config, rules []automation.Rule, schedules []scheduler.Schedule) (_ *runtimeRound, result error) {
	if err := scheduler.ValidateSchedulesWithConfig(cfg, schedules); err != nil {
		return nil, err
	}
	id, err := runtimeID("run-")
	if err != nil {
		return nil, err
	}
	queue, err := switcher.New(m.selected, cfg)
	if err != nil {
		return nil, err
	}
	embeddedStarted := false
	defer func() {
		if result != nil && !embeddedStarted {
			result = errors.Join(result, queue.Close())
		}
	}()
	service, err := daemon.New(queue)
	if err != nil {
		return nil, err
	}
	diagnostic, err := diagnostics.New(queue, cfg)
	if err != nil {
		return nil, err
	}
	if err := m.registerSources(service, m.opts); err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(ctx)
	// 每轮固定独立日程副本；闭包不能捕获启动时 m.schedules，否则日程保存后的
	// 下一次配置或规则提交会恢复旧日程，导致提交回执与实际调度输入不一致。
	round := &runtimeRound{
		generation: model.RuntimeGeneration(id),
		cfg:        cfg,
		rules:      rules,
		schedules:  cloneSchedules(schedules),
		service:    service,
		queue:      queue,
		diagnostic: diagnostic,
		life:       life,
		cancel:     cancel,
		done:       make(chan error, 1),
	}
	defer func() {
		if result != nil {
			cancel()
		}
	}()
	if len(rules) > 0 || len(round.schedules) > 0 {
		if err := service.RegisterAutomation(func(runtime daemon.AutomationRuntime) (daemon.Automation, error) {
			engine, err := scheduler.New(runtime, cfg, rules, round.schedules, scheduler.Options{})
			if err == nil {
				m.mu.Lock()
				round.engine = engine
				m.mu.Unlock()
			}
			return engine, err
		}); err != nil {
			return nil, err
		}
	}
	if err := service.RegisterManagement(func(ctx context.Context, request model.ManagementRequest) (model.ManagementResponse, error) {
		return m.management(ctx, round, request)
	}, func(caps []model.EventCapability) []model.EventCapability { return m.capabilities(round, caps) }); err != nil {
		return nil, err
	}
	embeddedStarted = true
	go func() {
		err := service.RunEmbedded(life)
		m.closeRound(round)
		round.done <- err
	}()
	select {
	case <-service.Ready():
		slog.Info("后台运行代已就绪",
			"generation", round.generation,
			"displays", len(cfg.Displays),
			"rules", len(rules),
			"schedules", len(round.schedules),
		)
		return round, nil
	case err := <-round.done:
		if err == nil {
			err = model.NewError(model.CodeBackendUnavailable, "新运行代启动前提前退出", nil)
		}
		slog.Error("后台运行代启动失败", "generation", round.generation, "error", ipc.PublicError(err))
		return nil, err
	}
}

// closeRound 先封闭受理，再在锁外取消；即使服务因其它错误自行退出，也必须
// 在发布 round.done 前建立同一屏障。原生写及恢复由 Daemon 的 Queue.Close 收口，
// 调用方随后在锁外等待 previewWG，确保会话最终状态已经发布而非仅硬件已停止。
func (m *runtimeManager) closeRound(round *runtimeRound) {
	m.mu.Lock()
	round.closing = true
	m.mu.Unlock()
	round.cancel()
}

func (m *runtimeManager) reload() (config.Config, []automation.Rule, []scheduler.Schedule, error) {
	// 保存报错不代表原文件未变，只重读当前 Writer 绑定的完整文档；不能借
	// 启动副本或其它文件拼接恢复，否则会把未知磁盘结果伪装成已回滚。
	return m.reloadUnifiedSettings()
}

func timerRuntimeState(configured bool, caps []model.EventCapability) model.TimerRuntimeState {
	timer := model.TimerRuntimeState{Configured: configured}
	for _, capability := range caps {
		if capability.Kind == model.EventResume {
			timer.ResumeAvailable = capability.Available
		}
		if capability.Kind == model.EventTimer {
			timer.Reason, timer.Running = capability.Reason, capability.Available
		}
	}
	timer.SkipGuaranteed = timer.Running && timer.ResumeAvailable
	return timer
}

func (m *runtimeManager) capabilities(round *runtimeRound, caps []model.EventCapability) []model.EventCapability {
	m.mu.Lock()
	engine := round.engine
	running := m.current == round && engine != nil && !m.applying
	m.mu.Unlock()
	enabled := false
	if engine != nil {
		for _, status := range engine.Status() {
			enabled = enabled || status.Schedule.Enabled && status.NextTrigger != nil
		}
	}
	resume := false
	resumeReason := ""
	for _, capability := range caps {
		if capability.Kind == model.EventResume {
			resume = capability.Available
			resumeReason = capability.Reason
		}
	}
	sourceErrSummary := ""
	if round.service != nil {
		var parts []string
		seen := make(map[string]bool)
		for _, sourceErr := range round.service.SourceErrors() {
			if sourceErr == nil {
				continue
			}
			msg := ipc.PublicError(sourceErr).Message
			if msg != "" && !seen[msg] {
				seen[msg] = true
				parts = append(parts, msg)
			}
		}
		if len(parts) > 0 {
			sourceErrSummary = strings.Join(parts, "；")
		}
	}
	for i := range caps {
		if caps[i].Kind == model.EventTimer {
			caps[i].Available = running && enabled
			if caps[i].Available {
				caps[i].Reason = "日程触发事件或直连切换动作；恢复跳过保证取决于真实恢复来源"
			} else {
				caps[i].Reason = "未配置启用的日程或当前日程运行实例尚未可用"
			}
			if !resume {
				caps[i].Reason += "；没有真实恢复来源，不能保证休眠错过跳过"
			}
			if sourceErrSummary != "" {
				caps[i].Reason += "；事件来源降级：" + sourceErrSummary
			} else if !resume && resumeReason != "" {
				caps[i].Reason += "；" + resumeReason
			}
			caps[i].FilterFields = []string{"name", "source", "attributes.scheduled_at", "attributes.timezone", "attributes.missed_policy"}
		}
	}
	return caps
}
