package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
		prev.EffectiveHistoryMaxSteps() != next.EffectiveHistoryMaxSteps()
}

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

func normalizeSettingsPathForCompare(abs string) string {
	clean := filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolvedDir, base)
	}
	return clean
}

func sameSettingsFilePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	if errA != nil {
		absA = filepath.Clean(a)
	}
	absB, errB := filepath.Abs(b)
	if errB != nil {
		absB = filepath.Clean(b)
	}
	if fiA, err1 := os.Stat(absA); err1 == nil {
		if fiB, err2 := os.Stat(absB); err2 == nil {
			if os.SameFile(fiA, fiB) {
				return true
			}
		}
	}
	normA := normalizeSettingsPathForCompare(absA)
	normB := normalizeSettingsPathForCompare(absB)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(normA, normB)
	}
	return normA == normB
}

func (m *settingsModule) daemonConnKey() (connected bool, localGen uint64, mgmtGen model.RuntimeGeneration) {
	if m.server == nil || m.server.service == nil {
		return false, 0, ""
	}
	snap := m.server.service.Snapshot()
	if !snap.Connected {
		return false, 0, ""
	}
	return true, snap.Generation, m.server.service.ManagementGeneration()
}

func (m *settingsModule) cacheDaemonSettingsPath(localGen uint64, mgmtGen model.RuntimeGeneration, settingsPath string) {
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath == "" {
		return
	}
	m.mu.Lock()
	m.cachedDaemonLocalGen = localGen
	m.cachedDaemonMgmtGen = mgmtGen
	m.cachedDaemonSettingsPath = settingsPath
	m.mu.Unlock()
}

// isDaemonActivePath 在锁外判定目标路径是否为在线后台排他持锁的活动配置文件。
// 按 (连接本地代际, 管理运行代) 缓存权威 SettingsPath；仅遇 CodeUnsupportedOperation 或空路径回退 m.state.ConfigPath，
// 其余错误（如 app.ErrBusy、超时）原样透传，绝不吞错退回本地写入撞锁。
func (m *settingsModule) isDaemonActivePath(ctx context.Context, targetPath string) (bool, error) {
	targetPath = strings.TrimSpace(targetPath)
	connected, localGen, mgmtGen := m.daemonConnKey()
	if !connected {
		m.mu.Lock()
		m.cachedDaemonSettingsPath = ""
		m.cachedDaemonLocalGen = 0
		m.cachedDaemonMgmtGen = ""
		m.mu.Unlock()
		return false, nil
	}
	if targetPath == "" {
		return false, nil
	}

	m.mu.Lock()
	cached := ""
	if m.cachedDaemonLocalGen == localGen && m.cachedDaemonMgmtGen == mgmtGen {
		cached = m.cachedDaemonSettingsPath
	}
	fallbackPath := m.state.ConfigPath
	m.mu.Unlock()

	if cached != "" {
		return sameSettingsFilePath(targetPath, cached), nil
	}

	activePath := ""
	list, err := m.server.service.HistoryList(ctx)
	if err != nil {
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			if stillConnected, _, _ := m.daemonConnKey(); stillConnected {
				return false, err
			}
			return false, nil
		}
		activePath = fallbackPath
	} else if trimmed := strings.TrimSpace(list.SettingsPath); trimmed != "" {
		activePath = trimmed
		// HistoryList 成功后 app.Service 可能已将 ManagementGeneration() 从空串刷新为真实运行代，
		// 重读键后再写入缓存（仅当仍属同一本地连接代际），避免下次请求因 "" != "gen-1" 冗余未命中。
		if stillConnected, curLocalGen, curMgmtGen := m.daemonConnKey(); stillConnected && curLocalGen == localGen {
			m.cacheDaemonSettingsPath(curLocalGen, curMgmtGen, activePath)
		}
	} else {
		activePath = fallbackPath
	}

	if activePath == "" {
		return false, nil
	}
	return sameSettingsFilePath(targetPath, activePath), nil
}

