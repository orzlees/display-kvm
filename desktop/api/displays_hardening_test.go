package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/model"
)

// controllableDisplaysClient 包装 fakeClient，按需注入确定性拒绝、超时、孤儿提交、
// 预览忙态与 VCP 读回观测等负向分支，不修改共享 server_test.go 测试桩。
type controllableDisplaysClient struct {
	*fakeClient
	mu             sync.Mutex
	onManagement   func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error)
	enumerateEmpty bool
}

func (c *controllableDisplaysClient) Enumerate(ctx context.Context) ([]model.Device, error) {
	c.mu.Lock()
	empty := c.enumerateEmpty
	c.mu.Unlock()
	if empty {
		return []model.Device{}, nil
	}
	return c.fakeClient.Enumerate(ctx)
}

func (c *controllableDisplaysClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	hook := c.onManagement
	c.mu.Unlock()
	next := func() (model.ManagementResponse, error) {
		return c.fakeClient.Management(ctx, req)
	}
	if hook != nil {
		return hook(ctx, req, next)
	}
	return next()
}

func newControllableDisplayServer(t *testing.T, cc *controllableDisplaysClient, connect bool) (*api.Server, *app.Service) {
	t.Helper()
	svc := app.New(func() (app.Client, error) { return cc, nil })
	t.Cleanup(svc.Close)
	if connect {
		if err := svc.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, svc
}

func doJSONWithCtx(t *testing.T, ctx context.Context, srv *api.Server, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf).WithContext(ctx)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set(api.TokenHeader, token)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestDisplaysBatchBindSwapAndConflict(t *testing.T) {
	fc := newFakeClient(t)
	fc.hotReloadOnApply = true
	fc.cfg.Displays = append(fc.cfg.Displays, model.Display{
		ID:       "third",
		Name:     "Third Monitor",
		Identity: model.IdentityHints{Manufacturer: "SAM", ProductCode: "3003", Serial: "SN-003", Path: "/dev/i2c-3"},
		Binding:  &model.Binding{Path: "/dev/i2c-3"},
	})
	fc.devices = append(fc.devices, model.Device{
		BackendID: "dev-3",
		Name:      "Third Monitor",
		Identity:  model.IdentityHints{Manufacturer: "SAM", ProductCode: "3003", Serial: "SN-003", Path: "/dev/i2c-3"},
	})
	cc := &controllableDisplaysClient{fakeClient: fc}
	srv, _ := newControllableDisplayServer(t, cc, true)

	// 1. 负向校验：未确认 / 空列表 / 重复 backend_id / 重复 display_id / 未知设备 / 抢占第三屏
	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"unconfirmed", map[string]any{
			"confirmed": false,
			"bindings":  []map[string]any{{"display_id": "left", "backend_id": "dev-2"}},
		}, http.StatusBadRequest},
		{"empty_bindings", map[string]any{
			"confirmed": true,
			"bindings":  []map[string]any{},
		}, http.StatusBadRequest},
		{"duplicate_backend_id", map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-1"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		}, http.StatusBadRequest},
		{"duplicate_display_id", map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-1"},
				{"display_id": "left", "backend_id": "dev-2"},
			},
		}, http.StatusBadRequest},
		{"unknown_backend_id", map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-missing"},
			},
		}, http.StatusNotFound},
		{"steal_non_participating_third", map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-3"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		}, http.StatusConflict},
	}
	for _, tc := range cases {
		rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), tc.body)
		if rec.Code != tc.want {
			t.Fatalf("%s: expected %d, got %d: %s", tc.name, tc.want, rec.Code, rec.Body.String())
		}
	}
	if fc.applyCount != 0 {
		t.Fatalf("rejected batch binds must not apply, got applyCount=%d", fc.applyCount)
	}

	// 2. 正向原子双屏路径互换（left ↔ right），保留原 DisplayID/Targets，支持可选改名
	swapRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), map[string]any{
		"confirmed": true,
		"bindings": []map[string]any{
			{"display_id": "left", "backend_id": "dev-2"},
			{"display_id": "right", "backend_id": "dev-1", "name": "Right Swapped"},
		},
	})
	if swapRec.Code != http.StatusOK {
		t.Fatalf("swap bind-batch failed: %d %s", swapRec.Code, swapRec.Body.String())
	}
	var state struct {
		Displays []struct {
			ID            model.DisplayID  `json:"id"`
			Name          string           `json:"name"`
			Binding       *model.Binding   `json:"binding"`
			MatchStatus   string           `json:"match_status"`
			MappedTargets []model.TargetID `json:"mapped_targets"`
		} `json:"displays"`
	}
	if err := json.Unmarshal(swapRec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	byID := make(map[model.DisplayID]struct {
		Name          string
		Path          string
		MatchStatus   string
		MappedTargets []model.TargetID
	})
	for _, d := range state.Displays {
		p := ""
		if d.Binding != nil {
			p = d.Binding.Path
		}
		byID[d.ID] = struct {
			Name          string
			Path          string
			MatchStatus   string
			MappedTargets []model.TargetID
		}{d.Name, p, d.MatchStatus, d.MappedTargets}
	}
	if byID["left"].Path != "/dev/i2c-2" || byID["left"].MatchStatus != "matched" || byID["left"].Name != "Left Monitor" || len(byID["left"].MappedTargets) != 2 {
		t.Fatalf("unexpected left display after swap: %+v", byID["left"])
	}
	if byID["right"].Path != "/dev/i2c-1" || byID["right"].MatchStatus != "matched" || byID["right"].Name != "Right Swapped" || len(byID["right"].MappedTargets) != 1 {
		t.Fatalf("unexpected right display after swap: %+v", byID["right"])
	}
	if byID["third"].Path != "/dev/i2c-3" || byID["third"].MatchStatus != "matched" {
		t.Fatalf("third display must remain untouched: %+v", byID["third"])
	}
}

