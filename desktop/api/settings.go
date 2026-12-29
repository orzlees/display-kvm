package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"slices"
	"sync"

	"github.com/orzlee/displayKvm/desktop/app/presentation"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

// settingsModule 管理桌面端本地设置、开机自启与完整配置文档的内存视图。
// 锁边界约束：mu 仅保护内存状态快照与原子提交，严禁在持有 mu 期间执行任何磁盘 IO、
// 外部系统命令（launchctl/systemctl/注册表）、原生对话框或宿主事件广播，防止慢 IO 阻塞并发读接口。
type settingsModule struct {
	mu                       sync.Mutex
	server                   *Server
	backend                  startup.Backend
	dialogs                  DialogBridge
	state                    startup.State
	base                     startup.State
	loaded                   bool
	uncertain                bool
	revision                 uint64
	readError                string
	readDiagnostic           *presentation.Diagnostic
	document                 settings.Document
	documentBase             settings.Document
	path                     string
	documentRevision         settings.Revision
	unsavedDocument          bool
	documentAvailable        bool
	documentError            string
	fileUnknown              string
	pendingPath              string
	pendingRevision          settings.Revision
	pendingDocument          *settings.Document
	pendingExistingDoc       *settings.Document
	cachedDaemonSettingsPath string
	cachedDaemonLocalGen     uint64
	cachedDaemonMgmtGen      model.RuntimeGeneration
}

type localWriteOptions struct {
	expectedRevision *uint64
	revisionErrMsg   string
	checkUncertain   bool
	checkFileUnknown bool
	fileUnknownMsg   string
	skipRefresh      bool
}

type localWriteSnapshot struct {
	document         settings.Document
	backend          startup.Backend
	path             string
	documentRevision settings.Revision
	unsaved          bool
	fileUnknown      string
}

func (s localWriteSnapshot) needPersist() bool {
	return s.backend != nil && !s.unsaved && s.path != ""
}

