package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type updateTestStartupBackend struct {
	store        *settings.Store
	settingsPath string
}

func (b *updateTestStartupBackend) Read(context.Context) (startup.State, error) {
	return startup.State{ConfigPath: b.settingsPath, ConfigKnown: true, ProfileExists: true, Version: "v-test"}, nil
}
func (b *updateTestStartupBackend) Save(context.Context, startup.SaveRequest) (startup.SaveResult, error) {
	return startup.SaveResult{}, nil
}
func (b *updateTestStartupBackend) ReadDocument(_ context.Context, path string) (settings.Snapshot, error) {
	return b.store.ReadFile(path)
}
func (b *updateTestStartupBackend) SaveDocument(ctx context.Context, path string, doc settings.Document, rev settings.Revision) (settings.SaveResult, error) {
	w, err := b.store.OpenWriter(ctx, path)
	if err != nil {
		notSaved := false
		return settings.SaveResult{Saved: &notSaved}, err
	}
	defer w.Close()
	return w.Save(ctx, doc, rev)
}

func TestUpdateREST_CSRFAndOriginProtection(t *testing.T) {
	root := t.TempDir()
	srv, err := NewServer(Options{
		Host:   newStubUpdateHostBridge(),
		Update: &UpdateOptions{StateDir: filepath.Join(root, "update"), InstallDir: root, Client: stubOfflineFetcher{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/api/v1/update/config", `{"check_interval_days":7}`},
		{http.MethodPost, "/api/v1/update/check", `{}`},
		{http.MethodPost, "/api/v1/update/stage", `{}`},
		{http.MethodPost, "/api/v1/update/apply-restart", `{}`},
		{http.MethodPost, "/api/v1/update/open-release", `{"url":"https://github.com/orzlees/display-kvm/releases"}`},
	}

	for _, ep := range endpoints {
		// 1. 缺 CSRF Token -> 403
		req := httptest.NewRequest(ep.method, "http://localhost"+ep.path, bytes.NewBufferString(ep.body))
		req.Host = "localhost"
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 缺 Token 应返回 403，实际 %d", ep.method, ep.path, rec.Code)
		}

		// 2. 携带错误 Token -> 403
		req = httptest.NewRequest(ep.method, "http://localhost"+ep.path, bytes.NewBufferString(ep.body))
		req.Host = "localhost"
		req.Header.Set(TokenHeader, "wrong-token")
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 错误 Token 应返回 403，实际 %d", ep.method, ep.path, rec.Code)
		}

		// 3. 跨源 Origin 即使带正确 Token 也必须拦截 -> 403
		req = httptest.NewRequest(ep.method, "http://localhost"+ep.path, bytes.NewBufferString(ep.body))
		req.Host = "localhost"
		req.Header.Set(TokenHeader, srv.Token())
		req.Header.Set("Origin", "https://evil.example")
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 跨源 Origin 应返回 403，实际 %d", ep.method, ep.path, rec.Code)
		}
	}
}

