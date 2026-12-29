package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func encodeRules(cfg config.Config, rules []automation.Rule) ([]byte, error) {
	if err := automation.ValidateRules(cfg, rules); err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []automation.Rule{}
	}
	data, err := json.Marshal(struct {
		Version int               `json:"version"`
		Rules   []automation.Rule `json:"rules"`
	}{1, rules})
	if err != nil {
		return nil, err
	}
	if _, err := automation.LoadRules(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return data, nil
}

func encodeSchedules(schedules []scheduler.Schedule) ([]byte, error) {
	if err := scheduler.ValidateSchedules(schedules); err != nil {
		return nil, err
	}
	if schedules == nil {
		schedules = []scheduler.Schedule{}
	}
	data, err := json.Marshal(struct {
		Version   int                  `json:"version"`
		Schedules []scheduler.Schedule `json:"schedules"`
	}{1, schedules})
	if err != nil {
		return nil, err
	}
	if _, err := scheduler.LoadSchedules(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return data, nil
}

func managementError(field, text string) *model.Error {
	err := model.NewError(model.CodeInvalidRequest, text, nil)
	err.Field = field
	return err
}

func managementData(data json.RawMessage, target any) error {
	if len(data) == 0 {
		return managementError("data", "操作缺少数据")
	}
	if err := model.DecodeJSON(data, target); err != nil {
		return model.NewError(model.CodeInvalidRequest, "管理数据结构无效", err)
	}
	return nil
}

// requireJSONFields 单次解码 JSON 对象并逐项确认必填字段已显式提供且非 null，
// 避免同一载荷重复反序列化，同时防止 0 值合法字段（如 vcp_set 的 value=0）被静默落成默认值。
func requireJSONFields(data json.RawMessage, required ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		field := "data"
		if len(required) == 1 {
			field = required[0]
		}
		return managementError(field, "管理数据结构无效")
	}
	for _, field := range required {
		raw, ok := fields[field]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return managementError(field, "操作缺少必填字段")
		}
	}
	return nil
}

// requireJSONField 用于在 0 值为合法业务值的协议载荷（如 vcp_set 的 value=0）中确认调用方显式提供了字段，
// 防止 JSON 缺省字段或 null 被 Go 结构体解码静默落成 0 值而误写硬件。
func requireJSONField(data json.RawMessage, field string) error {
	return requireJSONFields(data, field)
}

func (m *runtimeManager) management(ctx context.Context, round *runtimeRound, request model.ManagementRequest) (model.ManagementResponse, error) {
	if err := request.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	m.mu.Lock()
	response := model.ManagementResponse{Generation: round.generation}
	if m.current != nil {
		response.Generation = m.current.generation
	}
	if request.Action == model.ManagementCommitStatus {
		return m.handleCommitStatusLocked(request, response)
	}
	if request.Action == model.ManagementUpdateGet {
		return m.handleUpdateGetLocked(round, request, response)
	}
	if request.Action == model.ManagementActionShutdown {
		return m.handleShutdownLocked(round, request, response)
	}
	if m.current != round || round.closing || m.shuttingDown || m.applying && request.Action != model.ManagementTrialStop {
		m.mu.Unlock()
		return response, model.NewError(model.CodeBackendUnavailable, "运行代正在关停或已更换，请重新连接后查询", nil)
	}
	if request.Action != model.ManagementSnapshotAction &&
		request.Action != model.ManagementLoggingGet &&
		request.Action != model.ManagementLoggingSet &&
		request.Action != model.ManagementLoggingClean &&
		request.Action != model.ManagementHistoryList &&
		request.Action != model.ManagementHistoryUndo &&
		request.Action != model.ManagementHistoryRestore &&
		request.Action != model.ManagementHistorySetConfig &&
		request.Action != model.ManagementSettingsSet &&
		request.Action != model.ManagementUpdateTrigger &&
		request.ExpectedGeneration != round.generation {
		m.mu.Unlock()
		return response, managementError("expected_generation", "草稿运行代已过期，请重新读取后编辑")
	}
	if request.Action == model.ManagementApplyCommit {
		return m.handleApplyCommitLocked(round, request, response)
	}
	if request.Action == model.ManagementHistoryUndo || request.Action == model.ManagementHistoryRestore {
		return m.handleHistoryRollbackLocked(ctx, round, request, response)
	}
	// 登记屏障与 applying 共用锁；Apply 之后仅保留取消既有试切的通道，换代先等待
	// Daemon 的最终响应屏障，再等待这些管理操作退出，不能与新登记操作并发 Wait。
	m.operations.Add(1)
	m.mu.Unlock()
	defer m.operations.Done()

	switch request.Action {
	case model.ManagementSnapshotAction:
		return m.handleSnapshot(round, request, response)
	case model.ManagementPreviewStart:
		return m.handlePreviewStart(round, request, response)
	case model.ManagementPreviewStatus:
		return m.handlePreviewStatus(round, request, response)
	case model.ManagementSchedulesState:
		return m.handleSchedulesState(round, request, response)
	case model.ManagementDiagnose:
		return m.handleDiagnose(ctx, round, request, response)
	case model.ManagementCalibrationBegin, model.ManagementTrialBegin:
		return m.handleSessionBegin(ctx, round, request, response)
	case model.ManagementTrialStep, model.ManagementTrialStop:
		return m.handleTrialAction(ctx, round, request, response)
	case model.ManagementPrepareConfig, model.ManagementPrepareRules, model.ManagementPrepareCalibration, model.ManagementPrepareSchedules:
		return m.handlePrepareCommit(round, request, response)
	case model.ManagementPreviewRules, model.ManagementRuleRecords:
		return m.handleRuleManagement(round, request, response)
	case model.ManagementVCPGet:
		return m.handleVCPGet(ctx, round, request, response)
	case model.ManagementVCPSet:
		return m.handleVCPSet(ctx, round, request, response)
	case model.ManagementActionInputTest:
		return m.handleInputTest(ctx, round, request, response)
	case model.ManagementLoggingGet, model.ManagementLoggingSet, model.ManagementLoggingClean:
		return m.handleLoggingManagement(ctx, request, response)
	case model.ManagementHistoryList:
		return m.handleHistoryList(request, response)
	case model.ManagementHistorySetConfig:
		return m.handleHistorySetConfig(ctx, request, response)
	case model.ManagementSettingsSet:
		if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
			return response, managementError("data", "更新设置仅接受设置补丁参数")
		}
		res, err := m.updateSettings(ctx, request.Data)
		if err != nil {
			return response, err
		}
		response.Data, err = json.Marshal(res)
		return response, err
	case model.ManagementUpdateTrigger:
		return m.handleUpdateTrigger(round, request, response)
	default:
		return response, model.NewError(model.CodeUnsupportedOperation, "不支持的管理动作", nil)
	}
}

