package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

// managedLogFileBases 限定守护进程立即清理接口只允许清理受控的 displaykvmd 与 desktop 归档，
// 不接受调用方传入任意基名或目录，防止路径穿越或误删用户目录中的其他文件。
var managedLogFileBases = []string{"displaykvmd", "desktop"}

type unifiedSettings struct {
	writer   *settings.Writer
	snapshot settings.Snapshot
	resolved controltools.Paths
}

// 从首次读取前到全部运行代退出始终持有同一完整文档写者。若校验失败，立即
// 释放写锁；所有运行代共用该完整文档及其Revision，避免并行离线修改覆盖提交。
func openUnifiedSettings(ctx context.Context, path string, resolver controltools.Resolver, store *settings.Store) (*unifiedSettings, error) {
	if !filepath.IsAbs(path) {
		return nil, model.NewError(model.CodeInvalidConfig, "完整配置必须指定绝对路径", nil)
	}
	writer, err := store.OpenWriter(ctx, path)
	if err != nil {
		return nil, err
	}
	snapshot, err := writer.Read()
	var resolved controltools.Paths
	if err == nil {
		resolved, err = snapshot.Document.ValidateForService(resolver)
	}
	if err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	return &unifiedSettings{writer: writer, snapshot: snapshot, resolved: resolved}, nil
}

// saveCandidate是唯一管理循环使用的保存边界。只替本次分区，保留最新快照的
// 其它分区、桌面语言和原始工具覆盖，按所读Revision恰好保存一次，防止相邻设置
// 互相覆盖；解析后的安装绝对路径只供后端使用，不能替代用户文档中的空默认值。
func (m *runtimeManager) saveCandidate(ctx context.Context, kind model.ManagementAction, cfg config.Config, rules []automation.Rule, schedules []scheduler.Schedule) persistenceResult {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	beforeDoc := m.settingsSnapshot.Document
	document := beforeDoc
	switch kind {
	case model.ManagementPrepareConfig, model.ManagementPrepareCalibration:
		document.Configuration = cfg
	case model.ManagementPrepareRules:
		document.Rules = rules
	case model.ManagementPrepareSchedules:
		document.Schedules = schedules
	default:
		return persistenceResult{saved: known(false), err: managementError("kind", "未知完整配置保存分区")}
	}
	if err := document.Validate(); err != nil {
		return persistenceResult{saved: known(false), err: err}
	}
	preSnapshotID := m.recordPreSaveSnapshotLocked(ctx, beforeDoc, document, historySourceForCommitKind(kind))
	result, err := m.saveSettings(ctx, document, m.settingsSnapshot.Revision)
	if result.Saved != nil && !*result.Saved {
		m.rollbackPreSaveSnapshotLocked(ctx, preSnapshotID)
	}
	if result.Snapshot != nil {
		m.settingsSnapshot = *result.Snapshot
	}
	return persistenceResult{saved: result.Saved, err: err}
}

func (m *runtimeManager) reloadUnifiedSettings() (config.Config, []automation.Rule, []scheduler.Schedule, error) {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	snapshot, err := m.settingsWriter.Read()
	if err != nil {
		return config.Config{}, nil, nil, err
	}
	resolved, err := snapshot.Document.ValidateForService(m.opts.toolResolver)
	if err != nil {
		return config.Config{}, nil, nil, err
	}
	activeRuntime := controltools.Paths{ToolPath: m.opts.toolPath, BusctlPath: m.opts.busctlPath, UdevadmPath: m.opts.udevadmPath}
	// 后端及事件来源在启动时绑定工具路径。失败落盘后若磁盘工具已变化，重用旧
	// 后端会把新配置伪装成已生效，因此明确停止，交由下一次显式启动重新构造。
	// 空覆盖表示按程序位置使用包内工具，不代表后端路径为空；必须比较同一
	// 启动解析器得出的实际路径，否则正常默认设置也会被误判为工具变化。
	if resolved != activeRuntime {
		return config.Config{}, nil, nil, model.NewError(model.CodeInvalidConfig, "实际完整配置的运行工具已变化，当前后端无法恢复，请显式重新启动", nil)
	}
	m.settingsSnapshot = snapshot
	if m.logManager != nil {
		if reconfigErr := m.logManager.Reconfigure(snapshot.Document.Logging.ToLoggingConfig("displaykvmd")); reconfigErr != nil {
			slog.Warn("重读配置后热切换日志策略失败，保留当前日志配置", "error", reconfigErr)
		}
	}
	return snapshot.Document.Configuration, snapshot.Document.Rules, snapshot.Document.Schedules, nil
}

