package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

func (m *runtimeManager) handlePreviewStart(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	var data model.ManagementPreviewStartData
	if err := managementData(request.Data, &data); err != nil {
		return response, err
	}
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "预览启动仅接受已保存目标请求")
	}
	// 纯配置规划复用队列的保存映射规则，不持管理锁、不入队或等待硬件。
	initial, err := round.queue.PlanPreview(data.Request)
	if err != nil {
		return response, err
	}
	sessionID, err := runtimeID("session-")
	if err != nil {
		return response, err
	}
	session := &managedSession{
		view: model.CalibrationSession{
			ID:         sessionID,
			Kind:       "input_preview",
			Generation: round.generation,
			ExpiresAt:  time.Now().Add(managementLifetime),
		},
		preview: &initial,
	}
	m.mu.Lock()
	// 上面的严格解码和目标检查不持锁。此处必须重新核对全部受理条件，
	// 再与活动会话及 Add 一并登记；仅在入口初检会留下关闭后 Add 的竞态。
	if m.current != round || m.applying || round.closing || round.life.Err() != nil || request.ExpectedGeneration != round.generation {
		m.mu.Unlock()
		return response, model.NewError(model.CodeBackendUnavailable, "运行代正在关停或已更换，未接受预览", nil)
	}
	m.expireSessions()
	if round.activePreview != "" {
		m.mu.Unlock()
		err := model.NewError(model.CodeBackendUnavailable, "已有目标预览尚未完成恢复，请查询当前会话", nil)
		err.Retryable = true
		return response, err
	}
	if len(m.sessions) >= 32 {
		m.mu.Unlock()
		return response, managementError("session_id", "管理会话已达32个上限，请等待过期")
	}
	m.sessions[sessionID] = session
	round.activePreview, round.latestPreview = sessionID, sessionID
	round.previewWG.Add(1)
	view := session.view
	response.Session = &view
	response.Data, err = json.Marshal(initial.Clone())
	m.mu.Unlock()

	slog.Info("已启动目标输入预览",
		"session_id", sessionID,
		"target_id", data.Request.TargetID,
		"generation", round.generation,
		"displays", len(initial.Displays),
	)
	// 启动应答的 context 只拥有短管理请求，不拥有五秒保持及恢复责任。
	// 完整作业由本轮次生命 context 及专用 WaitGroup 持有，不延长 operations。
	go m.runPreview(round, sessionID, data.Request)
	return response, err
}

func (m *runtimeManager) handlePreviewStatus(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if len(request.Data) != 0 {
		return response, managementError("data", "预览查询不接受负载")
	}
	m.mu.Lock()
	m.expireSessions()
	id := request.SessionID
	if id == "" {
		id = round.latestPreview
	}
	session := m.sessions[id]
	if session == nil {
		m.mu.Unlock()
		if request.SessionID != "" {
			return response, managementError("session_id", "预览会话不存在或已过期")
		}
		return response, nil
	}
	if session.preview == nil || session.view.Generation != round.generation {
		m.mu.Unlock()
		return response, managementError("session_id", "预览会话不属于当前运行代")
	}
	view := session.view
	status := session.preview.Clone()
	m.mu.Unlock()
	response.Session = &view
	var err error
	response.Data, err = json.Marshal(status)
	return response, err
}

func (m *runtimeManager) runPreview(round *runtimeRound, id string, request model.SwitchRequest) {
	defer round.previewWG.Done()
	status, err := round.queue.Preview(round.life, request, func(status model.InputPreviewStatus) {
		m.mu.Lock()
		if session := m.sessions[id]; session != nil {
			copied := status.Clone()
			session.preview = &copied
		}
		m.mu.Unlock()
	})
	status = m.recordPreviewResult(round, id, status, err)

	if err != nil {
		slog.Warn("目标输入预览执行失败", "session_id", id, "target_id", request.TargetID, "state", status.State, "error", ipc.PublicError(err))
		return
	}
	slog.Info("目标输入预览执行完成", "session_id", id, "target_id", request.TargetID, "state", status.State, "displays", len(status.Displays))
}

func (m *runtimeManager) recordPreviewResult(round *runtimeRound, id string, status model.InputPreviewStatus, err error) model.InputPreviewStatus {
	m.mu.Lock()
	if session := m.sessions[id]; session != nil {
		if err != nil {
			// 尚未入队的语法/映射拒绝也要终结已应答会话，避免永远停在 queued；
			// 写入公开状态前必须经 ipc.PublicError 脱敏，防止底层路径或输出泄漏给对端。
			status = session.preview.Clone()
			status.State, status.Phase = "failed", "finished"
			if code := model.CodeOf(err); code == model.CodeCanceled || code == model.CodeTimeout {
				status.State = "cancelled"
			}
			now := time.Now()
			status.FinishedAt, status.HoldUntil, status.ActiveDisplayID = &now, nil, ""
			publicDetail := "预览未执行：" + ipc.PublicError(err).Error()
			for i := range status.Displays {
				status.Displays[i].SwitchStatus, status.Displays[i].RestoreStatus, status.Displays[i].Detail = "skipped", "not_needed", publicDetail
			}
		}
		copied := status.Clone()
		session.preview = &copied
		session.view.ExpiresAt = time.Now().Add(managementLifetime)
	}
	if round.activePreview == id {
		round.activePreview = ""
	}
	m.mu.Unlock()
	return status
}

