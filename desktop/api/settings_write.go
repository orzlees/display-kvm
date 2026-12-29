package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type settingsPutRequest struct {
	Revision        *uint64                              `json:"revision,omitempty"`
	Language        *string                              `json:"language,omitempty"`
	Theme           *string                              `json:"theme,omitempty"`
	HistoryMaxSteps *int                                 `json:"history_max_steps,omitempty"`
	Update          *model.ManagementUpdateSettingsPatch `json:"update,omitempty"`
	ServiceEnabled  *bool                                `json:"service_enabled,omitempty"`
	DesktopEnabled  *bool                                `json:"desktop_enabled,omitempty"`
}

type settingsPatchDiff struct {
	candidate           settings.Document
	prefChanged         bool
	historyStepsChanged bool
	updateChanged       bool
	docChanged          bool
}

func validateSettingsPutRequest(req settingsPutRequest) error {
	if req.Language != nil {
		switch *req.Language {
		case "system", "zh-CN", "en":
		default:
			return &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "language", message: "桌面语言只接受 system、zh-CN 或 en"}
		}
	}
	if req.Theme != nil {
		switch *req.Theme {
		case "system", "light", "dark":
		default:
			return &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "theme", message: "桌面主题只接受 system、light 或 dark"}
		}
	}
	if req.HistoryMaxSteps != nil {
		if err := settings.ValidateHistoryMaxSteps(*req.HistoryMaxSteps); err != nil {
			return err
		}
	}
	if req.Update != nil {
		if err := req.Update.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// diffSettingsPatchLocked 在持 m.mu 期间计算普通设置补丁差异：
// 仅修改 Desktop.Language / Desktop.Theme / HistoryMaxSteps / Update，绝不触碰 Document.Runtime 或 Desktop.Hotkeys。
func (m *settingsModule) diffSettingsPatchLocked(req settingsPutRequest) settingsPatchDiff {
	candidate := m.document
	prefChanged := false
	historyStepsChanged := false
	updateChanged := false
	if req.Language != nil && candidate.Desktop.Language != *req.Language {
		candidate.Desktop.Language = *req.Language
		prefChanged = true
	}
	if req.Theme != nil && candidate.Desktop.Theme != *req.Theme {
		candidate.Desktop.Theme = *req.Theme
		prefChanged = true
	}
	if req.HistoryMaxSteps != nil && candidate.EffectiveHistoryMaxSteps() != *req.HistoryMaxSteps {
		candidate.SetHistoryMaxSteps(*req.HistoryMaxSteps)
		historyStepsChanged = true
	}
	if req.Update != nil {
		nextUpd := candidate.EffectiveUpdateSettings()
		applyDesktopUpdatePatch(&nextUpd, *req.Update)
		if !updateSettingsPtrEqual(candidate.Update, &nextUpd) {
			candidate.SetUpdateSettings(nextUpd)
			updateChanged = true
		}
	}
	return settingsPatchDiff{
		candidate:           candidate,
		prefChanged:         prefChanged,
		historyStepsChanged: historyStepsChanged,
		updateChanged:       updateChanged,
		docChanged:          prefChanged || historyStepsChanged || updateChanged,
	}
}

func (m *settingsModule) prepareSettingsPutSnapshot(
	ctx context.Context,
	req settingsPutRequest,
	opts localWriteOptions,
) (localWriteSnapshot, settingsPatchDiff, error) {
	if !opts.skipRefresh {
		m.refreshWriteBaseline(ctx)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkWritePreconditionsLocked(opts); err != nil {
		return localWriteSnapshot{}, settingsPatchDiff{}, err
	}
	return m.snapshotLocalWriteLocked(), m.diffSettingsPatchLocked(req), nil
}

func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	var req settingsPutRequest
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存设置前初始化加载失败，继续基于当前状态校验", "error", err)
	}

	precheckOpts := localWriteOptions{
		expectedRevision: req.Revision,
		revisionErrMsg:   "设置页面版本已过期，请刷新后重试",
		checkUncertain:   true,
		skipRefresh:      true,
	}
	snap, diff, err := m.prepareSettingsPutSnapshot(r.Context(), req, precheckOpts)
	if err != nil {
		s.writeError(w, 0, err)
		return
	}
	if err := validateSettingsPutRequest(req); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}

	hasDocPatch := req.Language != nil || req.Theme != nil || req.HistoryMaxSteps != nil || req.Update != nil
	useDaemonRPC := false
	if snap.fileUnknown == "" && hasDocPatch && snap.needPersist() {
		var rpcErr error
		useDaemonRPC, rpcErr = m.shouldUseDaemonSettingsRPC(r.Context(), snap.path)
		if rpcErr != nil {
			s.writeError(w, 0, rpcErr)
			return
		}
		if !useDaemonRPC {
			// 凡走本地落盘路径（离线或在线编辑非后台活动本地档案），锁外静默刷新写基线（不递增 revision）；
			// 仅二次复核 revision 与 uncertain，确保坏文件状态下关闭开机自启逃生路径继续返回 200。
			refreshOpts := precheckOpts
			refreshOpts.skipRefresh = false
			snap, diff, err = m.prepareSettingsPutSnapshot(r.Context(), req, refreshOpts)
			if err != nil {
				s.writeError(w, 0, err)
				return
			}
		}
	}

	var fileOutcome *startup.Outcome
	docChanged := diff.docChanged
	if diff.docChanged {
		var wroteResp bool
		fileOutcome, docChanged, wroteResp = s.persistSettingsDocument(w, r, req, snap, diff, useDaemonRPC)
		if wroteResp {
			return
		}
	}

	s.commitSettingsStartupAndPrefs(w, r, req, fileOutcome, docChanged)
}

