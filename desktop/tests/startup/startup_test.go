package startup_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type documentWrite struct {
	path     string
	document settings.Document
	revision settings.Revision
}

type memoryBackend struct {
	state          startup.State
	readErr        error
	reads          int
	saves          []startup.SaveRequest
	save           func(startup.SaveRequest) (startup.SaveResult, error)
	documents      map[string]settings.Snapshot
	documentErrors map[string]error
	writes         []documentWrite
	write          func(documentWrite) (settings.SaveResult, error)
	events         []string
}

func (b *memoryBackend) Read(context.Context) (startup.State, error) {
	b.reads++
	return b.state, b.readErr
}

func (b *memoryBackend) Save(_ context.Context, request startup.SaveRequest) (startup.SaveResult, error) {
	b.events = append(b.events, "settings")
	b.saves = append(b.saves, request)
	if b.save != nil {
		return b.save(request)
	}
	result := startup.SaveResult{}
	if request.ConfigPath != nil {
		b.state.ConfigPath, b.state.ProfileExists = *request.ConfigPath, true
		result.Configuration = startup.Outcome{Attempted: true, Succeeded: true}
	}
	if request.ServiceEnabled != nil {
		b.state.Service.Enabled = *request.ServiceEnabled
		result.Service = startup.Outcome{Attempted: true, Succeeded: true}
	}
	if request.DesktopEnabled != nil {
		b.state.Desktop.Enabled = *request.DesktopEnabled
		result.Desktop = startup.Outcome{Attempted: true, Succeeded: true}
	}
	return result, nil
}

func (b *memoryBackend) ReadDocument(_ context.Context, path string) (settings.Snapshot, error) {
	if err := b.documentErrors[path]; err != nil {
		return settings.Snapshot{}, err
	}
	if snapshot, ok := b.documents[path]; ok {
		return snapshot, nil
	}
	return settings.Snapshot{}, os.ErrNotExist
}

func (b *memoryBackend) SaveDocument(_ context.Context, path string, document settings.Document, revision settings.Revision) (settings.SaveResult, error) {
	b.events = append(b.events, "document")
	write := documentWrite{path, document, revision}
	b.writes = append(b.writes, write)
	if b.write != nil {
		return b.write(write)
	}
	if b.documents == nil {
		b.documents = map[string]settings.Snapshot{}
	}
	snapshot := settings.Snapshot{Path: path, Document: document, Revision: settings.Revision("saved")}
	b.documents[path] = snapshot
	return settings.SaveResult{Saved: boolean(true), Snapshot: &snapshot}, nil
}

type dialogStub struct {
	open func(context.Context, string) (string, bool, error)
	save func(context.Context, string) (string, bool, error)
}

func (d dialogStub) PickFile(ctx context.Context, kind string) (string, bool, error) {
	if d.open == nil {
		return "", true, nil
	}
	return d.open(ctx, kind)
}

func (d dialogStub) SaveFile(ctx context.Context, suggested string) (string, bool, error) {
	if d.save == nil {
		return "", true, nil
	}
	return d.save(ctx, suggested)
}

type hostStub struct {
	mu     sync.Mutex
	themes []string
	events []string
}

func (h *hostStub) SetTheme(theme string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.themes = append(h.themes, theme)
	return nil
}

func (h *hostStub) EmitEvent(name string, _ any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, name)
}

func (h *hostStub) themesSnapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.themes...)
}

func (h *hostStub) StartDaemon(context.Context) error {
	return nil
}

func (h *hostStub) StopDaemon(context.Context) (bool, error) {
	return false, nil
}

type hotkeyBridgeStub struct {
	paused    bool
	conflicts map[string]string
	statuses  []api.HotkeyStatus
}

func (h *hotkeyBridgeStub) Statuses() []api.HotkeyStatus {
	return append([]api.HotkeyStatus(nil), h.statuses...)
}

func (h *hotkeyBridgeStub) Sync(bindings []settings.HotkeyBinding) []api.HotkeyStatus {
	out := make([]api.HotkeyStatus, 0, len(bindings))
	seen := map[string]string{}
	for _, b := range bindings {
		if !b.Enabled {
			out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: false, State: api.HotkeyStatusDisabled})
			continue
		}
		norm := strings.ToLower(strings.TrimSpace(b.Accelerator))
		if owner, dup := seen[norm]; dup {
			out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: true, State: api.HotkeyStatusConflict, Reason: "conflict with " + owner})
			continue
		}
		if reason, blocked := h.conflicts[norm]; blocked {
			out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: true, State: api.HotkeyStatusConflict, Reason: reason})
			continue
		}
		seen[norm] = b.ID
		out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: true, State: api.HotkeyStatusActive})
	}
	h.statuses = out
	return append([]api.HotkeyStatus(nil), out...)
}