func (m *runtimeManager) handleCommitStatusLocked(request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	defer m.mu.Unlock()
	if len(request.Data) != 0 {
		return response, managementError("data", "提交查询不接受负载")
	}
	if commit := m.commits[request.CommitID]; commit != nil {
		m.expireCommit(commit)
		status := commit.status
		response.Commit = &status
	} else {
		response.Commit = &model.CommitStatus{ID: request.CommitID, Phase: model.CommitUnknown}
	}
	return response, nil
}

func (m *runtimeManager) handleShutdownLocked(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	defer m.mu.Unlock()
	if len(request.Data) != 0 {
		return response, managementError("data", "停止后台操作不接受负载")
	}
	// 正在应用配置提交落盘时拒绝打断，避免磁盘原子替换与运行代重建处于半途状态。
	if m.applying {
		slog.Warn("拒绝管理停机：正在执行配置提交落盘", "generation", round.generation)
		err := model.NewError(model.CodeBackendUnavailable, "正在应用配置提交落盘，暂不可停止后台，请稍后重试", nil)
		err.Retryable = true
		return response, err
	}
	if m.shuttingDown {
		return response, nil
	}
	if m.current != round || round.closing {
		return response, model.NewError(model.CodeBackendUnavailable, "运行代正在关停或已更换，请重新连接后查询", nil)
	}
	// 在 operations.Add(1) 之前登记关闭并异步通知主循环，防止 run() 等待 operations.Wait() 时与本请求自锁；
	// 同时不在 handler 内同步 cancel serverCtx，由主循环先 Drain 确保 TCP 响应帧写出完毕。
	m.shuttingDown = true
	if m.shutdownCh != nil {
		select {
		case m.shutdownCh <- struct{}{}:
		default:
		}
	}
	slog.Info("已受理管理停机请求", "generation", round.generation)
	return response, nil
}

func (m *runtimeManager) handleApplyCommitLocked(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	defer m.mu.Unlock()
	commit := m.commits[request.CommitID]
	if commit == nil {
		return response, managementError("commit_id", "没有已登记的准备提交；不能自动重放")
	}
	m.expireCommit(commit)
	if commit.status.Phase != model.CommitAccepted {
		return response, managementError("commit_id", "提交已应用、过期或正在执行，不能重复Apply")
	}
	if len(request.Data) != 0 {
		return response, managementError("data", "Apply不接受替换草稿")
	}
	m.applying = true
	commit.status.Phase = model.CommitApplying
	status := commit.status
	response.Commit = &status
	m.requests <- commit
	slog.Info("已受理配置热重载Apply请求",
		"commit_id", commit.status.ID,
		"kind", commit.status.Kind,
		"generation", round.generation,
	)
	return response, nil
}

func (m *runtimeManager) handleSnapshot(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if len(request.Data) != 0 {
		return response, managementError("data", "快照不接受负载")
	}
	cfg, err := encodeManagedConfig(round.cfg)
	if err != nil {
		return response, err
	}
	rules, err := encodeRules(round.cfg, round.rules)
	if err != nil {
		return response, err
	}
	caps := round.service.Capabilities()
	m.mu.Lock()
	available := round.engine != nil
	m.mu.Unlock()
	timer := timerRuntimeState(len(round.schedules) > 0, caps)
	response.Snapshot = &model.ManagementSnapshot{
		Generation:      round.generation,
		Configuration:   cfg,
		Rules:           rules,
		RulesWritable:   m.settingsWriter != nil,
		EngineAvailable: available,
		Capabilities:    caps,
		Timer:           timer,
	}
	return response, nil
}