func (s *Server) persistSettingsDocument(
	w http.ResponseWriter,
	r *http.Request,
	req settingsPutRequest,
	snap localWriteSnapshot,
	diff settingsPatchDiff,
	useDaemonRPC bool,
) (*startup.Outcome, bool, bool) {
	if snap.fileUnknown != "" {
		s.writeError(w, http.StatusConflict, &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: "配置文件上次写入结果未知，请先重新读取",
		})
		return nil, diff.docChanged, true
	}
	if err := diff.candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return nil, diff.docChanged, true
	}

	if useDaemonRPC {
		outcome, handled, wroteResp := s.persistSettingsOnline(w, r, req, snap, diff)
		if wroteResp || handled {
			return outcome, diff.docChanged, wroteResp
		}
	} else if snap.backend == nil && diff.historyStepsChanged && !diff.prefChanged && !diff.updateChanged && s.daemonConnected() {
		// 保留无本地 startup.Backend 的纯 RPC 场景在线修改 history_max_steps 兼容路径。
		if _, err := s.service.HistorySetConfig(r.Context(), *req.HistoryMaxSteps); err != nil {
			s.writeError(w, 0, err)
			return nil, diff.docChanged, true
		}
		outcome := startup.Outcome{Attempted: true, Succeeded: true}
		s.settingsMod.mu.Lock()
		s.settingsMod.document.SetHistoryMaxSteps(*req.HistoryMaxSteps)
		s.settingsMod.mu.Unlock()
		return &outcome, diff.docChanged, false
	}

	if snap.needPersist() {
		return s.persistSettingsOffline(w, r, req, snap, diff, useDaemonRPC)
	}

	s.settingsMod.mu.Lock()
	s.settingsMod.document = diff.candidate
	s.settingsMod.mu.Unlock()
	return nil, diff.docChanged, false
}

func (s *Server) persistSettingsOnline(
	w http.ResponseWriter,
	r *http.Request,
	req settingsPutRequest,
	snap localWriteSnapshot,
	diff settingsPatchDiff,
) (*startup.Outcome, bool, bool) {
	m := s.settingsMod
	patch := model.ManagementSettingsUpdateRequest{Source: "desktop"}
	if diff.prefChanged && req.Language != nil {
		v := *req.Language
		patch.Language = &v
	}
	if diff.prefChanged && req.Theme != nil {
		v := *req.Theme
		patch.Theme = &v
	}
	if diff.historyStepsChanged && req.HistoryMaxSteps != nil {
		v := *req.HistoryMaxSteps
		patch.HistoryMaxSteps = &v
	}
	if diff.updateChanged && req.Update != nil {
		v := *req.Update
		patch.Update = &v
	}
	_, localGen, mgmtGen := m.daemonConnKey()
	res, err := s.service.UpdateSettings(r.Context(), patch)
	if err == nil {
		m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
		refreshed := refreshPersistedSnapshot(r.Context(), snap.backend, snap.path, "后台协同保存桌面设置后只读刷新本地文档失败")
		outcome := startup.Outcome{Attempted: true, Succeeded: true}
		m.mu.Lock()
		if refreshed != nil {
			m.acceptDocumentLocked(*refreshed)
		} else {
			if patch.Language != nil {
				m.document.Desktop.Language = *patch.Language
			}
			if patch.Theme != nil {
				m.document.Desktop.Theme = *patch.Theme
			}
			if patch.HistoryMaxSteps != nil {
				m.document.SetHistoryMaxSteps(*patch.HistoryMaxSteps)
			}
			if patch.Update != nil {
				nextUpd := m.document.EffectiveUpdateSettings()
				applyDesktopUpdatePatch(&nextUpd, *patch.Update)
				m.document.SetUpdateSettings(nextUpd)
			}
		}
		m.mu.Unlock()
		return &outcome, true, false
	}
	if model.CodeOf(err) != model.CodeUnsupportedOperation {
		s.writeError(w, 0, err)
		return nil, false, true
	}
	if !diff.historyStepsChanged || diff.prefChanged || diff.updateChanged {
		return nil, false, false
	}
	if _, hErr := s.service.HistorySetConfig(r.Context(), *req.HistoryMaxSteps); hErr != nil {
		if model.CodeOf(hErr) != model.CodeUnsupportedOperation {
			s.writeError(w, 0, hErr)
			return nil, false, true
		}
		return nil, false, false
	}
	refreshed := refreshPersistedSnapshot(r.Context(), snap.backend, snap.path, "")
	outcome := startup.Outcome{Attempted: true, Succeeded: true}
	m.mu.Lock()
	if refreshed != nil {
		m.acceptDocumentLocked(*refreshed)
	} else {
		m.document.SetHistoryMaxSteps(*req.HistoryMaxSteps)
	}
	m.mu.Unlock()
	return &outcome, true, false
}

