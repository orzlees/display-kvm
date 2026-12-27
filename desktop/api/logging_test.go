package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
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

// loggingDaemonClient 模拟在线 displaykvmd：真实持有 settings.json 排他写锁与 displaykvmd.log 管理器，
// 验证桌面端经 IPC 协同更新日志配置时零锁冲突且双端同步热生效。
type loggingDaemonClient struct {
	mu       sync.Mutex
	cfg      config.Config
	writer   *settings.Writer
	snapshot settings.Snapshot
	logMgr   *logging.Manager

	getCalls int
	setCalls int
	getErr   error
}

func (c *loggingDaemonClient) Configuration() (config.Config, error) {
	return c.cfg, nil
}

func (c *loggingDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{}, nil
}

func (c *loggingDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}

func (c *loggingDaemonClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := model.ManagementResponse{Generation: "gen-logging-1"}
	switch req.Action {
	case model.ManagementLoggingGet:
		c.getCalls++
		if c.getErr != nil {
			return resp, c.getErr
		}
		cfg := c.snapshot.Document.Logging.Effective()
		eff := c.logMgr.EffectiveConfig()
		data, err := json.Marshal(model.ManagementLoggingState{
			Config: model.ManagementLoggingConfig{
				Dir:           cfg.Dir,
				Level:         cfg.Level,
				MaxSizeMB:     cfg.MaxSizeMB,
				AutoClean:     cfg.AutoClean,
				RetentionDays: cfg.RetentionDays,
			},
			EffectiveDir: eff.Dir,
			ActivePath:   c.logMgr.ActivePath(),
			DefaultDir:   logging.DefaultDir(),
		})
		resp.Data = data
		return resp, err
	case model.ManagementLoggingSet:
		c.setCalls++
		var incoming model.ManagementLoggingConfig
		if err := model.DecodeJSON(req.Data, &incoming); err != nil {
			return resp, err
		}
		next := settings.LoggingSettings{
			Dir:           incoming.Dir,
			Level:         incoming.Level,
			MaxSizeMB:     incoming.MaxSizeMB,
			AutoClean:     incoming.AutoClean,
			RetentionDays: incoming.RetentionDays,
		}
		if err := next.Validate(); err != nil {
			return resp, err
		}
		prev := c.logMgr.Config()
		if err := c.logMgr.Reconfigure(next.ToLoggingConfig("displaykvmd")); err != nil {
			return resp, model.NewError(model.CodeIO, "后台日志热切换失败", err)
		}
		doc := c.snapshot.Document
		doc.Logging = next
		saved, err := c.writer.Save(ctx, doc, c.snapshot.Revision)
		if err != nil || saved.Snapshot == nil {
			_ = c.logMgr.Reconfigure(prev)
			return resp, err
		}
		c.snapshot = *saved.Snapshot
		eff := c.logMgr.EffectiveConfig()
		data, err := json.Marshal(model.ManagementLoggingState{
			Config:       incoming,
			EffectiveDir: eff.Dir,
			ActivePath:   c.logMgr.ActivePath(),
			DefaultDir:   logging.DefaultDir(),
		})
		resp.Data = data
		return resp, err
	case model.ManagementLoggingClean:
		var cleanReq model.ManagementLoggingCleanRequest
		if len(req.Data) > 0 {
			if err := model.DecodeJSON(req.Data, &cleanReq); err != nil {
				return resp, err
			}
		}
		eff := c.logMgr.EffectiveConfig()
		retention := eff.RetentionDays
		if cleanReq.RetentionDays != nil {
			retention = *cleanReq.RetentionDays
		}
		res, err := logging.CleanDir(eff.Dir, []string{"displaykvmd", "desktop"}, retention)
		if err != nil {
			return resp, model.NewError(model.CodeIO, "清理失败", err)
		}
		data, err := json.Marshal(model.ManagementLoggingCleanResult{
			Dir:          eff.Dir,
			RemovedFiles: res.RemovedFiles,
			FreedBytes:   res.FreedBytes,
		})
		resp.Data = data
		return resp, err
	default:
		return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
	}
}

