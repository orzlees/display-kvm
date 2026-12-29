package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/logging"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type sseReceivedEvent struct {
	Event string
	Data  string
}

func startRealSSESubscriber(t *testing.T, tsURL string) (<-chan sseReceivedEvent, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tsURL+"/api/v1/events", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("GET /api/v1/events status=%d", resp.StatusCode)
	}

	events := make(chan sseReceivedEvent, 64)
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		var curEvent, curData string
		signaledReady := false
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if curEvent != "" {
					if curEvent == "ready" && !signaledReady {
						signaledReady = true
						close(ready)
					}
					select {
					case events <- sseReceivedEvent{Event: curEvent, Data: curData}:
					case <-ctx.Done():
						return
					}
				}
				curEvent = ""
				curData = ""
				continue
			}
			if strings.HasPrefix(line, "event: ") {
				curEvent = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				curData = strings.TrimPrefix(line, "data: ")
			}
		}
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			t.Errorf("SSE scanner error: %v", err)
		}
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		cancel()
		<-done
		t.Fatal("SSE subscriber did not receive ready event in time")
	}

	cleanup := func() {
		cancel()
		<-done
	}
	return events, cleanup
}

func waitForHistorySaveEvent(t *testing.T, events <-chan sseReceivedEvent, wantRev uint64) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Event != "settings:history" {
				continue
			}
			var payload struct {
				Action   string `json:"action"`
				Revision uint64 `json:"revision"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
				t.Fatalf("invalid settings:history JSON %q: %v", ev.Data, err)
			}
			if payload.Action == "save" && payload.Revision == wantRev {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for settings:history save event with revision=%d", wantRev)
		}
	}
}

func doHTTPJSON(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = strings.NewReader(string(raw))
	} else {
		rdr = strings.NewReader("")
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-DisplayKVM-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, data
}

// TestWave1SettingsSaveExitsBroadcastHistoryAndHotkeysRevision 通过真实 httptest.Server + SSE 流
// 核验全部 4 处保存出口均写出一致 revision 并随后广播 settings:history {action:"save", revision}，
// 且 GET/PUT /api/v1/hotkeys 正确透出 revision。
func TestWave1SettingsSaveExitsBroadcastHistoryAndHotkeysRevision(t *testing.T) {
	sb := newFakeSettingsBackend()
	cfgPath := filepath.Join(t.TempDir(), "settings.json")
	initDoc := settings.NewDocument()
	initDoc.Configuration.Displays = []model.Display{{ID: "d1", Name: "Main"}}
	initDoc.Configuration.InputSchemes = []model.InputScheme{{ID: "hdmi1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}}
	initDoc.Configuration.Targets = []model.Target{{ID: "mac", Name: "Mac", Inputs: []model.TargetInput{{DisplayID: "d1", SchemeID: "hdmi1"}}}}
	initDoc.Configuration.Groups = []model.Group{{ID: "desk", Name: "Desk", DisplayIDs: []model.DisplayID{"d1"}}}
	sb.state.ConfigPath = cfgPath
	sb.state.ProfileExists = true
	sb.documents[cfgPath] = settings.Snapshot{
		Path:     cfgPath,
		Revision: "rev-0",
		Document: initDoc,
	}
	srv, err := api.NewServer(api.Options{
		Settings: sb,
		Host:     &fakeHost{},
		Hotkeys:  &fakeHotkeys{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	events, stopSSE := startRealSSESubscriber(t, ts.URL)
	defer stopSSE()
	token := srv.Token()

	// 1. PUT /api/v1/settings
	resp, body := doHTTPJSON(t, http.MethodPut, ts.URL+"/api/v1/settings", token, map[string]any{
		"theme": "dark",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings status=%d body=%s", resp.StatusCode, string(body))
	}
	var settingsResp struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &settingsResp); err != nil || settingsResp.Revision == 0 {
		t.Fatalf("unexpected settings response=%s err=%v", string(body), err)
	}
	waitForHistorySaveEvent(t, events, settingsResp.Revision)

	// 2. PUT /api/v1/settings/runtime
	resp, body = doHTTPJSON(t, http.MethodPut, ts.URL+"/api/v1/settings/runtime", token, map[string]any{
		"tool_path": "",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings/runtime status=%d body=%s", resp.StatusCode, string(body))
	}
	var runtimeResp struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &runtimeResp); err != nil || runtimeResp.Revision <= settingsResp.Revision {
		t.Fatalf("unexpected runtime response=%s prevRev=%d", string(body), settingsResp.Revision)
	}
	waitForHistorySaveEvent(t, events, runtimeResp.Revision)

	// 3. PUT /api/v1/logging
	resp, body = doHTTPJSON(t, http.MethodPut, ts.URL+"/api/v1/logging", token, map[string]any{
		"auto_clean":     true,
		"level":          "debug",
		"retention_days": 7,
		"max_size_mb":    10,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/logging status=%d body=%s", resp.StatusCode, string(body))
	}
	var loggingResp struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &loggingResp); err != nil || loggingResp.Revision <= runtimeResp.Revision {
		t.Fatalf("unexpected logging response=%s prevRev=%d", string(body), runtimeResp.Revision)
	}
	waitForHistorySaveEvent(t, events, loggingResp.Revision)

	// 4. GET /api/v1/hotkeys & PUT /api/v1/hotkeys
	resp, body = doHTTPJSON(t, http.MethodGet, ts.URL+"/api/v1/hotkeys", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/hotkeys status=%d body=%s", resp.StatusCode, string(body))
	}
	var hkGetResp struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &hkGetResp); err != nil || hkGetResp.Revision != loggingResp.Revision {
		t.Fatalf("GET /api/v1/hotkeys revision=%d want=%d body=%s", hkGetResp.Revision, loggingResp.Revision, string(body))
	}

	resp, body = doHTTPJSON(t, http.MethodPut, ts.URL+"/api/v1/hotkeys", token, map[string]any{
		"hotkeys": []settings.HotkeyBinding{
			{
				ID:          "hk-1",
				Enabled:     true,
				Accelerator: "Cmd+Shift+1",
				Action:      model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
			},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/hotkeys status=%d body=%s", resp.StatusCode, string(body))
	}
	var hkPutResp struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(body, &hkPutResp); err != nil || hkPutResp.Revision <= loggingResp.Revision {
		t.Fatalf("PUT /api/v1/hotkeys revision=%d prev=%d body=%s", hkPutResp.Revision, loggingResp.Revision, string(body))
	}
	// 同时验证 desktop:hotkeys 与 settings:history 均在 PUT 写响应后正常广播且载荷正确。
	var gotHotkeysEvent, gotHistoryEvent bool
	hkDeadline := time.After(3 * time.Second)
	for !gotHotkeysEvent || !gotHistoryEvent {
		select {
		case ev := <-events:
			switch ev.Event {
			case "desktop:hotkeys":
				var statuses []api.HotkeyStatus
				if err := json.Unmarshal([]byte(ev.Data), &statuses); err != nil {
					t.Fatalf("invalid desktop:hotkeys JSON %q: %v", ev.Data, err)
				}
				if len(statuses) == 1 && statuses[0].ID == "hk-1" && statuses[0].Accelerator == "Cmd+Shift+1" {
					gotHotkeysEvent = true
				}
			case "settings:history":
				var payload struct {
					Action   string `json:"action"`
					Revision uint64 `json:"revision"`
				}
				if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
					t.Fatalf("invalid settings:history JSON %q: %v", ev.Data, err)
				}
				if payload.Action == "save" && payload.Revision == hkPutResp.Revision {
					gotHistoryEvent = true
				}
			}
		case <-hkDeadline:
			t.Fatalf("timed out waiting for PUT /api/v1/hotkeys SSE events: gotHotkeys=%v gotHistory=%v", gotHotkeysEvent, gotHistoryEvent)
		}
	}
}

type failingListAfterUndoClient struct {
	*historyDaemonClient
	failHistoryList bool
	mu              sync.Mutex
}

func (c *failingListAfterUndoClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	failList := c.failHistoryList
	c.mu.Unlock()
	if req.Action == model.ManagementHistoryList && failList {
		return model.ManagementResponse{}, model.NewError(model.CodeIO, "simulated history refresh failure", errors.New("disk busy"))
	}
	res, err := c.historyDaemonClient.Management(ctx, req)
	if req.Action == model.ManagementHistoryUndo && err == nil {
		c.mu.Lock()
		c.failHistoryList = true
		c.mu.Unlock()
	}
	return res, err
}

// TestWave1HistoryRollbackRefreshFailureNeverSerializesNullItems 验证回退成功后刷新历史列表失败时，
// HTTP 200 响应 JSON 中的 items 严格序列化为空数组 [] 而非 null，并附带兼容字段 history_refresh_warning。
func TestWave1HistoryRollbackRefreshFailureNeverSerializesNullItems(t *testing.T) {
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

	cfgPath := filepath.Join(root, "settings.json")
	logDir := filepath.Join(root, "logs")
	doc1 := settings.NewDocument()
	doc1.Desktop.Theme = "light"
	doc1.Logging = settings.LoggingSettings{Dir: logDir, Level: logging.LevelWarn, MaxSizeMB: 10, AutoClean: true, RetentionDays: 7}
	doc2 := doc1
	doc2.Desktop.Theme = "dark"

	writer, err := store.OpenWriter(ctx, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Save(ctx, doc1, ""); err != nil {
		t.Fatalf("save doc1: %v", err)
	}
	if _, recorded, err := histStore.Record(ctx, cfgPath, doc1, doc2, "desktop", 20); err != nil || !recorded {
		t.Fatalf("record history: recorded=%v err=%v", recorded, err)
	}
	snap1, err := writer.Read()
	if err != nil {
		t.Fatal(err)
	}
	saved2, err := writer.Save(ctx, doc2, snap1.Revision)
	if err != nil || saved2.Snapshot == nil {
		t.Fatalf("save doc2: %v", err)
	}

	daemonLogMgr, err := logging.New(doc2.Logging.ToLoggingConfig("displaykvmd"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLogMgr.Close()
	desktopLogMgr, err := logging.New(doc2.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	baseClient := &historyDaemonClient{
		gen:          "gen-1",
		writer:       writer,
		snapshot:     *saved2.Snapshot,
		historyStore: histStore,
		logMgr:       daemonLogMgr,
	}
	client := &failingListAfterUndoClient{historyDaemonClient: baseClient}

	svc := app.New(func() (app.Client, error) { return client, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     &realFileStartupBackend{store: store, settingsPath: cfgPath},
		Host:         &historyHostStub{},
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	if strings.Contains(raw, `"items":null`) {
		t.Fatalf("history rollback response MUST NOT serialize items as null: %s", raw)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	items, ok := parsed["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("expected items to be non-nil empty JSON array [], got %T %v", parsed["items"], parsed["items"])
	}
	warning, _ := parsed["history_refresh_warning"].(string)
	if strings.TrimSpace(warning) == "" {
		t.Fatalf("expected non-empty history_refresh_warning when refresh fails, body=%s", raw)
	}
}

type corruptHistoryOnSetThemeHost struct {
	*historyHostStub
	historyDir string
	corrupted  bool
}

func (h *corruptHistoryOnSetThemeHost) SetTheme(theme string) error {
	if !h.corrupted && h.historyDir != "" {
		h.corrupted = true
		_ = os.RemoveAll(h.historyDir)
		_ = os.WriteFile(h.historyDir, []byte("not-a-dir"), 0o600)
	}
	return h.historyHostStub.SetTheme(theme)
}

// TestWave1OfflineHistoryRollbackRefreshFailureNeverSerializesNullItems 验证离线回退落盘成功后
// 刷新本地历史列表失败（viewErr != nil）时，HTTP 200 响应 JSON 中的 items 严格序列化为空数组 []
// 而非 null，并附带非空 history_refresh_warning 且磁盘配置已正确回退。
func TestWave1OfflineHistoryRollbackRefreshFailureNeverSerializesNullItems(t *testing.T) {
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
	histDir := filepath.Join(root, "history")
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: histDir})
	if err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(root, "settings.json")
	logDir := filepath.Join(root, "logs")
	doc1 := settings.NewDocument()
	doc1.Desktop.Theme = "light"
	doc1.Logging = settings.LoggingSettings{Dir: logDir, Level: logging.LevelWarn, MaxSizeMB: 10, AutoClean: true, RetentionDays: 7}
	doc2 := doc1
	doc2.Desktop.Theme = "dark"

	writer, err := store.OpenWriter(ctx, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Save(ctx, doc1, ""); err != nil {
		writer.Close()
		t.Fatalf("save doc1: %v", err)
	}
	if _, recorded, err := histStore.Record(ctx, cfgPath, doc1, doc2, "desktop", 20); err != nil || !recorded {
		writer.Close()
		t.Fatalf("record history: recorded=%v err=%v", recorded, err)
	}
	snap1, err := writer.Read()
	if err != nil {
		writer.Close()
		t.Fatal(err)
	}
	if _, err := writer.Save(ctx, doc2, snap1.Revision); err != nil {
		writer.Close()
		t.Fatalf("save doc2: %v", err)
	}
	writer.Close()

	desktopLogMgr, err := logging.New(doc2.Logging.ToLoggingConfig("desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktopLogMgr.Close()

	hostStub := &corruptHistoryOnSetThemeHost{
		historyHostStub: &historyHostStub{},
		historyDir:      histDir,
	}
	srv, err := api.NewServer(api.Options{
		Settings:     &realFileStartupBackend{store: store, settingsPath: cfgPath},
		Host:         hostStub,
		Logging:      desktopLogMgr,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", srv.Token(), map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("offline undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	if strings.Contains(raw, `"items":null`) {
		t.Fatalf("offline history rollback response MUST NOT serialize items as null: %s", raw)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if connected, ok := parsed["daemon_connected"].(bool); !ok || connected {
		t.Fatalf("expected daemon_connected=false, got %v", parsed["daemon_connected"])
	}
	if changed, ok := parsed["changed"].(bool); !ok || !changed {
		t.Fatalf("expected changed=true, got %v", parsed["changed"])
	}
	items, ok := parsed["items"].([]any)
	if !ok || len(items) != 0 {
		t.Fatalf("expected items to be non-nil empty JSON array [], got %T %v", parsed["items"], parsed["items"])
	}
	warning, _ := parsed["history_refresh_warning"].(string)
	if strings.TrimSpace(warning) == "" {
		t.Fatalf("expected non-empty history_refresh_warning when offline refresh fails, body=%s", raw)
	}
	// 核实磁盘已真实回退为 doc1（light）
	diskSnap, err := store.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read rolled back settings: %v", err)
	}
	if diskSnap.Document.Desktop.Theme != "light" {
		t.Fatalf("expected rolled back theme=light on disk, got %q", diskSnap.Document.Desktop.Theme)
	}
}

// TestWave1ConcurrentSettingsPutAndHistoryUndoRaceFree 验证并发 PUT /api/v1/settings 与
// POST /api/v1/settings/history/undo 在 -race 下零数据竞态且保留 GET /api/v1/overview 兼容路由。
func TestWave1ConcurrentSettingsPutAndHistoryUndoRaceFree(t *testing.T) {
	srv, _, _, _, _, _ := newTestServer(t)
	token := srv.Token()

	// 兼容路由 /api/v1/overview 返回 200 OK
	overviewRec := doJSON(t, srv, http.MethodGet, "/api/v1/overview", "", nil)
	if overviewRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/overview status=%d body=%s", overviewRec.Code, overviewRec.Body.String())
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		theme := "dark"
		if i%2 == 1 {
			theme = "light"
		}
		wg.Add(2)
		go func(th string) {
			defer wg.Done()
			_ = doJSON(t, srv, http.MethodPut, "/api/v1/settings", token, map[string]any{"theme": th})
		}(theme)
		go func() {
			defer wg.Done()
			_ = doJSON(t, srv, http.MethodPost, "/api/v1/settings/history/undo", token, map[string]any{})
		}()
	}
	wg.Wait()
}