func toModelLoggingConfig(cfg settings.LoggingSettings) model.ManagementLoggingConfig {
	eff := cfg.Effective()
	return model.ManagementLoggingConfig{
		Dir:           eff.Dir,
		Level:         eff.Level,
		MaxSizeMB:     eff.MaxSizeMB,
		AutoClean:     eff.AutoClean,
		RetentionDays: eff.RetentionDays,
	}
}

func fromModelLoggingConfig(cfg model.ManagementLoggingConfig) settings.LoggingSettings {
	return settings.LoggingSettings{
		Dir:           strings.TrimSpace(cfg.Dir),
		Level:         strings.TrimSpace(cfg.Level),
		MaxSizeMB:     cfg.MaxSizeMB,
		AutoClean:     cfg.AutoClean,
		RetentionDays: cfg.RetentionDays,
	}
}

func (m *runtimeManager) loggingStateLocked() model.ManagementLoggingState {
	persisted := m.settingsSnapshot.Document.Logging.Effective()
	state := model.ManagementLoggingState{
		Config:       toModelLoggingConfig(persisted),
		EffectiveDir: persisted.ToLoggingConfig("displaykvmd").EffectiveDir(),
		DefaultDir:   logging.DefaultDir(),
	}
	if m.logManager != nil {
		eff := m.logManager.EffectiveConfig()
		state.EffectiveDir = eff.Dir
		state.ActivePath = m.logManager.ActivePath()
	}
	return state
}

func (m *runtimeManager) currentLoggingState() model.ManagementLoggingState {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	return m.loggingStateLocked()
}

// closeLogging 在 settingsMu 保护下取出并关闭当前 logManager，确保运行期 updateLogging
// 动态创建的日志管理器在进程退出时也能可靠关闭，避免文件句柄与清理协程泄漏。
func (m *runtimeManager) closeLogging() {
	m.settingsMu.Lock()
	logMgr := m.logManager
	m.logManager = nil
	m.settingsMu.Unlock()
	if logMgr != nil {
		_ = logMgr.Close()
	}
}

// classifyLoggingError 将日志组件哨兵错误映射为契约错误码，同时保留固定脱敏外层 message，
// 避免安全或参数非法错误被统一误标为 CodeIO；供日志热更新、清理与历史回退共用。
func classifyLoggingError(message string, err error) error {
	if errors.Is(err, logging.ErrUnsafePath) || errors.Is(err, os.ErrPermission) {
		return model.NewError(model.CodePermissionDenied, message, err)
	}
	if errors.Is(err, logging.ErrInvalidConfig) {
		return model.NewError(model.CodeInvalidConfig, message, err)
	}
	var classified *model.Error
	if errors.As(err, &classified) && classified != nil && classified.Validate() == nil {
		return err
	}
	return model.NewError(model.CodeIO, message, err)
}

// rollbackLogManagerLocked 在日志热切后落盘失败时回滚 logManager 至旧策略；
// 回滚失败显式输出结构化 slog.Warn，避免内存日志配置与磁盘配置静默漂移。
func (m *runtimeManager) rollbackLogManagerLocked(prevLogCfg logging.Config, targetDir, action string) {
	if m.logManager == nil {
		return
	}
	if rollbackErr := m.logManager.Reconfigure(prevLogCfg); rollbackErr != nil {
		slog.Warn("配置保存失败后回滚后台日志策略失败",
			"action", action,
			"target_dir", targetDir,
			"rollback_dir", prevLogCfg.EffectiveDir(),
			"error", rollbackErr,
		)
	}
}