func TestDisplaysMatchStatusStatesAndBackfillConsistency(t *testing.T) {
	// 1. 未连接且未 scan -> unconfirmed
	fcOff := newFakeClient(t)
	ccOff := &controllableDisplaysClient{fakeClient: fcOff}
	srvOff, _ := newControllableDisplayServer(t, ccOff, false)
	recOff := doJSON(t, srvOff, http.MethodGet, "/api/v1/displays", "", nil)
	if recOff.Code != http.StatusOK {
		t.Fatalf("offline get=%d %s", recOff.Code, recOff.Body.String())
	}
	var stOff struct {
		Displays []struct {
			ID          model.DisplayID `json:"id"`
			MatchStatus string          `json:"match_status"`
		} `json:"displays"`
	}
	_ = json.Unmarshal(recOff.Body.Bytes(), &stOff)
	if len(stOff.Displays) != 0 {
		t.Fatalf("expected empty displays when never connected, got %+v", stOff.Displays)
	}

	// 2. 已连接且枚举为 0 台物理显示器 -> 首屏与换代后均返回 "missing"（非 "unconfirmed"）
	fcZero := newFakeClient(t)
	fcZero.devices = []model.Device{}
	ccZero := &controllableDisplaysClient{fakeClient: fcZero, enumerateEmpty: true}
	srvZero, _ := newControllableDisplayServer(t, ccZero, true)
	recZero := doJSON(t, srvZero, http.MethodGet, "/api/v1/displays", "", nil)
	if recZero.Code != http.StatusOK {
		t.Fatalf("zero-device get=%d %s", recZero.Code, recZero.Body.String())
	}
	var stZero struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CanBind    bool                    `json:"can_bind"`
		Displays   []struct {
			ID          model.DisplayID `json:"id"`
			MatchStatus string          `json:"match_status"`
		} `json:"displays"`
	}
	if err := json.Unmarshal(recZero.Body.Bytes(), &stZero); err != nil {
		t.Fatal(err)
	}
	if stZero.CanBind || len(stZero.Displays) != 2 {
		t.Fatalf("unexpected zero-device view: %+v", stZero)
	}
	for _, d := range stZero.Displays {
		if d.MatchStatus != "missing" {
			t.Fatalf("expected connected 0-device display %s match_status=missing, got %q", d.ID, d.MatchStatus)
		}
	}
	// 换代后同样保持 missing
	fcZero.mu.Lock()
	fcZero.generation = "gen-2"
	fcZero.mu.Unlock()
	recZero2 := doJSON(t, srvZero, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(recZero2.Body.Bytes(), &stZero)
	if stZero.Generation != "gen-2" {
		t.Fatalf("expected gen-2, got %q", stZero.Generation)
	}
	for _, d := range stZero.Displays {
		if d.MatchStatus != "missing" {
			t.Fatalf("expected post-reload 0-device display %s match_status=missing, got %q", d.ID, d.MatchStatus)
		}
	}

	// 3. quick-bind 回退 DiagnoseBackend 补查写回 m.devices 后即便提交失败，视图 match_status 与 CanBind 仍保持一致
	fcZero.mu.Lock()
	fcZero.devices = []model.Device{
		{BackendID: "dev-1", Name: "Left Monitor", Identity: model.IdentityHints{Manufacturer: "DEL", ProductCode: "1001", Serial: "SN-SECRET-001", Path: "/dev/i2c-1"}},
		{BackendID: "dev-2", Name: "Right Monitor", Identity: model.IdentityHints{Manufacturer: "LGD", ProductCode: "1002", Serial: "SN-SECRET-002", Path: "/dev/i2c-2"}},
	}
	fcZero.mu.Unlock()
	ccZero.mu.Lock()
	ccZero.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementPrepareConfig {
			return model.ManagementResponse{}, model.NewError(model.CodeInvalidConfig, "配置校验拒绝", nil)
		}
		return next()
	}
	ccZero.mu.Unlock()

	qbFail := doJSON(t, srvZero, http.MethodPost, "/api/v1/displays/quick-bind", srvZero.Token(), map[string]any{
		"display_id": "left",
		"backend_id": "dev-1",
		"name":       "Left Monitor",
	})
	if qbFail.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on rejected prepare, got %d: %s", qbFail.Code, qbFail.Body.String())
	}
	afterFail := doJSON(t, srvZero, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(afterFail.Body.Bytes(), &stZero)
	if !stZero.CanBind {
		t.Fatalf("expected CanBind=true after DiagnoseBackend backfill writeback")
	}
	for _, d := range stZero.Displays {
		if d.MatchStatus != "matched" {
			t.Fatalf("expected display %s match_status=matched after DiagnoseBackend backfill, got %q", d.ID, d.MatchStatus)
		}
	}
}

