package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type historyHostStub struct {
	mu     sync.Mutex
	themes []string
}

func (h *historyHostStub) SetTheme(theme string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.themes = append(h.themes, theme)
	return nil
}

func (h *historyHostStub) EmitEvent(string, any)                    {}
func (h *historyHostStub) StartDaemon(context.Context) error        { return nil }
func (h *historyHostStub) StopDaemon(context.Context) (bool, error) { return true, nil }
func (h *historyHostStub) lastTheme() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.themes) == 0 {
		return ""
	}
	return h.themes[len(h.themes)-1]
}

type historyHotkeyStub struct {
	mu       sync.Mutex
	bindings []settings.HotkeyBinding
	syncCnt  int
}

func (h *historyHotkeyStub) Statuses() []api.HotkeyStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]api.HotkeyStatus, 0, len(h.bindings))
	for _, b := range h.bindings {
		out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: b.Enabled, State: api.HotkeyStatusActive})
	}
	return out
}

func (h *historyHotkeyStub) Sync(bindings []settings.HotkeyBinding) []api.HotkeyStatus {
	h.mu.Lock()
	h.bindings = append([]settings.HotkeyBinding{}, bindings...)
	h.syncCnt++
	h.mu.Unlock()
	return h.Statuses()
}

func (h *historyHotkeyStub) Pause() error  { return nil }
func (h *historyHotkeyStub) Resume() error { return nil }
func (h *historyHotkeyStub) Paused() bool  { return false }