func newSettingsModule(server *Server, backend startup.Backend, dialogs DialogBridge) *settingsModule {
	doc := settings.NewDocument()
	m := &settingsModule{
		server:            server,
		backend:           backend,
		dialogs:           dialogs,
		document:          doc,
		documentBase:      doc,
		unsavedDocument:   true,
		documentAvailable: true,
	}
	if server != nil && server.commits != nil {
		server.commits.setOnApplied(m.reloadPersistedDocument)
	}
	return m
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
	Update            settings.UpdateSettings  `json:"update"`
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

func settingsViewMetadataChanged(prev, next settings.Document) bool {
	return prev.Desktop.Language != next.Desktop.Language ||
		prev.Desktop.Theme != next.Desktop.Theme ||
		!slices.EqualFunc(prev.Desktop.Hotkeys, next.Desktop.Hotkeys, hotkeyBindingEqual) ||
		prev.Runtime != next.Runtime ||
		prev.EffectiveHistoryMaxSteps() != next.EffectiveHistoryMaxSteps() ||
		prev.EffectiveUpdateSettings() != next.EffectiveUpdateSettings()
}

// reloadPersistedDocument 仅在已绑定非空本地路径且无未保存草稿/未知写/待确认覆盖时只读同步磁盘文档；
// 磁盘 Revision 未变零操作；变动时复核 startRev，且仅当 Desktop/Runtime/HistoryMaxSteps 实际改变时递增 m.revision，
// 防止仅 Configuration 变动（如 targets/save 触发 onApplied）造成设置页假 409。
func (m *settingsModule) reloadPersistedDocument(ctx context.Context) {
	m.mu.Lock()
	backend := m.backend
	targetPath := m.path
	currentDocRev := m.documentRevision
	startRev := m.revision
	if backend == nil || m.unsavedDocument || targetPath == "" || m.fileUnknown != "" || m.pendingPath != "" {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	snap, err := backend.ReadDocument(ctx, targetPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("同步磁盘最新配置文档失败，保留当前内存快照", "path", targetPath, "error", err)
		}
		return
	}
	if snap.Revision == currentDocRev {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.revision != startRev || m.unsavedDocument || m.path != targetPath || m.fileUnknown != "" || m.pendingPath != "" {
		return
	}
	prevDoc := m.document
	m.acceptDocumentLocked(snap)
	if settingsViewMetadataChanged(prevDoc, snap.Document) {
		m.revision++
	}
}

// refreshWriteBaseline 专用于写前静默刷新 document/documentBase/documentRevision：
// 绝不递增 m.revision（避免破坏调用方版本检查），且遇未保存草稿/未知写/待确认覆盖时跳过。
func (m *settingsModule) refreshWriteBaseline(ctx context.Context) {
	m.mu.Lock()
	backend := m.backend
	targetPath := m.path
	currentDocRev := m.documentRevision
	if backend == nil || m.unsavedDocument || targetPath == "" || m.fileUnknown != "" || m.pendingPath != "" {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	snap, err := backend.ReadDocument(ctx, targetPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("写前静默刷新磁盘文档基线失败，沿用内存基线", "path", targetPath, "error", err)
		}
		return
	}
	if snap.Revision == currentDocRev {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unsavedDocument || m.path != targetPath || m.fileUnknown != "" || m.pendingPath != "" {
		return
	}
	m.document = snap.Document
	m.documentBase = snap.Document
	m.documentRevision = snap.Revision
	m.documentAvailable = true
	m.documentError = ""
}

// checkWritePreconditionsLocked 在持 m.mu 短临界区内统一核验乐观版本、自启未知态与文件未知写状态。
func (m *settingsModule) checkWritePreconditionsLocked(opts localWriteOptions) error {
	if opts.expectedRevision != nil && *opts.expectedRevision != m.revision {
		msg := opts.revisionErrMsg
		if msg == "" {
			msg = "设置页面版本已过期，请刷新后重试"
		}
		return &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			field:   "revision",
			message: msg,
		}
	}
	if opts.checkUncertain && m.uncertain {
		return &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: "上次自启保存结果未知，请先重新读取状态",
		}
	}
	if opts.checkFileUnknown && m.fileUnknown != "" {
		msg := opts.fileUnknownMsg
		if msg == "" {
			msg = "配置文件上次写入结果未知，请先重新读取"
		}
		return &apiError{
			status:  http.StatusConflict,
			code:    model.CodeInvalidRequest,
			message: msg,
		}
	}
	return nil
}

func (m *settingsModule) snapshotLocalWriteLocked() localWriteSnapshot {
	return localWriteSnapshot{
		document:         m.document,
		backend:          m.backend,
		path:             m.path,
		documentRevision: m.documentRevision,
		unsaved:          m.unsavedDocument,
		fileUnknown:      m.fileUnknown,
	}
}

// prepareLocalWrite 统一封装「锁外静默刷新磁盘基线 -> 短临界区复核前提 -> 快照写基线」模式，
// 供设置、运行时、快捷键、日志与历史写入路径复用；严格遵守无锁 IO 红线且绝不递增 m.revision。
func (m *settingsModule) prepareLocalWrite(ctx context.Context, opts localWriteOptions) (localWriteSnapshot, error) {
	if !opts.skipRefresh {
		m.refreshWriteBaseline(ctx)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkWritePreconditionsLocked(opts); err != nil {
		return localWriteSnapshot{}, err
	}
	return m.snapshotLocalWriteLocked(), nil
}

// refreshPersistedSnapshot 在后台协同写入成功后于锁外只读重读本地配置文档，失败仅记录告警。
func refreshPersistedSnapshot(ctx context.Context, backend startup.Backend, path string, warnMsg string) *settings.Snapshot {
	if backend == nil || path == "" {
		return nil
	}
	snap, err := backend.ReadDocument(ctx, path)
	if err != nil {
		if warnMsg != "" {
			slog.Warn(warnMsg, "path", path, "error", err)
		}
		return nil
	}
	return &snap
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
		Update:            m.document.EffectiveUpdateSettings(),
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
		if !replace {
			m.reloadPersistedDocument(r.Context())
		}
	}

	m.mu.Lock()
	resp := m.viewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}
