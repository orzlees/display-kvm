package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

// settingsModule 管理桌面端本地设置、开机自启与完整配置文档的内存视图。
// 锁边界约束：mu 仅保护内存状态快照与原子提交，严禁在持有 mu 期间执行任何磁盘 IO、
// 外部系统命令（launchctl/systemctl/注册表）、原生对话框或宿主事件广播，防止慢 IO 阻塞并发读接口。
type settingsModule struct {
	mu                sync.Mutex
	server            *Server
	backend           startup.Backend
	dialogs           DialogBridge
	state             startup.State
	base              startup.State
	loaded            bool
	uncertain         bool
	revision          uint64
	readError         string
	readDiagnostic    *presentation.Diagnostic
	document          settings.Document
	documentBase      settings.Document
	path              string
	documentRevision  settings.Revision
	unsavedDocument   bool
	documentAvailable bool
	documentError     string
	fileUnknown       string
	pendingPath        string
	pendingRevision    settings.Revision
	pendingDocument    *settings.Document
	pendingExistingDoc *settings.Document
}

func newSettingsModule(server *Server, backend startup.Backend, dialogs DialogBridge) *settingsModule {
	doc := settings.NewDocument()
	return &settingsModule{
		server:            server,
		backend:           backend,
		dialogs:           dialogs,
		document:          doc,
		documentBase:      doc,
		unsavedDocument:   true,
		documentAvailable: true,
	}
}

func (s *Server) registerSettingsRoutes() {
	s.mux.HandleFunc("GET /api/v1/settings", s.handleSettingsGet)
	s.mux.HandleFunc("PUT /api/v1/settings", s.handleSettingsPut)
	s.mux.HandleFunc("GET /api/v1/settings/runtime", s.handleSettingsRuntimeGet)
	s.mux.HandleFunc("PUT /api/v1/settings/runtime", s.handleSettingsRuntimePut)
	s.mux.HandleFunc("POST /api/v1/settings/runtime/pick-tool", s.handleSettingsRuntimePickTool)
	s.mux.HandleFunc("POST /api/v1/settings/profile/new", s.handleSettingsProfileNew)
	s.mux.HandleFunc("POST /api/v1/settings/profile/open", s.handleSettingsProfileOpen)
	s.mux.HandleFunc("POST /api/v1/settings/profile/save-as", s.handleSettingsProfileSaveAs)
	s.mux.HandleFunc("POST /api/v1/settings/profile/confirm-overwrite", s.handleSettingsProfileConfirmOverwrite)
	s.mux.HandleFunc("POST /api/v1/settings/profile/cancel-overwrite", s.handleSettingsProfileCancelOverwrite)
	s.mux.HandleFunc("POST /api/v1/settings/profile/reload", s.handleSettingsProfileReload)
}

type pendingOverwriteView struct {
	Path string `json:"path"`
}

// settingsResponse 严格隔离普通设置与高级运行时工具路径：绝不在此结构中包含 Runtime/tool_path。
type settingsResponse struct {
	Revision          uint64                   `json:"revision"`
	Version           string                   `json:"version"`
	Loaded            bool                     `json:"loaded"`
	Uncertain         bool                     `json:"uncertain"`
	FileUnknown       bool                     `json:"file_unknown"`
	Language          string                   `json:"language"`
	Theme             string                   `json:"theme"`
	HistoryMaxSteps   int                      `json:"history_max_steps"`
	ConfigPath        string                   `json:"config_path"`
	ActiveConfigPath  string                   `json:"active_config_path"`
	ConfigKnown       bool                     `json:"config_known"`
	ProfileExists     bool                     `json:"profile_exists"`
	ConfigError       string                   `json:"config_error,omitempty"`
	UnsavedDocument   bool                     `json:"unsaved_document"`
	DocumentAvailable bool                     `json:"document_available"`
	DocumentError     string                   `json:"document_error,omitempty"`
	PendingOverwrite  *pendingOverwriteView    `json:"pending_overwrite,omitempty"`
	Service           startup.LoginState       `json:"service"`
	Desktop           startup.LoginState       `json:"desktop"`
	CanPick           bool                     `json:"can_pick"`
	CanSaveFile       bool                     `json:"can_save_file"`
	CanSave           bool                     `json:"can_save"`
	ReadError         string                   `json:"read_error,omitempty"`
	ReadDiagnostic    *presentation.Diagnostic `json:"read_diagnostic,omitempty"`
	Result            *startup.SaveResult      `json:"result,omitempty"`
	FileResult        *startup.Outcome         `json:"file_result,omitempty"`
	Canceled          bool                     `json:"canceled,omitempty"`
	OverwriteRequired bool                     `json:"overwrite_required,omitempty"`
}