// realFileStartupBackend 将 startup.Backend 桥接到真实 settings.Store，用于验证真实排他锁与原子落盘行为。
type realFileStartupBackend struct {
	store        *settings.Store
	settingsPath string
}

func (b *realFileStartupBackend) Read(context.Context) (startup.State, error) {
	return startup.State{
		ConfigPath:    b.settingsPath,
		ConfigKnown:   true,
		ProfileExists: true,
		Version:       "v-test",
	}, nil
}

func (b *realFileStartupBackend) Save(context.Context, startup.SaveRequest) (startup.SaveResult, error) {
	return startup.SaveResult{}, nil
}

func (b *realFileStartupBackend) ReadDocument(_ context.Context, path string) (settings.Snapshot, error) {
	return b.store.ReadFile(path)
}

func (b *realFileStartupBackend) SaveDocument(ctx context.Context, path string, doc settings.Document, rev settings.Revision) (settings.SaveResult, error) {
	writer, err := b.store.OpenWriter(ctx, path)
	if err != nil {
		notSaved := false
		return settings.SaveResult{Saved: &notSaved}, err
	}
	defer writer.Close()
	return writer.Save(ctx, doc, rev)
}

type dirDialogStub struct {
	pickDirPath     string
	pickDirCanceled bool
	pickDirErr      error
	pickDirCalls    int
	lastInitialDir  string

	openDirErr   error
	openDirCalls int
	lastOpenDir  string
}

func (d *dirDialogStub) PickFile(context.Context, string) (string, bool, error) {
	return "", true, nil
}

func (d *dirDialogStub) SaveFile(context.Context, string) (string, bool, error) {
	return "", true, nil
}

func (d *dirDialogStub) PickDirectory(_ context.Context, initialDir string) (string, bool, error) {
	d.pickDirCalls++
	d.lastInitialDir = initialDir
	return d.pickDirPath, d.pickDirCanceled, d.pickDirErr
}

func (d *dirDialogStub) OpenDirectory(_ context.Context, dir string) error {
	d.openDirCalls++
	d.lastOpenDir = dir
	return d.openDirErr
}