func (m *settingsModule) shouldUseDaemonSettingsRPC(ctx context.Context, savePath string) (bool, error) {
	if m.server == nil || !m.server.daemonConnected() || strings.TrimSpace(savePath) == "" {
		return false, nil
	}
	return m.isDaemonActivePath(ctx, savePath)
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

// saveHotkeys 仅更新 Desktop.Hotkeys 字段并保留 Language、Theme、Runtime 及其他配置分区不动。
// 在线编辑后台活动配置时经 UpdateSettings 协同落盘（仅 CodeUnsupportedOperation 回退本地）；
// 所有磁盘 IO 与 IPC 均在锁外执行。
func (m *settingsModule) saveHotkeys(ctx context.Context, bindings []settings.HotkeyBinding, liveCfg *config.Config) ([]settings.HotkeyBinding, config.Config, bool, uint64, error) {
	if err := m.ensureLoaded(ctx); err != nil {
		slog.Warn("保存快捷键前初始化设置状态失败，按当前内存文档继续校验", "error", err)
	}

	m.mu.Lock()
	if m.fileUnknown != "" {
		m.mu.Unlock()
		return nil, config.Config{}, false, 0, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件写入结果未知，请先重新读取配置后再保存快捷键"}
	}
	unsaved := m.unsavedDocument
	backend := m.backend
	savePath := m.path
	m.mu.Unlock()

	useDaemonRPC := false
	if backend != nil && !unsaved && savePath != "" {
		var rpcErr error
		useDaemonRPC, rpcErr = m.shouldUseDaemonSettingsRPC(ctx, savePath)
		if rpcErr != nil {
			return nil, config.Config{}, false, 0, rpcErr
		}
		// 无论在线校验目标引用还是离线本地写盘，先静默刷新最新磁盘基线（不递增 revision）。
		m.refreshWriteBaseline(ctx)
	}

	m.mu.Lock()
	if m.fileUnknown != "" {
		m.mu.Unlock()
		return nil, config.Config{}, false, 0, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件写入结果未知，请先重新读取配置后再保存快捷键"}
	}
	beforeDoc := m.document
	candidate := beforeDoc
	candidate.Desktop.Hotkeys = append([]settings.HotkeyBinding{}, bindings...)
	unsaved = m.unsavedDocument
	backend = m.backend
	savePath = m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	// 若当前内存文档尚未包含目标列表且后台已连接，先用当前后台配置核验热键目标与作用域；
	// 已落盘场景已通过上方 refreshWriteBaseline 同步最新磁盘配置，避免用滞后的 liveCfg 误拒新目标。
	if liveCfg != nil && len(candidate.Configuration.Targets) == 0 {
		checkDoc := candidate
		checkDoc.Configuration = *liveCfg
		if err := checkDoc.Validate(); err != nil {
			return nil, config.Config{}, false, 0, err
		}
	} else if err := candidate.Validate(); err != nil {
		return nil, config.Config{}, false, 0, err
	}

	if useDaemonRPC && m.server != nil && m.server.service != nil {
		modelHotkeys := toModelHotkeys(candidate.Desktop.Hotkeys)
		_, localGen, mgmtGen := m.daemonConnKey()
		res, err := m.server.service.UpdateSettings(ctx, model.ManagementSettingsUpdateRequest{
			Hotkeys: &modelHotkeys,
			Source:  "hotkeys",
		})
		if err == nil {
			m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
			var refreshed *settings.Snapshot
			if backend != nil && savePath != "" {
				if snap, readErr := backend.ReadDocument(ctx, savePath); readErr == nil {
					refreshed = &snap
				} else {
					slog.Warn("后台协同保存快捷键后只读刷新本地文档失败", "path", savePath, "error", readErr)
				}
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if refreshed != nil {
				m.acceptDocumentLocked(*refreshed)
			} else {
				m.document.Desktop.Hotkeys = candidate.Desktop.Hotkeys
			}
			m.revision++
			slog.Info("已通过后台协同保存全局快捷键", "path", savePath, "count", len(m.document.Desktop.Hotkeys))
			return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, true, m.revision, nil
		}
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			return nil, candidate.Configuration, false, 0, err
		}
	}

	if backend != nil && !unsaved && savePath != "" {
		res, err := m.saveDocumentWithHistory(ctx, backend, savePath, beforeDoc, candidate, docRev, "hotkeys", true)
		m.mu.Lock()
		defer m.mu.Unlock()
		if res.Saved == nil || (*res.Saved && res.Snapshot == nil) {
			m.fileUnknown = savePath
			slog.Warn("保存快捷键至配置文件结果未知", "path", savePath, "error", err)
			return nil, candidate.Configuration, false, 0, &apiError{status: http.StatusServiceUnavailable, code: model.CodeIO, message: "快捷键文件保存结果未知，请重新读取文件核对", cause: err}
		}
		if err != nil || !*res.Saved {
			slog.Warn("保存快捷键至配置文件失败", "path", savePath, "error", err)
			return nil, candidate.Configuration, false, 0, &apiError{status: http.StatusConflict, code: model.CodeOf(err), message: "保存快捷键至配置文件失败", cause: err}
		}
		m.acceptDocumentLocked(*res.Snapshot)
		m.revision++
		slog.Info("已保存全局快捷键至配置文件", "path", savePath, "count", len(m.document.Desktop.Hotkeys))
		return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, true, m.revision, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.document = candidate
	m.revision++
	return append([]settings.HotkeyBinding{}, m.document.Desktop.Hotkeys...), m.document.Configuration, false, m.revision, nil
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
		if !replace {
			m.reloadPersistedDocument(r.Context())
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
	unsaved := m.unsavedDocument
	needDocSave := docChanged && backend != nil && !unsaved && m.path != ""
	savePath := m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	hasDocPatch := req.Language != nil || req.Theme != nil || req.HistoryMaxSteps != nil
	useDaemonRPC := false
	if fileUnknown == "" && hasDocPatch && backend != nil && !unsaved && savePath != "" {
		var rpcErr error
		useDaemonRPC, rpcErr = m.shouldUseDaemonSettingsRPC(r.Context(), savePath)
		if rpcErr != nil {
			s.writeError(w, 0, rpcErr)
			return
		}
		if !useDaemonRPC {
			// 凡走本地落盘路径（离线或在线编辑非后台活动本地档案），锁外静默刷新写基线（不递增 revision）。
			m.refreshWriteBaseline(r.Context())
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
			// 仅二次复核 revision 与 uncertain；fileUnknown 仍仅在 docChanged 或开启服务/切配置路径时拦截，
			// 确保坏文件状态下关闭开机自启逃生路径继续返回 200。
			beforeDoc = m.document
			candidate = beforeDoc
			prefChanged = false
			historyStepsChanged = false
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
			docChanged = prefChanged || historyStepsChanged
			backend = m.backend
			fileUnknown = m.fileUnknown
			unsaved = m.unsavedDocument
			savePath = m.path
			docRev = m.documentRevision
			needDocSave = docChanged && backend != nil && !unsaved && savePath != ""
			m.mu.Unlock()
		}
	}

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
		daemonHandled := false
		if useDaemonRPC {
			patch := model.ManagementSettingsUpdateRequest{Source: "desktop"}
			if prefChanged && req.Language != nil {
				v := *req.Language
				patch.Language = &v
			}
			if prefChanged && req.Theme != nil {
				v := *req.Theme
				patch.Theme = &v
			}
			if historyStepsChanged && req.HistoryMaxSteps != nil {
				v := *req.HistoryMaxSteps
				patch.HistoryMaxSteps = &v
			}
			_, localGen, mgmtGen := m.daemonConnKey()
			res, err := s.service.UpdateSettings(r.Context(), patch)
			if err == nil {
				m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
				var refreshed *settings.Snapshot
				if backend != nil && savePath != "" {
					if snap, readErr := backend.ReadDocument(r.Context(), savePath); readErr == nil {
						refreshed = &snap
					} else {
						slog.Warn("后台协同保存桌面设置后只读刷新本地文档失败", "path", savePath, "error", readErr)
					}
				}
				outcome := startup.Outcome{Attempted: true, Succeeded: true}
				fileOutcome = &outcome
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
				}
				m.mu.Unlock()
				daemonHandled = true
			} else if model.CodeOf(err) != model.CodeUnsupportedOperation {
				s.writeError(w, 0, err)
				return
			} else if historyStepsChanged && !prefChanged {
				if _, hErr := s.service.HistorySetConfig(r.Context(), *req.HistoryMaxSteps); hErr == nil {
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
					daemonHandled = true
				} else if model.CodeOf(hErr) != model.CodeUnsupportedOperation {
					s.writeError(w, 0, hErr)
					return
				}
			}
		} else if backend == nil && historyStepsChanged && !prefChanged && s.daemonConnected() {
			// 保留无本地 startup.Backend 的纯 RPC 场景在线修改 history_max_steps 兼容路径。
			if _, err := s.service.HistorySetConfig(r.Context(), *req.HistoryMaxSteps); err != nil {
				s.writeError(w, 0, err)
				return
			}
			outcome := startup.Outcome{Attempted: true, Succeeded: true}
			fileOutcome = &outcome
			m.mu.Lock()
			m.document.SetHistoryMaxSteps(*req.HistoryMaxSteps)
			m.mu.Unlock()
			daemonHandled = true
		}

		if !daemonHandled && needDocSave {
			if useDaemonRPC {
				// 旧版后台不支持 settings_set 回退本地保存前，先静默刷新写基线并复核版本与未知写状态。
				m.refreshWriteBaseline(r.Context())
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
				if m.fileUnknown != "" {
					m.mu.Unlock()
					s.writeError(w, http.StatusConflict, &apiError{status: http.StatusConflict, code: model.CodeInvalidRequest, message: "配置文件上次写入结果未知，请先重新读取"})
					return
				}
				beforeDoc = m.document
				candidate = beforeDoc
				prefChanged = false
				historyStepsChanged = false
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
				docChanged = prefChanged || historyStepsChanged
				docRev = m.documentRevision
				savePath = m.path
				m.mu.Unlock()
				if docChanged {
					if err := candidate.Validate(); err != nil {
						s.writeError(w, http.StatusBadRequest, err)
						return
					}
				}
			}
			if docChanged {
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
			}
		} else if !daemonHandled {
			m.mu.Lock()
			m.document = candidate
			m.mu.Unlock()
		}
	}

	applyDesktopPreferences := func(appliedLang, appliedTheme string) (string, error) {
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
		// 仅当无任何文档变更、无任何可提交自启变更且请求显式携带的自启项因不支持或未知被全部跳过时明确报错；
		// 组合表单（如未知 service_enabled + 可信 desktop_enabled）因 needBackendSave==true 继续放行可信项。
		requestedStartup := req.ServiceEnabled != nil || req.DesktopEnabled != nil
		skippedServiceUnsupported := req.ServiceEnabled != nil && !m.state.Service.Supported
		skippedServiceUnknown := req.ServiceEnabled != nil && m.state.Service.Supported && !m.state.Service.Known
		skippedDesktopUnsupported := req.DesktopEnabled != nil && !m.state.Desktop.Supported
		skippedDesktopUnknown := req.DesktopEnabled != nil && m.state.Desktop.Supported && !m.state.Desktop.Known
		if !docChanged && requestedStartup &&
			(skippedServiceUnsupported || skippedServiceUnknown || skippedDesktopUnsupported || skippedDesktopUnknown) {
			m.mu.Unlock()
			if skippedServiceUnknown || skippedDesktopUnknown {
				s.writeError(w, http.StatusServiceUnavailable, &apiError{
					status:  http.StatusServiceUnavailable,
					code:    model.CodeBackendUnavailable,
					message: "所请求的开机自启项当前状态未知，无法执行更改",
				})
				return
			}
			s.writeError(w, http.StatusNotImplemented, &apiError{
				status:  http.StatusNotImplemented,
				code:    model.CodeUnsupportedOperation,
				message: "当前平台不支持所请求的开机自启项",
			})
			return
		}
		m.revision++
		resp := m.viewLocked()
		m.mu.Unlock()

		broadcastTheme, prefErr := applyDesktopPreferences(appliedLang, appliedTheme)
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
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": resp.Revision,
		})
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

	var (
		broadcastTheme string
		prefErr        error
	)
	// 文档已落盘且（未切换配置文件选择，或配置文件选择已确认）时应用语言与主题；
	// 独立开机自启项失败不得回滚已确认文档中的语言/主题偏好。
	if saveReq.ConfigPath == nil || (err == nil && saveRes.Configuration.Succeeded) {
		broadcastTheme, prefErr = applyDesktopPreferences(appliedLang, appliedTheme)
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
	if broadcastTheme != "" {
		s.Broadcast("desktop:theme", map[string]string{"theme": broadcastTheme})
	}
	if !failed || (docChanged && fileOutcome != nil && fileOutcome.Succeeded) {
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": resp.Revision,
		})
	}
}