type runtimeSettingsResponse struct {
	Revision          uint64                   `json:"revision"`
	Platform          string                   `json:"platform"`
	Path              string                   `json:"path"`
	DocumentAvailable bool                     `json:"document_available"`
	UnsavedDocument   bool                     `json:"unsaved_document"`
	FileUnknown       bool                     `json:"file_unknown"`
	CanPick           bool                     `json:"can_pick"`
	Runtime           settings.RuntimeSettings `json:"runtime"`
}

type runtimePickToolResponse struct {
	Field    string `json:"field,omitempty"`
	Path     string `json:"path"`
	Canceled bool   `json:"canceled"`
}

func (m *settingsModule) ensureLoaded(ctx context.Context) error {
	m.mu.Lock()
	needLoad := !m.loaded && m.backend != nil
	m.mu.Unlock()
	if !needLoad {
		return nil
	}
	return m.refreshFromBackend(ctx, true, false)
}

// refreshFromBackend 严格在锁外执行 startup.Backend.Read 与 ReadDocument，
// 仅在前后短时持锁读取快照与合并内存状态；若并发写已推进 revision，则不以陈旧读取覆盖最新文档。
func (m *settingsModule) refreshFromBackend(ctx context.Context, replace bool, updateBase bool) error {
	m.mu.Lock()
	backend := m.backend
	fileUnknown := m.fileUnknown
	startRev := m.revision
	if backend == nil {
		m.readError = "settings.error.backend"
		m.readDiagnostic = nil
		m.state.ConfigKnown = false
		m.mu.Unlock()
		return &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"}
	}
	m.mu.Unlock()

	state, err := backend.Read(ctx)
	var (
		docSnapshot *settings.Snapshot
		docReadErr  error
	)
	if replace && state.ConfigKnown && state.ConfigPath != "" && fileUnknown == "" {
		snap, readErr := backend.ReadDocument(ctx, state.ConfigPath)
		if readErr == nil {
			docSnapshot = &snap
		} else {
			docReadErr = readErr
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.state, m.readError, m.readDiagnostic = state, "", nil
	m.loaded = true
	if err != nil {
		m.readError = err.Error()
		m.readDiagnostic = presentation.DiagnosticFromError(err)
		slog.Warn("读取开机自启与配置档案状态失败", "error", err)
	} else if !state.ConfigKnown {
		m.readError = state.ConfigError
		if m.readError == "" {
			m.readError = "无法读取启动配置档案"
		}
		err = errors.New(m.readError)
		slog.Warn("启动配置档案状态不可知", "reason", m.readError)
	}
	if updateBase {
		m.base = state
	}
	if replace && m.revision == startRev {
		m.base = state
		if state.ConfigKnown && state.ConfigPath != "" && m.fileUnknown == "" {
			if docSnapshot != nil {
				m.acceptDocumentLocked(*docSnapshot)
			} else if docReadErr != nil {
				m.documentAvailable = false
				m.documentError = docReadErr.Error()
				slog.Warn("读取关联完整配置文档失败", "path", state.ConfigPath, "error", docReadErr)
			}
		} else if state.ConfigKnown && state.ConfigPath == "" && m.fileUnknown == "" {
			doc := settings.NewDocument()
			m.document, m.documentBase = doc, doc
			m.path, m.documentRevision = "", ""
			m.documentAvailable, m.unsavedDocument = true, true
			m.documentError = ""
		}
		m.revision++
	}
	return err
}

func (m *settingsModule) currentTheme(ctx context.Context) string {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("加载持久化主题偏好失败，沿用默认主题", "error", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.documentAvailable && m.document.Desktop.Theme != "" {
		return m.document.Desktop.Theme
	}
	return "system"
}

func (m *settingsModule) hotkeysSnapshot(ctx context.Context) ([]settings.HotkeyBinding, config.Config, bool) {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("读取全局快捷键配置快照失败，使用内存视图", "error", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	bindings := append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...)
	return bindings, m.document.Configuration, !m.unsavedDocument && m.path != ""
}

// saveHotkeys 仅更新 Desktop.Hotkeys 字段并保留 Language、Theme、Runtime 及其他配置分区不动。
// 磁盘保存操作在锁外执行，避免持锁阻塞并发读取。
func (m *settingsModule) saveHotkeys(ctx context.Context, bindings []settings.HotkeyBinding, liveCfg *config.Config) ([]settings.HotkeyBinding, config.Config, bool, error) {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("保存快捷键前初始化设置状态失败，按当前内存文档继续校验", "error", err)
	}

	m.mu.Lock()
	if m.fileUnknown != "" {
		m.mu.Unlock()
		return nil, config.Config{}, false, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件写入结果未知，请先重新读取配置后再保存快捷键"}
	}
	beforeDoc := m.document
	candidate := beforeDoc
	candidate.Desktop.Hotkeys = append([]settings.HotkeyBinding{}, bindings...)
	unsaved := m.unsavedDocument
	backend := m.backend
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	// 若尚未落盘独立配置文件且后台已连接，先用当前后台配置核验热键目标与作用域，避免引用失效目标。
	if unsaved && liveCfg != nil && len(candidate.Configuration.Targets) == 0 {
		checkDoc := candidate
		checkDoc.Configuration = *liveCfg
		if err := checkDoc.Validate(); err != nil {
			return nil, config.Config{}, false, err
		}
	} else {
		if err := candidate.Validate(); err != nil {
			return nil, config.Config{}, false, err
		}
	}

	if backend != nil && !unsaved && savePath != "" {
		res, err := m.saveDocumentWithHistory(ctx, backend, savePath, beforeDoc, candidate, docRev, "hotkeys", true)
		m.mu.Lock()
		defer m.mu.Unlock()
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = savePath
			slog.Warn("保存快捷键至配置文件结果未知", "path", savePath, "error", err)
			return nil, candidate.Configuration, false, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "快捷键文件保存结果未知，请重新读取文件核对", cause: err}
		}
		if err != nil || !*res.Saved {
			slog.Warn("保存快捷键至配置文件失败", "path", savePath, "error", err)
			return nil, candidate.Configuration, false, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "保存快捷键至配置文件失败", cause: err}
		}
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		slog.Info("已保存全局快捷键至配置文件", "path", savePath, "count", len(m.document.Desktop.Hotkeys))
		return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, true, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.document = candidate
	m.revision++
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, false, nil
}