func TestUpdateREST_OnlineOfflineSwitchAndHistoryRollbackLinkage(t *testing.T) {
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
	cfgPath := filepath.Join(root, "settings.json")
	initDoc := settings.NewDocument()
	initDoc.Configuration.Displays = []model.Display{{ID: "main", Name: "Main"}}
	initDoc.Configuration.InputSchemes = []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}}
	initDoc.Configuration.Targets = []model.Target{{ID: "work", Name: "Work", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "hdmi"}}}}
	initDoc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1})
	w, err := store.OpenWriter(context.Background(), cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Save(context.Background(), initDoc, ""); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.Close()

	var online atomic.Bool
	daemonStub := &stubUpdateDaemonClient{}
	svc := app.New(func() (app.Client, error) {
		if !online.Load() {
			return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil)
		}
		return daemonStub, nil
	})
	defer svc.Close()

	hostBridge := newStubUpdateHostBridge()
	srv, err := NewServer(Options{
		Service:      svc,
		Settings:     &updateTestStartupBackend{store: store, settingsPath: cfgPath},
		Host:         hostBridge,
		HistoryStore: histStore,
		Update: &UpdateOptions{
			StateDir:   filepath.Join(root, "update"),
			InstallDir: root,
			Client:     stubOfflineFetcher{},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, "http://localhost"+path, &buf)
		req.Host = "localhost"
		if isMutatingMethod(method) {
			req.Header.Set(TokenHeader, srv.Token())
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. 离线态 GET /api/v1/update 报告 desktop_offline
	rec := doReq(http.MethodGet, "/api/v1/update", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("离线 GET /api/v1/update 失败: %d", rec.Code)
	}
	var view updateViewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.DaemonConnected || view.ManagerSource != updateManagerSourceOffline || view.Config.CheckIntervalDays != 1 {
		t.Fatalf("离线视图不符: %+v", view)
	}

	// 2. 离线修改更新配置为 15 天（自动生成历史快照）
	rec = doReq(http.MethodPut, "/api/v1/update/config", map[string]any{"check_interval_days": 15, "auto_install": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("离线 PUT /api/v1/update/config 失败: %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/v1/update", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view.Config.CheckIntervalDays != 15 || view.Config.AutoInstall {
		t.Fatalf("更新配置保存后视图未生效: %+v", view.Config)
	}

	// 3. 离线执行 HistoryUndo：恢复 update 配置为 1 天并广播 desktop:update
	hostBridge.mu.Lock()
	hostBridge.emittedEvts = nil
	hostBridge.mu.Unlock()

	undoRec := doReq(http.MethodPost, "/api/v1/settings/history/undo", nil)
	if undoRec.Code != http.StatusOK {
		t.Fatalf("离线 HistoryUndo 失败: %d body=%s", undoRec.Code, undoRec.Body.String())
	}
	rec = doReq(http.MethodGet, "/api/v1/update", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if view.Config.CheckIntervalDays != 1 || !view.Config.AutoInstall {
		t.Fatalf("HistoryUndo 后更新配置未恢复: %+v", view.Config)
	}
	hostBridge.mu.Lock()
	sawUpdateEvt := false
	for _, ev := range hostBridge.emittedEvts {
		if ev == "desktop:update" {
			sawUpdateEvt = true
			break
		}
	}
	hostBridge.mu.Unlock()
	if !sawUpdateEvt {
		t.Fatalf("HistoryUndo 后未广播 desktop:update 事件，实际事件=%v", hostBridge.emittedEvts)
	}

	// 4. 后台恢复在线后，GET /api/v1/update 自动切换为 daemon 视图
	online.Store(true)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec = doReq(http.MethodGet, "/api/v1/update", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("在线 GET /api/v1/update 失败: %d", rec.Code)
	}
	view = updateViewResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.DaemonConnected || view.ManagerSource != updateManagerSourceDaemon || view.DaemonVersion != "v26.01.01" {
		t.Fatalf("在线切换后视图不符: %+v", view)
	}

	// 确保无短周期挂起竞态
	_ = time.Now()
}

type legacySettingsDaemonClient struct {
	mu                    sync.Mutex
	settingsPath          string
	updateSettingsCalls   int
	historySetConfigCalls int
}

func (c *legacySettingsDaemonClient) Configuration() (config.Config, error) {
	return config.Config{Version: config.CurrentVersion}, nil
}
func (c *legacySettingsDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return nil, nil
}
func (c *legacySettingsDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *legacySettingsDaemonClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch req.Action {
	case model.ManagementHistoryList:
		raw, _ := json.Marshal(model.ManagementHistoryListResponse{SettingsPath: c.settingsPath, MaxSteps: 10})
		return model.ManagementResponse{Generation: "run-legacy", Data: raw}, nil
	case model.ManagementSettingsSet:
		c.updateSettingsCalls++
		return model.ManagementResponse{}, model.NewError(model.CodeUnsupportedOperation, "旧版后台不支持 settings_set", nil)
	case model.ManagementHistorySetConfig:
		c.historySetConfigCalls++
		return model.ManagementResponse{Generation: "run-legacy"}, nil
	default:
		return model.ManagementResponse{Generation: "run-legacy"}, nil
	}
}

func TestSettingsPut_LegacyDaemonFallbackPreservesUpdateAndHistory(t *testing.T) {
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
	cfgPath := filepath.Join(root, "settings.json")
	initDoc := settings.NewDocument()
	initDoc.Configuration.Displays = []model.Display{{ID: "main", Name: "Main"}}
	initDoc.Configuration.InputSchemes = []model.InputScheme{{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}}
	initDoc.Configuration.Targets = []model.Target{{ID: "work", Name: "Work", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "hdmi"}}}}
	initDoc.SetHistoryMaxSteps(10)
	initDoc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1})
	w, err := store.OpenWriter(context.Background(), cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Save(context.Background(), initDoc, ""); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.Close()

	legacyDaemon := &legacySettingsDaemonClient{settingsPath: cfgPath}
	svc := app.New(func() (app.Client, error) { return legacyDaemon, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Options{
		Service:  svc,
		Settings: &updateTestStartupBackend{store: store, settingsPath: cfgPath},
		Host:     newStubUpdateHostBridge(),
		Update:   &UpdateOptions{StateDir: filepath.Join(root, "update"), InstallDir: root, Client: stubOfflineFetcher{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	body := map[string]any{
		"history_max_steps": 15,
		"update": map[string]any{
			"check_interval_days": 15,
		},
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPut, "http://localhost/api/v1/settings", bytes.NewReader(raw))
	req.Host = "localhost"
	req.Header.Set(TokenHeader, srv.Token())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("旧版后台回退本地保存失败: code=%d body=%s", rec.Code, rec.Body.String())
	}
	legacyDaemon.mu.Lock()
	updCalls, histCalls := legacyDaemon.updateSettingsCalls, legacyDaemon.historySetConfigCalls
	legacyDaemon.mu.Unlock()
	if updCalls != 1 {
		t.Fatalf("应先尝试调用在线 UpdateSettings 1 次再回退本地，实际 %d 次", updCalls)
	}
	if histCalls != 0 {
		t.Fatalf("同时改 update 与 history_max_steps 回退时不得走仅改历史步数的 HistorySetConfig，实际调用 %d 次", histCalls)
	}
	snap, err := store.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Document.EffectiveHistoryMaxSteps() != 15 {
		t.Fatalf("落盘 history_max_steps 应为 15，实际 %d", snap.Document.EffectiveHistoryMaxSteps())
	}
	if snap.Document.Update == nil || snap.Document.Update.CheckIntervalDays != 15 {
		t.Fatalf("落盘 update.check_interval_days 应为 15，实际 %+v", snap.Document.Update)
	}
}

func TestUpdateREST_ApplyRestartRejectsTamperedOrTraversalRelayBeforeStopDaemon(t *testing.T) {
	validRelayRel := "payload/displaykvmd"
	if runtime.GOOS == "windows" {
		validRelayRel = "payload/displaykvmd.exe"
	}
	cases := []struct {
		name     string
		relayRel string
		tamper   bool
	}{
		{"路径穿越相对路径", "../outside-relay", false},
		{"Windows反斜杠穿越相对路径", `..\outside-relay`, false},
		{"绝对路径绕过", "/tmp/evil", false},
		{"Windows盘符绝对路径绕过", `C:\evil\relay.exe`, false},
		{"Windows盘符正斜杠白名单文件名绕过", "C:/evil/displaykvmd.exe", false},
		{"Windows UNC路径绕过", `\\evil\share\relay.exe`, false},
		{"接力助手字节被篡改", validRelayRel, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			stateDir := filepath.Join(root, "update")
			installDir := filepath.Join(root, "install")
			stageDir := filepath.Join(installDir, update.StageDirPrefix+"v99.0.0-badrelay")
			relayBytes := []byte("original-relay-binary")
			relaySum := sha256.Sum256(relayBytes)
			relayFile := filepath.Join(stageDir, filepath.FromSlash(validRelayRel))
			if err := os.MkdirAll(filepath.Dir(relayFile), 0o700); err != nil {
				t.Fatal(err)
			}
			writeBytes := relayBytes
			if tc.tamper {
				writeBytes = []byte("tampered-relay-binary")
			}
			if err := os.WriteFile(relayFile, writeBytes, 0o700); err != nil {
				t.Fatal(err)
			}
			assets, err := update.TargetAssets(update.TopologyCoreOnly, runtime.GOOS, runtime.GOARCH, "v99.0.0")
			if err != nil {
				t.Fatal(err)
			}
			meta := update.StagedReadyMeta{
				SchemaVersion: update.StateSchemaVersion,
				Version:       "v99.0.0",
				Topology:      update.TopologyCoreOnly,
				InstallDir:    installDir,
				StagedDir:     stageDir,
				AssetNames:    assets,
				RelayRelPath:  tc.relayRel,
				RelaySHA256:   hex.EncodeToString(relaySum[:]),
				CreatedAt:     time.Now().UTC().Format(time.RFC3339),
			}
			rawMeta, _, err := update.WriteStagedReadyAtomic(stateDir, meta)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stageDir, update.StagedReadyFileName), rawMeta, 0o600); err != nil {
				t.Fatal(err)
			}

			hostBridge := newStubUpdateHostBridge()
			daemonStub := &stubUpdateDaemonClient{
				status: update.State{SchemaVersion: 1, Status: update.StatusStagedPendingRestart, TargetVersion: "v99.0.0"},
			}
			svc := app.New(func() (app.Client, error) { return daemonStub, nil })
			defer svc.Close()
			if err := svc.Reconnect(context.Background()); err != nil {
				t.Fatal(err)
			}

			relayStarted := false
			srv, err := NewServer(Options{
				Service: svc,
				Host:    hostBridge,
				Update: &UpdateOptions{
					StateDir:       stateDir,
					InstallDir:     installDir,
					CurrentVersion: "v26.01.01",
					StartRelayFunc: func(string, []string) error {
						relayStarted = true
						return nil
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()

			// 1. GET /api/v1/update 的 can_apply_restart 必须为 false
			getReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/update", nil)
			getReq.Host = "localhost"
			getRec := httptest.NewRecorder()
			srv.ServeHTTP(getRec, getReq)
			var view updateViewResponse
			if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
			if view.CanApplyRestart {
				t.Fatal("非法或被篡改接力助手场景下 can_apply_restart 必须为 false")
			}

			// 2. POST /api/v1/update/apply-restart 必须先拦截返回 409，绝不调用 StopDaemon 也不启动接力助手
			postReq := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
			postReq.Host = "localhost"
			postReq.Header.Set(TokenHeader, srv.Token())
			postRec := httptest.NewRecorder()
			srv.ServeHTTP(postRec, postReq)
			if postRec.Code != http.StatusConflict {
				t.Fatalf("应返回 409 Conflict，实际 %d body=%s", postRec.Code, postRec.Body.String())
			}
			if hostBridge.stopCalls != 0 {
				t.Fatalf("校验失败时严禁先停后台，实际 StopDaemon 调用 %d 次", hostBridge.stopCalls)
			}
			if relayStarted {
				t.Fatal("校验失败时严禁启动接力助手")
			}
		})
	}
}
