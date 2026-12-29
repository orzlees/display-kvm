package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

const hotkeysFileUnknownMsg = "配置文件写入结果未知，请先重新读取配置后再保存快捷键"

func toModelHotkeys(bindings []settings.HotkeyBinding) []model.ManagementHotkeyBinding {
	out := make([]model.ManagementHotkeyBinding, 0, len(bindings))
	for _, b := range bindings {
		action := b.Action
		action.DisplayIDs = append([]model.DisplayID(nil), b.Action.DisplayIDs...)
		out = append(out, model.ManagementHotkeyBinding{
			ID:          b.ID,
			Enabled:     b.Enabled,
			Accelerator: b.Accelerator,
			Action:      action,
		})
	}
	return out
}

func (m *settingsModule) hotkeysSnapshot(ctx context.Context) ([]settings.HotkeyBinding, config.Config, bool, uint64) {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("读取全局快捷键配置快照失败，使用内存视图", "error", err)
	}
	m.reloadPersistedDocument(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	bindings := append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...)
	return bindings, m.document.Configuration, !m.unsavedDocument && m.path != "", m.revision
}

func validateHotkeysCandidate(candidate settings.Document, liveCfg *config.Config) error {
	// 若当前内存文档尚未包含目标列表且后台已连接，先用当前后台配置核验热键目标与作用域；
	// 已落盘场景已通过 refreshWriteBaseline 同步最新磁盘配置，避免用滞后的 liveCfg 误拒新目标。
	if liveCfg != nil && len(candidate.Configuration.Targets) == 0 {
		checkDoc := candidate
		checkDoc.Configuration = *liveCfg
		return checkDoc.Validate()
	}
	return candidate.Validate()
}

// saveHotkeys 仅更新 Desktop.Hotkeys 字段并保留 Language、Theme、Runtime 及其他配置分区不动。
// 在线编辑后台活动配置时经 UpdateSettings 协同落盘（仅 CodeUnsupportedOperation 回退本地）；
// 所有磁盘 IO 与 IPC 均在锁外执行。
func (m *settingsModule) saveHotkeys(ctx context.Context, bindings []settings.HotkeyBinding, liveCfg *config.Config) ([]settings.HotkeyBinding, config.Config, bool, uint64, error) {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("保存快捷键前初始化设置状态失败，按当前内存文档继续校验", "error", err)
	}

	snap, err := m.prepareLocalWrite(ctx, localWriteOptions{
		checkFileUnknown: true,
		fileUnknownMsg:   hotkeysFileUnknownMsg,
		skipRefresh:      true,
	})
	if err != nil {
		return nil, config.Config{}, false, 0, err
	}

	useDaemonRPC := false
	if snap.needPersist() {
		useDaemonRPC, err = m.shouldUseDaemonSettingsRPC(ctx, snap.path)
		if err != nil {
			return nil, config.Config{}, false, 0, err
		}
		// 无论在线校验目标引用还是离线本地写盘，先锁外静默刷新最新磁盘基线（不递增 revision）。
		snap, err = m.prepareLocalWrite(ctx, localWriteOptions{
			checkFileUnknown: true,
			fileUnknownMsg:   hotkeysFileUnknownMsg,
		})
		if err != nil {
			return nil, config.Config{}, false, 0, err
		}
	}

	candidate := snap.document
	candidate.Desktop.Hotkeys = append([]settings.HotkeyBinding{}, bindings...)
	if err := validateHotkeysCandidate(candidate, liveCfg); err != nil {
		return nil, config.Config{}, false, 0, err
	}

	if useDaemonRPC && m.server != nil && m.server.service != nil {
		saved, cfg, rev, handled, rpcErr := m.saveHotkeysOnline(ctx, snap, candidate)
		if handled || rpcErr != nil {
			return saved, cfg, handled && rpcErr == nil, rev, rpcErr
		}
	}

	if snap.needPersist() {
		return m.saveHotkeysOffline(ctx, snap, candidate)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.document = candidate
	m.revision++
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, false, m.revision, nil
}

func (m *settingsModule) saveHotkeysOnline(
	ctx context.Context,
	snap localWriteSnapshot,
	candidate settings.Document,
) ([]settings.HotkeyBinding, config.Config, uint64, bool, error) {
	modelHotkeys := toModelHotkeys(candidate.Desktop.Hotkeys)
	_, localGen, mgmtGen := m.daemonConnKey()
	res, err := m.server.service.UpdateSettings(ctx, model.ManagementSettingsUpdateRequest{
		Hotkeys: &modelHotkeys,
		Source:  "hotkeys",
	})
	if err != nil {
		if model.CodeOf(err) == model.CodeUnsupportedOperation {
			return nil, config.Config{}, 0, false, nil
		}
		return nil, candidate.Configuration, 0, false, err
	}

	m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
	refreshed := refreshPersistedSnapshot(ctx, snap.backend, snap.path, "后台协同保存快捷键后只读刷新本地文档失败")

	m.mu.Lock()
	defer m.mu.Unlock()
	if refreshed != nil {
		m.acceptDocumentLocked(*refreshed)
	} else {
		m.document.Desktop.Hotkeys = candidate.Desktop.Hotkeys
	}
	m.revision++
	slog.Info("已通过后台协同保存全局快捷键", "path", snap.path, "count", len(m.document.Desktop.Hotkeys))
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, m.revision, true, nil
}

func (m *settingsModule) saveHotkeysOffline(
	ctx context.Context,
	snap localWriteSnapshot,
	candidate settings.Document,
) ([]settings.HotkeyBinding, config.Config, bool, uint64, error) {
	res, err := m.saveDocumentWithHistory(ctx, snap.backend, snap.path, snap.document, candidate, snap.documentRevision, "hotkeys", true)
	m.mu.Lock()
	defer m.mu.Unlock()
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		m.fileUnknown = snap.path
		slog.Warn("保存快捷键至配置文件结果未知", "path", snap.path, "error", err)
		return nil, candidate.Configuration, false, 0, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeIO,
			message: "快捷键文件保存结果未知，请重新读取文件核对",
			cause:   err,
		}
	}
	if err != nil || !*res.Saved {
		slog.Warn("保存快捷键至配置文件失败", "path", snap.path, "error", err)
		return nil, candidate.Configuration, false, 0, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeOf(err),
			message: "保存快捷键至配置文件失败",
			cause:   err,
		}
	}
	m.acceptDocumentLocked(*res.Snapshot)
	m.revision++
	slog.Info("已保存全局快捷键至配置文件", "path", snap.path, "count", len(m.document.Desktop.Hotkeys))
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, true, m.revision, nil
}
