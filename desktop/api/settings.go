package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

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
	pendingPath       string
	pendingRevision   settings.Revision
	pendingDocument   *settings.Document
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
	Runtime           settings.RuntimeSettings `json:"runtime"`
}

func (m *settingsModule) currentTheme(ctx context.Context) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.loaded && m.backend != nil {
		_ = m.readLocked(ctx, true)
	}
	if m.documentAvailable && m.document.Desktop.Theme != "" {
		return m.document.Desktop.Theme
	}
	return "system"
}

func (m *settingsModule) hotkeysSnapshot(ctx context.Context) ([]settings.HotkeyBinding, config.Config, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.loaded && m.backend != nil {
		_ = m.readLocked(ctx, true)
	}
	bindings := append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...)
	return bindings, m.document.Configuration, !m.unsavedDocument && m.path != ""
}

// saveHotkeys 仅更新 Desktop.Hotkeys 字段并保留 Language、Theme、Runtime 及其他配置分区不动。
func (m *settingsModule) saveHotkeys(ctx context.Context, bindings []settings.HotkeyBinding, liveCfg *config.Config) ([]settings.HotkeyBinding, config.Config, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.loaded && m.backend != nil {
		_ = m.readLocked(ctx, true)
	}
	if m.fileUnknown != "" {
		return nil, config.Config{}, false, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件写入结果未知，请先重新读取配置后再保存快捷键"}
	}
	candidate := m.document
	candidate.Desktop.Hotkeys = append([]settings.HotkeyBinding{}, bindings...)
	// 若尚未落盘独立配置文件且后台已连接，先用当前后台配置核验热键目标与作用域，避免引用失效目标。
	if m.unsavedDocument && liveCfg != nil && len(candidate.Configuration.Targets) == 0 {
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
	if m.backend != nil && !m.unsavedDocument && m.path != "" {
		res, err := m.backend.SaveDocument(ctx, m.path, candidate, m.documentRevision)
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = m.path
			return nil, candidate.Configuration, false, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "快捷键文件保存结果未知，请重新读取文件核对", cause: err}
		}
		if err != nil || !*res.Saved {
			return nil, candidate.Configuration, false, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "保存快捷键至配置文件失败", cause: err}
		}
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, true, nil
	}
	m.document = candidate
	m.revision++
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, false, nil
}

