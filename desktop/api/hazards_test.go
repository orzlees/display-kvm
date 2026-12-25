package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	coreclient "github.com/orzlee/displayKvm/internal/client"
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
	mu          sync.Mutex
	state       startup.State
	doc         settings.Document
	docPath     string
	docRev      settings.Revision
	readErr     error
	saveEntered chan struct{}
	saveRelease chan struct{}
	saveOnce    sync.Once
	saveResult  startup.SaveResult
	saveErr     error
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

func (h *failingHostBridge) SetTheme(string) error                    { return h.setThemeErr }
func (h *failingHostBridge) EmitEvent(string, any)                    {}
func (h *failingHostBridge) StartDaemon(context.Context) error        { return nil }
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
	mu         sync.Mutex
	cfg        config.Config
	generation model.RuntimeGeneration
	commits    map[model.RequestID]model.CommitStatus
	applyCalls atomic.Int32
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

func TestWriteErrorStructuredBusyRetryableAndFallbackStatus(t *testing.T) {
	cases := []struct {
		name           string
		fallbackStatus int
		err            error
		wantStatus     int
		wantCode       model.ErrorCode
		wantRetryable  bool
		wantErrorLog   bool
	}{
		{
			name:           "app.ErrBusy 映射 409 retryable 无 Error 日志",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            app.ErrBusy,
			wantStatus:     http.StatusConflict,
			wantCode:       model.CodeBackendUnavailable,
			wantRetryable:  true,
			wantErrorLog:   false,
		},
		{
			name:           "CodeBackendUnavailable Retryable=true 映射 409",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            &model.Error{Code: model.CodeBackendUnavailable, Message: "busy", Retryable: true},
			wantStatus:     http.StatusConflict,
			wantCode:       model.CodeBackendUnavailable,
			wantRetryable:  true,
			wantErrorLog:   false,
		},
		{
			name:           "CodeBackendUnavailable Retryable=false 保持 503",
			fallbackStatus: 0,
			err:            &model.Error{Code: model.CodeBackendUnavailable, Message: "down", Retryable: false},
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       model.CodeBackendUnavailable,
			wantRetryable:  false,
			wantErrorLog:   true,
		},
		{
			name:           "fallback 503 遇 CodeIO 保持 503",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            &model.Error{Code: model.CodeIO, Message: "io err"},
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       model.CodeIO,
			wantErrorLog:   true,
		},
		{
			name:           "fallback 503 遇 CodeInternal 保持 503",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            &model.Error{Code: model.CodeInternal, Message: "internal err"},
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       model.CodeInternal,
			wantErrorLog:   true,
		},
		{
			name:           "fallback 503 遇 CodeCanceled 保持 503",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            &model.Error{Code: model.CodeCanceled, Message: "canceled"},
			wantStatus:     http.StatusServiceUnavailable,
			wantCode:       model.CodeCanceled,
			wantErrorLog:   true,
		},
		{
			name:           "fallback 503 遇 CodeInvalidConfig 还原 400",
			fallbackStatus: http.StatusServiceUnavailable,
			err:            &model.Error{Code: model.CodeInvalidConfig, Message: "bad cfg"},
			wantStatus:     http.StatusBadRequest,
			wantCode:       model.CodeInvalidConfig,
			wantErrorLog:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := installMemoryLogger(t, slog.LevelDebug)
			srv, err := NewServer(Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()

			rec := httptest.NewRecorder()
			srv.writeError(rec, tc.fallbackStatus, tc.err)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var resp ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Code != tc.wantCode || resp.Retryable != tc.wantRetryable {
				t.Fatalf("resp=%+v want code=%q retryable=%v", resp, tc.wantCode, tc.wantRetryable)
			}
			sawError := false
			for _, r := range logs.snapshot() {
				if r.Level >= slog.LevelError {
					sawError = true
				}
			}
			if sawError != tc.wantErrorLog {
				t.Fatalf("sawErrorLog=%v want=%v records=%+v", sawError, tc.wantErrorLog, logs.snapshot())
			}
		})
	}
}

type blockingSSEWriter struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	blockOn int
	writes  int
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	buf     bytes.Buffer
}

func (w *blockingSSEWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *blockingSSEWriter) WriteHeader(code int) {
	w.mu.Lock()
	w.status = code
	w.mu.Unlock()
}

func (w *blockingSSEWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes++
	n := w.writes
	entered, release := w.entered, w.release
	blockOn := w.blockOn
	w.mu.Unlock()
	if n == blockOn && entered != nil {
		w.once.Do(func() { close(entered) })
		<-release
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *blockingSSEWriter) Flush() {}

func (w *blockingSSEWriter) output() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func parseSSEFrames(raw string) []struct {
	event string
	data  string
} {
	var out []struct {
		event string
		data  string
	}
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var curEvent, curData string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if curEvent != "" {
				out = append(out, struct {
					event string
					data  string
				}{event: curEvent, data: curData})
				curEvent, curData = "", ""
			}
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			curEvent = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			curData = strings.TrimPrefix(line, "data: ")
		}
	}
	return out
}