func TestLoggingAPIOnlineDualEndHotReconfigureAndClean(t *testing.T) {
	root := t.TempDir()
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	dir1 := filepath.Join(root, "logs-1")
	dir2 := filepath.Join(root, "logs-2")

	// 预先写入合法初始配置文件，并由模拟后台长期持有排他写锁。
	initDoc := settings.NewDocument()
	initDoc.Logging = settings.LoggingSettings{
		Dir:           dir1,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	daemonWriter, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer daemonWriter.Close()
	savedInit, err := daemonWriter.Save(context.Background(), initDoc, "")
	if err != nil || savedInit.Snapshot == nil {
		t.Fatalf("写入初始配置文件失败: %v", err)
	}

	daemonLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLogMgr.Close()

	desktopLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	daemonClient := &loggingDaemonClient{
		cfg:      initDoc.Configuration,
		writer:   daemonWriter,
		snapshot: *savedInit.Snapshot,
		logMgr:   daemonLogMgr,
	}
	svc := app.New(func() (app.Client, error) { return daemonClient, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatalf("连接模拟后台失败: %v", err)
	}

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	dialogs := &dirDialogStub{pickDirPath: dir2}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Dialogs:      dialogs,
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. GET /api/v1/logging 读取双端状态与能力标记。
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/logging", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/logging=%d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Revision          uint64                   `json:"revision"`
		Config            settings.LoggingSettings `json:"config"`
		EffectiveDir      string                   `json:"effective_dir"`
		DesktopActivePath string                   `json:"desktop_active_path"`
		DaemonActivePath  string                   `json:"daemon_active_path"`
		DaemonConnected   bool                     `json:"daemon_connected"`
		DaemonSynced      bool                     `json:"daemon_synced"`
		DesktopSynced     bool                     `json:"desktop_synced"`
		Persisted         bool                     `json:"persisted"`
		CanPickDir        bool                     `json:"can_pick_dir"`
		CanOpenDir        bool                     `json:"can_open_dir"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.DaemonConnected || !got.CanPickDir || !got.CanOpenDir || got.EffectiveDir != dir1 || got.Config.Level != "warn" {
		t.Fatalf("初始 GET 响应异常: %+v", got)
	}

	// 2. PUT /api/v1/logging 经后台 IPC 落盘（无排他锁冲突）并同步热切换双端日志。
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"revision":       got.Revision,
		"dir":            dir2,
		"level":          "debug",
		"max_size_mb":    30,
		"auto_clean":     false,
		"retention_days": 5,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("在线 PUT /api/v1/logging 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.DaemonSynced || !got.DesktopSynced || !got.Persisted || got.EffectiveDir != dir2 || got.Config.Level != "debug" {
		t.Fatalf("在线 PUT 返回状态异常: %+v", got)
	}
	if got.DaemonActivePath != filepath.Join(dir2, "displaykvmd.log") || got.DesktopActivePath != filepath.Join(dir2, "desktop.log") {
		t.Fatalf("双端活跃日志路径未切换至同一目录: daemon=%s desktop=%s", got.DaemonActivePath, got.DesktopActivePath)
	}

	// 实测双端在新目录立即记录 debug 日志。
	daemonLogMgr.Logger().Debug("daemon-hot-switched-msg")
	desktopLogMgr.Logger().Debug("desktop-hot-switched-msg")
	if b, err := os.ReadFile(filepath.Join(dir2, "displaykvmd.log")); err != nil || !strings.Contains(string(b), "daemon-hot-switched-msg") {
		t.Fatalf("displaykvmd.log 未记录热切换后的日志: %v %s", err, string(b))
	}
	if b, err := os.ReadFile(filepath.Join(dir2, "desktop.log")); err != nil || !strings.Contains(string(b), "desktop-hot-switched-msg") {
		t.Fatalf("desktop.log 未记录热切换后的日志: %v %s", err, string(b))
	}

	// 3. POST /api/v1/logging/clean 仅清理受控归档（displaykvmd / desktop），保护活跃日志与无关文件。
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	daemonArc := filepath.Join(dir2, "displaykvmd-20210101-120000.log")
	desktopArc := filepath.Join(dir2, "desktop-20210101-120000.log")
	otherFile := filepath.Join(dir2, "keep-me.log")
	for _, p := range []string{daemonArc, desktopArc, otherFile} {
		if err := os.WriteFile(p, []byte("archive-content"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/logging/clean", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/logging/clean=%d %s", rec.Code, rec.Body.String())
	}
	var cleanResp struct {
		Dir          string `json:"dir"`
		RemovedFiles int    `json:"removed_files"`
		FreedBytes   int64  `json:"freed_bytes"`
		Source       string `json:"source"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleanResp); err != nil {
		t.Fatal(err)
	}
	if cleanResp.RemovedFiles != 2 || cleanResp.Source != "daemon" || cleanResp.Dir != dir2 {
		t.Fatalf("在线清理响应异常: %+v", cleanResp)
	}
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatalf("无关文件被误删: %v", err)
	}

	// 4. POST /api/v1/logging/reset 双端恢复默认策略。
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/logging/reset", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/logging/reset=%d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Config != settings.DefaultLoggingSettings() || !got.DaemonSynced || !got.DesktopSynced {
		t.Fatalf("恢复默认失败: %+v", got)
	}
	diskSnap, err := store.ReadFile(settingsPath)
	if err != nil || diskSnap.Document.Logging != settings.DefaultLoggingSettings() {
		t.Fatalf("恢复默认未落盘: %+v %v", diskSnap.Document.Logging, err)
	}

	// 5. 确认不存在任何实时日志查看器/日志流路由。
	for _, forbidden := range []string{"/api/v1/logging/stream", "/api/v1/logging/tail", "/api/v1/logging/view", "/api/v1/logging/content"} {
		r := doJSON(t, srv, http.MethodGet, forbidden, "", nil)
		if r.Code != http.StatusNotFound {
			t.Fatalf("不应存在日志查看器路由 %s: got=%d", forbidden, r.Code)
		}
	}
}