func (m *runtimeManager) handleSchedulesState(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if len(request.Data) != 0 {
		return response, managementError("data", "日程读取不接受负载")
	}
	document, err := encodeSchedules(round.schedules)
	if err != nil {
		return response, err
	}
	m.mu.Lock()
	engine := round.engine
	m.mu.Unlock()
	statuses := []scheduler.ScheduleStatus{}
	// Status 内部有调度锁，不能持管理锁调用；operations 屏障保证读取结束前
	// 当前轮次不会被提交事务替换。无引擎时保留真实空状态，仍允许保存首条日程。
	if engine != nil {
		statuses = engine.Status()
	}
	// 严格解码入口只接受对象，核心原始列表必须放入统一的 items 对象中；
	// 无实例时仍发送显式空列表，不能用 null 替代“确实没有运行状态”的证据。
	encoded, err := json.Marshal(struct {
		Items []scheduler.ScheduleStatus `json:"items"`
	}{statuses})
	if err != nil {
		return response, err
	}
	caps := round.service.Capabilities()
	response.Data, err = json.Marshal(model.ManagementSchedulesData{
		Document: document,
		Writable: m.settingsWriter != nil,
		Statuses: encoded,
		Timer:    timerRuntimeState(len(round.schedules) > 0, caps),
	})
	return response, err
}

func (m *runtimeManager) handleRuleManagement(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	m.mu.Lock()
	engine := round.engine
	m.mu.Unlock()
	if engine == nil {
		return response, model.NewError(model.CodeBackendUnavailable, "当前运行代没有真实规则引擎", nil)
	}
	var value any
	var err error
	if request.Action == model.ManagementPreviewRules {
		var data model.ManagementPreviewRulesData
		if err := managementData(request.Data, &data); err != nil {
			return response, err
		}
		value, err = engine.Preview(data.Event)
	} else {
		if len(request.Data) != 0 {
			return response, managementError("data", "记录查询不接受负载")
		}
		value = engine.Records()
	}
	if err != nil {
		return response, err
	}
	response.Data, err = json.Marshal(value)
	return response, err
}

func (m *runtimeManager) handleLoggingManagement(ctx context.Context, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	switch request.Action {
	case model.ManagementLoggingGet:
		if len(request.Data) != 0 || request.SessionID != "" || request.CommitID != "" || request.Confirmed {
			return response, managementError("data", "读取后台日志配置不接受负载或会话参数")
		}
		state := m.currentLoggingState()
		var err error
		response.Data, err = json.Marshal(state)
		return response, err
	case model.ManagementLoggingSet:
		if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
			return response, managementError("data", "更新后台日志配置仅接受日志策略参数")
		}
		state, err := m.updateLogging(ctx, request.Data)
		if err != nil {
			return response, err
		}
		response.Data, err = json.Marshal(state)
		return response, err
	case model.ManagementLoggingClean:
		if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
			return response, managementError("data", "清理历史日志归档仅接受可选保留天数参数")
		}
		result, err := m.cleanLogs(request.Data)
		if err != nil {
			return response, err
		}
		response.Data, err = json.Marshal(result)
		return response, err
	default:
		return response, model.NewError(model.CodeUnsupportedOperation, "不支持的日志管理动作", nil)
	}
}

// expireSessions 要求调用方已持有 m.mu；Stop 只取消本会话，不回滚任何设备写入。
func (m *runtimeManager) expireSessions() {
	for id, session := range m.sessions {
		// 尚未结束的预览可能已经发写；过期清理不能抹掉恢复责任及查询依据。
		// worker 先发布最终 progress、runPreview 随后才清 active；中间即使已有
		// FinishedAt 也仍由轮次持有，不能删除会话使最终落地丢失或留下失效 active。
		active := m.current != nil && m.current.activePreview == id
		if session.preview != nil && (session.preview.FinishedAt == nil || active) {
			continue
		}
		if !time.Now().Before(session.view.ExpiresAt) {
			if session.trial != nil {
				session.trial.Stop()
			}
			delete(m.sessions, id)
		}
	}
}

// releasePayloadsLocked 要求调用方已持有 m.mu；仅清空终态提交不再需要的重对象引用，
// 绝不改写 c.expires，避免惰性续期阻碍超期终态回收。
func (c *managedCommit) releasePayloadsLocked() {
	c.round = nil
	c.doc = nil
	c.calibration = nil
	c.cfg = config.Config{}
	c.rules = nil
	c.schedules = nil
}

// expireCommit 要求调用方已持有 m.mu。
func (m *runtimeManager) expireCommit(commit *managedCommit) {
	if commit.status.Phase == model.CommitAccepted && (!time.Now().Before(commit.expires) || m.current == nil || commit.round != m.current) {
		commit.status.Phase = model.CommitFailed
		commit.status.Error = managementError("expected_generation", "准备提交已过期或所属运行代已退出，未保存未生效")
		commit.releasePayloadsLocked()
	}
}
