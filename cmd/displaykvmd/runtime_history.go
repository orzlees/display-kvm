package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"time"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

func historySourceForCommitKind(kind model.ManagementAction) string {
	switch kind {
	case model.ManagementPrepareConfig:
		return "config"
	case model.ManagementPrepareCalibration:
		return "calibration"
	case model.ManagementPrepareRules:
		return "rules"
	case model.ManagementPrepareSchedules:
		return "schedules"
	default:
		return "settings"
	}
}

func toModelHistoryEntry(entry settings.HistoryEntry) model.ManagementHistoryEntry {
	return model.ManagementHistoryEntry{
		ID:        entry.ID,
		CreatedAt: entry.CreatedAt.UTC(),
		Source:    entry.Source,
		Summary:   entry.Summary,
		Revision:  string(entry.Revision),
	}
}

func rulesEqual(a, b []automation.Rule) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func schedulesEqual(a, b []scheduler.Schedule) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// recordPreSaveSnapshotLocked 在持有 settingsMu 且即将原子保存新文档前写入旧文档快照。
// 快照写入失败仅记录 slog.Warn，绝不阻断或破坏原配置原子保存。
func (m *runtimeManager) recordPreSaveSnapshotLocked(ctx context.Context, beforeDoc, afterDoc settings.Document, source string) string {
	if m.historyStore == nil || m.settingsSnapshot.Path == "" {
		return ""
	}
	maxSteps := beforeDoc.EffectiveHistoryMaxSteps()
	entry, recorded, err := m.historyStore.Record(ctx, m.settingsSnapshot.Path, beforeDoc, afterDoc, source, maxSteps)
	if err != nil {
		slog.Warn("保存前自动记录配置历史快照失败，继续执行原子保存",
			"source", source,
			"path", m.settingsSnapshot.Path,
			"error", ipc.PublicError(err),
		)
		return ""
	}
	if !recorded || entry == nil {
		return ""
	}
	return entry.ID
}

func (m *runtimeManager) rollbackPreSaveSnapshotLocked(ctx context.Context, snapshotID string) {
	if snapshotID == "" || m.historyStore == nil || m.settingsSnapshot.Path == "" {
		return
	}
	if err := m.historyStore.Delete(ctx, m.settingsSnapshot.Path, snapshotID); err != nil {
		slog.Warn("配置保存失败后清理预存历史快照失败",
			"snapshot_id", snapshotID,
			"error", ipc.PublicError(err),
		)
	}
}

func (m *runtimeManager) handleHistoryList(request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if len(request.Data) != 0 || request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "查询配置历史列表不接受负载或会话参数")
	}
	m.settingsMu.Lock()
	settingsPath := m.settingsSnapshot.Path
	maxSteps := m.settingsSnapshot.Document.EffectiveHistoryMaxSteps()
	store := m.historyStore
	m.settingsMu.Unlock()

	items := []model.ManagementHistoryEntry{}
	if store != nil && settingsPath != "" {
		entries, err := store.List(settingsPath)
		if err != nil {
			slog.Warn("读取后台配置历史列表失败", "path", settingsPath, "error", ipc.PublicError(err))
			return response, err
		}
		for _, entry := range entries {
			items = append(items, toModelHistoryEntry(entry))
		}
	}
	payload := model.ManagementHistoryListResponse{
		MaxSteps:     maxSteps,
		Enabled:      maxSteps > 0,
		SettingsPath: settingsPath,
		Items:        items,
	}
	var err error
	response.Data, err = json.Marshal(payload)
	return response, err
}

func (m *runtimeManager) handleHistorySetConfig(ctx context.Context, request model.ManagementRequest, response model.ManagementResponse) (model.ManagementResponse, error) {
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		return response, managementError("data", "修改配置历史步数仅接受步数配置负载")
	}
	if err := requireJSONField(request.Data, "max_steps"); err != nil {
		return response, err
	}
	var reqCfg model.ManagementHistoryConfig
	if err := managementData(request.Data, &reqCfg); err != nil {
		return response, err
	}
	if err := reqCfg.Validate(); err != nil {
		return response, err
	}

	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if m.saveSettings == nil {
		return response, model.NewError(model.CodeBackendUnavailable, "后台未绑定可写完整配置存储，无法修改历史步数", nil)
	}
	candidateDoc := m.settingsSnapshot.Document
	candidateDoc.SetHistoryMaxSteps(reqCfg.MaxSteps)
	if err := candidateDoc.Validate(); err != nil {
		return response, err
	}
	result, err := m.saveSettings(ctx, candidateDoc, m.settingsSnapshot.Revision)
	if err != nil || result.Saved == nil || !*result.Saved || result.Snapshot == nil {
		if err != nil {
			return response, err
		}
		return response, model.NewError(model.CodeIO, "配置历史步数保存结果未知，请重新读取核对", nil)
	}
	m.settingsSnapshot = *result.Snapshot

	var pruned int
	if m.historyStore != nil && m.settingsSnapshot.Path != "" {
		var pruneErr error
		pruned, pruneErr = m.historyStore.Prune(ctx, m.settingsSnapshot.Path, reqCfg.MaxSteps)
		if pruneErr != nil {
			slog.Warn("更新配置历史步数后裁剪已有快照失败", "max_steps", reqCfg.MaxSteps, "error", ipc.PublicError(pruneErr))
		}
	}
	slog.Info("后台配置历史保存步数已更新",
		"max_steps", reqCfg.MaxSteps,
		"pruned", pruned,
	)
	response.Data, err = json.Marshal(reqCfg)
	return response, err
}