func TestSSEMaxClientsOverflowRecoveryAndThrottle(t *testing.T) {
	t.Run("max_clients_32_limit", func(t *testing.T) {
		srv, err := NewServer(Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		cancels := make([]context.CancelFunc, 0, maxSSEClients)
		dones := make([]chan struct{}, 0, maxSSEClients)
		for i := range maxSSEClients {
			ctx, cancel := context.WithCancel(context.Background())
			cancels = append(cancels, cancel)
			done := make(chan struct{})
			dones = append(dones, done)
			w := &blockingSSEWriter{}
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/events", nil).WithContext(ctx)
			go func() {
				srv.ServeHTTP(w, req)
				close(done)
			}()
			deadline := time.Now().Add(2 * time.Second)
			for srv.sseClientCount() < i+1 && time.Now().Before(deadline) {
				time.Sleep(2 * time.Millisecond)
			}
			if srv.sseClientCount() != i+1 {
				for _, c := range cancels {
					c()
				}
				t.Fatalf("SSE client %d did not register in time, count=%d", i+1, srv.sseClientCount())
			}
		}

		// 第 33 个连接返回 503。
		rec33 := httptest.NewRecorder()
		srv.ServeHTTP(rec33, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/events", nil))
		if rec33.Code != http.StatusServiceUnavailable {
			t.Fatalf("33rd SSE client expected 503, got %d body=%s", rec33.Code, rec33.Body.String())
		}

		// 断开 1 个连接后恢复 200。
		cancels[0]()
		<-dones[0]
		ctx34, cancel34 := context.WithCancel(context.Background())
		done34 := make(chan struct{})
		w34 := &blockingSSEWriter{}
		go func() {
			srv.ServeHTTP(w34, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/events", nil).WithContext(ctx34))
			close(done34)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for srv.sseClientCount() < maxSSEClients && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		if srv.sseClientCount() != maxSSEClients {
			t.Fatalf("expected 32 clients after reconnect, got %d", srv.sseClientCount())
		}
		w34.mu.Lock()
		status34 := w34.status
		w34.mu.Unlock()
		if status34 != http.StatusOK {
			t.Fatalf("reconnected SSE client expected 200, got %d", status34)
		}
		cancel34()
		<-done34
		for i := 1; i < len(cancels); i++ {
			cancels[i]()
			<-dones[i]
		}
	})

	t.Run("overflow_drains_stale_frames_and_pushes_authoritative_snapshot", func(t *testing.T) {
		svc := app.New(nil)
		t.Cleanup(svc.Close)
		srv, err := NewServer(Options{Service: svc})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()
		srv.sseHeartbeatInterval = 10 * time.Second

		w := &blockingSSEWriter{
			blockOn: 2, // 第 1 次为 ready，第 2 次阻塞在首帧事件写入
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/events", nil).WithContext(ctx))
			close(done)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for srv.sseClientCount() == 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		// 注入第 0 帧触发阻塞写入。
		srv.Broadcast("desktop:state", map[string]int{"seq": 0})
		select {
		case <-w.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("writer did not block on frame 0")
		}

		// 在写阻塞期间连续注入 25 帧递增状态与主题切换（含第 16 帧为 light），最终主题设为 dark。
		for i := 1; i <= 25; i++ {
			theme := "light"
			if i%2 == 1 {
				theme = "dark"
			}
			_ = svc.SetAppearance(theme)
			srv.Broadcast("desktop:theme", map[string]string{"theme": theme})
		}
		// 确保至少 16 帧满载并额外注入溢出帧（即使 watchChanges 已合并部分 desktop:state）。
		wantRev := srv.workbenchSnapshot().View.Revision
		close(w.release)

		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			frames := parseSSEFrames(w.output())
			sawHistory := false
			for _, f := range frames {
				if f.event == "settings:history" {
					sawHistory = true
				}
			}
			if sawHistory {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done

		frames := parseSSEFrames(w.output())
		var lastTheme, lastState string
		var sawHistory bool
		for _, f := range frames {
			switch f.event {
			case "desktop:theme":
				lastTheme = f.data
			case "desktop:state":
				lastState = f.data
			case "settings:history":
				sawHistory = true
			}
		}
		if !sawHistory {
			t.Fatalf("expected settings:history resync frame after overflow, got frames=%d", len(frames))
		}
		var themePayload struct {
			Theme string `json:"theme"`
		}
		if err := json.Unmarshal([]byte(lastTheme), &themePayload); err != nil {
			t.Fatalf("invalid last theme payload %q: %v", lastTheme, err)
		}
		if themePayload.Theme != "dark" {
			t.Fatalf("last theme=%q want=dark (stale frame overwrote authoritative snapshot)", themePayload.Theme)
		}
		var statePayload struct {
			View app.View `json:"view"`
		}
		if err := json.Unmarshal([]byte(lastState), &statePayload); err != nil {
			t.Fatalf("invalid last state payload %q: %v", lastState, err)
		}
		if statePayload.View.Revision != wantRev {
			t.Fatalf("last state revision=%d want=%d (stale frame overwrote authoritative snapshot)", statePayload.View.Revision, wantRev)
		}
	})

	t.Run("watch_changes_leading_and_trailing_throttle", func(t *testing.T) {
		svc := app.New(nil)
		t.Cleanup(svc.Close)
		host := &fakeHostCounter{}
		srv, err := NewServer(Options{Service: svc, Host: host})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// 单次切换首帧立即发出。
		_ = svc.SetAppearance("light")
		deadline := time.Now().Add(200 * time.Millisecond)
		for host.count("desktop:state") < 1 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		if host.count("desktop:state") != 1 {
			t.Fatalf("leading desktop:state expected 1, got %d", host.count("desktop:state"))
		}

		// 冷却期内连续触发 10 次变更，应合并为至多 1 个尾帧。
		for i := range 10 {
			theme := "dark"
			if i%2 == 0 {
				theme = "light"
			}
			_ = svc.SetAppearance(theme)
		}
		time.Sleep(sseThrottleCooldown * 3)
		got := host.count("desktop:state")
		if got < 2 || got > 3 {
			t.Fatalf("expected burst coalesced into trailing frame (2..3 total), got %d", got)
		}
	})
}

type fakeHostCounter struct {
	mu     sync.Mutex
	counts map[string]int
}

func (h *fakeHostCounter) SetTheme(string) error                    { return nil }
func (h *fakeHostCounter) StartDaemon(context.Context) error        { return nil }
func (h *fakeHostCounter) StopDaemon(context.Context) (bool, error) { return true, nil }
func (h *fakeHostCounter) EmitEvent(name string, _ any) {
	h.mu.Lock()
	if h.counts == nil {
		h.counts = make(map[string]int)
	}
	h.counts[name]++
	h.mu.Unlock()
}
func (h *fakeHostCounter) count(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.counts[name]
}

type pipelineMockClient struct {
	mu         sync.Mutex
	cfg        config.Config
	gen        model.RuntimeGeneration
	management func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)
}

func (c *pipelineMockClient) Configuration() (config.Config, error) { return c.cfg, nil }
func (c *pipelineMockClient) Enumerate(context.Context) ([]model.Device, error) {
	return nil, nil
}
func (c *pipelineMockClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *pipelineMockClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if req.Action == model.ManagementSnapshotAction {
		c.mu.Lock()
		gen := c.gen
		var cfgBuf bytes.Buffer
		_ = config.Encode(&cfgBuf, c.cfg)
		c.mu.Unlock()
		rulesBytes, _ := json.Marshal(struct {
			Version int               `json:"version"`
			Rules   []automation.Rule `json:"rules"`
		}{1, []automation.Rule{}})
		return model.ManagementResponse{
			Generation: gen,
			Snapshot: &model.ManagementSnapshot{
				Generation:      gen,
				Configuration:   cfgBuf.Bytes(),
				Rules:           rulesBytes,
				RulesWritable:   true,
				EngineAvailable: true,
			},
		}, nil
	}
	return c.management(ctx, req)
}

func newPipelineTestService(t *testing.T, fn func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (*app.Service, *commitPipeline) {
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
	mc := &pipelineMockClient{cfg: cfg, gen: "gen-p1", management: fn}
	svc := app.New(func() (app.Client, error) { return mc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	return svc, newCommitPipeline(svc)
}

func TestCommitPipelineClassificationRejectionRecoveryAndOnApplied(t *testing.T) {
	t.Run("isAmbiguousTransportErr_whitelist", func(t *testing.T) {
		nonAmbiguous := []error{
			nil,
			app.ErrBusy,
			fmt.Errorf("wrapped: %w", app.ErrBusy),
			&model.Error{Code: model.CodeBackendUnavailable, Retryable: true},
			&model.Error{Code: model.CodeBackendUnavailable, Retryable: false},
			&model.Error{Code: model.CodeInvalidRequest},
			&model.Error{Code: model.CodeInvalidConfig},
			&model.Error{Code: model.CodeUnsupportedOperation},
			&model.Error{Code: model.CodeNotFound},
			&model.Error{Code: model.CodePermissionDenied},
		}
		for _, err := range nonAmbiguous {
			if isAmbiguousTransportErr(err) {
				t.Fatalf("expected non-ambiguous for %v", err)
			}
		}
		ambiguous := []error{
			&model.Error{Code: model.CodeIO},
			&model.Error{Code: model.CodeInternal},
			&model.Error{Code: model.CodeTimeout},
			&model.Error{Code: model.CodeTransport},
			&model.Error{Code: model.CodeUnreachable},
			&model.Error{Code: model.CodeDaemonUnavailable},
			&model.Error{Code: model.CodeCanceled},
			context.DeadlineExceeded,
			errors.New("connection lost unexpectedly"),
		}
		for _, err := range ambiguous {
			if !isAmbiguousTransportErr(err) {
				t.Fatalf("expected ambiguous (fail-safe) for %v", err)
			}
		}
	})

	t.Run("prepare_on_rejected_paths", func(t *testing.T) {
		validID, err := coreclient.NewCommitID("gen-p1")
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name            string
			resp            model.ManagementResponse
			err             error
			checkGen        bool
			requireAccepted bool
			verify          func(model.ManagementResponse, model.RequestID) error
			wantReject      bool
			wantStatus      int
		}{
			{
				name:       "deterministic_busy_reject",
				err:        app.ErrBusy,
				wantReject: true,
			},
			{
				name:       "ambiguous_io_keeps_lock",
				err:        &model.Error{Code: model.CodeIO, Message: "broken pipe"},
				wantReject: false,
				wantStatus: http.StatusServiceUnavailable,
			},
			{
				name:       "check_response_gen_mismatch",
				resp:       model.ManagementResponse{Generation: "gen-other"},
				checkGen:   true,
				wantReject: true,
				wantStatus: http.StatusConflict,
			},
			{
				name:       "custom_verify_err",
				resp:       model.ManagementResponse{Generation: "gen-p1"},
				verify:     func(model.ManagementResponse, model.RequestID) error { return errors.New("bad receipt") },
				wantReject: true,
			},
			{
				name:            "custom_verify_nil_but_require_accepted_missing_commit",
				resp:            model.ManagementResponse{Generation: "gen-p1", Commit: nil},
				requireAccepted: true,
				verify:          func(model.ManagementResponse, model.RequestID) error { return nil },
				wantReject:      true,
				wantStatus:      http.StatusBadGateway,
			},
			{
				name: "custom_verify_nil_but_require_accepted_wrong_phase",
				resp: model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: validID, Kind: model.ManagementPrepareConfig, Phase: model.CommitUnknown},
				},
				requireAccepted: true,
				verify:          func(model.ManagementResponse, model.RequestID) error { return nil },
				wantReject:      true,
				wantStatus:      http.StatusBadGateway,
			},
			{
				name:       "default_502_invalid_receipt",
				resp:       model.ManagementResponse{Generation: "gen-p1", Commit: nil},
				wantReject: true,
				wantStatus: http.StatusBadGateway,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, p := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
					return tc.resp, tc.err
				})
				rejected := false
				_, err := p.prepare(context.Background(), commitPrepareOptions{
					Scope:            "targets",
					Action:           model.ManagementPrepareConfig,
					Generation:       "gen-p1",
					CommitID:         validID,
					Data:             json.RawMessage(`{}`),
					CheckResponseGen: tc.checkGen,
					RequireAccepted:  tc.requireAccepted,
					ErrorStatus:      http.StatusServiceUnavailable,
					UnknownErrorMsg:  "unknown",
					Verify:           tc.verify,
					OnRejected:       func(model.RequestID) { rejected = true },
				})
				if err == nil {
					t.Fatal("expected error")
				}
				if rejected != tc.wantReject {
					t.Fatalf("rejected=%v want=%v err=%v", rejected, tc.wantReject, err)
				}
				if tc.wantStatus != 0 {
					var ae *apiError
					if !errors.As(err, &ae) || ae.status != tc.wantStatus {
						t.Fatalf("expected apiError status=%d, got %v", tc.wantStatus, err)
					}
				}
			})
		}
	})

	t.Run("apply_verify_prior_and_reject_semantics", func(t *testing.T) {
		// VerifyPrior 遇 app.ErrBusy 原样返错（不被 503 遮蔽）
		_, pBusy := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
			return model.ManagementResponse{}, app.ErrBusy
		})
		_, _, err := pBusy.apply(context.Background(), commitApplyOptions{
			Scope:        "displays",
			ExpectedKind: model.ManagementPrepareConfig,
			Generation:   "gen-p1",
			CommitID:     "c-1",
			VerifyPrior:  true,
			ErrorStatus:  http.StatusServiceUnavailable,
		})
		if !errors.Is(err, app.ErrBusy) {
			t.Fatalf("expected raw app.ErrBusy, got %v", err)
		}

		// VerifyPrior 遇 {ID, Phase: CommitUnknown, Kind: ""} 返回 409 而非 502
		_, pUnknown := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit:     &model.CommitStatus{ID: "c-1", Phase: model.CommitUnknown, Kind: ""},
			}, nil
		})
		_, _, err = pUnknown.apply(context.Background(), commitApplyOptions{
			Scope:        "displays",
			ExpectedKind: model.ManagementPrepareConfig,
			Generation:   "gen-p1",
			CommitID:     "c-1",
			VerifyPrior:  true,
		})
		var ae *apiError
		if !errors.As(err, &ae) || ae.status != http.StatusConflict {
			t.Fatalf("expected 409 for prior CommitUnknown, got %v", err)
		}

		// VerifyPrior 遇非空错配 Kind 仍返 502
		_, pMismatch := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit:     &model.CommitStatus{ID: "c-1", Phase: model.CommitAccepted, Kind: model.ManagementPrepareRules},
			}, nil
		})
		_, _, err = pMismatch.apply(context.Background(), commitApplyOptions{
			Scope:        "displays",
			ExpectedKind: model.ManagementPrepareConfig,
			Generation:   "gen-p1",
			CommitID:     "c-1",
			VerifyPrior:  true,
		})
		if !errors.As(err, &ae) || ae.status != http.StatusBadGateway {
			t.Fatalf("expected 502 for mismatched Kind, got %v", err)
		}

		// Apply 遇确定性拒绝回调 OnRejected 并透传原错；遇超时/CodeIO/原始断连保留锁返 503
		for _, rejErr := range []error{
			app.ErrBusy,
			&model.Error{Code: model.CodeBackendUnavailable, Retryable: true, Message: "busy"},
			&model.Error{Code: model.CodeInvalidRequest, Message: "bad"},
		} {
			_, pRej := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
				return model.ManagementResponse{}, rejErr
			})
			rejected := false
			_, _, err := pRej.apply(context.Background(), commitApplyOptions{
				Scope:           "displays",
				ExpectedKind:    model.ManagementPrepareConfig,
				Generation:      "gen-p1",
				CommitID:        "c-1",
				ErrorStatus:     http.StatusServiceUnavailable,
				UnknownErrorMsg: "unknown",
				OnRejected:      func() { rejected = true },
			})
			if !rejected {
				t.Fatalf("expected OnRejected for %v", rejErr)
			}
			if !errors.Is(err, rejErr) {
				t.Fatalf("expected raw err %v, got %v", rejErr, err)
			}
		}
		for _, ambErr := range []error{
			&model.Error{Code: model.CodeTimeout, Message: "timeout"},
			&model.Error{Code: model.CodeIO, Message: "io"},
			errors.New("connection lost"),
		} {
			_, pAmb := newPipelineTestService(t, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
				return model.ManagementResponse{}, ambErr
			})
			rejected := false
			_, _, err := pAmb.apply(context.Background(), commitApplyOptions{
				Scope:           "displays",
				ExpectedKind:    model.ManagementPrepareConfig,
				Generation:      "gen-p1",
				CommitID:        "c-1",
				ErrorStatus:     http.StatusServiceUnavailable,
				UnknownErrorMsg: "unknown",
				OnRejected:      func() { rejected = true },
			})
			if rejected {
				t.Fatalf("must NOT call OnRejected for ambiguous err %v", ambErr)
			}
			var aeAmb *apiError
			if !errors.As(err, &aeAmb) || aeAmb.status != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 for ambiguous err %v, got %v", ambErr, err)
			}
		}
	})

	t.Run("executeOneClick_and_query_and_onApplied", func(t *testing.T) {
		// CommitApplying 超时返 504 retryable 且绝不调 OnRejected
		_, pApplying := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementPrepareConfig:
				return model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitAccepted, PreparedGeneration: "gen-p1"},
				}, nil
			case model.ManagementApplyCommit, model.ManagementCommitStatus:
				return model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitApplying, PreparedGeneration: "gen-p1"},
				}, nil
			}
			return model.ManagementResponse{}, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
		})
		rejected := false
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		_, _, err := pApplying.executeOneClick(ctx, oneClickCommitOptions{
			Scope:            "targets",
			PrepareAction:    model.ManagementPrepareConfig,
			Generation:       "gen-p1",
			Data:             json.RawMessage(`{}`),
			PrepareConfirmed: true,
			ApplyErrorStatus: http.StatusServiceUnavailable,
			OnRejected:       func(model.RequestID) { rejected = true },
		})
		if rejected {
			t.Fatal("must NOT call OnRejected when CommitApplying times out")
		}
		var ae *apiError
		if !errors.As(err, &ae) || ae.status != http.StatusGatewayTimeout || !ae.retryable {
			t.Fatalf("expected 504 retryable timeout, got %v", err)
		}

		// BeforeApply hook error (!applyDispatched) 调用一次 OnRejected
		_, pHook := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitAccepted, PreparedGeneration: "gen-p1"},
			}, nil
		})
		pHook.beforeApply = func(context.Context, CommitHookMeta) error { return errors.New("hook fail") }
		rejectCount := 0
		_, _, err = pHook.executeOneClick(context.Background(), oneClickCommitOptions{
			Scope:            "targets",
			PrepareAction:    model.ManagementPrepareConfig,
			Generation:       "gen-p1",
			Data:             json.RawMessage(`{}`),
			PrepareConfirmed: true,
			OnRejected:       func(model.RequestID) { rejectCount++ },
		})
		if err == nil || rejectCount != 1 {
			t.Fatalf("expected hook fail with 1 OnRejected, err=%v count=%d", err, rejectCount)
		}

		// CommitFailed 终态调用一次 OnRejected
		_, pFailed := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig {
				return model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitAccepted, PreparedGeneration: "gen-p1"},
				}, nil
			}
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitFailed, PreparedGeneration: "gen-p1"},
			}, nil
		})
		rejectCount = 0
		_, _, err = pFailed.executeOneClick(context.Background(), oneClickCommitOptions{
			Scope:            "targets",
			PrepareAction:    model.ManagementPrepareConfig,
			Generation:       "gen-p1",
			Data:             json.RawMessage(`{}`),
			PrepareConfirmed: true,
			OnRejected:       func(model.RequestID) { rejectCount++ },
		})
		if err == nil || rejectCount != 1 {
			t.Fatalf("expected CommitFailed with 1 OnRejected, err=%v count=%d", err, rejectCount)
		}

		// query 放行 {Phase: CommitUnknown, Kind: ""} 并拒绝非空错配 Kind
		_, pQuery := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.CommitID == "orphan" {
				return model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: "orphan", Phase: model.CommitUnknown, Kind: ""},
				}, nil
			}
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit:     &model.CommitStatus{ID: req.CommitID, Phase: model.CommitAccepted, Kind: model.ManagementPrepareRules},
			}, nil
		})
		qResp, qErr := pQuery.query(context.Background(), "displays", "orphan", model.ManagementPrepareConfig, "mismatch", nil)
		if qErr != nil || qResp.Commit == nil || qResp.Commit.Phase != model.CommitUnknown {
			t.Fatalf("expected orphan CommitUnknown passthrough, resp=%+v err=%v", qResp, qErr)
		}
		_, qErr = pQuery.query(context.Background(), "displays", "other", model.ManagementPrepareConfig, "mismatch", nil)
		if !errors.As(qErr, &ae) || ae.status != http.StatusBadGateway {
			t.Fatalf("expected 502 for mismatched query Kind, got %v", qErr)
		}

		// onApplied 仅在 apply 达 CommitApplied 时触发一次
		yes := true
		svcApplied, pApplied := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig {
				return model.ManagementResponse{
					Generation: "gen-p1",
					Commit:     &model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitAccepted, PreparedGeneration: "gen-p1"},
				}, nil
			}
			return model.ManagementResponse{
				Generation: "gen-p1",
				Commit: &model.CommitStatus{
					ID:                  req.CommitID,
					Kind:                model.ManagementPrepareConfig,
					Phase:               model.CommitApplied,
					PreparedGeneration:  "gen-p1",
					EffectiveGeneration: "gen-p1",
					Saved:               &yes,
					Effective:           &yes,
				},
			}, nil
		})
		appliedCalls := 0
		pApplied.setOnApplied(func(context.Context) { appliedCalls++ })
		_, _ = settleHotReloadCommit(context.Background(), svcApplied, "direct-settle", model.ManagementResponse{
			Generation: "gen-p1",
			Commit:     &model.CommitStatus{ID: "direct-settle", Kind: model.ManagementPrepareConfig, Phase: model.CommitApplied},
		})
		if appliedCalls != 0 {
			t.Fatalf("settleHotReloadCommit must NOT trigger onApplied, got %d", appliedCalls)
		}
		_, _, err = pApplied.executeOneClick(context.Background(), oneClickCommitOptions{
			Scope:            "targets",
			PrepareAction:    model.ManagementPrepareConfig,
			Generation:       "gen-p1",
			Data:             json.RawMessage(`{}`),
			PrepareConfirmed: true,
		})
		if err != nil || appliedCalls != 1 {
			t.Fatalf("executeOneClick CommitApplied expected onApplied=1 err=nil, got calls=%d err=%v", appliedCalls, err)
		}
	})
}