func (m *settingsModule) acceptDocumentLocked(snapshot settings.Snapshot) {
	m.document, m.documentBase = snapshot.Document, snapshot.Document
	m.path, m.documentRevision = snapshot.Path, snapshot.Revision
	m.documentAvailable, m.unsavedDocument = true, false
	m.documentError, m.pendingPath = "", ""
	m.pendingDocument = nil
	m.pendingExistingDoc = nil
}

func (m *settingsModule) canEditAnyLocked() bool {
	if m.backend == nil {
		return true
	}
	return m.loaded && (m.state.ConfigKnown || (m.state.Service.Supported && m.state.Service.Known) || (m.state.Desktop.Supported && m.state.Desktop.Known))
}

func (m *settingsModule) viewLocked() settingsResponse {
	lang := m.document.Desktop.Language
	if lang == "" {
		lang = "system"
	}
	theme := m.document.Desktop.Theme
	if theme == "" {
		theme = "system"
	}
	resp := settingsResponse{
		Revision:          m.revision,
		Version:           m.state.Version,
		Loaded:            m.loaded,
		Uncertain:         m.uncertain,
		FileUnknown:       m.fileUnknown != "",
		Language:          lang,
		Theme:             theme,
		HistoryMaxSteps:   m.document.EffectiveHistoryMaxSteps(),
		ConfigPath:        m.path,
		ActiveConfigPath:  m.state.ConfigPath,
		ConfigKnown:       m.state.ConfigKnown,
		ProfileExists:     m.state.ProfileExists,
		ConfigError:       m.state.ConfigError,
		UnsavedDocument:   m.unsavedDocument,
		DocumentAvailable: m.documentAvailable,
		DocumentError:     m.documentError,
		Service:           m.state.Service,
		Desktop:           m.state.Desktop,
		CanPick:           m.dialogs != nil,
		CanSaveFile:       m.canEditAnyLocked() && m.dialogs != nil && m.fileUnknown == "",
		CanSave:           m.canEditAnyLocked() && !m.uncertain,
		ReadError:         m.readError,
		ReadDiagnostic:    m.readDiagnostic,
	}
	if m.pendingPath != "" {
		resp.PendingOverwrite = &pendingOverwriteView{Path: m.pendingPath}
		resp.OverwriteRequired = true
	}
	return resp
}

