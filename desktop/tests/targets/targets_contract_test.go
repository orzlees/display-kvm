package targets_test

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
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

const generation model.RuntimeGeneration = "gen-targets-1"

type fakeClient struct {
	mu             sync.Mutex
	gen            model.RuntimeGeneration
	cfg            config.Config
	devices        []model.Device
	prepareLost    bool
	applyLost      bool
	applyErr       error
	commit         *model.CommitStatus
	preparedDoc    json.RawMessage
	saved          int
	previewStarts  int
	previewRunning bool
	previewTarget  model.TargetID
}

func baseConfig() config.Config {
	return config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{ID: "left", Name: "主屏", Identity: model.IdentityHints{Serial: "SN-L", Path: "path-l"}, Binding: &model.Binding{Path: "path-l"}},
			{ID: "right", Name: "副屏", Identity: model.IdentityHints{Serial: "SN-R", Path: "path-r"}, Binding: &model.Binding{Path: "path-r"}},
		},
		InputSchemes: []model.InputScheme{
			{ID: "dp-1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15},
			{ID: "hdmi-1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
		},
		Targets: []model.Target{
			{ID: "mac", Name: "Mac Studio", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp-1"}, {DisplayID: "right", SchemeID: "dp-1"}}},
		},
		Groups: []model.Group{
			{ID: "desk", Name: "办公桌", DisplayIDs: []model.DisplayID{"left", "right"}},
		},
	}
}

func newFake() *fakeClient {
	return &fakeClient{
		gen: generation,
		cfg: baseConfig(),
		devices: []model.Device{
			{BackendID: "b-left", Identity: model.IdentityHints{Serial: "SN-L", Path: "path-l"}},
			{BackendID: "b-right", Identity: model.IdentityHints{Serial: "SN-R", Path: "path-r"}},
		},
	}
}

func (f *fakeClient) Configuration() (config.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, nil
}

func (f *fakeClient) Enumerate(context.Context) ([]model.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]model.Device(nil), f.devices...), nil
}

func (f *fakeClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, errors.New("目标管理页不得调用概览 Switch")
}

func rawJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func (f *fakeClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	resp := model.ManagementResponse{Generation: f.gen}
	switch req.Action {
	case model.ManagementSnapshotAction:
		var cfgBuf bytes.Buffer
		_ = config.Encode(&cfgBuf, f.cfg)
		resp.Snapshot = &model.ManagementSnapshot{
			Generation:    f.gen,
			Configuration: cfgBuf.Bytes(),
			Rules:         rawJSON(struct{ Version int `json:"version"`; Rules []any `json:"rules"` }{1, []any{}}),
			RulesWritable: true,
			Capabilities:  []model.EventCapability{{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}}},
			Timer:         model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		}
		return resp, nil
	case model.ManagementPrepareConfig:
		f.preparedDoc = append(json.RawMessage(nil), req.Data...)
		f.commit = &model.CommitStatus{ID: req.CommitID, Kind: req.Action, Phase: model.CommitAccepted, PreparedGeneration: f.gen}
		if f.prepareLost {
			return model.ManagementResponse{}, errors.New("prepare connection lost")
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil
	case model.ManagementApplyCommit:
		if f.applyErr != nil {
			f.commit = &model.CommitStatus{
				ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitFailed, PreparedGeneration: f.gen,
				Error: model.NewError(model.CodeIO, f.applyErr.Error(), nil),
			}
			copyStatus := *f.commit
			resp.Commit = &copyStatus
			return resp, nil
		}
		f.saved++
		if len(f.preparedDoc) > 0 {
			if loaded, err := config.Load(bytes.NewReader(f.preparedDoc)); err == nil {
				f.cfg = loaded
			}
		}
		yes := true
		f.commit = &model.CommitStatus{
			ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitApplied, PreparedGeneration: f.gen,
			EffectiveGeneration: "gen-targets-2", Saved: &yes, Effective: &yes,
		}
		if f.applyLost {
			return model.ManagementResponse{}, errors.New("apply connection lost")
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil
	case model.ManagementCommitStatus:
		if f.commit == nil || f.commit.ID != req.CommitID {
			return model.ManagementResponse{}, model.NewError(model.CodeNotFound, "commit not found", nil)
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil
	case model.ManagementPreviewStart:
		var d model.ManagementPreviewStartData
		_ = json.Unmarshal(req.Data, &d)
		f.previewStarts++
		f.previewRunning = true
		f.previewTarget = d.Request.TargetID
		now := time.Now().UTC()
		hold := now.Add(5 * time.Second)
		orig := uint16(15)
		resp.Session = &model.CalibrationSession{ID: "pv-1", Kind: "input_preview", Generation: f.gen, ExpiresAt: hold}
		resp.Data = rawJSON(model.InputPreviewStatus{
			State: "running", Phase: "holding", TargetID: d.Request.TargetID,
			StartedAt: now, HoldUntil: &hold,
			Displays: []model.InputPreviewDisplayResult{{
				DisplayID: "left", OriginalInput: &orig, TargetInput: 17,
				SwitchStatus: "verified", RestoreStatus: "pending",
			}},
		})
		return resp, nil
	case model.ManagementPreviewStatus:
		if f.previewStarts == 0 {
			return resp, nil
		}
		now := time.Now().UTC()
		state := model.InputPreviewState("completed")
		phase := model.InputPreviewPhase("finished")
		if f.previewRunning {
			state = model.InputPreviewState("running")
			phase = model.InputPreviewPhase("holding")
		}
		resp.Session = &model.CalibrationSession{ID: "pv-1", Kind: "input_preview", Generation: f.gen, ExpiresAt: now.Add(time.Minute)}
		resp.Data = rawJSON(model.InputPreviewStatus{
			State: state, Phase: phase, TargetID: f.previewTarget,
			StartedAt: now, FinishedAt: &now,
			Displays: []model.InputPreviewDisplayResult{{
				DisplayID: "left", TargetInput: 17,
				SwitchStatus: "verified", RestoreStatus: "restored",
			}},
		})
		return resp, nil
	}
	return resp, nil
}

func setupTargetsServer(t *testing.T, f *fakeClient) *api.Server {
	t.Helper()
	lang, _ := i18n.New("zh-CN", nil)
	svc := app.NewWithLanguage(func() (app.Client, error) { return f, nil }, lang)
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func callJSON(t *testing.T, srv *api.Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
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

func TestTargetsContract(t *testing.T) {
	t.Run("多组共享显示器与取消提交保留草稿且丢弃恢复基线", func(t *testing.T) {
		f := newFake()
		srv := setupTargetsServer(t, f)

		getRec := callJSON(t, srv, http.MethodGet, "/api/v1/targets", nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("get targets=%d %s", getRec.Code, getRec.Body.String())
		}

		// 新增第二个屏组共享 left 显示器（一屏多组成员不互斥）
		addGroup := callJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", map[string]any{
			"name": "仅左屏组", "display_ids": []string{"left"},
		})
		if addGroup.Code != http.StatusCreated {
			t.Fatalf("create group=%d %s", addGroup.Code, addGroup.Body.String())
		}
		// 新增目标主机
		addTarget := callJSON(t, srv, http.MethodPost, "/api/v1/targets/items", map[string]any{
			"name": "Windows PC",
			"inputs": []map[string]any{
				{"display_id": "left", "scheme_id": "hdmi-1"},
				{"display_id": "right", "scheme_id": "hdmi-1"},
			},
		})
		if addTarget.Code != http.StatusCreated {
			t.Fatalf("create target=%d %s", addTarget.Code, addTarget.Body.String())
		}

		// Prepare -> Cancel MUST preserve draft (dirty=true, 2 groups, 2 targets) AND zero saves!
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", map[string]any{"generation": generation})
		if prepRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("prepare=%d saved=%d %s", prepRec.Code, f.saved, prepRec.Body.String())
		}
		cancelRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/cancel", nil)
		if cancelRec.Code != http.StatusOK {
			t.Fatalf("cancel commit=%d %s", cancelRec.Code, cancelRec.Body.String())
		}
		var afterCancel struct {
			Dirty   bool            `json:"dirty"`
			Groups  []model.Group   `json:"groups"`
			Targets []model.Target  `json:"targets"`
		}
		_ = json.Unmarshal(cancelRec.Body.Bytes(), &afterCancel)
		if !afterCancel.Dirty || len(afterCancel.Groups) != 2 || len(afterCancel.Targets) != 2 || f.saved != 0 {
			t.Fatalf("取消提交必须保留全部草稿且不保存：%+v saved=%d", afterCancel, f.saved)
		}

		// Discard restores baseline cleanly
		discRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/discard", nil)
		if discRec.Code != http.StatusOK {
			t.Fatalf("discard=%d %s", discRec.Code, discRec.Body.String())
		}
		var afterDiscard struct {
			Dirty   bool           `json:"dirty"`
			Groups  []model.Group  `json:"groups"`
			Targets []model.Target `json:"targets"`
		}
		_ = json.Unmarshal(discRec.Body.Bytes(), &afterDiscard)
		if afterDiscard.Dirty || len(afterDiscard.Groups) != 1 || len(afterDiscard.Targets) != 1 {
			t.Fatalf("丢弃草稿必须恢复基线：%+v", afterDiscard)
		}
	})

	t.Run("合法保存保留未编辑的显示器绑定与输入方案且禁止重放", func(t *testing.T) {
		f := newFake()
		srv := setupTargetsServer(t, f)
		_ = callJSON(t, srv, http.MethodGet, "/api/v1/targets", nil)
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", map[string]any{
			"name": "单屏组", "display_ids": []string{"left"},
		})

		// 过期运行代必须被拒绝且零提交
		stalePrep := callJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", map[string]any{"generation": "stale-gen"})
		if stalePrep.Code != http.StatusConflict || f.saved != 0 {
			t.Fatalf("过期运行代必须被拒绝：%d saved=%d", stalePrep.Code, f.saved)
		}

		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", map[string]any{"generation": generation})
		if prepRec.Code != http.StatusOK {
			t.Fatalf("prepare=%d %s", prepRec.Code, prepRec.Body.String())
		}
		var prepState struct {
			Commit struct {
				ID model.RequestID `json:"id"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(prepRec.Body.Bytes(), &prepState)

		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", map[string]any{
			"generation": generation, "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusOK || f.saved != 1 {
			t.Fatalf("apply=%d saved=%d %s", applyRec.Code, f.saved, applyRec.Body.String())
		}
		// 验证未编辑字段（显示器绑定、输入方案）完好无损
		if len(f.cfg.Displays) != 2 || f.cfg.Displays[0].Identity.Serial != "SN-L" || len(f.cfg.InputSchemes) != 2 || len(f.cfg.Groups) != 2 {
			t.Fatalf("保存目标/分组不得破坏未编辑的显示器绑定和输入方案：%+v", f.cfg)
		}

		// 重复 Apply 必须返回 409 且不产生第二次保存
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", map[string]any{
			"generation": generation, "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("重复提交不得产生第二次保存：%d saved=%d", replayRec.Code, f.saved)
		}
	})

	t.Run("Prepare与Apply断连只查询原ID且5秒预览防并发重入", func(t *testing.T) {
		f := newFake()
		srv := setupTargetsServer(t, f)
		_ = callJSON(t, srv, http.MethodGet, "/api/v1/targets", nil)

		// 5 秒安全预览启动后，进行中重复启动不向后台重发
		pv1 := callJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", map[string]any{"target_id": "mac"})
		if pv1.Code != http.StatusOK || f.previewStarts != 1 {
			t.Fatalf("preview start=%d starts=%d %s", pv1.Code, f.previewStarts, pv1.Body.String())
		}
		pv2 := callJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", map[string]any{"target_id": "mac"})
		if pv2.Code != http.StatusOK || f.previewStarts != 1 {
			t.Fatalf("运行中预览不得重入：%d starts=%d", pv2.Code, f.previewStarts)
		}
		f.mu.Lock()
		f.previewRunning = false
		f.mu.Unlock()
		pvStatus := callJSON(t, srv, http.MethodGet, "/api/v1/targets/preview/status", nil)
		if pvStatus.Code != http.StatusOK {
			t.Fatalf("preview status=%d %s", pvStatus.Code, pvStatus.Body.String())
		}

		// Prepare 断连后保留原 commit_id，仅允许查询原 ID
		f.prepareLost = true
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", map[string]any{
			"name": "测试断连组", "display_ids": []string{"left"},
		})
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", map[string]any{"generation": generation})
		if prepRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Prepare 断连应返回 503：%d", prepRec.Code)
		}
		queryRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/query", map[string]any{"commit_id": f.commit.ID})
		if queryRec.Code != http.StatusOK {
			t.Fatalf("查询原 commit_id 失败：%d %s", queryRec.Code, queryRec.Body.String())
		}
		// Apply 断连后禁止重发，可查询原 ID
		f.applyLost = true
		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", map[string]any{
			"generation": generation, "commit_id": f.commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusServiceUnavailable || f.saved != 1 {
			t.Fatalf("Apply 断连应返回 503：%d saved=%d", applyRec.Code, f.saved)
		}
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", map[string]any{
			"generation": generation, "commit_id": f.commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("Apply 断连后不得重发：%d saved=%d", replayRec.Code, f.saved)
		}
	})
}