func TestDiagnosticsHealthObservationIssueAndNoGenRegression(t *testing.T) {
	t.Run("observation_issue_marks_degraded", func(t *testing.T) {
		fc := newHookTestClient(t)
		svc := app.New(func() (app.Client, error) { return fc, nil })
		t.Cleanup(svc.Close)
		if err := svc.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Options{Service: svc})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		srv.diagnostics.mu.Lock()
		srv.diagnostics.generation = "gen-hook-1"
		srv.diagnostics.displays["left"] = diagnostics.Diagnostic{
			ObservationIssue: model.NewError(model.CodeIO, "readback failed", nil),
		}
		srv.diagnostics.mu.Unlock()

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/diagnostics", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/diagnostics status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp diagnosticsStateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Health != "degraded" {
			t.Fatalf("expected health=degraded with ObservationIssue, got %q", resp.Health)
		}
	})

	t.Run("slow_diagnostic_does_not_regress_generation", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		_, p := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action == model.ManagementDiagnose {
				once.Do(func() { close(entered) })
				<-release
				bd := diagnostics.BackendDiagnostic{Available: true}
				raw, _ := json.Marshal(bd)
				return model.ManagementResponse{Generation: "gen-p1", Data: raw}, nil
			}
			return model.ManagementResponse{Generation: "gen-p1"}, nil
		})
		srv, err := NewServer(Options{Service: p.service})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/diagnostics/run", strings.NewReader(`{}`))
			req.Header.Set(TokenHeader, srv.Token())
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			done <- rec
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("diagnostic run did not enter backend diagnose")
		}
		// 诊断飞行期间将 m.generation 推进到 gen-p2
		srv.diagnostics.mu.Lock()
		srv.diagnostics.generation = "gen-p2"
		srv.diagnostics.mu.Unlock()
		close(release)

		rec := <-done
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when slow diagnostic would regress generation, got %d body=%s", rec.Code, rec.Body.String())
		}
		srv.diagnostics.mu.Lock()
		gotGen := srv.diagnostics.generation
		srv.diagnostics.mu.Unlock()
		if gotGen != "gen-p2" {
			t.Fatalf("m.generation regressed to %q, want gen-p2", gotGen)
		}
	})

	t.Run("sequential_gen_advance_backend_and_display_succeed_and_clear_stale_cache", func(t *testing.T) {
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
		var mc *pipelineMockClient
		mc = &pipelineMockClient{
			cfg: cfg,
			gen: "gen-p1",
			management: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				mc.mu.Lock()
				gen := mc.gen
				mc.mu.Unlock()
				if req.Action == model.ManagementDiagnose {
					var data model.ManagementDiagnoseData
					if len(req.Data) > 0 {
						_ = json.Unmarshal(req.Data, &data)
					}
					if data.DisplayID != "" {
						raw, _ := json.Marshal(diagnostics.Diagnostic{Display: model.Display{ID: data.DisplayID}})
						return model.ManagementResponse{Generation: gen, Data: raw}, nil
					}
					raw, _ := json.Marshal(diagnostics.BackendDiagnostic{Available: true})
					return model.ManagementResponse{Generation: gen, Data: raw}, nil
				}
				return model.ManagementResponse{Generation: gen}, nil
			},
		}
		svc := app.New(func() (app.Client, error) { return mc, nil })
		t.Cleanup(svc.Close)
		if err := svc.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		srv, err := NewServer(Options{Service: svc})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		doRun := func(body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/diagnostics/run", strings.NewReader(body))
			req.Header.Set(TokenHeader, srv.Token())
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}

		// 1. 在 gen-p1 执行全量与单屏诊断建立缓存。
		if rec := doRun(`{}`); rec.Code != http.StatusOK {
			t.Fatalf("gen-p1 backend run=%d body=%s", rec.Code, rec.Body.String())
		}
		if rec := doRun(`{"display_id":"old-disp"}`); rec.Code != http.StatusOK {
			t.Fatalf("gen-p1 display run=%d body=%s", rec.Code, rec.Body.String())
		}

		// 2. 顺序推进后台至 gen-p2，不先 GET /api/v1/diagnostics，直接全量诊断。
		mc.mu.Lock()
		mc.gen = "gen-p2"
		mc.mu.Unlock()
		if rec := doRun(`{}`); rec.Code != http.StatusOK {
			t.Fatalf("gen-p2 backend run expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		srv.diagnostics.mu.Lock()
		if srv.diagnostics.generation != "gen-p2" || len(srv.diagnostics.displays) != 0 || srv.diagnostics.backend == nil {
			t.Fatalf("gen-p2 backend run cache state mismatch: gen=%q displays=%d backendNil=%v",
				srv.diagnostics.generation, len(srv.diagnostics.displays), srv.diagnostics.backend == nil)
		}
		srv.diagnostics.mu.Unlock()

		// 3. 顺序推进后台至 gen-p3，不先 GET /api/v1/diagnostics，直接单屏诊断应清空旧代 m.backend 与 m.displays。
		srv.diagnostics.mu.Lock()
		srv.diagnostics.displays["stale-disp"] = diagnostics.Diagnostic{Display: model.Display{ID: "stale-disp"}}
		srv.diagnostics.mu.Unlock()
		mc.mu.Lock()
		mc.gen = "gen-p3"
		mc.mu.Unlock()
		if rec := doRun(`{"display_id":"new-disp"}`); rec.Code != http.StatusOK {
			t.Fatalf("gen-p3 display run expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		srv.diagnostics.mu.Lock()
		if srv.diagnostics.generation != "gen-p3" || srv.diagnostics.backend != nil || len(srv.diagnostics.displays) != 1 {
			t.Fatalf("gen-p3 display run cache state mismatch: gen=%q backendNil=%v displays=%v",
				srv.diagnostics.generation, srv.diagnostics.backend == nil, srv.diagnostics.displays)
		}
		if _, hasNew := srv.diagnostics.displays["new-disp"]; !hasNew {
			t.Fatalf("gen-p3 display run missing new-disp: %v", srv.diagnostics.displays)
		}
		srv.diagnostics.mu.Unlock()
	})

	t.Run("mid_flight_snapshot_gen_mismatch_returns_409", func(t *testing.T) {
		_, p := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementSnapshotAction:
				return model.ManagementResponse{
					Generation: "gen-p1",
					Snapshot:   &model.ManagementSnapshot{Generation: "gen-p1"},
				}, nil
			case model.ManagementDiagnose:
				var data model.ManagementDiagnoseData
				if len(req.Data) > 0 {
					_ = json.Unmarshal(req.Data, &data)
				}
				if data.DisplayID != "" {
					raw, _ := json.Marshal(diagnostics.Diagnostic{Display: model.Display{ID: data.DisplayID}})
					return model.ManagementResponse{Generation: "gen-p2", Data: raw}, nil
				}
				raw, _ := json.Marshal(diagnostics.BackendDiagnostic{Available: true})
				return model.ManagementResponse{Generation: "gen-p2", Data: raw}, nil
			}
			return model.ManagementResponse{Generation: "gen-p1"}, nil
		})
		srv, err := NewServer(Options{Service: p.service})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		srv.diagnostics.mu.Lock()
		srv.diagnostics.generation = "gen-p1"
		srv.diagnostics.mu.Unlock()

		for _, body := range []string{`{}`, `{"display_id":"left"}`} {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/diagnostics/run", strings.NewReader(body))
			req.Header.Set(TokenHeader, srv.Token())
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("body=%s expected 409 on snapshot/diagnose gen mismatch, got %d body=%s", body, rec.Code, rec.Body.String())
			}
		}
		srv.diagnostics.mu.Lock()
		gotGen := srv.diagnostics.generation
		srv.diagnostics.mu.Unlock()
		if gotGen != "gen-p1" {
			t.Fatalf("m.generation changed on mismatch: got %q want gen-p1", gotGen)
		}
	})
}