func (m *settingsModule) readLocked(ctx context.Context, replace bool) error {
	if m.backend == nil {
		m.readError = "settings.error.backend"
		m.readDiagnostic = nil
		m.state.ConfigKnown = false
		return &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"}
	}
	state, err := m.backend.Read(ctx)
	m.state, m.readError, m.readDiagnostic = state, "", nil
	m.loaded = true
	if err != nil {
		m.readError = err.Error()
		m.readDiagnostic = presentation.DiagnosticFromError(err)
	} else if !state.ConfigKnown {
		m.readError = state.ConfigError
		if m.readError == "" {
			m.readError = "无法读取启动配置档案"
		}
		err = errors.New(m.readError)
	}
	if replace {
		m.base = state
		if state.ConfigKnown && state.ConfigPath != "" && m.fileUnknown == "" {
			if snapshot, readErr := m.backend.ReadDocument(ctx, state.ConfigPath); readErr == nil {
				m.acceptDocumentLocked(snapshot)
			} else {
				m.documentAvailable = false
				m.documentError = readErr.Error()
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

func (m *settingsModule) acceptDocumentLocked(snapshot settings.Snapshot) {
	m.document, m.documentBase = snapshot.Document, snapshot.Document
	m.path, m.documentRevision = snapshot.Path, snapshot.Revision
	m.documentAvailable, m.unsavedDocument = true, false
	m.documentError, m.pendingPath = "", ""
	m.pendingDocument = nil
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
		Runtime:           m.document.Runtime,
	}
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend != nil && m.pendingPath == "" && m.fileUnknown == "" {
		_ = m.readLocked(r.Context(), !m.loaded)
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision       *uint64 `json:"revision,omitempty"`
		Language       *string `json:"language,omitempty"`
		Theme          *string `json:"theme,omitempty"`
		ServiceEnabled *bool   `json:"service_enabled,omitempty"`
		DesktopEnabled *bool   `json:"desktop_enabled,omitempty"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.backend != nil && !m.loaded {
		_ = m.readLocked(r.Context(), true)
	}
	if req.Revision != nil && *req.Revision != m.revision {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "revision", message: "设置页面版本已过期，请刷新后重试"})
		return
	}
	if m.uncertain {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次自启保存结果未知，请先重新读取状态"})
		return
	}
	if req.Language != nil {
		switch *req.Language {
		case "system", "zh-CN", "en":
		default:
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "language", message: "桌面语言只接受 system、zh-CN 或 en"})
			return
		}
	}
	if req.Theme != nil {
		switch *req.Theme {
		case "system", "light", "dark":
		default:
			s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidConfig, field: "theme", message: "桌面主题只接受 system、light 或 dark"})
			return
		}
	}

	// 普通设置更新只修改 Desktop.Language / Desktop.Theme，绝不触碰 Document.Runtime 或 Desktop.Hotkeys。
	docChanged := false
	candidate := m.document
	if req.Language != nil && candidate.Desktop.Language != *req.Language {
		candidate.Desktop.Language = *req.Language
		docChanged = true
	}
	if req.Theme != nil && candidate.Desktop.Theme != *req.Theme {
		candidate.Desktop.Theme = *req.Theme
		docChanged = true
	}

	var fileOutcome *startup.Outcome
	if docChanged {
		if m.fileUnknown != "" {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件上次写入结果未知，请先重新读取"})
			return
		}
		if err := candidate.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
		if m.backend != nil && !m.unsavedDocument && m.path != "" {
			res, err := m.backend.SaveDocument(r.Context(), m.path, candidate, m.documentRevision)
			outcome := startup.Outcome{Attempted: true}
			if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
				m.fileUnknown = m.path
				outcome.Unknown = true
				if err != nil {
					outcome.Message = err.Error()
					outcome.Diagnostic = presentation.DiagnosticFromError(err)
				}
				m.revision++
				resp := m.viewLocked()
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
				resp.FileResult = &outcome
				s.writeJSON(w, http.StatusConflict, resp)
				return
			}
			outcome.Succeeded = true
			fileOutcome = &outcome
			m.acceptDocumentLocked(*res.Snapshot)
		} else {
			m.document = candidate
		}
	}

	applyDesktopPreferences := func() {
		if req.Language != nil {
			_ = s.language.SetPreference(m.document.Desktop.Language)
		}
		if req.Theme != nil {
			theme := m.document.Desktop.Theme
			if theme == "" {
				theme = "system"
			}
			if s.service != nil {
				_ = s.service.SetAppearance(theme)
			}
			if s.host != nil {
				_ = s.host.SetTheme(theme)
			}
			s.Broadcast("desktop:theme", map[string]string{"theme": theme})
		}
	}

	// 若后端读取失败导致无可编辑启动状态，阻止以空白请求覆盖系统启动项。
	if m.backend != nil && (req.ServiceEnabled != nil || req.DesktopEnabled != nil) && !m.canEditAnyLocked() {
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
		applyDesktopPreferences()
		m.revision++
		resp := m.viewLocked()
		resp.FileResult = fileOutcome
		s.writeJSON(w, http.StatusOK, resp)
		return
	}

	// 仅开启服务或切换启动配置文件时才要求文档已落盘；禁用自启项不受坏文件阻断。
	if saveReq.ConfigPath != nil || (saveReq.ServiceEnabled != nil && *saveReq.ServiceEnabled) {
		if !m.state.ConfigKnown || m.fileUnknown != "" || (m.unsavedDocument && !m.base.ProfileExists) {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "开启后台登录自启前必须先保存有效的配置文件"})
			return
		}
	}
	saveRes, err := m.backend.Save(r.Context(), saveReq)
	m.uncertain = err != nil || saveRes.Configuration.Unknown || saveRes.Service.Unknown || saveRes.Desktop.Unknown
	// 文档已落盘且（未切换配置文件选择，或配置文件选择已确认）时应用语言与主题；
	// 独立开机自启项失败不得回滚已确认文档中的语言/主题偏好。
	if saveReq.ConfigPath == nil || (err == nil && saveRes.Configuration.Succeeded) {
		applyDesktopPreferences()
	}
	_ = m.readLocked(r.Context(), false)
	if m.loaded {
		m.base = m.state
	}
	m.revision++

	failed := err != nil || len(saveRes.Problems) > 0
	for _, o := range []startup.Outcome{saveRes.Configuration, saveRes.Service, saveRes.Desktop} {
		if o.Attempted && (!o.Succeeded || o.Unknown) {
			failed = true
		}
	}
	resp := m.viewLocked()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend != nil && !m.loaded {
		_ = m.readLocked(r.Context(), true)
	}
	s.writeJSON(w, http.StatusOK, m.runtimeViewLocked())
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend != nil && !m.loaded {
		_ = m.readLocked(r.Context(), true)
	}
	if req.Revision != nil && *req.Revision != m.revision {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, field: "revision", message: "运行时设置版本已过期，请刷新后重试"})
		return
	}
	if m.fileUnknown != "" {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件上次写入结果未知，请先重新读取"})
		return
	}
	candidate := m.document
	if req.ToolPath != nil {
		candidate.Runtime.ToolPath = strings.TrimSpace(*req.ToolPath)
	}
	if req.BusctlPath != nil {
		candidate.Runtime.BusctlPath = strings.TrimSpace(*req.BusctlPath)
	}
	if req.UdevadmPath != nil {
		candidate.Runtime.UdevadmPath = strings.TrimSpace(*req.UdevadmPath)
	}
	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if m.backend != nil && !m.unsavedDocument && m.path != "" {
		res, err := m.backend.SaveDocument(r.Context(), m.path, candidate, m.documentRevision)
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = m.path
			m.revision++
			s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "运行时路径写入结果未知，请重新读取文件核对", cause: err})
			return
		}
		if err != nil || !*res.Saved {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "保存运行时工具路径失败", cause: err})
			return
		}
		m.acceptDocumentLocked(*res.Snapshot)
	} else {
		m.document = candidate
	}
	m.revision++
	s.writeJSON(w, http.StatusOK, m.runtimeViewLocked())
}

func (s *Server) handleSettingsProfileNew(w http.ResponseWriter, r *http.Request) {
	s.handleSettingsProfileSave(w, r, true)
}

func (s *Server) handleSettingsProfileSaveAs(w http.ResponseWriter, r *http.Request) {
	s.handleSettingsProfileSave(w, r, false)
}

func (s *Server) handleSettingsProfileSave(w http.ResponseWriter, r *http.Request, replacingDraft bool) {
	var req struct {
		Path string `json:"path,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if !m.loaded {
		_ = m.readLocked(r.Context(), true)
	}
	if m.fileUnknown != "" {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次文件写入结果未知，请先重新读取文件"})
		return
	}
	candidate := m.document
	if replacingDraft {
		candidate = settings.NewDocument()
	} else if !m.documentAvailable {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidConfig, message: "当前配置文档不可用，无法另存"})
		return
	}
	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	targetPath := req.Path
	if m.dialogs != nil && targetPath == "" {
		defaultSuggestion := suggestedSettingsPath()
		suggestion := m.path
		if suggestion == "" || m.unsavedDocument || replacingDraft {
			suggestion = defaultSuggestion
		}
		if suggestion != "" && suggestion == defaultSuggestion {
			// 仅当建议路径为默认 ~/.config/displaykvm/settings.json 时预先创建目录，
			// 避免 macOS NSSavePanel / Windows cfd 因目录不存在而忽略初始目录。
			_ = os.MkdirAll(filepath.Dir(suggestion), 0o700)
		}
		chosen, canceled, err := m.dialogs.SaveFile(r.Context(), suggestion)
		if err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		if canceled {
			resp := m.viewLocked()
			resp.Canceled = true
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
		targetPath = chosen
	}
	if err := validateAbsoluteSettingsPath(targetPath); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	existing, err := m.backend.ReadDocument(r.Context(), targetPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		outcome, writeErr := m.writeDocumentLocked(r.Context(), targetPath, "", candidate)
		m.revision++
		resp := m.viewLocked()
		resp.FileResult = &outcome
		if writeErr != nil {
			s.writeError(w, http.StatusConflict, writeErr)
			return
		}
		s.writeJSON(w, http.StatusOK, resp)
	case err != nil:
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "无法检查目标配置文件状态", cause: err})
	default:
		// 目标文件已存在时不静默覆盖：保存当前目标 Revision 供后续显式 confirm-overwrite 在持锁边界复核。
		m.pendingPath = targetPath
		m.pendingRevision = existing.Revision
		docCopy := candidate
		m.pendingDocument = &docCopy
		m.revision++
		resp := m.viewLocked()
		resp.OverwriteRequired = true
		s.writeJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) handleSettingsProfileOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path,omitempty"`
	}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if !m.loaded {
		_ = m.readLocked(r.Context(), true)
	}
	if m.fileUnknown != "" {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "上次文件写入结果未知，请先重新读取文件"})
		return
	}
	targetPath := req.Path
	if m.dialogs != nil && targetPath == "" {
		chosen, canceled, err := m.dialogs.PickFile(r.Context(), "config")
		if err != nil {
			s.writeError(w, http.StatusServiceUnavailable, err)
			return
		}
		if canceled {
			resp := m.viewLocked()
			resp.Canceled = true
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
		targetPath = chosen
	}
	if err := validateAbsoluteSettingsPath(targetPath); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	snapshot, err := m.backend.ReadDocument(r.Context(), targetPath)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeOf(err), message: "无法加载所选配置文件", cause: err})
		return
	}
	m.acceptDocumentLocked(snapshot)
	s.syncDesktopLoggingOffline(snapshot.Document.Logging)
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleSettingsProfileConfirmOverwrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if !s.decodeJSON(w, r, defaultJSONMaxBytes, &req) {
		return
	}
	if !req.Confirmed {
		s.writeError(w, http.StatusBadRequest, &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "confirmed", message: "覆盖已有配置文件需要 confirmed=true"})
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pendingPath == "" || m.pendingDocument == nil {
		s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "当前没有待确认覆盖的目标文件"})
		return
	}
	path, rev, doc := m.pendingPath, m.pendingRevision, *m.pendingDocument
	outcome, writeErr := m.writeDocumentLocked(r.Context(), path, rev, doc)
	m.revision++
	resp := m.viewLocked()
	resp.FileResult = &outcome
	if writeErr != nil {
		s.writeError(w, http.StatusConflict, writeErr)
		return
	}
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSettingsProfileCancelOverwrite(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingPath = ""
	m.pendingRevision = ""
	m.pendingDocument = nil
	m.revision++
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (s *Server) handleSettingsProfileReload(w http.ResponseWriter, r *http.Request) {
	var empty struct{}
	if !s.decodeOptionalJSON(w, r, defaultJSONMaxBytes, &empty) {
		return
	}
	m := s.settingsMod
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backend == nil {
		s.writeError(w, http.StatusServiceUnavailable, &apiError{status: http.StatusServiceUnavailable, code: model.CodeBackendUnavailable, message: "本地设置存储后端不可用"})
		return
	}
	if m.fileUnknown != "" {
		snapshot, err := m.backend.ReadDocument(r.Context(), m.fileUnknown)
		if errors.Is(err, os.ErrNotExist) {
			m.fileUnknown = ""
		} else if err != nil {
			s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "无法核对原目标配置文件", cause: err})
			return
		} else {
			m.acceptDocumentLocked(snapshot)
			m.fileUnknown = ""
		}
	}
	err := m.readLocked(r.Context(), true)
	if m.documentAvailable {
		s.syncDesktopLoggingOffline(m.document.Logging)
	}
	m.uncertain = false
	m.pendingPath, m.pendingRevision, m.pendingDocument = "", "", nil
	m.revision++
	if err != nil && !m.canEditAnyLocked() {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, m.viewLocked())
}