// handleHistoryRollbackLocked 在持有 m.mu 且未登记 m.operations 时受理 history_undo / history_restore，
// 复用 applyCommit 唯一换代通道执行排空、原子落盘、日志热切与新运行代启动，避免在 Handler 内阻塞导致 Drain 死锁。
func (m *runtimeManager) handleHistoryRollbackLocked(
	ctx context.Context,
	round *runtimeRound,
	request model.ManagementRequest,
	response model.ManagementResponse,
) (model.ManagementResponse, error) {
	isUndo := request.Action == model.ManagementHistoryUndo
	if request.SessionID != "" || request.CommitID != "" || request.Confirmed {
		m.mu.Unlock()
		return response, managementError("data", "配置历史回退不接受会话或外部提交参数")
	}
	var snapshotID string
	if isUndo {
		if len(request.Data) != 0 {
			m.mu.Unlock()
			return response, managementError("data", "撤销上一步不接受额外负载")
		}
	} else {
		var restoreReq model.ManagementHistoryRestoreRequest
		if err := managementData(request.Data, &restoreReq); err != nil {
			m.mu.Unlock()
			return response, err
		}
		if err := restoreReq.Validate(); err != nil {
			m.mu.Unlock()
			return response, err
		}
		snapshotID = restoreReq.SnapshotID
	}

	// 先在 m.mu 下抢占唯一 applying 槽位并立即释放锁，避免持锁执行历史文件读取与校验；
	// 任何提前失败或无需换代路径通过 defer 释放 applying 槽位。
	m.applying = true
	m.mu.Unlock()
	committed := false
	defer func() {
		if !committed {
			m.mu.Lock()
			m.applying = false
			m.mu.Unlock()
		}
	}()

	m.settingsMu.Lock()
	settingsPath := m.settingsSnapshot.Path
	currentDoc := m.settingsSnapshot.Document
	hasSave := m.saveSettings != nil
	store := m.historyStore
	m.settingsMu.Unlock()

	if !hasSave || settingsPath == "" || store == nil {
		return response, model.NewError(model.CodeBackendUnavailable, "后台未绑定可写完整配置存储或历史仓库，无法回退配置", nil)
	}

	var (
		snap settings.HistorySnapshot
		err  error
	)
	if isUndo {
		snap, err = store.Latest(settingsPath)
	} else {
		snap, err = store.Load(settingsPath, snapshotID)
	}
	if err != nil {
		return response, err
	}
	if err := snap.Document.Validate(); err != nil {
		return response, err
	}
	if m.opts.toolResolver != (controltools.Resolver{}) {
		resolved, resErr := snap.Document.ValidateForService(m.opts.toolResolver)
		if resErr != nil {
			return response, resErr
		}
		activeRuntime := controltools.Paths{
			ToolPath:    m.opts.toolPath,
			BusctlPath:  m.opts.busctlPath,
			UdevadmPath: m.opts.udevadmPath,
		}
		if resolved != activeRuntime {
			return response, model.NewError(model.CodeInvalidConfig, "目标历史快照的运行工具路径与当前运行中的后台不一致，请停止后台后离线回退或重启后台", nil)
		}
	}

	same, err := settings.DocumentEqual(currentDoc, snap.Document)
	if err != nil {
		return response, err
	}
	modelEntry := toModelHistoryEntry(snap.Entry)
	if same {
		// 撤销遇到与当前磁盘完全一致的栈顶快照时仍消费该条目，防止连续撤销停滞或死循环；
		// 指定回退遇到完全一致内容时幂等返回 changed=false，不产生冗余快照。
		if isUndo {
			if delErr := store.Delete(ctx, settingsPath, snap.Entry.ID); delErr != nil {
				slog.Warn("撤销幂等消费栈顶快照失败", "snapshot_id", snap.Entry.ID, "error", ipc.PublicError(delErr))
			}
		}
		result := model.ManagementHistoryActionResult{
			Action:           request.Action,
			Changed:          false,
			RestoredSnapshot: &modelEntry,
			MaxSteps:         currentDoc.EffectiveHistoryMaxSteps(),
			Generation:       round.generation,
		}
		response.Data, err = json.Marshal(result)
		return response, err
	}

	rawCommitID, err := runtimeID("history-")
	if err != nil {
		return response, err
	}
	commitID := model.RequestID(rawCommitID)
	docCopy := snap.Document
	entryCopy := snap.Entry
	commit := &managedCommit{
		status: model.CommitStatus{
			ID:                 commitID,
			Kind:               request.Action,
			Phase:              model.CommitApplying,
			PreparedGeneration: round.generation,
			Saved:              known(false),
			Effective:          known(false),
		},
		expires:      time.Now().Add(managementLifetime),
		doc:          &docCopy,
		historyEntry: &entryCopy,
		isUndo:       isUndo,
		round:        round,
	}

	m.mu.Lock()
	if m.current != round || round.closing || m.shuttingDown {
		m.mu.Unlock()
		return response, model.NewError(model.CodeBackendUnavailable, "运行代正在关停或已更换，请重新连接后重试", nil)
	}
	if len(m.commits) >= 256 {
		m.mu.Unlock()
		return response, managementError("commit_id", "本进程提交记录已达256个上限")
	}
	m.commits[commitID] = commit
	status := commit.status
	m.requests <- commit
	committed = true
	m.mu.Unlock()

	result := model.ManagementHistoryActionResult{
		Action:           request.Action,
		Changed:          true,
		RestoredSnapshot: &modelEntry,
		MaxSteps:         docCopy.EffectiveHistoryMaxSteps(),
		Generation:       round.generation,
		CommitID:         commitID,
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return response, err
	}
	response.Commit = &status
	response.Data = encoded
	slog.Info("已受理后台配置历史回退热重载请求",
		"action", request.Action,
		"snapshot_id", entryCopy.ID,
		"commit_id", commitID,
		"generation", round.generation,
	)
	return response, nil
}

