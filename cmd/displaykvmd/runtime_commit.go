package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

// validateCalibrationEvidence 在 Prepare 与落盘回调两处统一校验校准证据，
// 防止 lg_input_alt 携带 readback 或观测依据绕过前端/CLI 检查落盘。
func validateCalibrationEvidence(evidence diagnostics.CalibrationEvidence) error {
	if err := evidence.Scheme.Validate(); err != nil {
		return model.NewError(model.CodeInvalidConfig, "校准方案依据无效", err)
	}
	if evidence.Basis != diagnostics.BasisReadback && evidence.Basis != diagnostics.BasisManual {
		return model.NewError(model.CodeInvalidConfig, "校准依据类型无效", nil)
	}
	if evidence.Scheme.Protocol == model.ProtocolLGInputAlt && (evidence.Basis == diagnostics.BasisReadback || evidence.Observation != nil) {
		return model.NewError(model.CodeInvalidConfig, "lg_input_alt协议不支持可靠输入读回，拒绝readback或观测依据", nil)
	}
	return nil
}

// sanitizeAndValidateCalibrations 裁剪引用已删除显示器或目标的孤儿校准记录，
// 并拦截 lg_input_alt 携带 readback/观测依据；当全部记录被清理后将切片归一为 nil，
// 确保与 config.Load（omitempty）重读结果在热重载 DeepEqual 校验中保持一致。
func sanitizeAndValidateCalibrations(cfg *config.Config) error {
	if len(cfg.Calibrations) == 0 {
		cfg.Calibrations = nil
		return nil
	}
	displays := make(map[model.DisplayID]bool, len(cfg.Displays))
	for _, display := range cfg.Displays {
		displays[display.ID] = true
	}
	targets := make(map[model.TargetID]bool, len(cfg.Targets))
	for _, target := range cfg.Targets {
		targets[target.ID] = true
	}
	var kept []config.CalibrationMetadata
	for _, item := range cfg.Calibrations {
		if !displays[item.DisplayID] || !targets[item.TargetID] {
			continue
		}
		if item.Scheme.Protocol == model.ProtocolLGInputAlt && (item.Basis == string(diagnostics.BasisReadback) || item.Observation != nil) {
			return model.NewError(model.CodeInvalidConfig, "lg_input_alt协议不支持可靠输入读回，拒绝readback或观测依据", nil)
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 {
		cfg.Calibrations = nil
		return nil
	}
	cfg.Calibrations = kept
	return nil
}

// cloneConfig 深拷贝运行代配置的所有切片与指针字段，供 PrepareCalibration 在不污染
// 活动轮次的前提下离线投影并校验候选配置。
func cloneConfig(cfg config.Config) config.Config {
	copied := config.Config{Version: cfg.Version}
	if cfg.Displays != nil {
		copied.Displays = make([]model.Display, len(cfg.Displays))
		for i, display := range cfg.Displays {
			if display.Binding != nil {
				binding := *display.Binding
				display.Binding = &binding
			}
			copied.Displays[i] = display
		}
	}
	if cfg.InputSchemes != nil {
		copied.InputSchemes = append([]model.InputScheme(nil), cfg.InputSchemes...)
	}
	if cfg.Targets != nil {
		copied.Targets = make([]model.Target, len(cfg.Targets))
		for i, target := range cfg.Targets {
			if target.Inputs != nil {
				target.Inputs = append([]model.TargetInput(nil), target.Inputs...)
			}
			copied.Targets[i] = target
		}
	}
	if cfg.Groups != nil {
		copied.Groups = make([]model.Group, len(cfg.Groups))
		for i, group := range cfg.Groups {
			if group.DisplayIDs != nil {
				group.DisplayIDs = append([]model.DisplayID(nil), group.DisplayIDs...)
			}
			copied.Groups[i] = group
		}
	}
	if cfg.Calibrations != nil {
		copied.Calibrations = make([]config.CalibrationMetadata, len(cfg.Calibrations))
		for i, item := range cfg.Calibrations {
			if item.Observation != nil {
				obs := *item.Observation
				if obs.Value != nil {
					v := *obs.Value
					obs.Value = &v
				}
				item.Observation = &obs
			}
			if item.ObservationIssue != nil {
				issue := *item.ObservationIssue
				item.ObservationIssue = &issue
			}
			if item.ConfirmedAt != nil {
				at := *item.ConfirmedAt
				item.ConfirmedAt = &at
			}
			copied.Calibrations[i] = item
		}
	}
	return copied
}

func calibrationSchemeReferenced(targets []model.Target, id model.SchemeID) bool {
	for _, target := range targets {
		for _, input := range target.Inputs {
			if input.SchemeID == id {
				return true
			}
		}
	}
	return false
}

// projectCalibrationConfig 在深拷贝的配置副本上模拟 diagnostics.BeginCalibration/SaveCalibration
// 的方案追加/回收、目标映射更新与探测 ConfirmedAt 元数据 upsert，随后执行孤儿校准清理与
// Config.Validate()，确保非法校准在 Prepare 阶段即被拦截而不关闭运行中的旧队列。
func projectCalibrationConfig(base config.Config, evidence diagnostics.CalibrationEvidence, confirmedAt time.Time) (config.Config, error) {
	updated := cloneConfig(base)
	foundScheme := false
	for _, scheme := range updated.InputSchemes {
		if scheme.ID == evidence.Scheme.ID {
			if scheme != evidence.Scheme {
				return config.Config{}, model.NewError(model.CodeInvalidConfig, "已有方案可能被其他目标引用，新参数必须使用新的输入方案ID", nil)
			}
			foundScheme = true
			break
		}
	}
	if !foundScheme {
		updated.InputSchemes = append(updated.InputSchemes, evidence.Scheme)
	}
	targetIndex := -1
	for i, target := range updated.Targets {
		if target.ID == evidence.TargetID {
			targetIndex = i
			break
		}
	}
	if targetIndex < 0 {
		updated.Targets = append(updated.Targets, model.Target{ID: evidence.TargetID, Name: evidence.PortName})
		targetIndex = len(updated.Targets) - 1
	}
	target := &updated.Targets[targetIndex]
	var oldSchemeID model.SchemeID
	foundInput := false
	for i, input := range target.Inputs {
		if input.DisplayID == evidence.DisplayID {
			if input.SchemeID != evidence.Scheme.ID {
				oldSchemeID = input.SchemeID
			}
			target.Inputs[i].SchemeID = evidence.Scheme.ID
			foundInput = true
			break
		}
	}
	if !foundInput {
		target.Inputs = append(target.Inputs, model.TargetInput{DisplayID: evidence.DisplayID, SchemeID: evidence.Scheme.ID})
	}
	if oldSchemeID != "" && !calibrationSchemeReferenced(updated.Targets, oldSchemeID) {
		filtered := make([]model.InputScheme, 0, len(updated.InputSchemes))
		for _, scheme := range updated.InputSchemes {
			if scheme.ID != oldSchemeID {
				filtered = append(filtered, scheme)
			}
		}
		updated.InputSchemes = filtered
	}
	probeAt := confirmedAt
	metadata := config.CalibrationMetadata{
		DisplayID:        evidence.DisplayID,
		TargetID:         evidence.TargetID,
		PortName:         evidence.PortName,
		Scheme:           evidence.Scheme,
		Basis:            string(evidence.Basis),
		Observation:      evidence.Observation,
		ObservationIssue: evidence.ObservationIssue,
		ConfirmedAt:      &probeAt,
	}
	foundMeta := false
	for i, old := range updated.Calibrations {
		if old.DisplayID == metadata.DisplayID && old.TargetID == metadata.TargetID {
			updated.Calibrations[i] = metadata
			foundMeta = true
		}
	}
	if !foundMeta {
		updated.Calibrations = append(updated.Calibrations, metadata)
	}
	// 与 diagnostics.Service.SaveCalibration 预检顺序保持一致：先对未裁剪副本执行
	// updated.Validate()（含 1024 上限等校验），防止 Prepare 放行后 Apply 关闭旧运行代才失败。
	if err := updated.Validate(); err != nil {
		return config.Config{}, err
	}
	if err := sanitizeAndValidateCalibrations(&updated); err != nil {
		return config.Config{}, err
	}
	return updated, nil
}

func (m *runtimeManager) validateDocumentCandidate(cfg config.Config, rules []automation.Rule, schedules []scheduler.Schedule) error {
	if m.settingsWriter == nil {
		return nil
	}
	// settingsSnapshot 由 settingsMu 保护，须与 updateLogging / saveCandidate 使用同一把锁。
	m.settingsMu.Lock()
	candidate := m.settingsSnapshot.Document
	m.settingsMu.Unlock()
	if candidate.Kind != settings.Kind {
		return nil
	}
	// 同步核验桌面快捷键等完整文档跨分区引用，避免到 Apply 落盘才失败。
	candidate.Configuration = cfg
	candidate.Rules = rules
	candidate.Schedules = schedules
	return candidate.Validate()
}

func isTerminalCommitPhase(phase model.CommitPhase) bool {
	switch phase {
	case model.CommitApplied, model.CommitFailed, model.CommitUnknown:
		return true
	default:
		return false
	}
}

// pruneCommitsLocked 要求调用方已持有 m.mu：
// 先推进已过期的 accepted 草稿进入 failed 并释放重对象引用，再回收已过保留期的终态记录，
// 避免 15 分钟窗口外的历史提交永久占满 256 上限；窗口内记录仍严格保留以防重放。
func (m *runtimeManager) pruneCommitsLocked(now time.Time) {
	for id, commit := range m.commits {
		m.expireCommit(commit)
		if isTerminalCommitPhase(commit.status.Phase) && !now.Before(commit.expires) {
			delete(m.commits, id)
		}
	}
}

func (m *runtimeManager) handlePrepareCommit(round *runtimeRound, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	commit := &managedCommit{
		status: model.CommitStatus{
			ID:                 request.CommitID,
			Kind:               request.Action,
			Phase:              model.CommitAccepted,
			PreparedGeneration: round.generation,
			Saved:              known(false),
			Effective:          known(false),
		},
		expires: time.Now().Add(managementLifetime),
		round:   round,
	}
	var err error
	switch request.Action {
	case model.ManagementPrepareConfig:
		commit.cfg, err = config.Load(bytes.NewReader(request.Data))
		if err == nil {
			err = sanitizeAndValidateCalibrations(&commit.cfg)
		}
		if err == nil {
			err = automation.ValidateRules(commit.cfg, round.rules)
		}
		if err == nil {
			// 防止配置删除目标/分组后破坏已保存日程的直连动作引用，提前在 Prepare 阶段拦截。
			err = scheduler.ValidateSchedulesWithConfig(commit.cfg, round.schedules)
		}
		if err == nil {
			err = m.validateDocumentCandidate(commit.cfg, round.rules, round.schedules)
		}
	case model.ManagementPrepareRules:
		if m.settingsWriter == nil {
			return response, managementError("rules", "完整配置写者不可用，不能保存规则")
		}
		commit.rules, err = automation.LoadRules(bytes.NewReader(request.Data))
		if err == nil {
			err = automation.ValidateRules(round.cfg, commit.rules)
		}
		if err == nil {
			err = m.validateDocumentCandidate(round.cfg, commit.rules, round.schedules)
		}
	case model.ManagementPrepareCalibration:
		if !request.Confirmed || len(request.Data) != 0 {
			return response, managementError("confirmed", "校准保存必须明确确认且不能替换依据")
		}
		m.mu.Lock()
		m.expireSessions()
		session := m.sessions[request.SessionID]
		m.mu.Unlock()
		if session == nil || session.view.Generation != round.generation || session.calibration == nil {
			return response, managementError("session_id", "校准会话不存在或已过期")
		}
		evidence := session.calibration.Evidence()
		err = validateCalibrationEvidence(evidence)
		var projected config.Config
		if err == nil {
			projected, err = projectCalibrationConfig(round.cfg, evidence, time.Now())
		}
		if err == nil {
			err = automation.ValidateRules(projected, round.rules)
		}
		if err == nil {
			err = scheduler.ValidateSchedulesWithConfig(projected, round.schedules)
		}
		if err == nil {
			err = m.validateDocumentCandidate(projected, round.rules, round.schedules)
		}
		if err == nil {
			commit.calibration = session.calibration
		}
	case model.ManagementPrepareSchedules:
		if m.settingsWriter == nil {
			return response, managementError("schedules", "完整配置写者不可用，不能保存日程")
		}
		loaded, loadErr := scheduler.LoadSchedules(bytes.NewReader(request.Data))
		err = loadErr
		if err == nil {
			// 结合当前运行代配置核验日程直连动作的目标、分组与逐屏映射，避免非法引用留到触发期报错。
			err = scheduler.ValidateSchedulesWithConfig(round.cfg, loaded)
		}
		if err == nil {
			err = m.validateDocumentCandidate(round.cfg, round.rules, loaded)
		}
		if err == nil {
			commit.schedules = cloneSchedules(loaded)
		}
	}
	if err != nil {
		return response, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applying || m.current != round {
		return response, managementError("expected_generation", "校验期间运行代已改变")
	}
	m.pruneCommitsLocked(time.Now())
	if _, exists := m.commits[request.CommitID]; exists {
		return response, managementError("commit_id", "提交ID已登记，重用被拒绝；请查询原ID")
	}
	if len(m.commits) >= 256 {
		return response, managementError("commit_id", "本进程提交记录已达256个上限")
	}
	m.commits[request.CommitID] = commit
	status := commit.status
	response.Commit = &status
	slog.Debug("已登记配置准备提交",
		"commit_id", commit.status.ID,
		"kind", commit.status.Kind,
		"generation", round.generation,
	)
	return response, nil
}

func (m *runtimeManager) finishCommit(commit *managedCommit, phase model.CommitPhase, saved, effective *bool, generation model.RuntimeGeneration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	commit.status.Phase, commit.status.Saved, commit.status.Effective, commit.status.EffectiveGeneration = phase, saved, effective, generation
	if err != nil {
		commit.status.Error = ipc.PublicError(err)
	}
}

func (m *runtimeManager) persist(ctx context.Context, commit *managedCommit) (config.Config, []automation.Rule, []scheduler.Schedule, error) {
	m.finishCommit(commit, model.CommitSaving, known(false), known(false), "", nil)
	cfg, rules := commit.round.cfg, commit.round.rules
	schedules := cloneSchedules(commit.round.schedules)
	result := persistenceResult{saved: known(false)}
	var err error
	switch commit.status.Kind {
	case model.ManagementPrepareConfig:
		cfg = commit.cfg
		err = sanitizeAndValidateCalibrations(&cfg)
		if err == nil {
			commit.cfg = cfg
		}
	case model.ManagementPrepareRules:
		rules = commit.rules
	case model.ManagementPrepareCalibration:
		// diagnostics.Service.SaveCalibration 已按 (DisplayID, TargetID) 幂等 upsert 元数据，
		// 此处不再重复手写 upsert，仅补充依据安全校验与孤儿校准裁剪。
		_, err = commit.round.diagnostic.SaveCalibration(ctx, commit.calibration, true, func(ctx context.Context, updated config.Config, evidence diagnostics.CalibrationEvidence) error {
			if err := validateCalibrationEvidence(evidence); err != nil {
				return err
			}
			if err := sanitizeAndValidateCalibrations(&updated); err != nil {
				return err
			}
			if err := automation.ValidateRules(updated, rules); err != nil {
				return err
			}
			if err := scheduler.ValidateSchedulesWithConfig(updated, schedules); err != nil {
				return err
			}
			result = m.saveCandidate(ctx, commit.status.Kind, updated, rules, schedules)
			cfg = updated
			commit.cfg = updated
			return result.err
		})
	case model.ManagementPrepareSchedules:
		schedules = cloneSchedules(commit.schedules)
	case model.ManagementHistoryUndo, model.ManagementHistoryRestore:
		result = m.persistHistoryRollback(ctx, commit)
		if commit.doc != nil {
			cfg = commit.doc.Configuration
			rules = commit.doc.Rules
			schedules = cloneSchedules(commit.doc.Schedules)
		}
	}
	if err == nil &&
		commit.status.Kind != model.ManagementPrepareCalibration &&
		commit.status.Kind != model.ManagementHistoryUndo &&
		commit.status.Kind != model.ManagementHistoryRestore {
		result = m.saveCandidate(ctx, commit.status.Kind, cfg, rules, schedules)
	}
	err = errors.Join(err, result.err)
	if result.saved == nil {
		if err == nil {
			err = model.NewError(model.CodeIO, "没有可证明的保存结果", nil)
		}
		m.finishCommit(commit, model.CommitUnknown, nil, known(false), "", err)
		return cfg, rules, schedules, err
	}
	if err != nil || !*result.saved {
		if err == nil {
			err = model.NewError(model.CodeIO, "实际文件未保存为准备提交内容", nil)
		}
		m.finishCommit(commit, model.CommitFailed, result.saved, known(false), "", err)
		return cfg, rules, schedules, err
	}
	m.finishCommit(commit, model.CommitApplying, known(true), known(false), "", nil)
	return cfg, rules, schedules, nil
}