func (s *Server) handleSettingsRuntimeGet(w http.ResponseWriter, r *http.Request) {
	m := s.settingsMod
	if err := m.ensureLoaded(r.Context()); err != nil {
		slog.Warn("读取运行时设置前初始化状态失败", "error", err)
	}
	m.reloadPersistedDocument(r.Context())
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
	backend := m.backend
	unsaved := m.unsavedDocument
	savePath := m.path
	m.mu.Unlock()

	useDaemonRPC := false
	if backend != nil && !unsaved && savePath != "" {
		var rpcErr error
		useDaemonRPC, rpcErr = m.shouldUseDaemonSettingsRPC(r.Context(), savePath)
		if rpcErr != nil {
			s.writeError(w, 0, rpcErr)
			return
		}
		if !useDaemonRPC {
			m.refreshWriteBaseline(r.Context())
		}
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
	var trimmedTool, trimmedBusctl, trimmedUdevadm *string
	if req.ToolPath != nil {
		v := strings.TrimSpace(*req.ToolPath)
		candidate.Runtime.ToolPath = v
		trimmedTool = &v
	}
	if req.BusctlPath != nil {
		v := strings.TrimSpace(*req.BusctlPath)
		candidate.Runtime.BusctlPath = v
		trimmedBusctl = &v
	}
	if req.UdevadmPath != nil {
		v := strings.TrimSpace(*req.UdevadmPath)
		candidate.Runtime.UdevadmPath = v
		trimmedUdevadm = &v
	}
	backend = m.backend
	needSave := backend != nil && !m.unsavedDocument && m.path != ""
	savePath = m.path
	docRev := m.documentRevision
	m.mu.Unlock()

	if err := candidate.Validate(); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	if useDaemonRPC {
		if trimmedTool == nil && trimmedBusctl == nil && trimmedUdevadm == nil {
			m.mu.Lock()
			resp := m.runtimeViewLocked()
			m.mu.Unlock()
			s.writeJSON(w, http.StatusOK, resp)
			return
		}
		_, localGen, mgmtGen := m.daemonConnKey()
		res, err := s.service.UpdateSettings(r.Context(), model.ManagementSettingsUpdateRequest{
			ToolPath:    trimmedTool,
			BusctlPath:  trimmedBusctl,
			UdevadmPath: trimmedUdevadm,
			Source:      "runtime",
		})
		if err == nil {
			m.cacheDaemonSettingsPath(localGen, mgmtGen, res.SettingsPath)
			var refreshed *settings.Snapshot
			if backend != nil && savePath != "" {
				if snap, readErr := backend.ReadDocument(r.Context(), savePath); readErr == nil {
					refreshed = &snap
				} else {
					slog.Warn("后台协同更新运行时工具路径后只读刷新本地文档失败", "path", savePath, "error", readErr)
				}
			}
			m.mu.Lock()
			if refreshed != nil {
				m.acceptDocumentLocked(*refreshed)
			} else {
				m.document.Runtime = candidate.Runtime
			}
			m.revision++
			resp := m.runtimeViewLocked()
			m.mu.Unlock()
			slog.Info("已通过后台协同更新运行时工具路径", "path", savePath)
			s.writeJSON(w, http.StatusOK, resp)
			s.Broadcast("settings:history", map[string]any{
				"action":   "save",
				"revision": resp.Revision,
			})
			return
		}
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			// 在线异路径/不存在路径校验拒绝（400 CodeInvalidConfig）或忙态（409）严禁回退本地写入。
			s.writeError(w, 0, err)
			return
		}
		// 仅旧版后台不支持 settings_set 时才刷新写基线并回退本地保存。
		m.refreshWriteBaseline(r.Context())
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
		beforeDoc = m.document
		candidate = beforeDoc
		if trimmedTool != nil {
			candidate.Runtime.ToolPath = *trimmedTool
		}
		if trimmedBusctl != nil {
			candidate.Runtime.BusctlPath = *trimmedBusctl
		}
		if trimmedUdevadm != nil {
			candidate.Runtime.UdevadmPath = *trimmedUdevadm
		}
		docRev = m.documentRevision
		m.mu.Unlock()
		if err := candidate.Validate(); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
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
		s.Broadcast("settings:history", map[string]any{
			"action":   "save",
			"revision": resp.Revision,
		})
		return
	}

	m.mu.Lock()
	m.document = candidate
	m.revision++
	resp := m.runtimeViewLocked()
	m.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
	s.Broadcast("settings:history", map[string]any{
		"action":   "save",
		"revision": resp.Revision,
	})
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
