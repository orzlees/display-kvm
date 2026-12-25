package api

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

type apiInternalFakeClient struct {
	mu           sync.Mutex
	gen          model.RuntimeGeneration
	cfg          config.Config
	rules        []automation.Rule
	schedules    []scheduler.Schedule
	commits      map[model.RequestID]model.CommitStatus
	prepared     map[model.RequestID]json.RawMessage
	previewID    string
	previewState model.InputPreviewStatus
	snapCalls    int
	schedCalls   int
	statusCalls  int
	startCalls   int
	manageHook   func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error)
}

func newInternalFakeClient(t *testing.T) *apiInternalFakeClient {
	t.Helper()
	cfg, err := config.Load(strings.NewReader(`{
		"version": 3,
		"displays": [
			{"id":"left","name":"Left","identity":{"serial":"SN-1","path":"/dev/i2c-1"},"binding":{"path":"/dev/i2c-1"}}
		],
		"input_schemes": [
			{"id":"dp1","protocol":"vcp","vcp_code":96,"value":15}
		],
		"targets": [
			{"id":"mac","name":"Mac","inputs":[{"display_id":"left","scheme_id":"dp1"}]}
		],
		"groups": [
			{"id":"desk","name":"Desk","display_ids":["left"]}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	return &apiInternalFakeClient{
		gen:       "gen-1",
		cfg:       cfg,
		rules:     []automation.Rule{},
		schedules: []scheduler.Schedule{},
		commits:   make(map[model.RequestID]model.CommitStatus),
		prepared:  make(map[model.RequestID]json.RawMessage),
	}
}

func (f *apiInternalFakeClient) Configuration() (config.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, nil
}

func (f *apiInternalFakeClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{{BackendID: "dev-1", Name: "Left", Identity: model.IdentityHints{Serial: "SN-1", Path: "/dev/i2c-1"}}}, nil
}

func (f *apiInternalFakeClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, errors.New("unexpected switch")
}

func (f *apiInternalFakeClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if f.manageHook != nil {
		return f.manageHook(ctx, req, f.baseManagement)
	}
	return f.baseManagement(ctx, req)
}

func (f *apiInternalFakeClient) baseManagement(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	f.mu.Lock()
	gen := f.gen
	f.mu.Unlock()
	resp := model.ManagementResponse{Generation: gen}
	switch req.Action {
	case model.ManagementSnapshotAction:
		f.mu.Lock()
		f.snapCalls++
		var cfgBuf bytes.Buffer
		_ = config.Encode(&cfgBuf, f.cfg)
		rulesBytes, _ := json.Marshal(struct {
			Version int               `json:"version"`
			Rules   []automation.Rule `json:"rules"`
		}{1, f.rules})
		resp.Snapshot = &model.ManagementSnapshot{
			Generation:      gen,
			Configuration:   cfgBuf.Bytes(),
			Rules:           rulesBytes,
			RulesWritable:   true,
			EngineAvailable: true,
			Capabilities:    []model.EventCapability{{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}}},
			Timer:           model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		}
		f.mu.Unlock()
	case model.ManagementPreviewStart:
		var d model.ManagementPreviewStartData
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.startCalls++
		f.previewID = "pv-1"
		hold := time.Now().Add(5 * time.Second).UTC()
		f.previewState = model.InputPreviewStatus{
			State: "running", Phase: "holding", TargetID: d.Request.TargetID,
			StartedAt: time.Now().UTC(), HoldUntil: &hold,
			Displays: []model.InputPreviewDisplayResult{{
				DisplayID: "left", TargetInput: 15, SwitchStatus: "verified", RestoreStatus: "pending",
			}},
		}
		st := f.previewState
		f.mu.Unlock()
		resp.Session = &model.CalibrationSession{ID: "pv-1", Kind: "input_preview", Generation: gen, ExpiresAt: time.Now().Add(time.Minute)}
		resp.Data, _ = json.Marshal(st)
	case model.ManagementPreviewStatus:
		f.mu.Lock()
		f.statusCalls++
		pid := f.previewID
		st := f.previewState
		f.mu.Unlock()
		if pid != "" {
			resp.Session = &model.CalibrationSession{ID: pid, Kind: "input_preview", Generation: gen, ExpiresAt: time.Now().Add(time.Minute)}
			resp.Data, _ = json.Marshal(st)
		}
	case model.ManagementPrepareRules, model.ManagementPrepareSchedules, model.ManagementPrepareConfig:
		f.mu.Lock()
		f.prepared[req.CommitID] = append(json.RawMessage(nil), req.Data...)
		st := model.CommitStatus{ID: req.CommitID, Kind: req.Action, Phase: model.CommitAccepted, PreparedGeneration: gen}
		f.commits[req.CommitID] = st
		f.mu.Unlock()
		resp.Commit = &st
	case model.ManagementApplyCommit:
		f.mu.Lock()
		st := f.commits[req.CommitID]
		yes := true
		st.Phase = model.CommitApplied
		st.EffectiveGeneration = gen
		st.Saved = &yes
		st.Effective = &yes
		f.commits[req.CommitID] = st
		f.mu.Unlock()
		resp.Commit = &st
	case model.ManagementCommitStatus:
		f.mu.Lock()
		st, ok := f.commits[req.CommitID]
		f.mu.Unlock()
		if !ok {
			return resp, model.NewError(model.CodeNotFound, "commit not found", nil)
		}
		resp.Commit = &st
	case model.ManagementRuleRecords:
		resp.Data = json.RawMessage("[]")
	case model.ManagementSchedulesState:
		f.mu.Lock()
		f.schedCalls++
		docBytes, _ := json.Marshal(struct {
			Version   int                  `json:"version"`
			Schedules []scheduler.Schedule `json:"schedules"`
		}{1, f.schedules})
		statuses := make([]scheduler.ScheduleStatus, 0, len(f.schedules))
		next := time.Now().Add(time.Hour).UTC()
		for _, item := range f.schedules {
			n := next
			statuses = append(statuses, scheduler.ScheduleStatus{Schedule: item, NextTrigger: &n, MissedPolicy: "skip"})
		}
		stBytes, _ := json.Marshal(struct {
			Items []scheduler.ScheduleStatus `json:"items"`
		}{Items: statuses})
		resp.Data, _ = json.Marshal(model.ManagementSchedulesData{
			Document: docBytes,
			Writable: true,
			Statuses: stBytes,
			Timer:    model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		})
		f.mu.Unlock()
	}
	return resp, nil
}

func newInternalServer(t *testing.T, fc *apiInternalFakeClient) (*Server, *app.Service) {
	t.Helper()
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, svc
}

func doInternalJSON(t *testing.T, srv *Server, method, target, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestOneClickPreviewGuardAndCrossPageRecovery(t *testing.T) {
	t.Run("运行中拦截rules/schedules保存且后台完成清会话后一次200", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		srv, _ := newInternalServer(t, fc)
		if rec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"}); rec.Code != http.StatusOK {
			t.Fatalf("preview/start=%d %s", rec.Code, rec.Body.String())
		}
		rulePayload := map[string]any{"rules": []automation.Rule{}}
		schedPayload := map[string]any{"schedules": []scheduler.Schedule{}}

		if r := doInternalJSON(t, srv, http.MethodPost, "/api/v1/rules/save", srv.Token(), rulePayload); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), `"retryable":true`) {
			t.Fatalf("rules/save during running preview=%d %s", r.Code, r.Body.String())
		}
		if s := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), schedPayload); s.Code != http.StatusConflict || !strings.Contains(s.Body.String(), `"retryable":true`) {
			t.Fatalf("schedules/save during running preview=%d %s", s.Code, s.Body.String())
		}

		fc.mu.Lock()
		fc.previewID = ""
		fc.mu.Unlock()

		if r := doInternalJSON(t, srv, http.MethodPost, "/api/v1/rules/save", srv.Token(), rulePayload); r.Code != http.StatusOK {
			t.Fatalf("rules/save after preview cleared=%d %s", r.Code, r.Body.String())
		}
		if s := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), schedPayload); s.Code != http.StatusOK {
			t.Fatalf("schedules/save after preview cleared=%d %s", s.Code, s.Body.String())
		}
		if tRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), map[string]any{"targets": fc.cfg.Targets, "groups": fc.cfg.Groups}); tRec.Code != http.StatusOK {
			t.Fatalf("targets/save after preview cleared=%d %s", tRec.Code, tRec.Body.String())
		}
	})

	t.Run("后台换代且PreviewStatus返CodeBackendUnavailable时跨页一次自愈返200", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		fc.manageHook = func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPreviewStatus && req.ExpectedGeneration == "gen-1" {
				fc.mu.Lock()
				curGen := fc.gen
				fc.mu.Unlock()
				if curGen != "gen-1" {
					return model.ManagementResponse{}, model.NewError(model.CodeBackendUnavailable, "stale gen", nil)
				}
			}
			return next(ctx, req)
		}
		srv, _ := newInternalServer(t, fc)
		if rec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"}); rec.Code != http.StatusOK {
			t.Fatalf("preview/start=%d %s", rec.Code, rec.Body.String())
		}
		fc.mu.Lock()
		fc.gen = "gen-2"
		fc.mu.Unlock()

		if r := doInternalJSON(t, srv, http.MethodPost, "/api/v1/rules/save", srv.Token(), map[string]any{"rules": []automation.Rule{}}); r.Code != http.StatusOK {
			t.Fatalf("rules/save cross-gen self-heal=%d %s", r.Code, r.Body.String())
		}
		if s := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), map[string]any{"schedules": []scheduler.Schedule{}}); s.Code != http.StatusOK {
			t.Fatalf("schedules/save cross-gen self-heal=%d %s", s.Code, s.Body.String())
		}
	})

	t.Run("previewStart遇断连后Connected=false时hasActivePreview自动重连并一次返200", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		var dropStart atomic.Bool
		dropStart.Store(true)
		fc.manageHook = func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPreviewStart && dropStart.Load() {
				return model.ManagementResponse{}, errors.New("connection reset")
			}
			return next(ctx, req)
		}
		srv, svc := newInternalServer(t, fc)
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		svc.Close()
		// 构造 Connected == false && pending == false && unknown == true 状态。
		svc2 := app.New(func() (app.Client, error) { return fc, nil })
		t.Cleanup(svc2.Close)
		srv2, err := NewServer(Options{Service: svc2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv2.Close)
		srv2.targets.previewPending = false
		srv2.targets.previewUnknown = true
		srv2.targets.previewGeneration = "gen-1"
		dropStart.Store(false)

		if r := doInternalJSON(t, srv2, http.MethodPost, "/api/v1/rules/save", srv2.Token(), map[string]any{"rules": []automation.Rule{}}); r.Code != http.StatusOK {
			t.Fatalf("rules/save disconnected self-heal=%d %s", r.Code, r.Body.String())
		}
		// 无活动预览时保持零 IPC / 零 Reconnect。
		fc.mu.Lock()
		beforeStatus := fc.statusCalls
		fc.mu.Unlock()
		if srv2.targets.hasActivePreview(context.Background()) {
			t.Fatal("expected inactive preview fast path false")
		}
		fc.mu.Lock()
		afterStatus := fc.statusCalls
		fc.mu.Unlock()
		if afterStatus != beforeStatus {
			t.Fatalf("expected 0 IPC on inactive fast path, got %d -> %d", beforeStatus, afterStatus)
		}
	})
}

func TestTargetsPreviewRejectResetTerminalCacheAndSeqGuard(t *testing.T) {
	t.Run("预览启动确定性拒绝复位pending与unknown且可立即重起", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		var reject atomic.Bool
		reject.Store(true)
		fc.manageHook = func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPreviewStart && reject.Load() {
				return model.ManagementResponse{}, model.NewError(model.CodeUnsupportedOperation, "lg_input_alt unsupported", nil)
			}
			return next(ctx, req)
		}
		srv, _ := newInternalServer(t, fc)
		rec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("expected 501 original error, got %d %s", rec.Code, rec.Body.String())
		}
		srv.targets.mu.Lock()
		pending, unknown := srv.targets.previewPending, srv.targets.previewUnknown
		srv.targets.mu.Unlock()
		if pending || unknown {
			t.Fatalf("expected pending=false unknown=false after reject, got pending=%v unknown=%v", pending, unknown)
		}
		reject.Store(false)
		okRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		if okRec.Code != http.StatusOK {
			t.Fatalf("subsequent legal preview=%d %s", okRec.Code, okRec.Body.String())
		}
	})

	t.Run("终态completed后不再轮询且后台清会话仍稳定返回completed", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		srv, _ := newInternalServer(t, fc)
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		fc.mu.Lock()
		fc.previewState.State = "completed"
		fc.previewState.Phase = "finished"
		fc.mu.Unlock()
		first := doInternalJSON(t, srv, http.MethodGet, "/api/v1/targets/preview/status", "", nil)
		if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"state":"completed"`) {
			t.Fatalf("first terminal status=%d %s", first.Code, first.Body.String())
		}
		fc.mu.Lock()
		fc.previewID = ""
		callsBefore := fc.statusCalls
		fc.mu.Unlock()

		second := doInternalJSON(t, srv, http.MethodGet, "/api/v1/targets/preview/status", "", nil)
		if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"state":"completed"`) || strings.Contains(second.Body.String(), `"error":{`) {
			t.Fatalf("second terminal status=%d %s", second.Code, second.Body.String())
		}
		fc.mu.Lock()
		callsAfter := fc.statusCalls
		fc.mu.Unlock()
		if callsAfter != callsBefore {
			t.Fatalf("expected 0 extra preview/status IPC after terminal state, got %d -> %d", callsBefore, callsAfter)
		}
	})

	t.Run("旧startSeq慢轮询不覆写新预览且换代清空全部7个preview字段", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		srv, _ := newInternalServer(t, fc)
		// 启动旧预览状态并记录旧 seq。
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		srv.targets.mu.Lock()
		oldSeq := srv.targets.previewSeq
		oldSID := srv.targets.previewID
		oldGen := srv.targets.previewGeneration
		// 模拟新预览启动推进 previewSeq。
		srv.targets.previewSeq++
		srv.targets.previewID = "pv-2"
		srv.targets.mu.Unlock()

		// 后台返回 Session: nil，但由于 startSeq 已过期，不得清零 pv-2。
		fc.mu.Lock()
		fc.previewID = ""
		fc.mu.Unlock()
		srv.targets.previewMu.Lock()
		srv.targets.pollPreviewStatus(context.Background(), oldSeq, oldSID, oldGen)
		srv.targets.previewMu.Unlock()

		srv.targets.mu.Lock()
		if srv.targets.previewID != "pv-2" || srv.targets.preview == nil {
			srv.targets.mu.Unlock()
			t.Fatalf("stale pollPreviewStatus overwrote newer preview: id=%q preview=%v", srv.targets.previewID, srv.targets.preview)
		}
		srv.targets.resetPreviewLocked()
		if srv.targets.previewID != "" || srv.targets.previewGeneration != "" || srv.targets.preview != nil ||
			srv.targets.previewPending || srv.targets.previewUnknown || srv.targets.previewChecked || srv.targets.previewError != nil {
			srv.targets.mu.Unlock()
			t.Fatal("resetPreviewLocked did not clear all 7 preview* fields")
		}
		srv.targets.mu.Unlock()
	})
}

func TestSchedulesTimezoneAndDST(t *testing.T) {
	origLocaltime, origTimezone := localtimePath, timezonePath
	t.Cleanup(func() {
		localtimePath, timezonePath = origLocaltime, origTimezone
	})
	t.Setenv("TZ", "")

	dir := t.TempDir()
	localtimePath = filepath.Join(dir, "missing-localtime")
	timezonePath = filepath.Join(dir, "missing-timezone")
	if got := localIANATimezone(); got != "" {
		t.Fatalf("expected empty string when TZ and system files are unresolvable, got %q", got)
	}

	// 可注入 /etc/timezone 验证解析。
	tzFile := filepath.Join(dir, "timezone")
	if err := os.WriteFile(tzFile, []byte("Asia/Shanghai\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	timezonePath = tzFile
	if got := localIANATimezone(); got != "Asia/Shanghai" {
		t.Fatalf("expected Asia/Shanghai from timezonePath, got %q", got)
	}

	// TZ 带可选 ":" 前缀优先。
	t.Setenv("TZ", ":America/New_York")
	if got := localIANATimezone(); got != "America/New_York" {
		t.Fatalf("expected America/New_York from TZ, got %q", got)
	}

	// 夏令时跳日验证：2026-03-08 02:30 在 America/New_York 不存在，应跳至 2026-03-09T06:30:00Z。
	now := time.Date(2026, 3, 8, 6, 0, 0, 0, time.UTC)
	got, err := previewNextScheduleFire("02:30", "America/New_York", now)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("DST preview mismatch: got %s want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

func TestSchedulesAndRulesHardening(t *testing.T) {
	t.Run("schedules_commit_query空ID返400且不覆写活动commit", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		srv, _ := newInternalServer(t, fc)
		emptyRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/commit/query", srv.Token(), map[string]any{"commit_id": ""})
		if emptyRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on empty commit_id, got %d %s", emptyRec.Code, emptyRec.Body.String())
		}
		// 登记活动 commit 后查询无关 commit_id 不得覆写。
		srv.schedules.mu.Lock()
		srv.schedules.generation = "gen-1"
		srv.schedules.commit = &model.CommitStatus{ID: "sched-active", Kind: model.ManagementPrepareSchedules, Phase: model.CommitAccepted, PreparedGeneration: "gen-1"}
		srv.schedules.mu.Unlock()

		fc.mu.Lock()
		fc.commits["sched-other"] = model.CommitStatus{ID: "sched-other", Kind: model.ManagementPrepareSchedules, Phase: model.CommitApplied, PreparedGeneration: "gen-1"}
		fc.mu.Unlock()
		otherRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/commit/query", srv.Token(), map[string]any{"commit_id": "sched-other"})
		if otherRec.Code != http.StatusOK {
			t.Fatalf("other query=%d %s", otherRec.Code, otherRec.Body.String())
		}
		srv.schedules.mu.Lock()
		curID := srv.schedules.commit.ID
		srv.schedules.mu.Unlock()
		if curID != "sched-active" {
			t.Fatalf("unrelated commit query overwrote active commit: %q", curID)
		}
	})

	t.Run("schedules_apply未登记提交返409且跨模块Kind返502", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		fc.manageHook = func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementCommitStatus && req.CommitID == "unknown-1" {
				st := model.CommitStatus{ID: "unknown-1", Phase: model.CommitUnknown, Kind: ""}
				return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
			}
			if req.Action == model.ManagementCommitStatus && req.CommitID == "wrong-kind-1" {
				st := model.CommitStatus{ID: "wrong-kind-1", Phase: model.CommitAccepted, Kind: model.ManagementPrepareConfig, PreparedGeneration: "gen-1"}
				return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
			}
			return next(ctx, req)
		}
		srv, _ := newInternalServer(t, fc)
		unkRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": "unknown-1", "confirmed": true,
		})
		if unkRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for unregistered commit, got %d %s", unkRec.Code, unkRec.Body.String())
		}
		wrongRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": "wrong-kind-1", "confirmed": true,
		})
		if wrongRec.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 for cross-module commit kind, got %d %s", wrongRec.Code, wrongRec.Body.String())
		}
	})

	t.Run("schedules一键保存拒绝自愈与两阶段Apply恢复及孤儿解锁", func(t *testing.T) {
		var applyErr atomic.Pointer[error]
		var orphan atomic.Bool
		var keepAcc atomic.Bool
		fc := newInternalFakeClient(t)
		fc.manageHook = func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				if p := applyErr.Load(); p != nil && *p != nil {
					return model.ManagementResponse{}, *p
				}
			}
			if req.Action == model.ManagementCommitStatus {
				if orphan.Load() {
					st := model.CommitStatus{ID: req.CommitID, Phase: model.CommitUnknown, Kind: ""}
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				}
				if keepAcc.Load() {
					st := model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareSchedules, Phase: model.CommitAccepted, PreparedGeneration: "gen-1"}
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				}
			}
			return next(ctx, req)
		}
		srv, _ := newInternalServer(t, fc)

		// One-click ApplyCommit retryable rejection -> 409 retryable:true & clears m.commit
		retryErr := error(func() error {
			e := model.NewError(model.CodeBackendUnavailable, "busy", nil)
			e.Retryable = true
			return e
		}())
		applyErr.Store(&retryErr)
		saveRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), map[string]any{"schedules": []scheduler.Schedule{}})
		if saveRec.Code != http.StatusConflict || !strings.Contains(saveRec.Body.String(), `"retryable":true`) {
			t.Fatalf("schedules/save retryable=%d %s", saveRec.Code, saveRec.Body.String())
		}
		srv.schedules.mu.Lock()
		if srv.schedules.commit != nil {
			srv.schedules.mu.Unlock()
			t.Fatal("expected schedules commit cleared after deterministic reject")
		}
		srv.schedules.mu.Unlock()

		// Two-phase Prepare -> Apply app.ErrBusy -> restores applySent=false & CommitAccepted
		applyErr.Store(nil)
		prepRec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/prepare", srv.Token(), map[string]any{
			"generation": "gen-1", "schedules": []scheduler.Schedule{},
		})
		if prepRec.Code != http.StatusOK {
			t.Fatalf("prepare=%d %s", prepRec.Code, prepRec.Body.String())
		}
		var pr model.ManagementResponse
		_ = json.Unmarshal(prepRec.Body.Bytes(), &pr)

		busyErr := error(app.ErrBusy)
		applyErr.Store(&busyErr)
		appBusy := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": pr.Commit.ID, "confirmed": true,
		})
		if appBusy.Code != http.StatusConflict || !strings.Contains(appBusy.Body.String(), `"retryable":true`) {
			t.Fatalf("expected 409 retryable on schedule apply ErrBusy, got %d %s", appBusy.Code, appBusy.Body.String())
		}
		srv.schedules.mu.Lock()
		if srv.schedules.applySent || srv.schedules.commit == nil || srv.schedules.commit.Phase != model.CommitAccepted {
			srv.schedules.mu.Unlock()
			t.Fatalf("expected applySent=false and CommitAccepted restored, got applySent=%v commit=%+v", srv.schedules.applySent, srv.schedules.commit)
		}
		srv.schedules.mu.Unlock()
		// 桩从 client.Management 直接返回 app.ErrBusy 时 desktop/app 会保守置 connected=false，此处补重连以续测超时恢复路径。
		if rec := doInternalJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil); rec.Code != http.StatusOK {
			t.Fatalf("reconnect after mocked ErrBusy=%d %s", rec.Code, rec.Body.String())
		}

		// Apply timeout -> query returns CommitAccepted -> resets applySent=false -> retry Apply 200
		toErr := error(model.NewError(model.CodeTimeout, "timeout", nil))
		applyErr.Store(&toErr)
		appTO := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": pr.Commit.ID, "confirmed": true,
		})
		if appTO.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on timeout, got %d", appTO.Code)
		}
		// While applySent==true, orphan response keeps commit locked
		orphan.Store(true)
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil)
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/commit/query", srv.Token(), map[string]any{"commit_id": pr.Commit.ID})
		srv.schedules.mu.Lock()
		if srv.schedules.commit == nil || !srv.schedules.applySent {
			srv.schedules.mu.Unlock()
			t.Fatal("must keep commit locked on orphan response when applySent==true")
		}
		srv.schedules.mu.Unlock()
		orphan.Store(false)

		keepAcc.Store(true)
		_ = doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/commit/query", srv.Token(), map[string]any{"commit_id": pr.Commit.ID})
		keepAcc.Store(false)
		srv.schedules.mu.Lock()
		if srv.schedules.applySent {
			srv.schedules.mu.Unlock()
			t.Fatal("expected applySent=false after CommitAccepted query")
		}
		srv.schedules.mu.Unlock()

		applyErr.Store(nil)
		if okApp := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": pr.Commit.ID, "confirmed": true,
		}); okApp.Code != http.StatusOK {
			t.Fatalf("retry apply=%d %s", okApp.Code, okApp.Body.String())
		}
	})

	t.Run("rules/save与schedules/save单次预读复用", func(t *testing.T) {
		fc := newInternalFakeClient(t)
		srv, _ := newInternalServer(t, fc)
		if r := doInternalJSON(t, srv, http.MethodPost, "/api/v1/rules/save", srv.Token(), map[string]any{"rules": []automation.Rule{}}); r.Code != http.StatusOK {
			t.Fatalf("rules/save=%d %s", r.Code, r.Body.String())
		}
		fc.mu.Lock()
		snapAfterRules := fc.snapCalls
		fc.mu.Unlock()
		// validateDraft 1 次 + HotReloadSync 1 次 + buildRulesState 1 次 = 3 次（已移除入口冗余预读的 4 次）。
		if snapAfterRules != 3 {
			t.Fatalf("expected 3 snapshot calls for rules/save (validate + HotReloadSync + rebuild), got %d", snapAfterRules)
		}

		if s := doInternalJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), map[string]any{"schedules": []scheduler.Schedule{}}); s.Code != http.StatusOK {
			t.Fatalf("schedules/save=%d %s", s.Code, s.Body.String())
		}
		fc.mu.Lock()
		schedCalls := fc.schedCalls
		fc.mu.Unlock()
		// validateDraft 1 次 + buildSchedulesState 1 次 = 2 次。
		if schedCalls != 2 {
			t.Fatalf("expected 2 schedules_state calls for schedules/save (1 validate + 1 rebuild), got %d", schedCalls)
		}
	})
}