// persistHistoryRollback 在 applyCommit 的唯一主循环内执行配置历史回退的原子落盘、日志热切换与历史索引更新。
func (m *runtimeManager) persistHistoryRollback(ctx context.Context, commit *managedCommit) persistenceResult {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if m.saveSettings == nil || commit.doc == nil {
		return persistenceResult{saved: known(false), err: model.NewError(model.CodeBackendUnavailable, "后台完整配置存储不可用，无法落盘回退快照", nil)}
	}
	beforeDoc := m.settingsSnapshot.Document
	targetDoc := *commit.doc

	// 指定步回退前自动备份当前状态（撤销上一步不额外压栈，防止连续撤销死循环）。
	var backupID string
	if !commit.isUndo {
		backupID = m.recordPreSaveSnapshotLocked(ctx, beforeDoc, targetDoc, "history_restore")
	}

	// 若目标文档的日志策略有变化，先验证并热切后台日志管理器；保存失败时立即回滚旧日志参数。
	var (
		prevLogCfg logging.Config
		logSwitched bool
	)
	if m.logManager != nil && beforeDoc.Logging.Effective() != targetDoc.Logging.Effective() {
		prevLogCfg = m.logManager.Config()
		if err := m.logManager.Reconfigure(targetDoc.Logging.ToLoggingConfig("displaykvmd")); err != nil {
			m.rollbackPreSaveSnapshotLocked(ctx, backupID)
			return persistenceResult{saved: known(false), err: model.NewError(model.CodeIO, "回退切换后台日志目录或参数失败", err)}
		}
		logSwitched = true
	}

	result, err := m.saveSettings(ctx, targetDoc, m.settingsSnapshot.Revision)
	if err != nil || result.Saved == nil || !*result.Saved || result.Snapshot == nil {
		if result.Saved != nil && !*result.Saved {
			m.rollbackPreSaveSnapshotLocked(ctx, backupID)
		}
		if logSwitched {
			_ = m.logManager.Reconfigure(prevLogCfg)
		}
		return persistenceResult{saved: result.Saved, err: err}
	}
	m.settingsSnapshot = *result.Snapshot

	if m.historyStore != nil && m.settingsSnapshot.Path != "" {
		if commit.isUndo && commit.historyEntry != nil {
			if delErr := m.historyStore.Delete(ctx, m.settingsSnapshot.Path, commit.historyEntry.ID); delErr != nil {
				slog.Warn("撤销配置成功后消费历史条目失败", "snapshot_id", commit.historyEntry.ID, "error", ipc.PublicError(delErr))
			}
		}
		if _, pruneErr := m.historyStore.Prune(ctx, m.settingsSnapshot.Path, targetDoc.EffectiveHistoryMaxSteps()); pruneErr != nil {
			slog.Warn("回退配置后按目标保留步数裁剪历史失败", "max_steps", targetDoc.EffectiveHistoryMaxSteps(), "error", ipc.PublicError(pruneErr))
		}
	}

	snapshotID := ""
	if commit.historyEntry != nil {
		snapshotID = commit.historyEntry.ID
	}
	slog.Info("后台配置历史回退已原子落盘",
		"action", commit.status.Kind,
		"snapshot_id", snapshotID,
		"backup_snapshot_id", backupID,
		"max_steps", targetDoc.EffectiveHistoryMaxSteps(),
	)
	return persistenceResult{saved: result.Saved, err: nil}
}