func TestBindDisplaysBatchEmptyBindingPathFallsBackToIdentityPath(t *testing.T) {
	baseCfg := config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{
				ID:       "left",
				Name:     "Left Monitor",
				Identity: model.IdentityHints{Manufacturer: "DEL", ProductCode: "1001", Serial: "SN-001", Path: "/dev/i2c-1"},
				Binding:  &model.Binding{Path: "/dev/i2c-1"},
			},
			{
				ID:       "third",
				Name:     "Third Monitor",
				Identity: model.IdentityHints{Manufacturer: "SAM", ProductCode: "3003", Serial: "SN-003", Path: "/dev/i2c-3"},
				Binding:  &model.Binding{Path: ""},
			},
		},
	}
	devices := []model.Device{
		{
			BackendID: "dev-3",
			Name:      "Third Monitor",
			Identity:  model.IdentityHints{Manufacturer: "SAM", ProductCode: "3003", Serial: "SN-003", Path: "/dev/i2c-3"},
		},
	}
	_, err := bindDisplaysBatch(baseCfg, devices, []displayBatchBindItem{
		{DisplayID: "left", BackendID: "dev-3"},
	})
	var ae *apiError
	if !errors.As(err, &ae) || ae.status != http.StatusConflict || !strings.Contains(ae.message, "third") {
		t.Fatalf("expected 409 naming owner 'third', got err=%v", err)
	}
}

