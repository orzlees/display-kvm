package schedules_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

const generation model.RuntimeGeneration = "gen-sched-1"

type fakeClient struct {
	mu          sync.Mutex
	gen         model.RuntimeGeneration
	cfg         config.Config
	schedules   []scheduler.Schedule
	commit      *model.CommitStatus
	preparedDoc json.RawMessage
	prepareLost bool
	applyLost   bool
	saved       int
}

func newFake() *fakeClient {
	return &fakeClient{
		gen: generation,
		cfg: config.Config{
			Version:      config.CurrentVersion,
			Displays:     []model.Display{{ID: "left", Name: "主屏", Binding: &model.Binding{Path: "p1"}}},
			InputSchemes: []model.InputScheme{{ID: "dp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}},
			Targets:      []model.Target{{ID: "mac", Name: "Mac", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp"}}}},
			Groups:       []model.Group{{ID: "desk", Name: "桌面", DisplayIDs: []model.DisplayID{"left"}}},
		},
		schedules: []scheduler.Schedule{
			{
				ID:       "morning-mac",
				Enabled:  true,
				Time:     "09:00",
				Timezone: "Asia/Shanghai",
				Action:   &model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
			},
			{
				ID:       "evening-timer",
				Enabled:  true,
				Time:     "18:30",
				Timezone: "UTC",
			},
		},
	}
}

func (f *fakeClient) Configuration() (config.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, nil
}

func (f *fakeClient) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{{BackendID: "b-left", Identity: model.IdentityHints{Path: "p1"}}}, nil
}

func (f *fakeClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, errors.New("定时页不得调用概览 Switch")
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
			Capabilities:  []model.EventCapability{{Kind: model.EventTimer, Available: true, FilterFields: []string{"source", "name"}}},
			Timer:         model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		}
		return resp, nil

	case model.ManagementSchedulesState:
		docBytes := rawJSON(struct {
			Version   int                  `json:"version"`
			Schedules []scheduler.Schedule `json:"schedules"`
		}{Version: 1, Schedules: f.schedules})
		next := time.Now().UTC().Add(time.Hour)
		statuses := make([]scheduler.ScheduleStatus, 0, len(f.schedules))
		for _, item := range f.schedules {
			n := next
			statuses = append(statuses, scheduler.ScheduleStatus{
				Schedule:     item,
				NextTrigger:  &n,
				MissedPolicy: "skip",
			})
		}
		statusBytes := rawJSON(struct {
			Items []scheduler.ScheduleStatus `json:"items"`
		}{Items: statuses})
		resp.Data = rawJSON(model.ManagementSchedulesData{
			Document: docBytes,
			Writable: true,
			Statuses: statusBytes,
			Timer:    model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		})
		return resp, nil

	case model.ManagementPrepareSchedules:
		f.preparedDoc = append(json.RawMessage(nil), req.Data...)
		f.commit = &model.CommitStatus{ID: req.CommitID, Kind: req.Action, Phase: model.CommitAccepted, PreparedGeneration: f.gen}
		if f.prepareLost {
			return model.ManagementResponse{}, errors.New("prepare lost")
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementApplyCommit:
		f.saved++
		if len(f.preparedDoc) > 0 {
			if loaded, err := scheduler.LoadSchedules(bytes.NewReader(f.preparedDoc)); err == nil {
				f.schedules = loaded
			}
		}
		yes := true
		f.commit = &model.CommitStatus{
			ID: req.CommitID, Kind: model.ManagementPrepareSchedules, Phase: model.CommitApplied, PreparedGeneration: f.gen,
			EffectiveGeneration: "gen-sched-2", Saved: &yes, Effective: &yes,
		}
		if f.applyLost {
			return model.ManagementResponse{}, errors.New("apply lost")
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
	}
	return resp, nil
}

func setupSchedulesServer(t *testing.T, f *fakeClient, langPref string) (*app.Service, *api.Server) {
	t.Helper()
	lang, _ := i18n.New(langPref, nil)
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
	return svc, srv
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

func TestSchedulesContract(t *testing.T) {
	t.Run("非法时间Local时区与非法直连目标在预检前即拒绝", func(t *testing.T) {
		f := newFake()
		_, srv := setupSchedulesServer(t, f, "zh-CN")

		// 下次触发预览拒绝 "Local" 时区
		pvLocal := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/preview", map[string]any{
			"time": "09:00", "timezone": "Local",
		})
		if pvLocal.Code != http.StatusBadRequest {
			t.Fatalf("Local 时区必须拒绝：%d", pvLocal.Code)
		}
		pvOK := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/preview", map[string]any{
			"time": "09:00", "timezone": "Asia/Shanghai",
		})
		if pvOK.Code != http.StatusOK {
			t.Fatalf("显式 IANA 时区预览失败：%d %s", pvOK.Code, pvOK.Body.String())
		}

		// 非法直连目标由 ValidateSchedulesWithConfig 拒绝，不进入 Prepare
		badAction := []scheduler.Schedule{{
			ID: "bad-act", Enabled: true, Time: "09:00", Timezone: "UTC",
			Action: &model.SwitchRequest{TargetID: "nonexistent"},
		}}
		valBad := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/validate", map[string]any{
			"generation": generation, "schedules": badAction,
		})
		if valBad.Code != http.StatusBadRequest || f.saved != 0 {
			t.Fatalf("非法直连切屏目标必须返回 400：%d saved=%d", valBad.Code, f.saved)
		}
	})

	t.Run("直连目标与仅发射事件定时任务两阶段提交防重放与断连只查原ID", func(t *testing.T) {
		f := newFake()
		_, srv := setupSchedulesServer(t, f, "zh-CN")

		getRec := callJSON(t, srv, http.MethodGet, "/api/v1/schedules", nil)
		if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), "morning-mac") {
			t.Fatalf("schedules get=%d %s", getRec.Code, getRec.Body.String())
		}

		// 过期运行代禁止 Prepare
		stalePrep := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/prepare", map[string]any{
			"generation": "stale-gen", "schedules": f.schedules,
		})
		if stalePrep.Code != http.StatusConflict || f.saved != 0 {
			t.Fatalf("过期运行代必须拒绝：%d saved=%d", stalePrep.Code, f.saved)
		}

		// Prepare -> Apply -> 禁止重放 Apply
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/prepare", map[string]any{
			"generation": generation, "schedules": f.schedules,
		})
		if prepRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("prepare=%d saved=%d %s", prepRec.Code, f.saved, prepRec.Body.String())
		}
		var prepResp model.ManagementResponse
		_ = json.Unmarshal(prepRec.Body.Bytes(), &prepResp)

		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", map[string]any{
			"generation": generation, "commit_id": prepResp.Commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusOK || f.saved != 1 {
			t.Fatalf("apply=%d saved=%d %s", applyRec.Code, f.saved, applyRec.Body.String())
		}

		// 重复 Apply 返回 409
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/reconnect", nil)
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", map[string]any{
			"generation": generation, "commit_id": prepResp.Commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("重复 Apply 不得再次保存：%d saved=%d", replayRec.Code, f.saved)
		}

		// 查询原提交编号成功
		queryRec := callJSON(t, srv, http.MethodPost, "/api/v1/schedules/commit/query", map[string]any{
			"commit_id": prepResp.Commit.ID,
		})
		if queryRec.Code != http.StatusOK {
			t.Fatalf("query commit=%d %s", queryRec.Code, queryRec.Body.String())
		}
	})

	t.Run("缺少CSRF令牌与跨站请求拒绝修改定时任务", func(t *testing.T) {
		f := newFake()
		_, srv := setupSchedulesServer(t, f, "zh-CN")
		body, _ := json.Marshal(map[string]any{"generation": generation, "schedules": f.schedules})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/schedules/prepare", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("缺少 X-DisplayKVM-Token 必须返回 403：%d", rec.Code)
		}
	})
}

func TestSettingsProductSchedulesLanguageProjection(t *testing.T) {
	f := newFake()
	svc, srv := setupSchedulesServer(t, f, "en")
	if err := svc.Language().SetPreference("zh-CN"); err != nil {
		t.Fatal(err)
	}
	boot := callJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", nil)
	if boot.Code != http.StatusOK || !strings.Contains(boot.Body.String(), `"locale":"zh-CN"`) {
		t.Fatalf("定时任务模块语言同步失败：%d %s", boot.Code, boot.Body.String())
	}
}