// updateLogging 通过守护进程唯一持有的 settings.json 写者协同更新 logging 分区并原地热切换日志参数：
// 1. 先执行严格字段与路径校验，再调用 logManager.Reconfigure 验证目标目录可写；
// 2. 随后在 settingsMu 串行保护下按最新 Revision 原子保存 settings.json；
// 3. 若磁盘保存失败或结果未知，立即回滚 logManager 至旧配置，避免内存状态与配置文件漂移。
func (m *runtimeManager) updateLogging(ctx context.Context, raw json.RawMessage) (model.ManagementLoggingState, error) {
	if err := requireJSONFields(raw, "dir", "level", "max_size_mb", "auto_clean", "retention_days"); err != nil {
		return model.ManagementLoggingState{}, err
	}
	var reqCfg model.ManagementLoggingConfig
	if err := managementData(raw, &reqCfg); err != nil {
		return model.ManagementLoggingState{}, err
	}
	nextSettings := fromModelLoggingConfig(reqCfg)
	if err := nextSettings.Validate(); err != nil {
		return model.ManagementLoggingState{}, err
	}

	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if m.saveSettings == nil {
		return model.ManagementLoggingState{}, model.NewError(model.CodeBackendUnavailable, "后台未绑定可写完整配置存储，无法保存日志配置", nil)
	}
	beforeDoc := m.settingsSnapshot.Document
	candidateDoc := beforeDoc
	candidateDoc.Logging = nextSettings
	if err := candidateDoc.Validate(); err != nil {
		return model.ManagementLoggingState{}, err
	}

	nextLogCfg := nextSettings.ToLoggingConfig("displaykvmd")
	var (
		prevLogCfg logging.Config
		switched   bool
		createdMgr *logging.Manager
	)
	if m.logManager != nil {
		prevLogCfg = m.logManager.Config()
		if err := m.logManager.Reconfigure(nextLogCfg); err != nil {
			return model.ManagementLoggingState{}, classifyLoggingError("切换后台日志目录或参数失败", err)
		}
		switched = true
	} else {
		mgr, err := logging.New(nextLogCfg, logging.WithFallbackWriter(os.Stderr))
		if err != nil {
			return model.ManagementLoggingState{}, classifyLoggingError("初始化后台日志目录或参数失败", err)
		}
		createdMgr = mgr
	}

	preSnapshotID := m.recordPreSaveSnapshotLocked(ctx, beforeDoc, candidateDoc, "logging")
	result, err := m.saveSettings(ctx, candidateDoc, m.settingsSnapshot.Revision)
	if err != nil || result.Saved == nil || !*result.Saved || result.Snapshot == nil {
		if result.Saved != nil && !*result.Saved {
			m.rollbackPreSaveSnapshotLocked(ctx, preSnapshotID)
		}
		if switched {
			m.rollbackLogManagerLocked(prevLogCfg, nextLogCfg.EffectiveDir(), "update_logging")
		}
		if createdMgr != nil {
			if closeErr := createdMgr.Close(); closeErr != nil {
				slog.Warn("日志配置保存失败后关闭新建日志管理器失败",
					"action", "update_logging",
					"target_dir", nextLogCfg.EffectiveDir(),
					"error", closeErr,
				)
			}
		}
		if err != nil {
			return model.ManagementLoggingState{}, err
		}
		return model.ManagementLoggingState{}, model.NewError(model.CodeIO, "日志配置保存结果未知，请重新读取核对", nil)
	}

	m.settingsSnapshot = *result.Snapshot
	if createdMgr != nil {
		m.logManager = createdMgr
		slog.SetDefault(createdMgr.Logger())
	}
	if m.logManager != nil {
		m.logManager.Logger().Info("后台日志配置已热更新",
			"dir", m.logManager.EffectiveConfig().Dir,
			"level", nextSettings.Level,
			"max_size_mb", nextSettings.MaxSizeMB,
			"auto_clean", nextSettings.AutoClean,
			"retention_days", nextSettings.RetentionDays,
		)
	}
	return m.loggingStateLocked(), nil
}

// cleanLogs 仅清理当前生效日志目录下的受控白名单归档（displaykvmd / desktop），
// 目录扫描与删除在释放 settingsMu 后执行，避免 I/O 阻塞并发配置读操作。
func (m *runtimeManager) cleanLogs(raw json.RawMessage) (model.ManagementLoggingCleanResult, error) {
	var req model.ManagementLoggingCleanRequest
	if len(raw) != 0 {
		if err := managementData(raw, &req); err != nil {
			return model.ManagementLoggingCleanResult{}, err
		}
		if err := req.Validate(); err != nil {
			return model.ManagementLoggingCleanResult{}, err
		}
	}

	m.settingsMu.Lock()
	persisted := m.settingsSnapshot.Document.Logging.Effective()
	logMgr := m.logManager
	m.settingsMu.Unlock()

	var dir string
	var retentionDays int
	if logMgr != nil {
		eff := logMgr.EffectiveConfig()
		dir = eff.Dir
		retentionDays = eff.RetentionDays
	} else {
		eff := persisted.ToLoggingConfig("displaykvmd")
		dir = eff.EffectiveDir()
		retentionDays = eff.RetentionDays
	}
	if req.RetentionDays != nil {
		retentionDays = *req.RetentionDays
	}

	cleanRes, err := logging.CleanDir(dir, managedLogFileBases, retentionDays)
	if err != nil {
		slog.Warn("手动清理历史日志归档失败", "dir", dir, "retention_days", retentionDays, "error", err)
		return model.ManagementLoggingCleanResult{}, classifyLoggingError("清理历史日志归档失败", err)
	}
	slog.Info("手动清理历史日志归档完成",
		"dir", dir,
		"retention_days", retentionDays,
		"removed_files", cleanRes.RemovedFiles,
		"freed_bytes", cleanRes.FreedBytes,
	)
	return model.ManagementLoggingCleanResult{
		Dir:          dir,
		RemovedFiles: cleanRes.RemovedFiles,
		FreedBytes:   cleanRes.FreedBytes,
	}, nil
}