func (s *Server) persistSettingsOffline(
	w http.ResponseWriter,
	r *http.Request,
	req settingsPutRequest,
	snap localWriteSnapshot,
	diff settingsPatchDiff,
	fromDaemonFallback bool,
) (*startup.Outcome, bool, bool) {
	m := s.settingsMod
	if fromDaemonFallback {
		// 旧版后台不支持 settings_set 回退本地保存前，先锁外静默刷新写基线并复核版本与未知写状态。
		var err error
		snap, diff, err = m.prepareSettingsPutSnapshot(r.Context(), req, localWriteOptions{
			expectedRevision: req.Revision,
			revisionErrMsg:   "设置页面版本已过期，请刷新后重试",
			checkUncertain:   true,
			checkFileUnknown: true,
			fileUnknownMsg:   "配置文件上次写入结果未知，请先重新读取",
		})
		if err != nil {
			s.writeError(w, 0, err)
			return nil, diff.docChanged, true
		}
		if !diff.docChanged {
			return nil, false, false
		}
		if err := diff.candidate.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return nil, true, true
		}
	}

	res, err := m.saveDocumentWithHistory(r.Context(), snap.backend, snap.path, snap.document, diff.candidate, snap.documentRevision, "desktop", diff.prefChanged || diff.updateChanged)
	outcome := startup.Outcome{Attempted: true}
	m.mu.Lock()
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		m.fileUnknown = snap.path
		outcome.Unknown = true
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()
		slog.Warn("保存桌面偏好至配置文件结果未知", "path", snap.path, "error", err)
		resp.FileResult = &outcome
		s.writeJSON(w, http.StatusConflict, resp)
		return nil, true, true
	}
	if err != nil || !*res.Saved {
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()
		slog.Warn("保存桌面偏好至配置文件失败", "path", snap.path, "error", err)
		resp.FileResult = &outcome
		s.writeJSON(w, http.StatusConflict, resp)
		return nil, true, true
	}
	outcome.Succeeded = true
	m.acceptDocumentLocked(*res.Snapshot)
	m.mu.Unlock()
	return &outcome, true, false
}

// applyDesktopPreferences 在锁外将已确认的语言与外观主题热应用到服务与宿主，
// 绝不在此处广播 SSE，而是返回待广播主题由调用方在 writeJSON 之后统一广播。
func (s *Server) applyDesktopPreferences(req settingsPutRequest, appliedLang, appliedTheme string) (string, error) {
	var errs []error
	var broadcastTheme string
	if req.Language != nil {
		if err := s.language.SetPreference(appliedLang); err != nil {
			slog.Warn("应用桌面语言偏好失败", "language", appliedLang, "error", err)
			errs = append(errs, err)
		}
	}
	if req.Theme != nil {
		theme := appliedTheme
		if theme == "" {
			theme = "system"
		}
		themeOK := true
		if s.service != nil {
			if err := s.service.SetAppearance(theme); err != nil {
				slog.Warn("同步桌面外观主题至共享服务失败", "theme", theme, "error", err)
				errs = append(errs, err)
				themeOK = false
			}
		}
		if s.host != nil {
			if err := s.host.SetTheme(theme); err != nil {
				slog.Warn("同步桌面外观主题至原生宿主失败", "theme", theme, "error", err)
				errs = append(errs, err)
				themeOK = false
			}
		}
		if themeOK {
			broadcastTheme = theme
		}
	}
	return broadcastTheme, errors.Join(errs...)
}