// ensureNoActivePreview 仅拦截进入 round.queue 的硬件管理操作：预览保持及恢复期约 5s 以上，
// 若放行排队会撞上非切换 IPC 请求 10s 硬超时，并在预览恢复后产生尾随误写。
func (m *runtimeManager) ensureNoActivePreview(round *runtimeRound) error {
	m.mu.Lock()
	active := round.activePreview != ""
	m.mu.Unlock()
	if active {
		err := model.NewError(model.CodeBackendUnavailable, "正在执行限时输入预览，请等待预览恢复后再操作", nil)
		err.Retryable = true
		return err
	}
	return nil
}

func (m *runtimeManager) handleDiagnose(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if err := m.ensureNoActivePreview(round); err != nil {
		return response, err
	}
	var data model.ManagementDiagnoseData
	if err := managementData(request.Data, &data); err != nil {
		return response, err
	}
	var value any
	var err error
	if data.DisplayID == "" {
		if data.SchemeID != "" {
			return response, managementError("scheme_id", "方案诊断必须指定显示器")
		}
		value, err = round.diagnostic.InspectBackend(ctx)
	} else {
		value, err = round.diagnostic.Inspect(ctx, data.DisplayID, data.SchemeID)
	}
	if err != nil {
		return response, err
	}
	response.Data, err = json.Marshal(value)
	return response, err
}

func (m *runtimeManager) handleSessionBegin(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if err := m.ensureNoActivePreview(round); err != nil {
		return response, err
	}
	sessionID, err := runtimeID("session-")
	if err != nil {
		return response, err
	}
	session := &managedSession{
		view: model.CalibrationSession{
			ID:         sessionID,
			Generation: round.generation,
			ExpiresAt:  time.Now().Add(managementLifetime),
		},
	}
	if request.Action == model.ManagementCalibrationBegin {
		var data model.ManagementCalibrationBeginData
		if err := managementData(request.Data, &data); err != nil {
			return response, err
		}
		session.calibration, err = round.diagnostic.BeginCalibration(ctx, diagnostics.CalibrationRequest{
			DisplayID: data.DisplayID,
			TargetID:  data.TargetID,
			PortName:  data.PortName,
			Scheme:    data.Scheme,
		})
		if err != nil {
			return response, err
		}
		session.view.Kind = "calibration"
		session.view.Evidence, err = json.Marshal(session.calibration.Evidence())
	} else {
		var data model.ManagementTrialBeginData
		if err := managementData(request.Data, &data); err != nil {
			return response, err
		}
		session.trial, err = round.diagnostic.PlanTrial(ctx, data.Requests)
		if err != nil {
			return response, err
		}
		session.view.Kind = "trial"
		session.view.Progress, err = json.Marshal(session.trial.Progress())
	}
	if err != nil {
		return response, err
	}
	m.mu.Lock()
	m.expireSessions()
	if len(m.sessions) >= 32 {
		m.mu.Unlock()
		return response, managementError("session_id", "管理会话已达32个上限，请停止或等待过期")
	}
	m.sessions[sessionID] = session
	view := session.view
	response.Session = &view
	m.mu.Unlock()
	slog.Debug("已创建管理诊断会话", "session_id", sessionID, "kind", view.Kind, "generation", round.generation)
	return response, nil
}

func (m *runtimeManager) handleTrialAction(ctx context.Context, round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if request.Action != model.ManagementTrialStop {
		if err := m.ensureNoActivePreview(round); err != nil {
			return response, err
		}
	}
	if len(request.Data) != 0 {
		return response, managementError("data", "试切步骤与停止不接受负载")
	}
	m.mu.Lock()
	m.expireSessions()
	session := m.sessions[request.SessionID]
	m.mu.Unlock()
	if session == nil || session.view.Generation != round.generation || session.trial == nil {
		return response, managementError("session_id", "试切会话不存在或已过期")
	}
	var progress diagnostics.TrialProgress
	var err error
	if request.Action == model.ManagementTrialStop {
		session.trial.Stop()
		progress = session.trial.Progress()
	} else {
		progress, err = session.trial.Step(ctx, request.Confirmed)
	}
	if err != nil {
		return response, err
	}
	view := session.view
	view.Progress, err = json.Marshal(progress)
	if err != nil {
		return response, err
	}
	response.Session = &view
	return response, nil
}