func (h *hotkeyBridgeStub) Pause() error  { h.paused = true; return nil }
func (h *hotkeyBridgeStub) Resume() error { h.paused = false; return nil }
func (h *hotkeyBridgeStub) Paused() bool  { return h.paused }

type settingsView struct {
	Revision          uint64              `json:"revision"`
	Version           string              `json:"version"`
	Loaded            bool                `json:"loaded"`
	Uncertain         bool                `json:"uncertain"`
	FileUnknown       bool                `json:"file_unknown"`
	Language          string              `json:"language"`
	Theme             string              `json:"theme"`
	ConfigPath        string              `json:"config_path"`
	ActiveConfigPath  string              `json:"active_config_path"`
	ConfigKnown       bool                `json:"config_known"`
	ProfileExists     bool                `json:"profile_exists"`
	ConfigError       string              `json:"config_error"`
	UnsavedDocument   bool                `json:"unsaved_document"`
	DocumentAvailable bool                `json:"document_available"`
	DocumentError     string              `json:"document_error"`
	Service           startup.LoginState  `json:"service"`
	Desktop           startup.LoginState  `json:"desktop"`
	CanPick           bool                `json:"can_pick"`
	CanSaveFile       bool                `json:"can_save_file"`
	CanSave           bool                `json:"can_save"`
	ReadError         string              `json:"read_error"`
	Result            *startup.SaveResult `json:"result"`
	FileResult        *startup.Outcome    `json:"file_result"`
	Canceled          bool                `json:"canceled"`
	OverwriteRequired bool                `json:"overwrite_required"`
}

func initialState() startup.State {
	return startup.State{
		ConfigKnown: true,
		Service:     startup.LoginState{Supported: true, Known: true},
		Desktop:     startup.LoginState{Supported: true, Known: true},
	}
}