func (m *settingsModule) buildStartupSaveRequestLocked(req settingsPutRequest) (startup.SaveRequest, bool) {
	saveReq := startup.SaveRequest{Expected: m.base}
	if m.backend != nil {
		if m.state.ConfigKnown && m.path != "" && !m.unsavedDocument && m.path != m.base.ConfigPath {
			p := m.path
			saveReq.ConfigPath = &p
		}
		if req.ServiceEnabled != nil && m.state.Service.Supported && m.state.Service.Known {
			v := *req.ServiceEnabled
			saveReq.ServiceEnabled = &v
		}
		if req.DesktopEnabled != nil && m.state.Desktop.Supported && m.state.Desktop.Known {
			v := *req.DesktopEnabled
			saveReq.DesktopEnabled = &v
		}
	}
	needSave := m.backend != nil && (saveReq.ConfigPath != nil || saveReq.ServiceEnabled != nil || saveReq.DesktopEnabled != nil)
	return saveReq, needSave
}

func (m *settingsModule) skippedStartupErrorLocked(req settingsPutRequest, docChanged bool) *apiError {
	// 仅当无任何文档变更、无任何可提交自启变更且请求显式携带的自启项因不支持或未知被全部跳过时明确报错；
	// 组合表单（如未知 service_enabled + 可信 desktop_enabled）因 needBackendSave==true 继续放行可信项。
	requestedStartup := req.ServiceEnabled != nil || req.DesktopEnabled != nil
	if docChanged || !requestedStartup {
		return nil
	}
	skippedServiceUnsupported := req.ServiceEnabled != nil && !m.state.Service.Supported
	skippedServiceUnknown := req.ServiceEnabled != nil && m.state.Service.Supported && !m.state.Service.Known
	skippedDesktopUnsupported := req.DesktopEnabled != nil && !m.state.Desktop.Supported
	skippedDesktopUnknown := req.DesktopEnabled != nil && m.state.Desktop.Supported && !m.state.Desktop.Known
	if skippedServiceUnknown || skippedDesktopUnknown {
		return &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeBackendUnavailable,
			message: "所请求的开机自启项当前状态未知，无法执行更改",
		}
	}
	if skippedServiceUnsupported || skippedDesktopUnsupported {
		return &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前平台不支持所请求的开机自启项",
		}
	}
	return nil
}

func (s *Server) commitSettingsStartupAndPrefs(
	w http.ResponseWriter,
	r *http.Request,
	req settingsPutRequest,
	fileOutcome *startup.Outcome,
	docChanged bool,
) {
	m := s.settingsMod
	m.mu.Lock()
	appliedLang := m.document.Desktop.Language
	appliedTheme := m.document.Desktop.Theme
	// 若后端读取失败导致无可编辑启动状态，阻止以空白请求覆盖系统启动项。
	if m.backend != nil && (req.ServiceEnabled != nil || req.DesktopEnabled != nil) && !m.canEditAnyLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{
			status:  http.StatusServiceUnavailable,
			code:    model.CodeBackendUnavailable,
			message: "启动设置尚未成功读取，禁止写入",
		})
		return
	}

	saveReq, needBackendSave := m.buildStartupSaveRequestLocked(req)
	if !needBackendSave {
		if skipErr := m.skippedStartupErrorLocked(req, docChanged); skipErr != nil {
			m.mu.Unlock()
			s.writeError(w, skipErr.status, skipErr)
			return
		}
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()
		s.finishSettingsPreferencesOnly(w, req, appliedLang, appliedTheme, fileOutcome, resp)
		return
	}

	// 仅开启服务或切换启动配置文件时才要求文档已落盘；禁用自启项不受坏文件阻断。
	if saveReq.ConfigPath != nil || (saveReq.ServiceEnabled != nil && *saveReq.ServiceEnabled) {
		if !m.state.ConfigKnown || m.fileUnknown != "" || (m.unsavedDocument && !m.base.ProfileExists) {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{
				status:  http.StatusConflict,
				code:    model.CodeInvalidRequest,
				message: "开启后台登录自启前必须先保存有效的配置文件",
			})
			return
		}
	}
	backend := m.backend
	m.mu.Unlock()

	s.finishSettingsWithBackendSave(w, r, req, backend, saveReq, appliedLang, appliedTheme, fileOutcome, docChanged)
}