func hotkeyBindingEqual(a, b settings.HotkeyBinding) bool {
	return a.ID == b.ID &&
		a.Enabled == b.Enabled &&
		a.Accelerator == b.Accelerator &&
		a.Action.ID == b.Action.ID &&
		a.Action.TargetID == b.Action.TargetID &&
		a.Action.GroupID == b.Action.GroupID &&
		a.Action.TimeoutMillis == b.Action.TimeoutMillis &&
		slices.Equal(a.Action.DisplayIDs, b.Action.DisplayIDs)
}

// updateSettings 通过守护进程唯一持有的 settings.json 写锁协同更新桌面与运行工具设置：
// 1. 在线改动 Runtime 且存在 toolResolver 时强校 ValidateForService == activeRuntime，拒绝异路径或缺失路径；
// 2. 按显式业务字段与 EffectiveHistoryMaxSteps 区分真实内容变更与步数变更，幂等请求不写入重复快照；
// 3. 仅改步数不写快照仅裁剪，真实内容变更先快照后落盘（确认未保存回滚预存快照）并在步数变化时于落盘后裁剪。
func (m *runtimeManager) updateSettings(ctx context.Context, raw json.RawMessage) (model.ManagementSettingsUpdateResult, error) {
	var req model.ManagementSettingsUpdateRequest
	if err := managementData(raw, &req); err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}
	if err := req.Validate(); err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}

	var reloadUpdateCfg *settings.UpdateSettings
	defer func() {
		if reloadUpdateCfg != nil {
			m.reloadUpdateManager(*reloadUpdateCfg)
		}
	}()
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if m.saveSettings == nil {
		return model.ManagementSettingsUpdateResult{}, model.NewError(model.CodeBackendUnavailable, "后台未绑定可写完整配置存储，无法保存设置", nil)
	}
	beforeDoc := m.settingsSnapshot.Document
	candidateDoc := beforeDoc
	if req.Language != nil {
		candidateDoc.Desktop.Language = *req.Language
	}
	if req.Theme != nil {
		candidateDoc.Desktop.Theme = *req.Theme
	}
	if req.Hotkeys != nil {
		converted := make([]settings.HotkeyBinding, len(*req.Hotkeys))
		for i, hk := range *req.Hotkeys {
			var displayIDs []model.DisplayID
			if len(hk.Action.DisplayIDs) > 0 {
				displayIDs = append([]model.DisplayID(nil), hk.Action.DisplayIDs...)
			}
			action := hk.Action
			action.DisplayIDs = displayIDs
			converted[i] = settings.HotkeyBinding{
				ID:          hk.ID,
				Enabled:     hk.Enabled,
				Accelerator: hk.Accelerator,
				Action:      action,
			}
		}
		candidateDoc.Desktop.Hotkeys = converted
	}
	if req.HistoryMaxSteps != nil {
		candidateDoc.SetHistoryMaxSteps(*req.HistoryMaxSteps)
	}
	if req.ToolPath != nil {
		candidateDoc.Runtime.ToolPath = *req.ToolPath
	}
	if req.BusctlPath != nil {
		candidateDoc.Runtime.BusctlPath = *req.BusctlPath
	}
	if req.UdevadmPath != nil {
		candidateDoc.Runtime.UdevadmPath = *req.UdevadmPath
	}
	if req.Update != nil {
		u := candidateDoc.EffectiveUpdateSettings()
		applyUpdateSettingsPatch(&u, *req.Update)
		if err := settings.ValidateUpdateSettings(u); err != nil {
			return model.ManagementSettingsUpdateResult{}, err
		}
		candidateDoc.SetUpdateSettings(u)
	}
	if err := candidateDoc.Validate(); err != nil {
		return model.ManagementSettingsUpdateResult{}, err
	}

	runtimeChanged := candidateDoc.Runtime != beforeDoc.Runtime
	if runtimeChanged && m.opts.toolResolver != (controltools.Resolver{}) {
		resolved, resErr := candidateDoc.ValidateForService(m.opts.toolResolver)
		if resErr != nil {
			return model.ManagementSettingsUpdateResult{}, model.NewError(
				model.CodeInvalidConfig,
				"在线运行中不能将工具路径改为不可用或与当前后台实例不同的路径，请先停止后台服务后再修改工具路径并重启",
				resErr,
			)
		}
		activeRuntime := controltools.Paths{
			ToolPath:    m.opts.toolPath,
			BusctlPath:  m.opts.busctlPath,
			UdevadmPath: m.opts.udevadmPath,
		}
		if resolved != activeRuntime {
			return model.ManagementSettingsUpdateResult{}, model.NewError(
				model.CodeInvalidConfig,
				"在线运行中不能将工具路径改为与当前后台实例不同的路径，请先停止后台服务后再修改工具路径并重启",
				nil,
			)
		}
	}

	updateChanged := !updateSettingsPtrEqual(beforeDoc.Update, candidateDoc.Update)
	contentChanged := candidateDoc.Desktop.Language != beforeDoc.Desktop.Language ||
		candidateDoc.Desktop.Theme != beforeDoc.Desktop.Theme ||
		!slices.EqualFunc(candidateDoc.Desktop.Hotkeys, beforeDoc.Desktop.Hotkeys, hotkeyBindingEqual) ||
		runtimeChanged ||
		updateChanged
	maxStepsChanged := candidateDoc.EffectiveHistoryMaxSteps() != beforeDoc.EffectiveHistoryMaxSteps()
	if !contentChanged && !maxStepsChanged {
		return model.ManagementSettingsUpdateResult{
			SettingsPath:    m.settingsSnapshot.Path,
			HistoryMaxSteps: beforeDoc.EffectiveHistoryMaxSteps(),
		}, nil
	}

	var preSnapshotID string
	if contentChanged {
		source := strings.TrimSpace(req.Source)
		if source == "" {
			source = "settings"
		}
		preSnapshotID = m.recordPreSaveSnapshotLocked(ctx, beforeDoc, candidateDoc, source)
	}
	result, err := m.saveSettings(ctx, candidateDoc, m.settingsSnapshot.Revision)
	if err != nil || result.Saved == nil || !*result.Saved || result.Snapshot == nil {
		if result.Saved != nil && !*result.Saved {
			m.rollbackPreSaveSnapshotLocked(ctx, preSnapshotID)
		}
		if err != nil {
			return model.ManagementSettingsUpdateResult{}, err
		}
		return model.ManagementSettingsUpdateResult{}, model.NewError(model.CodeIO, "设置保存结果未知，请重新读取核对", nil)
	}
	m.settingsSnapshot = *result.Snapshot

	nextMaxSteps := candidateDoc.EffectiveHistoryMaxSteps()
	if maxStepsChanged && m.historyStore != nil && m.settingsSnapshot.Path != "" {
		if _, pruneErr := m.historyStore.Prune(ctx, m.settingsSnapshot.Path, nextMaxSteps); pruneErr != nil {
			slog.Warn("协同更新设置后按新保留步数裁剪历史快照失败", "max_steps", nextMaxSteps, "error", pruneErr)
		}
	}
	effUpdate := candidateDoc.EffectiveUpdateSettings()
	if updateChanged {
		reloadUpdateCfg = &effUpdate
	}
	return model.ManagementSettingsUpdateResult{
		SettingsPath:    m.settingsSnapshot.Path,
		HistoryMaxSteps: nextMaxSteps,
	}, nil
}

func applyUpdateSettingsPatch(dst *settings.UpdateSettings, patch model.ManagementUpdateSettingsPatch) {
	if patch.AutoCheck != nil {
		dst.AutoCheck = *patch.AutoCheck
	}
	if patch.AutoInstall != nil {
		dst.AutoInstall = *patch.AutoInstall
	}
	if patch.IncludePrerelease != nil {
		dst.IncludePrerelease = *patch.IncludePrerelease
	}
	if patch.CheckIntervalDays != nil {
		dst.CheckIntervalDays = *patch.CheckIntervalDays
	}
}

func updateSettingsPtrEqual(a, b *settings.UpdateSettings) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
