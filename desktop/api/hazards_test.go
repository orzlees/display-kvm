package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

type capturedLogRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

type memoryLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []capturedLogRecord
}

func newMemoryLogHandler(min slog.Level) *memoryLogHandler {
	return &memoryLogHandler{min: min}
}

func (h *memoryLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.min
}

func (h *memoryLogHandler) Handle(_ context.Context, rec slog.Record) error {
	attrs := make(map[string]any)
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedLogRecord{
		Level:   rec.Level,
		Message: rec.Message,
		Attrs:   attrs,
	})
	h.mu.Unlock()
	return nil
}

func (h *memoryLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *memoryLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *memoryLogHandler) snapshot() []capturedLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]capturedLogRecord, len(h.records))
	copy(out, h.records)
	return out
}

func installMemoryLogger(t *testing.T, min slog.Level) *memoryLogHandler {
	t.Helper()
	h := newMemoryLogHandler(min)
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

type blockingStartupBackend struct {
	mu           sync.Mutex
	state        startup.State
	doc          settings.Document
	docPath      string
	docRev       settings.Revision
	readErr      error
	saveEntered  chan struct{}
	saveRelease  chan struct{}
	saveOnce     sync.Once
	saveResult   startup.SaveResult
	saveErr      error
}

func (b *blockingStartupBackend) Read(context.Context) (startup.State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, b.readErr
}

func (b *blockingStartupBackend) Save(ctx context.Context, _ startup.SaveRequest) (startup.SaveResult, error) {
	if b.saveEntered != nil {
		b.saveOnce.Do(func() { close(b.saveEntered) })
	}
	if b.saveRelease != nil {
		select {
		case <-b.saveRelease:
		case <-ctx.Done():
			return startup.SaveResult{}, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.saveResult, b.saveErr
}

func (b *blockingStartupBackend) ReadDocument(_ context.Context, path string) (settings.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return settings.Snapshot{
		Path:     path,
		Document: b.doc,
		Revision: b.docRev,
	}, nil
}

func (b *blockingStartupBackend) SaveDocument(_ context.Context, path string, doc settings.Document, _ settings.Revision) (settings.SaveResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.doc = doc
	b.docPath = path
	b.docRev = "rev-next"
	saved := true
	snap := settings.Snapshot{Path: path, Document: doc, Revision: b.docRev}
	return settings.SaveResult{Saved: &saved, Snapshot: &snap}, nil
}

type blockingDialogBridge struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	path    string
}

func (d *blockingDialogBridge) PickFile(ctx context.Context, _ string) (string, bool, error) {
	if d.entered != nil {
		d.once.Do(func() { close(d.entered) })
	}
	if d.release != nil {
		select {
		case <-d.release:
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}
	return d.path, d.path == "", nil
}

func (d *blockingDialogBridge) SaveFile(context.Context, string) (string, bool, error) {
	return "", true, nil
}

type failingHostBridge struct {
	setThemeErr error
}

func (h *failingHostBridge) SetTheme(string) error              { return h.setThemeErr }
func (h *failingHostBridge) EmitEvent(string, any)              {}
func (h *failingHostBridge) StartDaemon(context.Context) error  { return nil }
func (h *failingHostBridge) StopDaemon(context.Context) (bool, error) { return true, nil }

// TestSettingsLockFreeIOErrorPropagationAndTokenRedaction 回归验证隐患 1：
// 1. 阻塞型 Save 与 PickFile 在锁外执行，期间并发读 GET /api/v1/bootstrap、/hotkeys、/settings/runtime 不被 m.mu 阻塞；
// 2. HostBridge.SetTheme 与 Backend.Read 错误不被静默吞掉，透出错误码并记录 slog.Warn；
// 3. 令牌校验失败日志绝不泄露明文 srv.Token()。
func TestSettingsLockFreeIOErrorPropagationAndTokenRedaction(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	logs := installMemoryLogger(t, slog.LevelDebug)

	doc := settings.NewDocument()
	backend := &blockingStartupBackend{
		state: startup.State{
			ConfigPath:    settingsPath,
			ConfigKnown:   true,
			ProfileExists: true,
			Service:       startup.LoginState{Supported: true, Known: true, Enabled: false},
			Desktop:       startup.LoginState{Supported: true, Known: true, Enabled: false},
			Version:       "v1",
		},
		doc:         doc,
		docPath:     settingsPath,
		docRev:      "rev-1",
		saveEntered: make(chan struct{}),
		saveRelease: make(chan struct{}),
		saveResult: startup.SaveResult{
			Desktop: startup.Outcome{Attempted: true, Succeeded: true},
		},
	}
	dialogs := &blockingDialogBridge{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		path:    settingsPath,
	}
	hostBridge := &failingHostBridge{}
	svc := app.New(nil)
	t.Cleanup(svc.Close)

	srv, err := NewServer(Options{
		Service:  svc,
		Settings: backend,
		Dialogs:  dialogs,
		Host:     hostBridge,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	doReq := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set(TokenHeader, token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 先初始化加载一次设置状态。
	if rec := doReq(http.MethodGet, "/api/v1/settings", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings 失败: %d %s", rec.Code, rec.Body.String())
	}

	// 1a. PUT /api/v1/settings 在 backend.Save 阻塞期间，并发读接口必须即时返回而不被 m.mu 阻塞。
	putDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		putDone <- doReq(http.MethodPut, "/api/v1/settings", `{"desktop_enabled":true}`, srv.Token())
	}()
	select {
	case <-backend.saveEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("PUT /api/v1/settings 未进入 backend.Save")
	}

	for _, readPath := range []string{"/api/v1/bootstrap", "/api/v1/hotkeys", "/api/v1/settings/runtime"} {
		readDone := make(chan int, 1)
		go func(p string) {
			readDone <- doReq(http.MethodGet, p, "", "").Code
		}(readPath)
		select {
		case code := <-readDone:
			if code != http.StatusOK {
				t.Fatalf("backend.Save 阻塞期间并发读 %s 返回非 200: %d", readPath, code)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("backend.Save 阻塞期间并发读 %s 被 settingsModule.mu 阻塞", readPath)
		}
	}
	close(backend.saveRelease)
	if rec := <-putDone; rec.Code != http.StatusOK {
		t.Fatalf("释放 backend.Save 后 PUT /api/v1/settings 应成功: %d %s", rec.Code, rec.Body.String())
	}

	// 1b. POST /api/v1/settings/profile/open 在 PickFile 弹窗阻塞期间，并发读接口同样不被 m.mu 阻塞。
	openDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		openDone <- doReq(http.MethodPost, "/api/v1/settings/profile/open", `{}`, srv.Token())
	}()
	select {
	case <-dialogs.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("POST /api/v1/settings/profile/open 未进入 PickFile")
	}
	readDone := make(chan int, 1)
	go func() {
		readDone <- doReq(http.MethodGet, "/api/v1/settings/runtime", "", "").Code
	}()
	select {
	case code := <-readDone:
		if code != http.StatusOK {
			t.Fatalf("PickFile 阻塞期间并发读 /api/v1/settings/runtime 失败: %d", code)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("PickFile 阻塞期间并发读被 settingsModule.mu 阻塞")
	}
	close(dialogs.release)
	if rec := <-openDone; rec.Code != http.StatusOK {
		t.Fatalf("释放 PickFile 后 profile/open 应成功: %d %s", rec.Code, rec.Body.String())
	}

	// 2. HostBridge.SetTheme 错误不得被静默吞掉：纯偏好变更必须返回 500；伴随自启保存时写入 problems 并返回 409，同时记录 slog.Warn。
	hostBridge.setThemeErr = errors.New("native theme failed")
	recTheme := doReq(http.MethodPut, "/api/v1/settings", `{"theme":"dark"}`, srv.Token())
	if recTheme.Code != http.StatusInternalServerError {
		t.Fatalf("SetTheme 失败时纯偏好 PUT /api/v1/settings 应返回 500，实际=%d body=%s", recTheme.Code, recTheme.Body.String())
	}
	recThemeWithSave := doReq(http.MethodPut, "/api/v1/settings", `{"theme":"light","desktop_enabled":true}`, srv.Token())
	if recThemeWithSave.Code != http.StatusConflict || !strings.Contains(recThemeWithSave.Body.String(), "native theme failed") {
		t.Fatalf("SetTheme 失败且伴随自启保存应返回 409 并携带 problems：code=%d body=%s", recThemeWithSave.Code, recThemeWithSave.Body.String())
	}

	// Backend.Read 错误不得被静默吞掉：应写入 read_error 并记录 slog.Warn。
	backend.mu.Lock()
	backend.readErr = errors.New("launchctl read boom")
	backend.mu.Unlock()
	recRead := doReq(http.MethodGet, "/api/v1/settings", "", "")
	if recRead.Code != http.StatusOK || !strings.Contains(recRead.Body.String(), "launchctl read boom") {
		t.Fatalf("Backend.Read 错误应透出到响应中：code=%d body=%s", recRead.Code, recRead.Body.String())
	}

	// 3. 令牌校验失败必须记录 slog.Warn 且绝不泄露明文 srv.Token() 或请求携带的错误令牌。
	badToken := "bad-secret-token-xyz-999"
	recBadTok := doReq(http.MethodPut, "/api/v1/settings", `{"theme":"light"}`, badToken)
	if recBadTok.Code != http.StatusForbidden {
		t.Fatalf("无效令牌必须返回 403，实际=%d", recBadTok.Code)
	}

	var sawThemeWarn, sawReadWarn, sawTokenWarn bool
	for _, rec := range logs.snapshot() {
		raw := rec.Message
		for k, v := range rec.Attrs {
			raw += " " + k + "=" + toString(v)
		}
		if strings.Contains(raw, srv.Token()) || strings.Contains(raw, badToken) {
			t.Fatalf("日志泄露明文会话令牌: %s", raw)
		}
		if rec.Level == slog.LevelWarn && strings.Contains(rec.Message, "外观主题至原生宿主失败") {
			sawThemeWarn = true
		}
		if rec.Level == slog.LevelWarn && strings.Contains(rec.Message, "获取设置页面状态时读取后端失败") {
			sawReadWarn = true
		}
		if rec.Level == slog.LevelWarn && strings.Contains(rec.Message, "缺少或无效会话令牌") {
			sawTokenWarn = true
		}
	}
	if !sawThemeWarn || !sawReadWarn || !sawTokenWarn {
		t.Fatalf("缺少预期 Warn 日志: theme=%v read=%v token=%v", sawThemeWarn, sawReadWarn, sawTokenWarn)
	}
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if err, ok := v.(error); ok {
		return err.Error()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

type failAfterNWriter struct {
	mu        sync.Mutex
	header    http.Header
	status    int
	failAfter int // 第 failAfter+1 次 Write 返回 err
	writes    int
	err       error
	flushed   int
	buf       bytes.Buffer
}

func (w *failAfterNWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failAfterNWriter) WriteHeader(code int) {
	w.mu.Lock()
	w.status = code
	w.mu.Unlock()
}

func (w *failAfterNWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	if w.writes > w.failAfter {
		return 0, w.err
	}
	return w.buf.Write(p)
}

func (w *failAfterNWriter) Flush() {
	w.mu.Lock()
	w.flushed++
	w.mu.Unlock()
}

// TestSSEWriteFailureDisconnectsCleansUpAndLogs 回归验证隐患 2：
// ready、broadcast 事件帧与 heartbeat 任一阶段写入失败均立即退出、清理 s.clients（sseClientCount()==0）并输出 slog.Warn。
func TestSSEWriteFailureDisconnectsCleansUpAndLogs(t *testing.T) {
	cases := []struct {
		name      string
		failAfter int
		trigger   func(s *Server)
		wantEvent string
	}{
		{
			name:      "ready帧写错立即清理",
			failAfter: 0,
			trigger:   func(*Server) {},
			wantEvent: "ready",
		},
		{
			name:      "广播事件帧写错立即清理",
			failAfter: 1,
			trigger: func(s *Server) {
				s.Broadcast("desktop:theme", map[string]string{"theme": "dark"})
			},
			wantEvent: "desktop:theme",
		},
		{
			name:      "heartbeat心跳帧写错立即清理",
			failAfter: 1,
			trigger:   func(*Server) {},
			wantEvent: "heartbeat",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := installMemoryLogger(t, slog.LevelDebug)
			svc := app.New(nil)
			t.Cleanup(svc.Close)

			srv, err := NewServer(Options{Service: svc})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.Close)
			if tc.wantEvent == "heartbeat" {
				srv.sseHeartbeatInterval = 15 * time.Millisecond
			} else {
				srv.sseHeartbeatInterval = 10 * time.Second
			}

			w := &failAfterNWriter{
				failAfter: tc.failAfter,
				err:       io.ErrClosedPipe,
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/events", nil).WithContext(ctx)

			done := make(chan struct{})
			go func() {
				srv.ServeHTTP(w, req)
				close(done)
			}()

			if tc.failAfter > 0 && tc.wantEvent == "desktop:theme" {
				deadline := time.Now().Add(2 * time.Second)
				for srv.sseClientCount() == 0 && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
				if srv.sseClientCount() != 1 {
					t.Fatalf("等待 SSE 订阅建立超时，clients=%d", srv.sseClientCount())
				}
				tc.trigger(srv)
			}

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				cancel()
				t.Fatal("SSE 写错后 handleEvents 未立即退出")
			}

			if got := srv.sseClientCount(); got != 0 {
				t.Fatalf("SSE 写错退出后必须清理订阅者，剩余 clients=%d", got)
			}

			sawWarn := false
			for _, rec := range logs.snapshot() {
				if rec.Level == slog.LevelWarn && strings.Contains(rec.Message, "SSE 推送写入失败") && rec.Attrs["event"] == tc.wantEvent {
					sawWarn = true
				}
			}
			if !sawWarn {
				t.Fatalf("未捕获事件 %q 的 SSE 写错 Warn 日志，实际=%+v", tc.wantEvent, logs.snapshot())
			}
		})
	}
}

type hookTestClient struct {
	mu           sync.Mutex
	cfg          config.Config
	generation   model.RuntimeGeneration
	commits      map[model.RequestID]model.CommitStatus
	applyCalls   atomic.Int32
}

func newHookTestClient(t *testing.T) *hookTestClient {
	t.Helper()
	cfg, err := config.Load(strings.NewReader(`{
		"version": 3,
		"displays": [
			{"id":"left","name":"Left","identity":{"manufacturer":"DEL","product_code":"1001","path":"/dev/i2c-1"},"binding":{"path":"/dev/i2c-1"}}
		],
		"input_schemes": [
			{"id":"dp1","protocol":"vcp","vcp_code":96,"value":15}
		],
		"targets": [
			{"id":"mac","name":"Mac","inputs":[{"display_id":"left","scheme_id":"dp1"}]}
		],
		"groups": []
	}`))
	if err != nil {
		t.Fatal(err)
	}
	return &hookTestClient{
		cfg:        cfg,
		generation: "gen-hook-1",
		commits:    make(map[model.RequestID]model.CommitStatus),
	}
}

func (c *hookTestClient) Configuration() (config.Config, error) { return c.cfg, nil }
func (c *hookTestClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{{BackendID: "dev-1", Name: "Left", Identity: model.IdentityHints{Manufacturer: "DEL", ProductCode: "1001", Path: "/dev/i2c-1"}}}, nil
}
func (c *hookTestClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}

func (c *hookTestClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := model.ManagementResponse{Generation: c.generation}
	switch req.Action {
	case model.ManagementSnapshotAction:
		var cfgBuf bytes.Buffer
		_ = config.Encode(&cfgBuf, c.cfg)
		rulesBytes, _ := json.Marshal(struct {
			Version int               `json:"version"`
			Rules   []automation.Rule `json:"rules"`
		}{1, []automation.Rule{}})
		resp.Snapshot = &model.ManagementSnapshot{
			Generation:      c.generation,
			Configuration:   cfgBuf.Bytes(),
			Rules:           rulesBytes,
			RulesWritable:   true,
			EngineAvailable: true,
			Capabilities:    []model.EventCapability{{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}}},
			Timer:           model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		}
	case model.ManagementDiagnose:
		bd := diagnostics.BackendDiagnostic{
			Available: true,
			Devices:   []model.Device{{BackendID: "dev-1", Name: "Left", Identity: model.IdentityHints{Manufacturer: "DEL", ProductCode: "1001", Path: "/dev/i2c-1"}}},
		}
		resp.Data, _ = json.Marshal(bd)
	case model.ManagementRuleRecords:
		resp.Data, _ = json.Marshal([]automation.Record{})
	case model.ManagementSchedulesState:
		docBytes, _ := json.Marshal(struct {
			Version   int                  `json:"version"`
			Schedules []scheduler.Schedule `json:"schedules"`
		}{1, []scheduler.Schedule{}})
		statusBytes, _ := json.Marshal(struct {
			Items []scheduler.ScheduleStatus `json:"items"`
		}{Items: []scheduler.ScheduleStatus{}})
		resp.Data, _ = json.Marshal(model.ManagementSchedulesData{
			Document: docBytes,
			Writable: true,
			Statuses: statusBytes,
			Timer:    model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		})
	case model.ManagementPrepareConfig,
		model.ManagementPrepareCalibration,
		model.ManagementPrepareRules,
		model.ManagementPrepareSchedules:
		st := model.CommitStatus{
			ID:                 req.CommitID,
			Kind:               req.Action,
			Phase:              model.CommitAccepted,
			PreparedGeneration: c.generation,
		}
		c.commits[req.CommitID] = st
		resp.Commit = &st
	case model.ManagementApplyCommit:
		c.applyCalls.Add(1)
		yes := true
		st := c.commits[req.CommitID]
		st.Phase = model.CommitApplied
		st.EffectiveGeneration = c.generation
		st.Saved = &yes
		st.Effective = &yes
		c.commits[req.CommitID] = st
		resp.Commit = &st
	case model.ManagementCommitStatus:
		if st, ok := c.commits[req.CommitID]; ok {
			resp.Commit = &st
		}
	}
	return resp, nil
}

// TestSharedCommitPipelineBeforeCommitAppHookAcrossAllFourDomains 验证共享 commitPipeline 钩子：
// displays / targets / rules / schedules 四域应用提交前均触发 Options.BeforeCommitApp，且钩子返回错误时阻止调用 ApplyCommit。
func TestSharedCommitPipelineBeforeCommitAppHookAcrossAllFourDomains(t *testing.T) {
	fc := newHookTestClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	var (
		hookMu     sync.Mutex
		hookScopes []string
		failNext   atomic.Bool
	)
	srv, err := NewServer(Options{
		Service: svc,
		BeforeCommitApp: func(_ context.Context, meta CommitHookMeta) error {
			hookMu.Lock()
			hookScopes = append(hookScopes, meta.Scope)
			hookMu.Unlock()
			if failNext.Load() {
				return errors.New("snapshot backup failed")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	postJSON := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader(body))
		req.Header.Set(TokenHeader, srv.Token())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	getJSON := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. displays：快速绑定一键保存触发 commitPipeline.executeOneClick -> BeforeCommitApp("displays")
	if rec := getJSON("/api/v1/displays"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/displays 失败: %d %s", rec.Code, rec.Body.String())
	}
	recDisp := postJSON("/api/v1/displays/quick-bind", `{"backend_id":"dev-1","display_id":"left","name":"Left Renamed"}`)
	if recDisp.Code != http.StatusOK {
		t.Fatalf("displays quick-bind 失败: %d %s", recDisp.Code, recDisp.Body.String())
	}

	// 2. targets：一键保存触发 commitPipeline.executeOneClick -> BeforeCommitApp("targets")
	if rec := getJSON("/api/v1/targets"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/targets 失败: %d %s", rec.Code, rec.Body.String())
	}
	recTarget := postJSON("/api/v1/targets/save", `{}`)
	if recTarget.Code != http.StatusOK {
		t.Fatalf("targets save 失败: %d %s", recTarget.Code, recTarget.Body.String())
	}

	// 3. rules：保存触发 commitPipeline.executeOneClick -> BeforeCommitApp("rules")
	if rec := getJSON("/api/v1/rules"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/rules 失败: %d %s", rec.Code, rec.Body.String())
	}
	recRule := postJSON("/api/v1/rules/save", `{"rules":[]}`)
	if recRule.Code != http.StatusOK {
		t.Fatalf("rules save 失败: %d %s", recRule.Code, recRule.Body.String())
	}

	// 4. schedules：保存触发 commitPipeline.executeOneClick -> BeforeCommitApp("schedules")
	if rec := getJSON("/api/v1/schedules"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/schedules 失败: %d %s", rec.Code, rec.Body.String())
	}
	recSched := postJSON("/api/v1/schedules/save", `{"schedules":[]}`)
	if recSched.Code != http.StatusOK {
		t.Fatalf("schedules save 失败: %d %s", recSched.Code, recSched.Body.String())
	}

	hookMu.Lock()
	gotScopes := append([]string(nil), hookScopes...)
	hookMu.Unlock()
	wantScopes := []string{"displays", "targets", "rules", "schedules"}
	if len(gotScopes) != len(wantScopes) {
		t.Fatalf("四域钩子调用不完整: got=%v want=%v", gotScopes, wantScopes)
	}
	for i, w := range wantScopes {
		if gotScopes[i] != w {
			t.Fatalf("钩子域顺序不匹配[%d]: got=%q want=%q", i, gotScopes[i], w)
		}
	}
	if fc.applyCalls.Load() != 4 {
		t.Fatalf("四域正常提交应调用 4 次 ApplyCommit，实际=%d", fc.applyCalls.Load())
	}

	// 5. 钩子返回错误时必须阻断 ApplyCommit，不得继续发送管理应用请求。
	failNext.Store(true)
	beforeApply := fc.applyCalls.Load()
	recBlocked := postJSON("/api/v1/targets/save", `{}`)
	if recBlocked.Code == http.StatusOK {
		t.Fatalf("BeforeCommitApp 返回错误时应中止提交，实际返回 200: %s", recBlocked.Body.String())
	}
	if fc.applyCalls.Load() != beforeApply {
		t.Fatalf("BeforeCommitApp 失败后不得调用 ApplyCommit: before=%d after=%d", beforeApply, fc.applyCalls.Load())
	}
}

func TestPlatformStartCommandsUseSettingsFlagAndUnifiedDefaultPath(t *testing.T) {
	cases := []struct {
		goos string
		want string
	}{
		{"darwin", `displaykvmd -settings "$HOME/.config/displaykvm/settings.json"`},
		{"linux", `displaykvmd -settings "$HOME/.config/displaykvm/settings.json"`},
		{"windows", `displaykvmd.exe -settings "%USERPROFILE%\.config\displaykvm\settings.json"`},
	}
	for _, tc := range cases {
		cmds := platformStartCommands(tc.goos)
		if len(cmds) != 1 {
			t.Fatalf("%s: expected 1 command, got %v", tc.goos, cmds)
		}
		if cmds[0] != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.goos, cmds[0], tc.want)
		}
		if strings.Contains(cmds[0], "--config") {
			t.Fatalf("%s: command must not use invalid --config flag: %q", tc.goos, cmds[0])
		}
	}
}