func newStartupAPI(t *testing.T, backend startup.Backend, dialogs api.DialogBridge, lang *i18n.Manager, host api.HostBridge, hk api.HotkeyBridge) *api.Server {
	t.Helper()
	if lang == nil {
		var err error
		lang, err = i18n.New("zh-CN", nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	svc := app.NewWithLanguage(func() (app.Client, error) { return nil, errors.New("offline") }, lang)
	t.Cleanup(svc.Close)
	srv, err := api.NewServer(api.Options{
		Service:  svc,
		Settings: backend,
		Dialogs:  dialogs,
		Host:     host,
		Hotkeys:  hk,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func doAPI(t *testing.T, srv *api.Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set(api.TokenHeader, srv.Token())
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func decodeSettings(t *testing.T, rec *httptest.ResponseRecorder) settingsView {
	t.Helper()
	var v settingsView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("解码设置响应失败：%v body=%s", err, rec.Body.String())
	}
	return v
}

func TestUnifiedSettingsFirstVisitOffersCreationAndTwoIndependentItems(t *testing.T) {
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, dialogStub{}, nil, nil, nil)
	rec := doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	if rec.Code != http.StatusOK || len(backend.saves) != 0 || len(backend.writes) != 0 {
		t.Fatalf("首次读取不得创建文件或开启启动项：status=%d saves=%d writes=%d", rec.Code, len(backend.saves), len(backend.writes))
	}
	v := decodeSettings(t, rec)
	if !v.Loaded || !v.ConfigKnown || v.ProfileExists || !v.Service.Supported || !v.Desktop.Supported || !v.UnsavedDocument {
		t.Fatalf("首次访问应清晰暴露未选配置文件与双独立启动项：%+v", v)
	}
	for _, old := range []string{`"rules_path"`, `"schedules_path"`, `"tool_path"`} {
		if strings.Contains(rec.Body.String(), old) {
			t.Fatalf("普通设置 API 不得暴露旧多文件或工具路径字段：%s", old)
		}
	}
}

func TestReadFailureCannotOverwriteUnreadableSettings(t *testing.T) {
	backend := &memoryBackend{readErr: errors.New("无法读取启动设置")}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	_ = doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil)
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{"desktop_enabled": true})
	if rec.Code == http.StatusOK || len(backend.saves) != 0 {
		t.Fatalf("读取失败不得以空白请求覆盖启动设置：status=%d saves=%d", rec.Code, len(backend.saves))
	}
}

func TestDesktopOnlyDoesNotRequireServiceFilesOrChangeService(t *testing.T) {
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	if rec.Code != http.StatusOK || len(backend.saves) != 1 {
		t.Fatalf("桌面启动必须可单独设置：status=%d saves=%d body=%s", rec.Code, len(backend.saves), rec.Body.String())
	}
	request := backend.saves[0]
	if request.ConfigPath != nil || request.ServiceEnabled != nil || request.DesktopEnabled == nil || !*request.DesktopEnabled {
		t.Fatalf("请求混入无关操作：%+v", request)
	}
}

func TestDuplicateOldFormCannotWriteTwice(t *testing.T) {
	backend := &memoryBackend{state: initialState()}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	first := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	if first.Code != http.StatusOK {
		t.Fatalf("首次保存失败：%d %s", first.Code, first.Body.String())
	}
	second := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	if second.Code != http.StatusConflict || len(backend.saves) != 1 {
		t.Fatalf("过期 revision 不能写入两次：status=%d saves=%d", second.Code, len(backend.saves))
	}
}

func TestUnknownSaveResultBlocksWritesUntilExplicitReload(t *testing.T) {
	backend := &memoryBackend{
		state: initialState(),
		save: func(startup.SaveRequest) (startup.SaveResult, error) {
			return startup.SaveResult{}, errors.New("保存结果暂时无法确认")
		},
	}
	srv := newStartupAPI(t, backend, nil, nil, nil, nil)
	v := decodeSettings(t, doAPI(t, srv, http.MethodGet, "/api/v1/settings", nil))
	rec1 := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v.Revision, "desktop_enabled": true,
	})
	v1 := decodeSettings(t, rec1)
	if !v1.Uncertain {
		t.Fatalf("未知保存结果必须标记 uncertain=true：%+v", v1)
	}
	rec2 := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{
		"revision": v1.Revision, "desktop_enabled": true,
	})
	if rec2.Code != http.StatusConflict || len(backend.saves) != 1 {
		t.Fatalf("未知结果不得重发：status=%d saves=%d", rec2.Code, len(backend.saves))
	}
	// 显式重载后解除 uncertain 锁
	rel := doAPI(t, srv, http.MethodPost, "/api/v1/settings/profile/reload", nil)
	if rel.Code != http.StatusOK {
		t.Fatalf("显式重载失败：%d %s", rel.Code, rel.Body.String())
	}
	v2 := decodeSettings(t, rel)
	if v2.Uncertain {
		t.Fatalf("显式重载后应解除 uncertain 锁：%+v", v2)
	}
}

func TestThemePersistenceSyncsHostAndPreservesRuntime(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	toolPath := filepath.Join(dir, "m1ddc")
	doc := settings.NewDocument()
	doc.Runtime.ToolPath = toolPath
	doc.Desktop.Theme = "light"

	backend := &memoryBackend{
		state: initialState(),
		documents: map[string]settings.Snapshot{
			cfgPath: {Path: cfgPath, Revision: "rev-1", Document: doc},
		},
	}
	backend.state.ConfigPath, backend.state.ProfileExists = cfgPath, true
	host := &hostStub{}
	srv := newStartupAPI(t, backend, nil, nil, host, nil)

	// 1. 初始 bootstrap 同步持久化主题 light
	boot := doAPI(t, srv, http.MethodGet, "/api/v1/bootstrap", nil)
	if boot.Code != http.StatusOK || !strings.Contains(boot.Body.String(), `"theme":"light"`) {
		t.Fatalf("bootstrap 应反映持久化主题 light：%d %s", boot.Code, boot.Body.String())
	}

	// 2. 非法主题枚举必须拒绝
	bad := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{"theme": "sepia"})
	if bad.Code != http.StatusBadRequest || len(backend.writes) != 0 {
		t.Fatalf("非法主题必须返回 400 且不写盘：%d writes=%d", bad.Code, len(backend.writes))
	}

	// 3. 保存 dark 主题：落盘、同步 HostBridge、保留 Runtime.ToolPath
	ok := doAPI(t, srv, http.MethodPut, "/api/v1/settings", map[string]any{"theme": "dark"})
	if ok.Code != http.StatusOK {
		t.Fatalf("保存主题 dark 失败：%d %s", ok.Code, ok.Body.String())
	}
	if len(backend.writes) != 1 || backend.writes[0].document.Desktop.Theme != "dark" || backend.writes[0].document.Runtime.ToolPath != toolPath {
		t.Fatalf("主题持久化必须保留 Runtime.ToolPath：%+v", backend.writes)
	}
	themes := host.themesSnapshot()
	if len(themes) == 0 || themes[len(themes)-1] != "dark" {
		t.Fatalf("主题变更未实时同步至 HostBridge：%v", themes)
	}
}