func TestSettingsConfirmOverwriteABARejected(t *testing.T) {
	dir := t.TempDir()
	activePath := filepath.Join(dir, "active.json")
	targetPath := filepath.Join(dir, "target.json")

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	_, p := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
		if req.Action == model.ManagementHistoryList {
			once.Do(func() { close(entered) })
			<-release
			raw, _ := json.Marshal(model.ManagementHistoryListResponse{SettingsPath: activePath})
			return model.ManagementResponse{Generation: "gen-p1", Data: raw}, nil
		}
		return model.ManagementResponse{Generation: "gen-p1"}, nil
	})
	docOrig := settings.NewDocument()
	backend := &blockingStartupBackend{
		state: startup.State{
			ConfigPath:    activePath,
			ConfigKnown:   true,
			ProfileExists: true,
		},
		doc:    docOrig,
		docRev: "rev-orig",
	}
	srv, err := NewServer(Options{Service: p.service, Settings: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 构造首次待确认覆盖状态（docA）。
	docA := settings.NewDocument()
	docA.Desktop.Theme = "light"
	existingCopy := docOrig
	srv.settingsMod.mu.Lock()
	srv.settingsMod.backend = backend
	srv.settingsMod.pendingPath = targetPath
	srv.settingsMod.pendingRevision = "rev-orig"
	srv.settingsMod.pendingDocument = &docA
	srv.settingsMod.pendingExistingDoc = &existingCopy
	srv.settingsMod.mu.Unlock()

	// 2. 发起 confirm-overwrite，在锁外 isDaemonActivePath(HistoryList) 处阻塞。
	confirmDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/settings/profile/confirm-overwrite", strings.NewReader(`{"confirmed":true}`))
		req.Header.Set(TokenHeader, srv.Token())
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		confirmDone <- rec
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("confirm-overwrite did not enter HistoryList")
	}

	// 3. 阻塞期间并发 cancel-overwrite + 同路径重新挂起新的 pendingDocument 指针（docB）。
	cancelReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/settings/profile/cancel-overwrite", nil)
	cancelReq.Header.Set(TokenHeader, srv.Token())
	cancelRec := httptest.NewRecorder()
	srv.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel-overwrite=%d %s", cancelRec.Code, cancelRec.Body.String())
	}
	docB := settings.NewDocument()
	docB.Desktop.Theme = "dark"
	srv.settingsMod.mu.Lock()
	srv.settingsMod.pendingPath = targetPath
	srv.settingsMod.pendingRevision = "rev-orig"
	srv.settingsMod.pendingDocument = &docB
	srv.settingsMod.pendingExistingDoc = &existingCopy
	srv.settingsMod.mu.Unlock()

	// 4. 放行旧 confirm-overwrite，应因 pendingDocument 指针身份变更返回 409，且不覆写文件或清掉 docB。
	close(release)
	confirmRec := <-confirmDone
	if confirmRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on ABA confirm-overwrite, got %d body=%s", confirmRec.Code, confirmRec.Body.String())
	}
	backend.mu.Lock()
	gotRev := backend.docRev
	backend.mu.Unlock()
	if gotRev != "rev-orig" {
		t.Fatalf("target file was overwritten by stale confirm-overwrite: rev=%q", gotRev)
	}
	srv.settingsMod.mu.Lock()
	stillDocB := srv.settingsMod.pendingDocument == &docB
	srv.settingsMod.mu.Unlock()
	if !stillDocB {
		t.Fatal("stale confirm-overwrite cleared or replaced newer pendingDocument docB")
	}
}