func (m *settingsModule) writeDocumentLocked(ctx context.Context, path string, rev settings.Revision, doc settings.Document) (startup.Outcome, error) {
	m.pendingPath, m.pendingRevision, m.pendingDocument = "", "", nil
	res, err := m.backend.SaveDocument(ctx, path, doc, rev)
	outcome := startup.Outcome{Attempted: true}
	if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
		m.fileUnknown = path
		outcome.Unknown = true
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		return outcome, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "文件写入结果未知，请重新读取核对后再操作", cause: err}
	}
	if !*res.Saved || err != nil {
		if err != nil {
			outcome.Message = err.Error()
			outcome.Diagnostic = presentation.DiagnosticFromError(err)
		}
		return outcome, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "配置文件未能保存（可能被外部修改或后台持有写锁）", cause: err}
	}
	outcome.Succeeded = true
	m.acceptDocumentLocked(*res.Snapshot)
	return outcome, nil
}

func suggestedSettingsPath() string {
	// 三端（macOS / Linux / Windows）统一默认配置目录为 ~/.config/displaykvm/settings.json，
	// 仅在无法解析用户主目录时回退到系统配置目录；内部 IPC/锁/登录自启目录仍保持 os.UserConfigDir()。
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		return filepath.Join(homeDir, ".config", "displaykvm", "settings.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "displaykvm", "settings.json")
}

func validateAbsoluteSettingsPath(path string) error {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return &apiError{status: http.StatusBadRequest, code: model.CodeInvalidRequest, field: "path", message: "配置文件路径必须为有效的绝对路径"}
	}
	return nil
}