func (s *Server) finishSettingsPreferencesOnly(
	w http.ResponseWriter,
	req settingsPutRequest,
	appliedLang, appliedTheme string,
	fileOutcome *startup.Outcome,
	resp settingsResponse,
) {
	broadcastTheme, prefErr := s.applyDesktopPreferences(req, appliedLang, appliedTheme)
	if prefErr != nil {
		s.writeError(w, http.StatusInternalServerError, &apiError{
			status:  http.StatusInternalServerError,
			code:    model.CodeInternal,
			message: "应用桌面外观或语言偏好失败",
			cause:   prefErr,
		})
		return
	}
	slog.Info("已更新桌面偏好设置", "language", appliedLang, "theme", appliedTheme, "persisted", fileOutcome != nil && fileOutcome.Succeeded)
	resp.FileResult = fileOutcome
	s.writeJSON(w, http.StatusOK, resp)
	if broadcastTheme != "" {
		s.Broadcast("desktop:theme", map[string]string{"theme": broadcastTheme})
	}
	if req.Update != nil {
		s.notifyUpdateConfigChanged(context.Background(), resp.Update)
	}
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": resp.Revision,
	})
}

func (s *Server) finishSettingsWithBackendSave(
	w http.ResponseWriter,
	r *http.Request,
	req settingsPutRequest,
	backend startup.Backend,
	saveReq startup.SaveRequest,
	appliedLang, appliedTheme string,
	fileOutcome *startup.Outcome,
	docChanged bool,
) {
	// 在锁外执行开机自启系统命令与档案写入，避免阻塞并发读请求。
	saveRes, err := backend.Save(r.Context(), saveReq)
	uncertain := err != nil || saveRes.Configuration.Unknown || saveRes.Service.Unknown || saveRes.Desktop.Unknown

	var (
		broadcastTheme string
		prefErr        error
	)
	// 文档已落盘且（未切换配置文件选择，或配置文件选择已确认）时应用语言与主题；
	// 独立开机自启项失败不得回滚已确认文档中的语言/主题偏好。
	if saveReq.ConfigPath == nil || (err == nil && saveRes.Configuration.Succeeded) {
		broadcastTheme, prefErr = s.applyDesktopPreferences(req, appliedLang, appliedTheme)
		if prefErr != nil {
			saveRes.Problems = append(saveRes.Problems, startup.Problem{
				Message:    prefErr.Error(),
				Diagnostic: presentation.DiagnosticFromError(prefErr),
			})
		}
	}

	m := s.settingsMod
	if refreshErr := m.refreshFromBackend(r.Context(), false, true); refreshErr != nil {
		slog.Warn("保存开机自启设置后刷新系统状态失败", "error", refreshErr)
	}

	m.mu.Lock()
	m.uncertain = uncertain
	m.revision++
	resp := m.viewLocked()
	m.mu.Unlock()

	failed := err != nil || prefErr != nil || len(saveRes.Problems) > 0
	for _, o := range []startup.Outcome{saveRes.Configuration, saveRes.Service, saveRes.Desktop} {
		if o.Attempted && (!o.Succeeded || o.Unknown) {
			failed = true
		}
	}
	if failed {
		slog.Warn("开机自启与设置保存未完全成功",
			"uncertain", uncertain,
			"service_attempted", saveRes.Service.Attempted,
			"service_ok", saveRes.Service.Succeeded,
			"desktop_attempted", saveRes.Desktop.Attempted,
			"desktop_ok", saveRes.Desktop.Succeeded,
			"error", err,
		)
	} else {
		slog.Info("已保存开机自启与桌面设置",
			"service_attempted", saveRes.Service.Attempted,
			"desktop_attempted", saveRes.Desktop.Attempted,
			"config_changed", saveReq.ConfigPath != nil,
		)
	}
	resp.Result = &saveRes
	resp.FileResult = fileOutcome
	status := http.StatusOK
	if failed {
		status = http.StatusConflict
	}
	s.writeJSON(w, status, resp)
	if broadcastTheme != "" {
		s.Broadcast("desktop:theme", map[string]string{"theme": broadcastTheme})
	}
	if req.Update != nil && (!failed || (docChanged && fileOutcome != nil && fileOutcome.Succeeded)) {
		s.notifyUpdateConfigChanged(context.Background(), resp.Update)
	}
	if !failed || (docChanged && fileOutcome != nil && fileOutcome.Succeeded) {
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": resp.Revision,
		})
	}
}