func TestDisplaysPrepareRecoveryAndCommitLifecycle(t *testing.T) {
	t.Run("Prepare与一键保存确定性拒绝自愈及Apply超时保护", func(t *testing.T) {
		fc := newFakeClient(t)
		fc.hotReloadOnApply = true
		cc := &controllableDisplaysClient{fakeClient: fc}
		srv, _ := newControllableDisplayServer(t, cc, true)
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)

		// 1. 一键 bind-batch 在 Prepare 阶段遇确定性拒绝 -> 清空 m.commit 可立即重试
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig {
				return model.ManagementResponse{}, model.NewError(model.CodeInvalidConfig, "bad cfg", nil)
			}
			return next()
		}
		cc.mu.Unlock()
		rec1 := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-2"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		})
		if rec1.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on Prepare rejection, got %d: %s", rec1.Code, rec1.Body.String())
		}

		// 2. 一键 bind-batch 在 ApplyCommit 阶段遇瞬态忙拒（Retryable=true）-> 409 retryable:true 且清空 m.commit
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				err := model.NewError(model.CodeBackendUnavailable, "正在执行预览", nil)
				err.Retryable = true
				return model.ManagementResponse{}, err
			}
			return next()
		}
		cc.mu.Unlock()
		rec2 := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-2"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		})
		if rec2.Code != http.StatusConflict {
			t.Fatalf("expected 409 on retryable ApplyCommit rejection, got %d: %s", rec2.Code, rec2.Body.String())
		}
		var errBody api.ErrorResponse
		_ = json.Unmarshal(rec2.Body.Bytes(), &errBody)
		if !errBody.Retryable {
			t.Fatalf("expected retryable=true, got %+v", errBody)
		}

		// 3. 恢复后立即重发可成功，证明 m.commit 已归零
		cc.mu.Lock()
		cc.onManagement = nil
		cc.mu.Unlock()
		rec3 := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-2"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		})
		if rec3.Code != http.StatusOK {
			t.Fatalf("expected 200 immediately after rejection recovery, got %d: %s", rec3.Code, rec3.Body.String())
		}

		// 4. 一键 bind-batch 在 CommitApplying 终态轮询超时 -> 504 且保留 m.commit 受保护
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				return model.ManagementResponse{
					Generation: fc.generation,
					Commit: &model.CommitStatus{
						ID:                 req.CommitID,
						Kind:               model.ManagementPrepareConfig,
						Phase:              model.CommitApplying,
						PreparedGeneration: fc.generation,
					},
				}, nil
			}
			if req.Action == model.ManagementCommitStatus {
				return model.ManagementResponse{
					Generation: fc.generation,
					Commit: &model.CommitStatus{
						ID:                 req.CommitID,
						Kind:               model.ManagementPrepareConfig,
						Phase:              model.CommitApplying,
						PreparedGeneration: fc.generation,
					},
				}, nil
			}
			return next()
		}
		cc.mu.Unlock()
		shortCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		timeoutRec := doJSONWithCtx(t, shortCtx, srv, http.MethodPost, "/api/v1/displays/bind-batch", srv.Token(), map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-1"},
				{"display_id": "right", "backend_id": "dev-2"},
			},
		})
		if timeoutRec.Code != http.StatusGatewayTimeout {
			t.Fatalf("expected 504 on applying timeout, got %d: %s", timeoutRec.Code, timeoutRec.Body.String())
		}
		stRec := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
		var st struct {
			CanBind bool `json:"can_bind"`
			Commit  *struct {
				ID       model.RequestID `json:"id"`
				CanApply bool            `json:"can_apply"`
				CanQuery bool            `json:"can_query"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &st)
		if st.Commit == nil || st.Commit.ID == "" || st.Commit.CanApply || !st.Commit.CanQuery || st.CanBind {
			t.Fatalf("expected protected pending commit after 504 timeout, got %+v", st)
		}

		// 5. CommitFailed 终态应清空 m.commit 并返回错误
		fc2 := newFakeClient(t)
		cc2 := &controllableDisplaysClient{fakeClient: fc2}
		cc2.mu.Lock()
		cc2.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				return model.ManagementResponse{
					Generation: fc2.generation,
					Commit: &model.CommitStatus{
						ID:                 req.CommitID,
						Kind:               model.ManagementPrepareConfig,
						Phase:              model.CommitFailed,
						PreparedGeneration: fc2.generation,
						Error:              model.NewError(model.CodeIO, "disk full", nil),
					},
				}, nil
			}
			return next()
		}
		cc2.mu.Unlock()
		srv2, _ := newControllableDisplayServer(t, cc2, true)
		_ = doJSON(t, srv2, http.MethodGet, "/api/v1/displays", "", nil)
		failRec := doJSON(t, srv2, http.MethodPost, "/api/v1/displays/bind-batch", srv2.Token(), map[string]any{
			"confirmed": true,
			"bindings": []map[string]any{
				{"display_id": "left", "backend_id": "dev-2"},
				{"display_id": "right", "backend_id": "dev-1"},
			},
		})
		if failRec.Code < 400 {
			t.Fatalf("expected error status on CommitFailed, got %d: %s", failRec.Code, failRec.Body.String())
		}
		st2 := doJSON(t, srv2, http.MethodGet, "/api/v1/displays", "", nil)
		var state2 struct {
			Commit any `json:"commit"`
		}
		_ = json.Unmarshal(st2.Body.Bytes(), &state2)
		if state2.Commit != nil {
			t.Fatalf("expected CommitFailed to clear m.commit, got %+v", state2.Commit)
		}
	})

	t.Run("两阶段Apply拒绝与同代CommitAccepted复位及孤儿CommitUnknown解锁", func(t *testing.T) {
		fc := newFakeClient(t)
		cc := &controllableDisplaysClient{fakeClient: fc}
		srv, _ := newControllableDisplayServer(t, cc, true)
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)

		// Prepare 两阶段提交
		prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind", srv.Token(), map[string]any{
			"generation": "gen-1",
			"display_id": "left",
			"name":       "Left Updated",
			"backend_id": "dev-1",
			"confirmed":  true,
		})
		if prepRec.Code != http.StatusOK {
			t.Fatalf("prepare bind=%d %s", prepRec.Code, prepRec.Body.String())
		}
		var prepState struct {
			Commit struct {
				ID       model.RequestID `json:"id"`
				CanApply bool            `json:"can_apply"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(prepRec.Body.Bytes(), &prepState)
		if prepState.Commit.ID == "" || !prepState.Commit.CanApply {
			t.Fatalf("expected can_apply=true, got %+v", prepState)
		}

		// 1. Apply 遭确定性拒绝（CodeBackendUnavailable{Retryable:true}）-> 409 且恢复 can_apply=true
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				err := model.NewError(model.CodeBackendUnavailable, "busy preview", nil)
				err.Retryable = true
				return model.ManagementResponse{}, err
			}
			return next()
		}
		cc.mu.Unlock()
		applyBusy := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if applyBusy.Code != http.StatusConflict {
			t.Fatalf("expected 409 on retryable busy Apply, got %d: %s", applyBusy.Code, applyBusy.Body.String())
		}
		afterBusy := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
		_ = json.Unmarshal(afterBusy.Body.Bytes(), &prepState)
		if !prepState.Commit.CanApply {
			t.Fatalf("expected CanApply restored to true after deterministic Apply rejection, got %+v", prepState)
		}

		// 2. Apply 遇传输超时（包未达后台，后台仍为 CommitAccepted）-> 503，直接重放返 409，
		// 调用同代 commit/query 确认 CommitAccepted 后复位 can_apply=true，随后重试 Apply 成功。
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				return model.ManagementResponse{}, model.NewError(model.CodeTimeout, "timeout before daemon", nil)
			}
			return next()
		}
		cc.mu.Unlock()
		applyTO := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if applyTO.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on Apply timeout, got %d: %s", applyTO.Code, applyTO.Body.String())
		}
		directReplay := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if directReplay.Code != http.StatusConflict {
			t.Fatalf("expected 409 on direct Apply replay after timeout, got %d", directReplay.Code)
		}
		queryAccepted := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", srv.Token(), map[string]any{
			"commit_id": prepState.Commit.ID,
		})
		if queryAccepted.Code != http.StatusOK {
			t.Fatalf("query accepted=%d %s", queryAccepted.Code, queryAccepted.Body.String())
		}
		_ = json.Unmarshal(queryAccepted.Body.Bytes(), &prepState)
		if !prepState.Commit.CanApply {
			t.Fatalf("expected same-gen CommitAccepted query to restore CanApply=true, got %+v", prepState)
		}

		// 3. Query 返回 CommitFailed 时绝不重开 CanApply
		cc.mu.Lock()
		cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementCommitStatus {
				return model.ManagementResponse{
					Generation: fc.generation,
					Commit: &model.CommitStatus{
						ID:                 req.CommitID,
						Kind:               model.ManagementPrepareConfig,
						Phase:              model.CommitFailed,
						PreparedGeneration: fc.generation,
						Error:              model.NewError(model.CodeIO, "apply failed", nil),
					},
				}, nil
			}
			return next()
		}
		cc.mu.Unlock()
		queryFailed := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", srv.Token(), map[string]any{
			"commit_id": prepState.Commit.ID,
		})
		if queryFailed.Code != http.StatusOK {
			t.Fatalf("query failed status=%d: %s", queryFailed.Code, queryFailed.Body.String())
		}
		var failedState struct {
			Commit struct {
				Phase    model.CommitPhase `json:"phase"`
				CanApply bool              `json:"can_apply"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(queryFailed.Body.Bytes(), &failedState); err != nil {
			t.Fatal(err)
		}
		if failedState.Commit.Phase != model.CommitFailed || failedState.Commit.CanApply {
			t.Fatalf("CommitFailed must never reopen CanApply, got %+v", failedState)
		}

		// 4. 正常重试 Apply 前复位一次 Accepted 即可成功（使用新服务器测孤儿 CommitUnknown 解锁）
		fcOrph := newFakeClient(t)
		ccOrph := &controllableDisplaysClient{fakeClient: fcOrph}
		var orphanID model.RequestID
		ccOrph.mu.Lock()
		ccOrph.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig {
				orphanID = req.CommitID
				return model.ManagementResponse{}, errors.New("connection lost during prepare")
			}
			if req.Action == model.ManagementCommitStatus {
				return model.ManagementResponse{
					Generation: fcOrph.generation,
					Commit: &model.CommitStatus{
						ID:    req.CommitID,
						Phase: model.CommitUnknown,
						Kind:  "",
					},
				}, nil
			}
			return next()
		}
		ccOrph.mu.Unlock()
		srvOrph, _ := newControllableDisplayServer(t, ccOrph, true)
		_ = doJSON(t, srvOrph, http.MethodGet, "/api/v1/displays", "", nil)
		lostRec := doJSON(t, srvOrph, http.MethodPost, "/api/v1/displays/bind", srvOrph.Token(), map[string]any{
			"generation": "gen-1", "display_id": "left", "name": "Left", "backend_id": "dev-1", "confirmed": true,
		})
		if lostRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on ambiguous Prepare loss, got %d: %s", lostRec.Code, lostRec.Body.String())
		}
		qOrph := doJSON(t, srvOrph, http.MethodPost, "/api/v1/displays/commit/query", srvOrph.Token(), map[string]any{
			"commit_id": orphanID,
		})
		if qOrph.Code != http.StatusOK {
			t.Fatalf("orphan query=%d %s", qOrph.Code, qOrph.Body.String())
		}
		var orphState struct {
			CanScan bool `json:"can_scan"`
			Commit  any  `json:"commit"`
		}
		_ = json.Unmarshal(qOrph.Body.Bytes(), &orphState)
		if orphState.Commit != nil || !orphState.CanScan {
			t.Fatalf("expected same-gen orphan CommitUnknown(Kind=='') to unlock page, got %+v", orphState)
		}

		// 5. 活动预备单期间查询无关 commit_id 必须返 409 且不清空原 m.commit
		fcGuard := newFakeClient(t)
		ccGuard := &controllableDisplaysClient{fakeClient: fcGuard}
		var activeID model.RequestID
		queryCalls := 0
		ccGuard.mu.Lock()
		ccGuard.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig {
				activeID = req.CommitID
				return model.ManagementResponse{}, errors.New("lost prepare reply")
			}
			if req.Action == model.ManagementCommitStatus {
				queryCalls++
				return model.ManagementResponse{
					Generation: fcGuard.generation,
					Commit: &model.CommitStatus{
						ID:    req.CommitID,
						Phase: model.CommitUnknown,
						Kind:  "",
					},
				}, nil
			}
			return next()
		}
		ccGuard.mu.Unlock()
		srvGuard, _ := newControllableDisplayServer(t, ccGuard, true)
		_ = doJSON(t, srvGuard, http.MethodGet, "/api/v1/displays", "", nil)
		_ = doJSON(t, srvGuard, http.MethodPost, "/api/v1/displays/bind", srvGuard.Token(), map[string]any{
			"generation": "gen-1", "display_id": "left", "name": "Left", "backend_id": "dev-1", "confirmed": true,
		})
		unrelatedQuery := doJSON(t, srvGuard, http.MethodPost, "/api/v1/displays/commit/query", srvGuard.Token(), map[string]any{
			"commit_id": "unrelated-commit-id",
		})
		if unrelatedQuery.Code != http.StatusConflict || queryCalls != 0 {
			t.Fatalf("expected 409 with 0 daemon queries for unrelated commit_id, got code=%d calls=%d body=%s", unrelatedQuery.Code, queryCalls, unrelatedQuery.Body.String())
		}
		stillPending := doJSON(t, srvGuard, http.MethodGet, "/api/v1/displays", "", nil)
		var guardState struct {
			Commit *struct {
				ID model.RequestID `json:"id"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(stillPending.Body.Bytes(), &guardState)
		if guardState.Commit == nil || guardState.Commit.ID != activeID {
			t.Fatalf("unrelated commit/query must preserve active m.commit %q, got %+v", activeID, guardState.Commit)
		}
	})
}

