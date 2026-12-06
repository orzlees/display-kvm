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
			err = automation.ValidateRules(commit.cfg, round.rules)
		}
		if err == nil {
			// 防止配置删除目标/分组后破坏已保存日程的直连动作引用，提前在 Prepare 阶段拦截。
			err = scheduler.ValidateSchedulesWithConfig(commit.cfg, round.schedules)
		}
		if err == nil && m.settingsWriter != nil {
			// settingsSnapshot 由 settingsMu 保护，须与 updateLogging / saveCandidate 使用同一把锁。
			m.settingsMu.Lock()
			candidate := m.settingsSnapshot.Document
			m.settingsMu.Unlock()
			if candidate.Kind == settings.Kind {
				// 同步核验桌面快捷键等完整文档跨分区引用，避免到 Apply 落盘才失败。
				candidate.Configuration = commit.cfg
				candidate.Rules = round.rules
				candidate.Schedules = round.schedules
				err = candidate.Validate()
			}
		}
	case model.ManagementPrepareRules:
		if m.settingsWriter == nil {
			return response, managementError("rules", "完整配置写者不可用，不能保存规则")
		}
		commit.rules, err = automation.LoadRules(bytes.NewReader(request.Data))
		if err == nil {
			err = automation.ValidateRules(round.cfg, commit.rules)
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
		commit.calibration = session.calibration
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
	case model.ManagementPrepareRules:
		rules = commit.rules
	case model.ManagementPrepareCalibration:
		_, err = commit.round.diagnostic.SaveCalibration(ctx, commit.calibration, true, func(ctx context.Context, updated config.Config, evidence diagnostics.CalibrationEvidence) error {
			metadata := config.CalibrationMetadata{
				DisplayID:        evidence.DisplayID,
				TargetID:         evidence.TargetID,
				PortName:         evidence.PortName,
				Scheme:           evidence.Scheme,
				Basis:            string(evidence.Basis),
				Observation:      evidence.Observation,
				ObservationIssue: evidence.ObservationIssue,
				ConfirmedAt:      evidence.ConfirmedAt,
			}
			found := false
			for i, old := range updated.Calibrations {
				if old.DisplayID == metadata.DisplayID && old.TargetID == metadata.TargetID {
					updated.Calibrations[i] = metadata
					found = true
				}
			}
			if !found {
				updated.Calibrations = append(updated.Calibrations, metadata)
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
	if commit.status.Kind != model.ManagementPrepareCalibration &&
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