func (m *settingsModule) runtimeViewLocked() runtimeSettingsResponse {
	return runtimeSettingsResponse{
		Revision:          m.revision,
		Platform:          runtime.GOOS,
		Path:              m.path,
		DocumentAvailable: m.documentAvailable,
		UnsavedDocument:   m.unsavedDocument,
		FileUnknown:       m.fileUnknown != "",
		CanPick:           m.dialogs != nil,
		Runtime:           m.document.Runtime,
	}
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	m := s.settingsMod
	m.mu.Lock()
	needRead := m.backend != nil && m.pendingPath == "" && m.fileUnknown == ""
	replace := !m.loaded
	m.mu.Unlock()

	if needRead {
		if err := m.refreshFromBackend(r.Context(), replace, false); err != nil {
			slog.Warn("获取设置页面状态时读取后端失败", "error", err)
		}
	}

	m.mu.Lock()
	resp := m.viewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision        *uint64 `json:"revision,omitempty"`
		Language        *string `json:"language,omitempty"`
		Theme           *string `json:"theme,omitempty"`
		HistoryMaxSteps *int    `json:"history_max_steps,omitempty"`
		ServiceEnabled  *bool   `json:"service_enabled,omitempty"`
		DesktopEnabled  *bool   `json:"desktop_enabled,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存设置前初始化加载失败，继续基于当前状态校验", "error", err)
	}

	m.mu.Lock()
	if req.Revision != nil && *req.Revision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "revision", message: "设置页面版本已过期，请刷新后重试"})
		return
	}
	if m.uncertain {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次自启保存结果未知，请先重新读取状态"})
		return
	}
	if req.Language != nil {
		switch *req.Language {
		case "system", "zh-CN", "en":
		default:
			m.mu.Unlock()
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "language", message: "桌面语言只接受 system、zh-CN 或 en"})
			return
		}
	}
	if req.Theme != nil {
		switch *req.Theme {
		case "system", "light", "dark":
		default:
			m.mu.Unlock()
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "theme", message: "桌面主题只接受 system、light 或 dark"})
			return
		}
	}
	if req.HistoryMaxSteps != nil {
		if err := settings.ValidateHistoryMaxSteps(*req.HistoryMaxSteps); err != nil {
			m.mu.Unlock()
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
	}

	// 普通设置更新只修改 Desktop.Language / Desktop.Theme / HistoryMaxSteps，绝不触碰 Document.Runtime 或 Desktop.Hotkeys。
	beforeDoc := m.document
	candidate := beforeDoc
	prefChanged := false
	historyStepsChanged := false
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
	docChanged := prefChanged || historyStepsChanged

	backend := m.backend
	fileUnknown := m.fileUnknown
	needDocSave := docChanged && backend != nil && !m.unsavedDocument && m.path != ""
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	var fileOutcome *startup.Outcome
	if docChanged {
		if fileUnknown != "" {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件上次写入结果未知，请先重新读取"})
			return
		}
		if err := candidate.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
		if historyStepsChanged && !prefChanged && s.daemonConnected() {
			if _, err := s.service.HistorySetConfig(r.Context(), *req.HistoryMaxSteps); err != nil {
				s.writeError(w, 0, err)
				return
			}
			var refreshed *settings.Snapshot
			if backend != nil && savePath != "" {
				if snap, readErr := backend.ReadDocument(r.Context(), savePath); readErr == nil {
					refreshed = &snap
				}
			}
			outcome := startup.Outcome{Attempted: true, Succeeded: true}
			fileOutcome = &outcome
			m.mu.Lock()
			if refreshed != nil {
				m.acceptDocumentLocked(*refreshed)
			} else {
				m.document.SetHistoryMaxSteps(*req.HistoryMaxSteps)
			}
			m.mu.Unlock()
		} else if needDocSave {
			res, err := m.saveDocumentWithHistory(r.Context(), backend, savePath, beforeDoc, candidate, docRev, "desktop", prefChanged)
			outcome := startup.Outcome{Attempted: true}
			m.mu.Lock()
			if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
				m.fileUnknown = savePath
				outcome.Unknown = true
				if err != nil {
					outcome.Message = err.Error()
					outcome.Diagnostic = presentation.DiagnosticFromError(err)
				}
				m.revision++
				resp := m.viewLocked()
				m.mu.Unlock()
				slog.Warn("保存桌面偏好至配置文件结果未知", "path", savePath, "error", err)
				resp.FileResult = &outcome
				s.writeJSON(w, http.StatusConflict, resp)
				return
			}
			if err != nil || !*res.Saved {
				if err != nil {
					outcome.Message = err.Error()
					outcome.Diagnostic = presentation.DiagnosticFromError(err)
				}
				m.revision++
				resp := m.viewLocked()
				m.mu.Unlock()
				slog.Warn("保存桌面偏好至配置文件失败", "path", savePath, "error", err)
				resp.FileResult = &outcome
				s.writeJSON(w, http.StatusConflict, resp)
				return
			}
			outcome.Succeeded = true
			fileOutcome = &outcome
			m.acceptDocumentLocked(*res.Snapshot)
			m.mu.Unlock()
		} else {
			m.mu.Lock()
			m.document = candidate
			m.mu.Unlock()
		}
	}

	applyDesktopPreferences := func(appliedLang, appliedTheme string) error {
		var errs []error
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
			if s.service != nil {
				if err := s.service.SetAppearance(theme); err != nil {
					slog.Warn("同步桌面外观主题至共享服务失败", "theme", theme, "error", err)
					errs = append(errs, err)
				}
			}
			if s.host != nil {
				if err := s.host.SetTheme(theme); err != nil {
					slog.Warn("同步桌面外观主题至原生宿主失败", "theme", theme, "error", err)
					errs = append(errs, err)
				}
			}
			s.Broadcast("desktop:theme", map[string]string{"theme": theme})
		}
		return errors.Join(errs...)
	}

	m.mu.Lock()
	appliedLang := m.document.Desktop.Language
	appliedTheme := m.document.Desktop.Theme
	// 若后端读取失败导致无可编辑启动状态，阻止以空白请求覆盖系统启动项。
	if m.backend != nil && (req.ServiceEnabled != nil || req.DesktopEnabled != nil) && !m.canEditAnyLocked() {
		m.mu.Unlock()
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "启动设置尚未成功读取，禁止写入"})
		return
	}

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
	needBackendSave := m.backend != nil && (saveReq.ConfigPath != nil || saveReq.ServiceEnabled != nil || saveReq.DesktopEnabled != nil)
	if !needBackendSave {
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()

		if prefErr := applyDesktopPreferences(appliedLang, appliedTheme); prefErr != nil {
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
		return
	}

	// 仅开启服务或切换启动配置文件时才要求文档已落盘；禁用自启项不受坏文件阻断。
	if saveReq.ConfigPath != nil || (saveReq.ServiceEnabled != nil && *saveReq.ServiceEnabled) {
		if !m.state.ConfigKnown || m.fileUnknown != "" || (m.unsavedDocument && !m.base.ProfileExists) {
			m.mu.Unlock()
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "开启后台登录自启前必须先保存有效的配置文件"})
			return
		}
	}
	m.mu.Unlock()

	// 在锁外执行开机自启系统命令与档案写入，避免阻塞并发读请求。
	saveRes, err := backend.Save(r.Context(), saveReq)
	uncertain := err != nil || saveRes.Configuration.Unknown || saveRes.Service.Unknown || saveRes.Desktop.Unknown

	var prefErr error
	// 文档已落盘且（未切换配置文件选择，或配置文件选择已确认）时应用语言与主题；
	// 独立开机自启项失败不得回滚已确认文档中的语言/主题偏好。
	if saveReq.ConfigPath == nil || (err == nil && saveRes.Configuration.Succeeded) {
		prefErr = applyDesktopPreferences(appliedLang, appliedTheme)
		if prefErr != nil {
			saveRes.Problems = append(saveRes.Problems, startup.Problem{
				Message:    prefErr.Error(),
				Diagnostic: presentation.DiagnosticFromError(prefErr),
			})
		}
	}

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
}

func (s *Server) handleSettingsRuntimeGet(w http.ResponseWriter, r *http.Request) {
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("读取运行时设置前初始化状态失败", "error", err)
	}
	m.mu.Lock()
	resp := m.runtimeViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsRuntimePut(w http.ResponseWriter, r *http.Request) {
	// 仅接受运行时工具路径字段，指针语义支持局部更新而不清空未提交字段。
	var req struct {
		Revision    *uint64 `json:"revision,omitempty"`
		ToolPath    *string `json:"tool_path,omitempty"`
		BusctlPath  *string `json:"busctl_path,omitempty"`
		UdevadmPath *string `json:"udevadm_path,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("保存运行时工具路径前初始化状态失败", "error", err)
	}

	m.mu.Lock()
	if req.Revision != nil && *req.Revision != m.revision {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "revision", message: "运行时设置版本已过期，请刷新后重试"})
		return
	}
	if m.fileUnknown != "" {
		m.mu.Unlock()
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件上次写入结果未知，请先重新读取"})
		return
	}
	beforeDoc := m.document
	candidate := beforeDoc
	if req.ToolPath != nil {
		candidate.Runtime.ToolPath = strings.TrimSpace(*req.ToolPath)
	}
	if req.BusctlPath != nil {
		candidate.Runtime.BusctlPath = strings.TrimSpace(*req.BusctlPath)
	}
	if req.UdevadmPath != nil {
		candidate.Runtime.UdevadmPath = strings.TrimSpace(*req.UdevadmPath)
	}
	backend := m.backend
	needSave := backend != nil && !m.unsavedDocument && m.path != ""
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if needSave {
		res, err := m.saveDocumentWithHistory(r.Context(), backend, savePath, beforeDoc, candidate, docRev, "runtime", true)
		m.mu.Lock()
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = savePath
			m.revision++
			m.mu.Unlock()
			slog.Warn("写入运行时工具路径结果未知", "path", savePath, "error", err)
			s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "运行时路径写入结果未知，请重新读取文件核对", cause: err})
			return
		}
		if err != nil || !*res.Saved {
			m.mu.Unlock()
			slog.Warn("写入运行时工具路径失败", "path", savePath, "error", err)
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "保存运行时工具路径失败", cause: err})
			return
		}
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		resp := m.runtimeViewLocked()
		m.mu.Unlock()
		slog.Info("已更新并持久化运行时工具路径", "path", savePath)
		s.writeJSON(w, http.StatusOK, resp)
		return
	}

	m.mu.Lock()
	m.document = candidate
	m.revision++
	resp := m.runtimeViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsRuntimePickTool(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Field string `json:"field,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	field := strings.TrimSpace(req.Field)
	switch field {
	case "", "tool_path", "busctl_path", "udevadm_path":
	default:
		s.writeError(w, http.StatusBadRequest, &apiError{
			status:  http.StatusBadRequest,
			code:    model.CodeInvalidRequest,
			field:   "field",
			message: "不支持的工具路径字段，仅支持 tool_path、busctl_path 或 udevadm_path",
		})
		return
	}
	dialogs := s.dialogBridge()
	if dialogs == nil {
		s.writeError(w, http.StatusNotImplemented, &apiError{
			status:  http.StatusNotImplemented,
			code:    model.CodeUnsupportedOperation,
			message: "当前宿主未启用原生文件选择器",
		})
		return
	}
	chosen, canceled, err := dialogs.PickFile(r.Context(), "tool")
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, runtimePickToolResponse{
		Field:    field,
		Path:     chosen,
		Canceled: canceled,
	})
}