func TestDesktopHistoryAPIOfflineAutoSnapshotUndoRestoreAndConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}

	settingsPath := filepath.Join(root, "settings.json")
	logDir := filepath.Join(root, "logs")
	initDoc := settings.NewDocument()
	initDoc.Configuration.Displays = []model.Display{{ID: "main", Name: "Main"}}
	initDoc.Configuration.InputSchemes = []model.InputScheme{{ID: "hdmi1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}}
	initDoc.Configuration.Targets = []model.Target{{ID: "work", Name: "Work", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "hdmi1"}}}}
	initDoc.Desktop.Language = "zh-CN"
	initDoc.Desktop.Theme = "light"
	initDoc.Logging = settings.LoggingSettings{
		Dir:           logDir,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}

	w, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Save(context.Background(), initDoc, ""); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.Close()

	desktopLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	hostStub := &historyHostStub{}
	hotkeyStub := &historyHotkeyStub{}
	srv, err := api.NewServer(api.Options{
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Host:         hostStub,
		Hotkeys:      hotkeyStub,
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// CSRF 门禁验证：缺令牌写操作必须返回 403。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("缺少令牌执行撤销应返回 403，实际 %d", rec.Code)
	}

	// 1. 离线编辑 1：切换语言与主题。
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"language": "en",
		"theme":    "dark",
	}); rec.Code != http.StatusOK {
		t.Fatalf("更新桌面设置失败: %d %s", rec.Code, rec.Body.String())
	}

	// 2. 离线编辑 2：修改日志配置。
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"level":       "debug",
		"max_size_mb": 32,
	}); rec.Code != http.StatusOK {
		t.Fatalf("离线更新日志失败: %d %s", rec.Code, rec.Body.String())
	}

	// 3. 离线编辑 3：添加全局快捷键。
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/hotkeys", srv.Token(), map[string]any{
		"hotkeys": []map[string]any{{
			"id":          "hk-1",
			"enabled":     true,
			"accelerator": "Ctrl+Alt+1",
			"action":      map[string]any{"target_id": "work"},
		}},
	}); rec.Code != http.StatusOK {
		t.Fatalf("离线更新快捷键失败: %d %s", rec.Code, rec.Body.String())
	}

	// 4. 离线编辑 4：修改运行工具路径。
	toolPath := filepath.Join(root, "fake-tool")
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/runtime", srv.Token(), map[string]any{
		"tool_path": toolPath,
	}); rec.Code != http.StatusOK {
		t.Fatalf("离线更新运行工具路径失败: %d %s", rec.Code, rec.Body.String())
	}

	// 5. 无实质变化提交不产生重复快照。
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/runtime", srv.Token(), map[string]any{
		"tool_path": toolPath,
	}); rec.Code != http.StatusOK {
		t.Fatalf("幂等保存运行工具路径失败: %d %s", rec.Code, rec.Body.String())
	}

	// 查询历史列表：应有 4 条快照，最新在前。
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/settings/history", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("查询历史列表失败: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		MaxSteps int  `json:"max_steps"`
		Enabled  bool `json:"enabled"`
		CanUndo  bool `json:"can_undo"`
		Items    []struct {
			ID      string `json:"id"`
			Source  string `json:"source"`
			Summary string `json:"summary"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.MaxSteps != 10 || !listResp.Enabled || !listResp.CanUndo || len(listResp.Items) != 4 {
		t.Fatalf("历史列表状态异常: %+v", listResp)
	}
	if !strings.Contains(listResp.Items[0].Summary, "运行工具路径") ||
		!strings.Contains(listResp.Items[1].Summary, "全局快捷键") ||
		!strings.Contains(listResp.Items[2].Summary, "调整日志配置") {
		t.Fatalf("历史摘要异常: %+v", listResp.Items)
	}

	// 6. 连续撤销 4 次，验证磁盘落盘与桌面端热同步（热键/日志/主题/语言），第 5 次返回 404。
	for step := 1; step <= 4; step++ {
		rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", srv.Token(), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次离线撤销失败: %d %s", step, rec.Code, rec.Body.String())
		}
	}
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", srv.Token(), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("空历史再次撤销应返回 404，实际 %d: %s", rec.Code, rec.Body.String())
	}

	diskAfterUndo, err := store.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if diskAfterUndo.Document.Runtime.ToolPath != "" ||
		len(diskAfterUndo.Document.Desktop.Hotkeys) != 0 ||
		diskAfterUndo.Document.Logging.Level != logging.LevelWarn ||
		diskAfterUndo.Document.Desktop.Theme != "light" ||
		diskAfterUndo.Document.Desktop.Language != "zh-CN" {
		t.Fatalf("连续撤销后磁盘状态未完整还原: %+v", diskAfterUndo.Document)
	}
	if desktopLogMgr.EffectiveConfig().Level != logging.LevelWarn {
		t.Fatalf("离线撤销后桌面日志管理器未热切换: %+v", desktopLogMgr.EffectiveConfig())
	}
	if hostStub.lastTheme() != "light" {
		t.Fatalf("离线撤销后宿主主题未热同步: got=%q", hostStub.lastTheme())
	}
	if len(hotkeyStub.Statuses()) != 0 {
		t.Fatalf("离线撤销后全局快捷键未热同步清空: %+v", hotkeyStub.Statuses())
	}

	// 7. 指定快照 ID 回退与错误边界。
	_ = doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"theme": "dark"})
	_ = doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"language": "en"})
	rec = doJSON(t, srv, http.MethodGet, "/api/v1/settings/history", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	oldestID := listResp.Items[len(listResp.Items)-1].ID

	rec = doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/restore", srv.Token(), map[string]any{
		"snapshot_id": oldestID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("离线指定步回退失败: %d %s", rec.Code, rec.Body.String())
	}
	if hostStub.lastTheme() != "light" {
		t.Fatalf("指定步回退后主题未热同步: %q", hostStub.lastTheme())
	}
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/restore", srv.Token(), map[string]any{"snapshot_id": "missing-id"}); rec.Code != http.StatusNotFound {
		t.Fatalf("不存在快照 ID 应返回 404，实际 %d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/restore", srv.Token(), map[string]any{"snapshot_id": "../bad"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("非法快照 ID 应返回 400，实际 %d", rec.Code)
	}

	// 8. 修改保存步数配置（0 / 50 / 越界拒绝）。
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 max_steps 应返回 400，实际 %d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": 51}); rec.Code != http.StatusBadRequest {
		t.Fatalf("超限 max_steps=51 应返回 400，实际 %d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": -1}); rec.Code != http.StatusBadRequest {
		t.Fatalf("负数 max_steps=-1 应返回 400，实际 %d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": 50}); rec.Code != http.StatusOK {
		t.Fatalf("设置 max_steps=50 失败: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": 0}); rec.Code != http.StatusOK {
		t.Fatalf("设置 max_steps=0 失败: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodGet, "/api/v1/settings/history", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.MaxSteps != 0 || listResp.Enabled || len(listResp.Items) != 0 {
		t.Fatalf("设置 max_steps=0 后应清空并禁用历史: %+v", listResp)
	}
}

// historyDaemonClient 模拟在线 displaykvmd（持有真实 settings.Writer 排他锁、HistoryStore 与 logging.Manager），
// 验证桌面端在线模式下经 IPC 协同查询、配置步数、撤销与指定步回退并触发双端热生效。
type historyDaemonClient struct {
	mu           sync.Mutex
	gen          model.RuntimeGeneration
	writer       *settings.Writer
	snapshot     settings.Snapshot
	historyStore *settings.HistoryStore
	logMgr       *logging.Manager
}

func (c *historyDaemonClient) Configuration() (config.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot.Document.Configuration, nil
}
func (c *historyDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{}, nil
}
func (c *historyDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}

func (c *historyDaemonClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := model.ManagementResponse{Generation: c.gen}
	switch req.Action {
	case model.ManagementHistoryList:
		entries, err := c.historyStore.List(c.snapshot.Path)
		if err != nil {
			return resp, err
		}
		items := make([]model.ManagementHistoryEntry, 0, len(entries))
		for _, e := range entries {
			items = append(items, model.ManagementHistoryEntry{
				ID: e.ID, CreatedAt: e.CreatedAt, Source: e.Source, Summary: e.Summary, Revision: string(e.Revision),
			})
		}
		maxSteps := c.snapshot.Document.EffectiveHistoryMaxSteps()
		resp.Data, err = json.Marshal(model.ManagementHistoryListResponse{
			MaxSteps: maxSteps, Enabled: maxSteps > 0, SettingsPath: c.snapshot.Path, Items: items,
		})
		return resp, err
	case model.ManagementHistorySetConfig:
		var cfg model.ManagementHistoryConfig
		if err := model.DecodeJSON(req.Data, &cfg); err != nil {
			return resp, err
		}
		doc := c.snapshot.Document
		doc.SetHistoryMaxSteps(cfg.MaxSteps)
		saved, err := c.writer.Save(ctx, doc, c.snapshot.Revision)
		if err != nil || saved.Snapshot == nil {
			return resp, err
		}
		c.snapshot = *saved.Snapshot
		_, _ = c.historyStore.Prune(ctx, c.snapshot.Path, cfg.MaxSteps)
		resp.Data, err = json.Marshal(cfg)
		return resp, err
	case model.ManagementHistoryUndo, model.ManagementHistoryRestore:
		isUndo := req.Action == model.ManagementHistoryUndo
		var (
			snap settings.HistorySnapshot
			err  error
		)
		if isUndo {
			snap, err = c.historyStore.Latest(c.snapshot.Path)
		} else {
			var rReq model.ManagementHistoryRestoreRequest
			if err := model.DecodeJSON(req.Data, &rReq); err != nil {
				return resp, err
			}
			snap, err = c.historyStore.Load(c.snapshot.Path, rReq.SnapshotID)
		}
		if err != nil {
			return resp, err
		}
		if !isUndo {
			_, _, _ = c.historyStore.Record(ctx, c.snapshot.Path, c.snapshot.Document, snap.Document, "history_restore", c.snapshot.Document.EffectiveHistoryMaxSteps())
		}
		if err := c.logMgr.Reconfigure(snap.Document.Logging.ToLoggingConfig("displaykvmd")); err != nil {
			return resp, err
		}
		saved, err := c.writer.Save(ctx, snap.Document, c.snapshot.Revision)
		if err != nil || saved.Snapshot == nil {
			return resp, err
		}
		c.snapshot = *saved.Snapshot
		if isUndo {
			_ = c.historyStore.Delete(ctx, c.snapshot.Path, snap.Entry.ID)
		}
		c.gen = c.gen + "-next"
		resp.Generation = c.gen
		resp.Commit = &model.CommitStatus{
			ID:                  "history-online-commit",
			Kind:                req.Action,
			Phase:               model.CommitApplied,
			EffectiveGeneration: c.gen,
		}
		entry := model.ManagementHistoryEntry{
			ID: snap.Entry.ID, CreatedAt: snap.Entry.CreatedAt, Source: snap.Entry.Source, Summary: snap.Entry.Summary, Revision: string(snap.Entry.Revision),
		}
		resp.Data, err = json.Marshal(model.ManagementHistoryActionResult{
			Action:           req.Action,
			Changed:          true,
			RestoredSnapshot: &entry,
			MaxSteps:         snap.Document.EffectiveHistoryMaxSteps(),
			Generation:       c.gen,
			CommitID:         "history-online-commit",
		})
		return resp, err
	default:
		return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
	}
}

func TestDesktopHistoryAPIOnlineIPCCollaboration(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}

	settingsPath := filepath.Join(root, "settings.json")
	logDir := filepath.Join(root, "logs")
	docV0 := settings.NewDocument()
	docV0.Desktop.Theme = "light"
	docV0.Logging = settings.LoggingSettings{Dir: logDir, Level: logging.LevelWarn, MaxSizeMB: 10, AutoClean: true, RetentionDays: 7}

	docV1 := docV0
	docV1.Desktop.Theme = "dark"
	docV1.Logging.Level = logging.LevelDebug

	// 模拟后台持有排他锁并已产生一条历史快照（docV0 -> docV1）。
	writer, err := store.OpenWriter(ctx, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Save(ctx, docV0, ""); err != nil {
		t.Fatal(err)
	}
	entryV0, recorded, err := histStore.Record(ctx, settingsPath, docV0, docV1, "logging", 10)
	if err != nil || !recorded {
		t.Fatalf("记录初始历史快照失败: %v", err)
	}
	snap0, err := writer.Read()
	if err != nil {
		t.Fatal(err)
	}
	saved1, err := writer.Save(ctx, docV1, snap0.Revision)
	if err != nil || saved1.Snapshot == nil {
		t.Fatal(err)
	}

	daemonLogMgr, err := logging.New(docV1.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLogMgr.Close()
	desktopLogMgr, err := logging.New(docV1.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	daemonCli := &historyDaemonClient{
		gen:          "run-1",
		writer:       writer,
		snapshot:     *saved1.Snapshot,
		historyStore: histStore,
		logMgr:       daemonLogMgr,
	}
	svc := app.New(func() (app.Client, error) { return daemonCli, nil })
	defer svc.Close()
	if err := svc.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	hostStub := &historyHostStub{}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Host:         hostStub,
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 在线 GET /api/v1/settings/history 经由 daemon 返回历史列表。
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/settings/history", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("在线查询历史失败: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Source          string `json:"source"`
		DaemonConnected bool   `json:"daemon_connected"`
		Items           []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Source != "daemon" || !listResp.DaemonConnected || len(listResp.Items) != 1 || listResp.Items[0].ID != entryV0.ID {
		t.Fatalf("在线历史列表结果异常: %+v", listResp)
	}

	// 2. 在线 PUT /api/v1/settings/history/config 经由后台唯一写锁更新步数无锁冲突。
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": 15})
	if rec.Code != http.StatusOK {
		t.Fatalf("在线修改历史步数失败: %d %s", rec.Code, rec.Body.String())
	}
	diskSnap, err := store.ReadFile(settingsPath)
	if err != nil || diskSnap.Document.EffectiveHistoryMaxSteps() != 15 {
		t.Fatalf("在线修改历史步数未落盘: %+v %v", diskSnap.Document.HistoryMaxSteps, err)
	}

	// 3. 在线 POST /api/v1/settings/history/undo 经由后台原子回退并同步热切双端日志与桌面主题。
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", srv.Token(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("在线撤销失败: %d %s", rec.Code, rec.Body.String())
	}
	if daemonLogMgr.EffectiveConfig().Level != logging.LevelWarn || desktopLogMgr.EffectiveConfig().Level != logging.LevelWarn {
		t.Fatalf("在线撤销后双端日志未同步热生效: daemon=%s desktop=%s", daemonLogMgr.EffectiveConfig().Level, desktopLogMgr.EffectiveConfig().Level)
	}
	if hostStub.lastTheme() != "light" {
		t.Fatalf("在线撤销后桌面宿主主题未同步热生效: %q", hostStub.lastTheme())
	}
}

type unknownSaveStartupBackend struct {
	inner startup.Backend
	force bool
}

func (b *unknownSaveStartupBackend) Read(ctx context.Context) (startup.State, error) {
	return b.inner.Read(ctx)
}

func (b *unknownSaveStartupBackend) Save(ctx context.Context, req startup.SaveRequest) (startup.SaveResult, error) {
	return b.inner.Save(ctx, req)
}

func (b *unknownSaveStartupBackend) ReadDocument(ctx context.Context, path string) (settings.Snapshot, error) {
	return b.inner.ReadDocument(ctx, path)
}

func (b *unknownSaveStartupBackend) SaveDocument(ctx context.Context, path string, doc settings.Document, expected settings.Revision) (settings.SaveResult, error) {
	if b.force {
		return settings.SaveResult{Saved: nil}, errors.New("simulated unknown disk write")
	}
	return b.inner.SaveDocument(ctx, path, doc, expected)
}

type applyingTimeoutDaemonClient struct {
	mu       sync.Mutex
	gen      model.RuntimeGeneration
	snapshot settings.Snapshot
}

func (c *applyingTimeoutDaemonClient) Configuration() (config.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot.Document.Configuration, nil
}
func (c *applyingTimeoutDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{}, nil
}
func (c *applyingTimeoutDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *applyingTimeoutDaemonClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := model.ManagementResponse{Generation: c.gen}
	switch req.Action {
	case model.ManagementHistoryUndo:
		data, err := json.Marshal(model.ManagementHistoryActionResult{
			Action:   model.ManagementHistoryUndo,
			Changed:  true,
			MaxSteps: c.snapshot.Document.EffectiveHistoryMaxSteps(),
			CommitID: "slow-undo-commit",
		})
		if err != nil {
			return resp, err
		}
		resp.Commit = &model.CommitStatus{
			ID:    "slow-undo-commit",
			Kind:  model.ManagementHistoryUndo,
			Phase: model.CommitApplying,
		}
		resp.Data = data
		return resp, nil
	case model.ManagementCommitStatus:
		resp.Commit = &model.CommitStatus{
			ID:    req.CommitID,
			Kind:  model.ManagementHistoryUndo,
			Phase: model.CommitApplying,
		}
		return resp, nil
	case model.ManagementHistoryList:
		data, err := json.Marshal(model.ManagementHistoryListResponse{
			MaxSteps:     c.snapshot.Document.EffectiveHistoryMaxSteps(),
			Enabled:      true,
			SettingsPath: c.snapshot.Path,
			Items:        []model.ManagementHistoryEntry{},
		})
		if err != nil {
			return resp, err
		}
		resp.Data = data
		return resp, nil
	default:
		return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
	}
}

func TestDesktopHistoryOfflineLockedSaveZeroEviction(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	doc := settings.NewDocument()
	doc.SetHistoryMaxSteps(3)
	doc.Desktop.Theme = "light"
	w, err := store.OpenWriter(ctx, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	// 预填 3 条快照至上限 maxSteps=3（确保 oldest 快照与当前磁盘主题 "dark" 不同，触发真实写盘撞锁）。
	doc.Desktop.Theme = "dark"
	if _, err := w.Save(ctx, doc, ""); err != nil {
		w.Close()
		t.Fatal(err)
	}
	prev := doc
	prev.Desktop.Theme = "light"
	for _, theme := range []string{"system", "dark", "light"} {
		next := prev
		next.Desktop.Theme = theme
		if _, recorded, recErr := histStore.Record(ctx, settingsPath, prev, next, "desktop", 3); recErr != nil || !recorded {
			w.Close()
			t.Fatalf("预填历史快照失败: recorded=%v err=%v", recorded, recErr)
		}
		prev = next
	}
	beforeEntries, err := histStore.List(settingsPath)
	if err != nil || len(beforeEntries) != 3 {
		w.Close()
		t.Fatalf("预期 3 条初始快照: len=%d err=%v", len(beforeEntries), err)
	}
	oldestID := beforeEntries[len(beforeEntries)-1].ID

	// 保持 w 排他写锁打开，模拟离线保存撞锁。
	defer w.Close()

	srv, err := api.NewServer(api.Options{
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 离线 PUT /settings 撞锁返回 409，原 3 条快照无驱逐。
	rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"theme": "system"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("撞锁保存应返回 409: got=%d body=%s", rec.Code, rec.Body.String())
	}
	afterSaveEntries, err := histStore.List(settingsPath)
	if err != nil || len(afterSaveEntries) != 3 {
		t.Fatalf("撞锁保存后历史条数应保持 3: got=%d err=%v", len(afterSaveEntries), err)
	}
	for i := range beforeEntries {
		if afterSaveEntries[i].ID != beforeEntries[i].ID {
			t.Fatalf("撞锁保存误改动了历史栈: before=%+v after=%+v", beforeEntries, afterSaveEntries)
		}
	}

	// 2. 离线 POST /history/restore 撞锁返回 409，原 3 条快照无驱逐。
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/restore", srv.Token(), map[string]any{"snapshot_id": oldestID})
	if rec.Code != http.StatusConflict {
		t.Fatalf("撞锁 restore 应返回 409: got=%d body=%s", rec.Code, rec.Body.String())
	}
	afterRestoreEntries, err := histStore.List(settingsPath)
	if err != nil || len(afterRestoreEntries) != 3 {
		t.Fatalf("撞锁 restore 后历史条数应保持 3: got=%d err=%v", len(afterRestoreEntries), err)
	}
	for i := range beforeEntries {
		if afterRestoreEntries[i].ID != beforeEntries[i].ID {
			t.Fatalf("撞锁 restore 误改动了历史栈: before=%+v after=%+v", beforeEntries, afterRestoreEntries)
		}
	}
}

func TestDesktopHistoryOfflineRestoreUnknownBackupAndFileUnknown(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	doc0 := settings.NewDocument()
	doc0.Desktop.Theme = "light"
	doc1 := doc0
	doc1.Desktop.Theme = "dark"
	w, err := store.OpenWriter(ctx, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Save(ctx, doc1, ""); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.Close()

	entry0, recorded, err := histStore.Record(ctx, settingsPath, doc0, doc1, "desktop", 10)
	if err != nil || !recorded {
		t.Fatalf("记录初始快照失败: %v", err)
	}

	wrapped := &unknownSaveStartupBackend{
		inner: &realFileStartupBackend{store: store, settingsPath: settingsPath},
		force: true,
	}
	srv, err := api.NewServer(api.Options{
		Settings:     wrapped,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/restore", srv.Token(), map[string]any{"snapshot_id": entry0.ID})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未知落盘 restore 应返回 503: got=%d body=%s", rec.Code, rec.Body.String())
	}

	entries, err := histStore.List(settingsPath)
	if err != nil || len(entries) < 2 {
		t.Fatalf("未知落盘 restore 后应补录备份快照: len=%d err=%v", len(entries), err)
	}
	if entries[0].Source != "history_restore_unknown" {
		t.Fatalf("预期栈顶备份快照 source=history_restore_unknown，实际 %q", entries[0].Source)
	}

	getSet := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	if getSet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings 失败: %d %s", getSet.Code, getSet.Body.String())
	}
	var setResp struct {
		FileUnknown bool `json:"file_unknown"`
	}
	if err := json.Unmarshal(getSet.Body.Bytes(), &setResp); err != nil || !setResp.FileUnknown {
		t.Fatalf("未知落盘 restore 后 file_unknown 应为 true: resp=%+v err=%v", setResp, err)
	}
}

func TestDesktopHistoryOnlineRollbackTimeoutApplying(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	doc := settings.NewDocument()
	doc.Desktop.Theme = "dark"
	w, err := store.OpenWriter(ctx, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := w.Save(ctx, doc, "")
	w.Close()
	if err != nil || saved.Snapshot == nil {
		t.Fatalf("写入初始配置失败: %v", err)
	}

	daemonCli := &applyingTimeoutDaemonClient{gen: "gen-slow", snapshot: *saved.Snapshot}
	svc := app.New(func() (app.Client, error) { return daemonCli, nil })
	defer svc.Close()
	if err := svc.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 先读取初始设置快照并记录 revision。
	getBefore := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var before struct {
		Revision uint64 `json:"revision"`
		Theme    string `json:"theme"`
	}
	if err := json.Unmarshal(getBefore.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 180*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "/api/v1/settings/history/undo", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-DisplayKVM-Token", srv.Token())
	rec := &responseRecorderAdapter{}
	srv.ServeHTTP(rec, req)
	if rec.code != http.StatusGatewayTimeout {
		t.Fatalf("CommitApplying 未终态应返回 504: got=%d body=%s", rec.code, string(rec.body))
	}
	var errResp struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
	}
	if err := json.Unmarshal(rec.body, &errResp); err != nil || errResp.Code != string(model.CodeTimeout) || !errResp.Retryable {
		t.Fatalf("期望 timeout 且 retryable=true: got=%+v err=%v", errResp, err)
	}
	getAfter := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var after struct {
		Revision uint64 `json:"revision"`
		Theme    string `json:"theme"`
	}
	if err := json.Unmarshal(getAfter.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.Theme != before.Theme || after.Revision != before.Revision {
		t.Fatalf("慢回退未生效时不得覆盖本地快照: before=%+v after=%+v", before, after)
	}
}

type responseRecorderAdapter struct {
	header http.Header
	code   int
	body   []byte
}

func (r *responseRecorderAdapter) Header() http.Header {
	if r.header == nil {
		r.header = make(http.Header)
	}
	return r.header
}
func (r *responseRecorderAdapter) WriteHeader(statusCode int) { r.code = statusCode }
func (r *responseRecorderAdapter) Write(p []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	r.body = append(r.body, p...)
	return len(p), nil
}