func TestLoggingAPIOfflinePersistRollbackCleanAndDirectoryBridges(t *testing.T) {
	root := t.TempDir()
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	dir1 := filepath.Join(root, "offline-logs-1")
	dir2 := filepath.Join(root, "offline-logs-2")

	// 预先写入初始配置并关闭写者，模拟后台离线态。
	initDoc := settings.NewDocument()
	initDoc.Logging = settings.LoggingSettings{
		Dir:           dir1,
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

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	dialogs := &dirDialogStub{pickDirPath: dir2}
	srv, err := api.NewServer(api.Options{
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Dialogs:      dialogs,
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 离线 PUT 直接原子落盘并热切换 desktop.log。
	rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"dir":            dir2,
		"level":          "info",
		"max_size_mb":    20,
		"auto_clean":     true,
		"retention_days": 3,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("离线 PUT 失败: %d %s", rec.Code, rec.Body.String())
	}
	diskSnap, err := store.ReadFile(settingsPath)
	if err != nil || diskSnap.Document.Logging.Dir != dir2 || diskSnap.Document.Logging.Level != "info" {
		t.Fatalf("离线 PUT 未正确落盘: %+v %v", diskSnap.Document.Logging, err)
	}
	if desktopLogMgr.EffectiveConfig().Dir != dir2 || desktopLogMgr.EffectiveConfig().Level != "info" {
		t.Fatalf("离线 PUT 未热切换 desktop.log: %+v", desktopLogMgr.EffectiveConfig())
	}

	// 2. 外部进程持锁导致离线保存冲突时，必须返回 409 并回滚 desktop.log 至 dir2 + info。
	blocker, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	dir3 := filepath.Join(root, "offline-logs-3")
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"dir":   dir3,
		"level": "debug",
	})
	blocker.Close()
	if rec.Code != http.StatusConflict {
		t.Fatalf("外部持锁冲突应返回 409: got=%d %s", rec.Code, rec.Body.String())
	}
	if desktopLogMgr.EffectiveConfig().Dir != dir2 || desktopLogMgr.EffectiveConfig().Level != "info" {
		t.Fatalf("落盘冲突后 desktop.log 未回滚: %+v", desktopLogMgr.EffectiveConfig())
	}

	// 3. 离线本地白名单清理。
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	arc := filepath.Join(dir2, "desktop-20200101-010203.log")
	extra := filepath.Join(dir2, "random.log")
	for _, p := range []string{arc, extra} {
		if err := os.WriteFile(p, []byte("123456"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/logging/clean", srv.Token(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("离线清理失败: %d %s", rec.Code, rec.Body.String())
	}
	var cleanResp struct {
		RemovedFiles int    `json:"removed_files"`
		Source       string `json:"source"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cleanResp)
	if cleanResp.RemovedFiles != 1 || cleanResp.Source != "local" {
		t.Fatalf("离线清理结果异常: %+v", cleanResp)
	}
	if _, err := os.Stat(arc); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("过期归档未被删除")
	}
	if _, err := os.Stat(extra); err != nil {
		t.Fatal("无关文件被误删")
	}

	// 4. 原生目录选择与打开日志目录。
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/logging/pick-dir", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("pick-dir 失败: %d %s", rec.Code, rec.Body.String())
	}
	if dialogs.pickDirCalls != 1 || dialogs.lastInitialDir != dir2 {
		t.Fatalf("pick-dir 调用参数异常: calls=%d initial=%q", dialogs.pickDirCalls, dialogs.lastInitialDir)
	}
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK || dialogs.openDirCalls != 1 || dialogs.lastOpenDir != dir2 {
		t.Fatalf("open-dir 失败: code=%d calls=%d dir=%q body=%s", rec.Code, dialogs.openDirCalls, dialogs.lastOpenDir, rec.Body.String())
	}

	// 5. 拒绝相对路径、普通文件与缺失 CSRF Token。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": "relative/dir"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("相对路径应返回 400: got=%d", rec.Code)
	}
	notDir := filepath.Join(root, "plain-file")
	_ = os.WriteFile(notDir, []byte("x"), 0o600)
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": notDir}); rec.Code != http.StatusBadRequest {
		t.Fatalf("普通文件应返回 400: got=%d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", "", map[string]any{"level": "debug"}); rec.Code != http.StatusForbidden {
		t.Fatalf("缺少 Token 的写操作应返回 403: got=%d", rec.Code)
	}
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{"level": "invalid"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("非法日志等级应返回 400: got=%d", rec.Code)
	}
}

func TestLoggingAPIOnlinePartialFailureAndFullUpdateSkipGet(t *testing.T) {
	root := t.TempDir()
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	dir1 := filepath.Join(root, "logs-base")
	dir2 := filepath.Join(root, "logs-full")

	initDoc := settings.NewDocument()
	initDoc.Logging = settings.LoggingSettings{
		Dir:           dir1,
		Level:         logging.LevelWarn,
		MaxSizeMB:     15,
		AutoClean:     true,
		RetentionDays: 10,
	}
	daemonWriter, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer daemonWriter.Close()
	savedInit, err := daemonWriter.Save(context.Background(), initDoc, "")
	if err != nil || savedInit.Snapshot == nil {
		t.Fatalf("写入初始配置失败: %v", err)
	}

	daemonLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLogMgr.Close()
	desktopLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	daemonClient := &loggingDaemonClient{
		cfg:      initDoc.Configuration,
		writer:   daemonWriter,
		snapshot: *savedInit.Snapshot,
		logMgr:   daemonLogMgr,
		getErr:   model.NewError(model.CodeIO, "模拟后台查询日志基线失败", nil),
	}
	svc := app.New(func() (app.Client, error) { return daemonClient, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatalf("连接模拟后台失败: %v", err)
	}

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 在线局部更新查基线失败必须直接报错，且绝不调用 UpdateLogging 拿本地旧快照覆盖后台。
	rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"level": "debug",
	})
	if rec.Code == http.StatusOK {
		t.Fatalf("在线局部更新查基线失败必须报错: got=%d body=%s", rec.Code, rec.Body.String())
	}
	if daemonClient.getCalls != 1 || daemonClient.setCalls != 0 {
		t.Fatalf("在线局部更新失败时 IPC 调用计数异常: getCalls=%d setCalls=%d", daemonClient.getCalls, daemonClient.setCalls)
	}
	if daemonLogMgr.EffectiveConfig().Level != logging.LevelWarn || daemonLogMgr.EffectiveConfig().Dir != dir1 {
		t.Fatalf("局部更新失败不应修改后台日志配置: %+v", daemonLogMgr.EffectiveConfig())
	}

	// 2. 提供完整 5 个字段的全量更新必须跳过多余的 LoggingState 查询（即使 getErr 仍在也应成功）。
	daemonClient.getCalls = 0
	daemonClient.setCalls = 0
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"dir":            dir2,
		"level":          "info",
		"max_size_mb":    25,
		"auto_clean":     false,
		"retention_days": 5,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("全量 5 字段更新应成功且不查 LoggingState: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if daemonClient.getCalls != 0 || daemonClient.setCalls != 1 {
		t.Fatalf("全量 5 字段更新不应额外查询 LoggingState: getCalls=%d setCalls=%d", daemonClient.getCalls, daemonClient.setCalls)
	}
	if daemonLogMgr.EffectiveConfig().Dir != dir2 || daemonLogMgr.EffectiveConfig().Level != logging.LevelInfo {
		t.Fatalf("全量更新未生效至后台: %+v", daemonLogMgr.EffectiveConfig())
	}
	if desktopLogMgr.EffectiveConfig().Dir != dir2 || desktopLogMgr.EffectiveConfig().Level != logging.LevelInfo {
		t.Fatalf("全量更新未生效至桌面端: %+v", desktopLogMgr.EffectiveConfig())
	}
}

func TestLoggingAPIOnlineReconfigureFailureStillRefreshesRevision(t *testing.T) {
	root := t.TempDir()
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	dir1 := filepath.Join(root, "logs-initial")
	dir2 := filepath.Join(root, "logs-desktop-conflict")
	// 预先将 dir2/desktop.log 创建为目录，使后台 displaykvmd.log 与 settings.json 成功落盘，
	// 但桌面端 desktop.log 热切换触发 EISDIR -> ErrUnsafePath（映射为 403 CodePermissionDenied），
	// 用于验证本地快照与 Revision 仍被及时刷新。
	if err := os.MkdirAll(filepath.Join(dir2, "desktop.log"), 0o700); err != nil {
		t.Fatal(err)
	}

	initDoc := settings.NewDocument()
	initDoc.Logging = settings.LoggingSettings{
		Dir:           dir1,
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	daemonWriter, err := store.OpenWriter(context.Background(), settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer daemonWriter.Close()
	savedInit, err := daemonWriter.Save(context.Background(), initDoc, "")
	if err != nil || savedInit.Snapshot == nil {
		t.Fatalf("写入初始配置失败: %v", err)
	}

	daemonLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLogMgr.Close()
	desktopLogMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	daemonClient := &loggingDaemonClient{
		cfg:      initDoc.Configuration,
		writer:   daemonWriter,
		snapshot: *savedInit.Snapshot,
		logMgr:   daemonLogMgr,
	}
	svc := app.New(func() (app.Client, error) { return daemonClient, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatalf("连接模拟后台失败: %v", err)
	}

	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 先读取初始 revision（触发首次加载并记录旧 documentRevision）。
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/logging", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("初始 GET /api/v1/logging 失败: %d %s", rec.Code, rec.Body.String())
	}
	var before struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}

	// 在线 PUT：后台落盘成功，但桌面端 desktop.log 碰撞目录触发 ErrUnsafePath -> 403 CodePermissionDenied。
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{
		"revision":       before.Revision,
		"dir":            dir2,
		"level":          "debug",
		"max_size_mb":    20,
		"auto_clean":     false,
		"retention_days": 5,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("桌面端热切换命中 ErrUnsafePath 应返回 403: got=%d body=%s", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Code != string(model.CodePermissionDenied) {
		t.Fatalf("桌面端热切换命中 ErrUnsafePath 应返回 permission_denied: got=%+v err=%v body=%s", errResp, err, rec.Body.String())
	}

	// 验证磁盘已落盘为 dir2，且 GET /api/v1/logging 返回的本地 revision 已推进（未重读前即已同步）。
	diskSnap, err := store.ReadFile(settingsPath)
	if err != nil || diskSnap.Document.Logging.Dir != dir2 {
		t.Fatalf("后台应已落盘新目录 dir2: doc=%+v err=%v", diskSnap.Document.Logging, err)
	}
	rec = doJSON(t, srv, http.MethodGet, "/api/v1/logging", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("失败后 GET /api/v1/logging 失败: %d %s", rec.Code, rec.Body.String())
	}
	var after struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.Revision <= before.Revision {
		t.Fatalf("后台落盘成功后即使桌面端 Reconfigure 失败，本地 revision 仍须刷新: before=%d after=%d", before.Revision, after.Revision)
	}

	// 释放模拟后台排他锁后直接写入桌面偏好，验证内存 documentRevision 与磁盘一致，不会触发 409 假版本冲突。
	if err := daemonWriter.Close(); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"revision": after.Revision,
		"theme":    "dark",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("后续写入桌面偏好不应触发假版本冲突: code=%d body=%s", rec.Code, rec.Body.String())
	}
	finalSnap, err := store.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if finalSnap.Document.Desktop.Theme != "dark" || finalSnap.Document.Logging.Dir != dir2 {
		t.Fatalf("后续偏好写入后配置不完整: desktop=%+v logging=%+v", finalSnap.Document.Desktop, finalSnap.Document.Logging)
	}
}

func TestLoggingAPISentinelErrorsAndOpenDirWhitelist(t *testing.T) {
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
	settingsPath := filepath.Join(root, "settings.json")
	validDir := filepath.Join(root, "logs-valid")
	initDoc := settings.NewDocument()
	initDoc.Logging = settings.LoggingSettings{
		Dir:           validDir,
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

	logMgr, err := logging.New(initDoc.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer logMgr.Close()
	dialogs := &dirDialogStub{}
	srv, err := api.NewServer(api.Options{
		Settings: &realFileStartupBackend{store: store, settingsPath: settingsPath},
		Dialogs:  dialogs,
		Logging:  logMgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 符号链接日志目录：PUT -> 403 permission_denied；open-dir -> 400 且零调用打开器。
	// 放入独立子测试，避免非 CI Windows 缺软链权限时连带跳过后续断言。
	t.Run("symlink_rejected", func(t *testing.T) {
		realTarget := filepath.Join(root, "sym-target")
		if err := os.MkdirAll(realTarget, 0o700); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(root, "logs-sym")
		if err := os.Symlink(realTarget, symDir); err != nil {
			// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
			if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
				(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
				t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
			}
			t.Fatalf("创建符号链接失败: %v", err)
		}
		rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{"dir": symDir})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("软链日志目录应返回 403: got=%d body=%s", rec.Code, rec.Body.String())
		}
		var errResp struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Code != string(model.CodePermissionDenied) {
			t.Fatalf("软链日志目录错误码应为 permission_denied: got=%+v", errResp)
		}
		symOpenRec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": symDir})
		if symOpenRec.Code != http.StatusBadRequest || dialogs.openDirCalls != 0 {
			t.Fatalf("软链目录应返回 400 且零调用打开器: code=%d calls=%d body=%s", symOpenRec.Code, dialogs.openDirCalls, symOpenRec.Body.String())
		}
	})

	// 2. 0777 弱权限日志目录 -> 403 permission_denied。
	// Windows 不使用 POSIX 0777 权限模型，仅在非 root Unix 上校验。
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		weakDir := filepath.Join(root, "logs-weak")
		if err := os.MkdirAll(weakDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(weakDir, 0o777); err != nil {
			t.Fatal(err)
		}
		rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{"dir": weakDir})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("0777 日志目录应返回 403: got=%d body=%s", rec.Code, rec.Body.String())
		}
		var errResp struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Code != string(model.CodePermissionDenied) {
			t.Fatalf("0777 日志目录错误码应为 permission_denied: got=%+v", errResp)
		}
	}

	// 3. 非法配置参数 -> 400 invalid_config。
	rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{"max_size_mb": 0})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法 max_size_mb 应返回 400: got=%d body=%s", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Code != string(model.CodeInvalidConfig) {
		t.Fatalf("非法 max_size_mb 错误码应为 invalid_config: got=%+v", errResp)
	}

	// 4. open-dir 拒绝 UNC 路径（含混合斜杠）与白名单外目录（均不调用 OpenDirectory）。
	for _, badUNC := range []string{`\\127.0.0.1\share\logs`, `\/192.0.2.1/share/logs`, `/\192.0.2.1/share/logs`, `//192.0.2.1/share/logs`} {
		uncRec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": badUNC})
		if uncRec.Code != http.StatusBadRequest || dialogs.openDirCalls != 0 {
			t.Fatalf("UNC 路径 %q 应返回 400 且零调用打开器: code=%d calls=%d body=%s", badUNC, uncRec.Code, dialogs.openDirCalls, uncRec.Body.String())
		}
	}
	otherDir := filepath.Join(root, "unrelated-dir")
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	otherRec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": otherDir})
	if otherRec.Code != http.StatusBadRequest || dialogs.openDirCalls != 0 {
		t.Fatalf("非白名单目录应返回 400 且零调用打开器: code=%d calls=%d body=%s", otherRec.Code, dialogs.openDirCalls, otherRec.Body.String())
	}
	okRec := doJSON(t, srv, http.MethodPost, "/api/v1/logging/open-dir", srv.Token(), map[string]any{"dir": validDir})
	if okRec.Code != http.StatusOK || dialogs.openDirCalls != 1 {
		t.Fatalf("当前生效目录应允许打开: code=%d calls=%d body=%s", okRec.Code, dialogs.openDirCalls, okRec.Body.String())
	}
}