func TestDisplaysPreviewIsolationTrialGatesObservedAndVCP0x60(t *testing.T) {
	fc := newFakeClient(t)
	fc.vcpValues[vcpKey("left", 0x60)] = 15
	fc.vcpValues[vcpKey("right", 0x60)] = 17
	cc := &controllableDisplaysClient{fakeClient: fc}
	srv, _ := newControllableDisplayServer(t, cc, true)

	// 1. 先建立健康 DDC 缓存
	probeOK := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{})
	if probeOK.Code != http.StatusOK {
		t.Fatalf("initial probe-all=%d", probeOK.Code)
	}

	// 2. 模拟后台活跃 5s 预览返回瞬态 CodeBackendUnavailable{Retryable:true}
	// probe-all(force=true) 与 inspect 均不得覆写健康 DDC 缓存！
	cc.mu.Lock()
	cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementDiagnose || req.Action == model.ManagementVCPGet {
			var d model.ManagementDiagnoseData
			_ = json.Unmarshal(req.Data, &d)
			if req.Action == model.ManagementVCPGet || d.DisplayID != "" {
				err := model.NewError(model.CodeBackendUnavailable, "正在执行 5s 预览", nil)
				err.Retryable = true
				return model.ManagementResponse{}, err
			}
		}
		return next()
	}
	cc.mu.Unlock()

	probeBusy := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{"force": true})
	if probeBusy.Code != http.StatusOK {
		t.Fatalf("probe-all during preview=%d %s", probeBusy.Code, probeBusy.Body.String())
	}
	var diagState struct {
		Diagnostics map[model.DisplayID]*api.DisplayDiagnosticSnapshot `json:"diagnostics"`
	}
	_ = json.Unmarshal(probeBusy.Body.Bytes(), &diagState)
	if diagState.Diagnostics["left"] == nil || diagState.Diagnostics["left"].DDCStatus != "ok" || diagState.Diagnostics["left"].CurrentInputLabel != "DisplayPort 1 (15)" {
		t.Fatalf("healthy left cache was corrupted by transient busy error: %+v", diagState.Diagnostics["left"])
	}
	inspBusy := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", srv.Token(), map[string]any{"generation": "gen-1"})
	if inspBusy.Code != http.StatusConflict {
		t.Fatalf("expected 409 on retryable inspect during preview, got %d: %s", inspBusy.Code, inspBusy.Body.String())
	}

	// 3. 真实硬件 CodeTransport 仍应记为 ddc_status="error"
	cc.mu.Lock()
	cc.onManagement = nil
	cc.mu.Unlock()
	fc.mu.Lock()
	fc.vcpGetErr = map[string]error{
		vcpKey("right", 0x60): model.NewError(model.CodeTransport, "DDC bus error", nil),
	}
	fc.mu.Unlock()
	probeErr := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{"force": true})
	_ = json.Unmarshal(probeErr.Body.Bytes(), &diagState)
	if diagState.Diagnostics["right"] == nil || diagState.Diagnostics["right"].DDCStatus != "error" {
		t.Fatalf("real transport error must still record ddc_status=error, got %+v", diagState.Diagnostics["right"])
	}

	// 4. VCP 0x60 写入同步更新/失效诊断缓存，非 0x60 写不影响输入缓存；未 probe 屏带有效观测时直接初始化缓存。
	cc.mu.Lock()
	cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementVCPSet {
			var d model.VCPWriteRequest
			_ = json.Unmarshal(req.Data, &d)
			if d.Code == 0x60 && d.Value == 18 {
				now := time.Now().UTC()
				val := uint16(18)
				res := model.VCPResult{
					DisplayID: d.DisplayID,
					Code:      0x60,
					Value:     &val,
					SentAt:    &now,
					Observation: &model.VCPObservation{
						Code:       0x60,
						Value:      18,
						ObservedAt: now,
					},
				}
				raw, _ := json.Marshal(res)
				return model.ManagementResponse{Generation: fc.generation, Data: raw}, nil
			}
		}
		return next()
	}
	cc.mu.Unlock()
	// 尚未 probe 的新服务器直接 VCP 0x60 切源带观测应初始化 m.diagnostics[left]。
	srvUnprobed, _ := newControllableDisplayServer(t, cc, true)
	unprobedSet := doJSON(t, srvUnprobed, http.MethodPut, "/api/v1/displays/left/vcp", srvUnprobed.Token(), map[string]any{"code": 0x60, "value": 18})
	if unprobedSet.Code != http.StatusOK {
		t.Fatalf("unprobed vcp set 0x60 with obs=%d", unprobedSet.Code)
	}
	unprobedGet := doJSON(t, srvUnprobed, http.MethodGet, "/api/v1/displays", "", nil)
	var unprobedDiag struct {
		Diagnostics map[model.DisplayID]*api.DisplayDiagnosticSnapshot `json:"diagnostics"`
	}
	_ = json.Unmarshal(unprobedGet.Body.Bytes(), &unprobedDiag)
	if unprobedDiag.Diagnostics["left"] == nil || unprobedDiag.Diagnostics["left"].CurrentInputValue == nil || *unprobedDiag.Diagnostics["left"].CurrentInputValue != 18 || unprobedDiag.Diagnostics["left"].CurrentInputLabel != "HDMI 2 (18)" {
		t.Fatalf("expected unprobed VCP 0x60 write with observation to initialize cache, got %+v", unprobedDiag.Diagnostics["left"])
	}
	setObs := doJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", srv.Token(), map[string]any{"code": 0x60, "value": 18})
	if setObs.Code != http.StatusOK {
		t.Fatalf("vcp set 0x60 with obs=%d", setObs.Code)
	}
	afterSetObs := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(afterSetObs.Body.Bytes(), &diagState)
	if diagState.Diagnostics["left"].CurrentInputValue == nil || *diagState.Diagnostics["left"].CurrentInputValue != 18 || diagState.Diagnostics["left"].CurrentInputLabel != "HDMI 2 (18)" {
		t.Fatalf("expected VCP 0x60 write with observation to sync cache, got %+v", diagState.Diagnostics["left"])
	}
	// 非 0x60（亮度）不影响输入缓存
	_ = doJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", srv.Token(), map[string]any{"code": 0x10, "value": 50})
	afterBright := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(afterBright.Body.Bytes(), &diagState)
	if diagState.Diagnostics["left"].CurrentInputLabel != "HDMI 2 (18)" {
		t.Fatalf("brightness write must not alter input cache, got %+v", diagState.Diagnostics["left"])
	}
	// 0x60 写无读回观测时失效旧输入缓存
	_ = doJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", srv.Token(), map[string]any{"code": 0x60, "value": 17})
	afterNoObs := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(afterNoObs.Body.Bytes(), &diagState)
	if diagState.Diagnostics["left"].CurrentInputValue != nil || diagState.Diagnostics["left"].CurrentInputLabel != "" {
		t.Fatalf("expected VCP 0x60 write without observation to clear stale input cache, got %+v", diagState.Diagnostics["left"])
	}

	// 5. 试切门禁：quick-bind / schemes 增删 / bind-batch 均拦截 409；
	// 试切步进遇确定性忙拒不置 trialUncertain，遇模糊超时置 trialUncertain；
	// 开启新试切清空旧 m.observed。
	cc.mu.Lock()
	cc.onManagement = nil
	cc.mu.Unlock()
	start1 := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", srv.Token(), map[string]any{
		"generation": "gen-1", "target_id": "mac", "confirmed": true,
	})
	if start1.Code != http.StatusOK {
		t.Fatalf("trial start 1=%d %s", start1.Code, start1.Body.String())
	}
	for name, tc := range map[string]struct {
		method string
		path   string
		body   any
	}{
		"quick-bind": {http.MethodPost, "/api/v1/displays/quick-bind", map[string]any{"display_id": "left", "backend_id": "dev-1", "name": "Left"}},
		"bind-batch": {http.MethodPost, "/api/v1/displays/bind-batch", map[string]any{"confirmed": true, "bindings": []map[string]any{{"display_id": "left", "backend_id": "dev-1"}}}},
		"scheme-add": {http.MethodPost, "/api/v1/displays/left/schemes", map[string]any{"name": "X", "protocol": "vcp", "value": 27}},
		"scheme-del": {http.MethodDelete, "/api/v1/displays/left/schemes/hdmi1", nil},
	} {
		rec := doJSON(t, srv, tc.method, tc.path, srv.Token(), tc.body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 during open trial for %s, got %d: %s", name, rec.Code, rec.Body.String())
		}
	}

	// trial/step 遇确定性忙拒不置 trialUncertain
	cc.mu.Lock()
	cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementTrialStep {
			err := model.NewError(model.CodeBackendUnavailable, "preview active", nil)
			err.Retryable = true
			return model.ManagementResponse{}, err
		}
		return next()
	}
	cc.mu.Unlock()
	stepBusy := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/step", srv.Token(), map[string]any{
		"generation": "gen-1", "session_id": "trial-session-1", "confirmed": true,
	})
	if stepBusy.Code != http.StatusConflict {
		t.Fatalf("expected 409 on retryable busy trial/step, got %d: %s", stepBusy.Code, stepBusy.Body.String())
	}
	var trialState struct {
		Trial *struct {
			Uncertain bool            `json:"uncertain"`
			CanStep   bool            `json:"can_step"`
			Observed  map[string]bool `json:"observed"`
		} `json:"trial"`
	}
	stAfterStepBusy := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(stAfterStepBusy.Body.Bytes(), &trialState)
	if trialState.Trial == nil || trialState.Trial.Uncertain || !trialState.Trial.CanStep {
		t.Fatalf("deterministic busy rejection must not set trialUncertain, got %+v", trialState.Trial)
	}

	// 正常 step + confirm 写入 observed，然后 stop -> 新 start 必须清空 m.observed
	cc.mu.Lock()
	cc.onManagement = nil
	cc.mu.Unlock()
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/step", srv.Token(), map[string]any{
		"generation": "gen-1", "session_id": "trial-session-1", "confirmed": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("trial step=%d %s", rec.Code, rec.Body.String())
	}
	confirmRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/confirm", srv.Token(), map[string]any{
		"request_id": "trial-req-1", "display_id": "left", "confirmed": true,
	})
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("trial confirm=%d %s", confirmRec.Code, confirmRec.Body.String())
	}
	trialState.Trial = nil
	if err := json.Unmarshal(confirmRec.Body.Bytes(), &trialState); err != nil {
		t.Fatal(err)
	}
	if trialState.Trial == nil || len(trialState.Trial.Observed) != 1 {
		t.Fatalf("expected 1 observed item after confirm, got %+v", trialState.Trial)
	}
	stopRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/stop", srv.Token(), map[string]any{"session_id": "trial-session-1"})
	if stopRec.Code != http.StatusOK {
		t.Fatalf("trial stop=%d %s", stopRec.Code, stopRec.Body.String())
	}
	start2 := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", srv.Token(), map[string]any{
		"generation": "gen-1", "target_id": "mac", "confirmed": true,
	})
	if start2.Code != http.StatusOK {
		t.Fatalf("trial start 2=%d %s", start2.Code, start2.Body.String())
	}
	trialState.Trial = nil
	if err := json.Unmarshal(start2.Body.Bytes(), &trialState); err != nil {
		t.Fatal(err)
	}
	if trialState.Trial == nil || len(trialState.Trial.Observed) != 0 {
		t.Fatalf("expected observed cleared on new trial start, got %+v", trialState.Trial)
	}

	// trial/step 遇传输超时必须置 trialUncertain=true 并返 503
	cc.mu.Lock()
	cc.onManagement = func(ctx context.Context, req model.ManagementRequest, next func() (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementTrialStep {
			return model.ManagementResponse{}, model.NewError(model.CodeTimeout, "timeout", nil)
		}
		return next()
	}
	cc.mu.Unlock()
	stepTO := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/step", srv.Token(), map[string]any{
		"generation": "gen-1", "session_id": "trial-session-1", "confirmed": true,
	})
	if stepTO.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 on ambiguous trial/step timeout, got %d: %s", stepTO.Code, stepTO.Body.String())
	}
	stAfterTO := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = json.Unmarshal(stAfterTO.Body.Bytes(), &trialState)
	if trialState.Trial == nil || !trialState.Trial.Uncertain || trialState.Trial.CanStep {
		t.Fatalf("ambiguous timeout must set trialUncertain=true, got %+v", trialState.Trial)
	}
}