func TestHotkeysConflictDetectionPersistenceAndPauseResume(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	doc := settings.NewDocument()
	doc.Configuration = config.Config{
		Version:      config.CurrentVersion,
		Displays:     []model.Display{{ID: "left", Name: "主屏", Binding: &model.Binding{Path: "p1"}}},
		InputSchemes: []model.InputScheme{{ID: "dp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}},
		Targets: []model.Target{
			{ID: "mac", Name: "Mac", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp"}}},
			{ID: "pc", Name: "PC", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp"}}},
		},
		Groups: []model.Group{{ID: "desk", Name: "桌面", DisplayIDs: []model.DisplayID{"left"}}},
	}

	backend := &memoryBackend{
		state: initialState(),
		documents: map[string]settings.Snapshot{
			cfgPath: {Path: cfgPath, Revision: "rev-1", Document: doc},
		},
	}
	backend.state.ConfigPath, backend.state.ProfileExists = cfgPath, true
	hk := &hotkeyBridgeStub{conflicts: map[string]string{"cmd+q": "系统保留高危快捷键"}}
	srv := newStartupAPI(t, backend, nil, nil, nil, hk)

	// 1. 重复加速键会被 settings.Document.Validate 拒绝，不落盘
	dupRec := doAPI(t, srv, http.MethodPut, "/api/v1/hotkeys", map[string]any{
		"hotkeys": []settings.HotkeyBinding{
			{ID: "hk1", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"}},
			{ID: "hk2", Enabled: true, Accelerator: "ctrl+alt+1", Action: model.SwitchRequest{TargetID: "pc", GroupID: "desk"}},
		},
	})
	if dupRec.Code != http.StatusBadRequest || len(backend.writes) != 0 {
		t.Fatalf("配置内重复热键必须被校验拒绝：%d writes=%d", dupRec.Code, len(backend.writes))
	}

	// 2. 保存有效绑定（含 OS 冲突项与停用项）：持久化并返回实时状态
	putRec := doAPI(t, srv, http.MethodPut, "/api/v1/hotkeys", map[string]any{
		"hotkeys": []settings.HotkeyBinding{
			{ID: "hk-ok", Enabled: true, Accelerator: "Ctrl+Alt+1", Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"}},
			{ID: "hk-conflict", Enabled: true, Accelerator: "Cmd+Q", Action: model.SwitchRequest{TargetID: "pc", GroupID: "desk"}},
			{ID: "hk-off", Enabled: false, Accelerator: "Ctrl+Alt+2", Action: model.SwitchRequest{TargetID: "pc", GroupID: "desk"}},
		},
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("hotkeys put=%d %s", putRec.Code, putRec.Body.String())
	}
	var resp struct {
		Bindings []settings.HotkeyBinding `json:"bindings"`
		Statuses []api.HotkeyStatus       `json:"statuses"`
		Paused   bool                     `json:"paused"`
	}
	_ = json.Unmarshal(putRec.Body.Bytes(), &resp)
	if len(resp.Statuses) != 3 || resp.Statuses[0].State != api.HotkeyStatusActive || resp.Statuses[1].State != api.HotkeyStatusConflict || resp.Statuses[2].State != api.HotkeyStatusDisabled {
		t.Fatalf("热键状态回执不正确：%+v", resp.Statuses)
	}

	// 3. 录制快捷键前 Pause / 结束后 Resume
	pauseRec := doAPI(t, srv, http.MethodPost, "/api/v1/hotkeys/pause", nil)
	if pauseRec.Code != http.StatusOK || !hk.Paused() {
		t.Fatalf("pause 失败：%d paused=%v", pauseRec.Code, hk.Paused())
	}
	resumeRec := doAPI(t, srv, http.MethodPost, "/api/v1/hotkeys/resume", nil)
	if resumeRec.Code != http.StatusOK || hk.Paused() {
		t.Fatalf("resume 失败：%d paused=%v", resumeRec.Code, hk.Paused())
	}
}
