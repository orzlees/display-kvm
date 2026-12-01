package devices_test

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
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
)

const generation model.RuntimeGeneration = "generation-18"

type fakeClient struct {
	mu             sync.Mutex
	gen            model.RuntimeGeneration
	cfg            config.Config
	devices        []model.Device
	requests       []model.ManagementRequest
	ambiguous      bool
	unsupported    bool
	prepareLost    bool
	applyLost      bool
	applyFailed    bool
	queryPhase     model.CommitPhase
	trialState     model.ExecutionState
	trialError     *model.Error
	progress       diagnostics.TrialProgress
	commit         *model.CommitStatus
	hardware       int
	saved          int
	directSwitches int
	enumerations   int
	vcpValues      map[uint8]uint16
	stepEntered    chan struct{}
	stepRelease    chan struct{}
}

func fixtureConfig() config.Config {
	return config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{{
			ID:       "left",
			Name:     "左侧工作屏",
			Identity: model.IdentityHints{Serial: "SN-PRIVATE-LEFT", Path: "/dev/i2c-left"},
			Binding:  &model.Binding{Path: "/dev/i2c-left"},
		}},
		InputSchemes: []model.InputScheme{{ID: "left-work", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}},
		Targets:      []model.Target{{ID: "work", Name: "工作电脑", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "left-work"}}}},
	}
}

func newFake() *fakeClient {
	return &fakeClient{
		gen: generation,
		cfg: fixtureConfig(),
		devices: []model.Device{{
			BackendID: "native-left",
			Name:      "工作屏",
			Identity:  model.IdentityHints{Serial: "SN-PRIVATE-LEFT", Path: "/dev/i2c-left"},
		}},
		trialState: model.StateConfirmed,
		vcpValues:  map[uint8]uint16{model.VCPBrightness: 70, model.VCPContrast: 50, model.VCPVolume: 35},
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
	f.enumerations++
	return append([]model.Device(nil), f.devices...), nil
}

func (f *fakeClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.directSwitches++
	return model.SwitchResult{}, errors.New("设备页不得绕过管理试切调用概览Switch")
}

func rawJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func (f *fakeClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if err := req.Validate(); err != nil {
		return model.ManagementResponse{}, err
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	if req.Action == model.ManagementTrialStep {
		f.hardware++
	}
	entered, release := f.stepEntered, f.stepRelease
	if req.Action == model.ManagementTrialStep && entered != nil {
		f.mu.Unlock()
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return model.ManagementResponse{}, ctx.Err()
		}
		f.mu.Lock()
	}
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

	case model.ManagementDiagnose:
		var d model.ManagementDiagnoseData
		_ = json.Unmarshal(req.Data, &d)
		if d.DisplayID == "" {
			resp.Data = rawJSON(diagnostics.BackendDiagnostic{
				Available: true,
				Devices:   append([]model.Device(nil), f.devices...),
			})
			return resp, nil
		}
		var found model.Display
		for _, disp := range f.cfg.Displays {
			if disp.ID == d.DisplayID {
				found = disp
			}
		}
		diag := diagnostics.Diagnostic{
			Display:         found,
			Candidates:      append([]model.Device(nil), f.devices...),
			Capabilities:    model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt}, CanReadInput: true},
			InputConfidence: diagnostics.BasisManual,
			CanCalibrate:    true,
		}
		if f.ambiguous {
			diag.IdentityIssue = model.NewError(model.CodeIdentityAmbiguous, "发现两台候选显示器匹配同一绑定，不会自动合并", nil)
		}
		if f.unsupported {
			diag.Capabilities = model.DeviceCapabilities{}
			diag.CanCalibrate = false
			diag.CapabilityIssue = model.NewError(model.CodeUnsupportedOperation, "显示器固件不支持 DDC/CI 切源", nil)
		}
		resp.Data = rawJSON(diag)
		return resp, nil

	case model.ManagementCalibrationBegin:
		var d model.ManagementCalibrationBeginData
		_ = json.Unmarshal(req.Data, &d)
		ev := rawJSON(diagnostics.CalibrationEvidence{
			DisplayID: d.DisplayID,
			TargetID:  d.TargetID,
			PortName:  d.PortName,
			Scheme:    d.Scheme,
			Basis:     diagnostics.BasisManual,
		})
		resp.Session = &model.CalibrationSession{
			ID: "cal-18", Kind: "calibration", Generation: f.gen, ExpiresAt: time.Now().Add(time.Hour), Evidence: ev,
		}
		return resp, nil

	case model.ManagementPrepareConfig, model.ManagementPrepareCalibration:
		if f.prepareLost {
			phase := f.queryPhase
			if phase == "" {
				phase = model.CommitAccepted
			}
			f.commit = &model.CommitStatus{
				ID: req.CommitID, Kind: req.Action, Phase: phase, PreparedGeneration: f.gen,
			}
			return model.ManagementResponse{}, errors.New("connection lost during prepare")
		}
		f.commit = &model.CommitStatus{
			ID: req.CommitID, Kind: req.Action, Phase: model.CommitAccepted, PreparedGeneration: f.gen,
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementApplyCommit:
		yes := true
		if f.applyLost {
			phase := f.queryPhase
			if phase == "" {
				phase = model.CommitApplied
			}
			f.saved++
			f.commit = &model.CommitStatus{
				ID: req.CommitID, Kind: model.ManagementPrepareCalibration, Phase: phase, PreparedGeneration: f.gen,
				EffectiveGeneration: "generation-19", Saved: &yes, Effective: &yes,
			}
			return model.ManagementResponse{}, errors.New("connection lost during apply")
		}
		if f.applyFailed {
			f.commit = &model.CommitStatus{
				ID: req.CommitID, Kind: model.ManagementPrepareCalibration, Phase: model.CommitFailed, PreparedGeneration: f.gen,
				Error: model.NewError(model.CodeIO, "配置文件写盘失败", nil),
			}
			copyStatus := *f.commit
			resp.Commit = &copyStatus
			return resp, nil
		}
		f.saved++
		f.commit = &model.CommitStatus{
			ID: req.CommitID, Kind: model.ManagementPrepareCalibration, Phase: model.CommitApplied, PreparedGeneration: f.gen,
			EffectiveGeneration: "generation-19", Saved: &yes, Effective: &yes,
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementCommitStatus:
		if f.commit == nil || f.commit.ID != req.CommitID {
			return model.ManagementResponse{}, model.NewError(model.CodeNotFound, "提交编号不存在", nil)
		}
		copyStatus := *f.commit
		resp.Commit = &copyStatus
		return resp, nil

	case model.ManagementTrialBegin:
		f.progress = diagnostics.TrialProgress{Total: 1, Next: 0, Results: []model.SwitchResult{}}
		resp.Session = &model.CalibrationSession{
			ID: "trial-18", Kind: "trial", Generation: f.gen, ExpiresAt: time.Now().Add(time.Hour),
			Progress: rawJSON(f.progress),
		}
		return resp, nil

	case model.ManagementTrialStep:
		f.progress.Next++
		sent := time.Now().UTC()
		val := uint16(17)
		row := model.DisplayResult{
			DisplayID:    "left",
			State:        f.trialState,
			DesiredValue: val,
			SentAt:       &sent,
			Error:        f.trialError,
		}
		if f.trialState == model.StateConfirmed {
			row.Observation = &model.InputObservation{Value: &val, ObservedAt: sent.Add(time.Millisecond)}
		}
		f.progress.Results = append(f.progress.Results, model.SwitchResult{
			RequestID: "trial-req-18",
			Displays:  []model.DisplayResult{row},
		})
		resp.Session = &model.CalibrationSession{
			ID: req.SessionID, Kind: "trial", Generation: f.gen, ExpiresAt: time.Now().Add(time.Hour),
			Progress: rawJSON(f.progress),
		}
		return resp, nil

	case model.ManagementTrialStop:
		f.progress.Stopped = true
		resp.Session = &model.CalibrationSession{
			ID: req.SessionID, Kind: "trial", Generation: f.gen, ExpiresAt: time.Now().Add(time.Hour),
			Progress: rawJSON(f.progress),
		}
		return resp, nil

	case model.ManagementVCPGet:
		var d model.VCPReadRequest
		_ = json.Unmarshal(req.Data, &d)
		maxVal := uint16(100)
		val := f.vcpValues[d.Code]
		resp.Data = rawJSON(model.VCPResult{
			DisplayID: d.DisplayID,
			Code:      d.Code,
			Observation: &model.VCPObservation{
				Code:       d.Code,
				Value:      val,
				MaxValue:   &maxVal,
				ObservedAt: time.Now().UTC(),
			},
		})
		return resp, nil

	case model.ManagementVCPSet:
		var d model.VCPWriteRequest
		_ = json.Unmarshal(req.Data, &d)
		f.vcpValues[d.Code] = d.Value
		val := d.Value
		sent := time.Now().UTC()
		resp.Data = rawJSON(model.VCPResult{
			DisplayID: d.DisplayID,
			Code:      d.Code,
			Value:     &val,
			SentAt:    &sent,
		})
		return resp, nil
	}
	return resp, nil
}

func setupServer(t *testing.T, f *fakeClient, langPref string) (*app.Service, *api.Server) {
	t.Helper()
	lang, err := i18n.New(langPref, nil)
	if err != nil {
		t.Fatal(err)
	}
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
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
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

func TestDevicesContract(t *testing.T) {
	t.Run("完整扫描保留歧义且不自动合并", func(t *testing.T) {
		f := newFake()
		f.ambiguous = true
		f.devices = append(f.devices, model.Device{
			BackendID: "native-dup", Name: "同名副屏",
			Identity: model.IdentityHints{Serial: "SN-PRIVATE-LEFT", Path: "/dev/i2c-left"},
		})
		_, srv := setupServer(t, f, "zh-CN")

		getRec := callJSON(t, srv, http.MethodGet, "/api/v1/displays", nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("get displays=%d %s", getRec.Code, getRec.Body.String())
		}
		scanRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", map[string]any{"generation": generation})
		if scanRec.Code != http.StatusOK {
			t.Fatalf("scan=%d %s", scanRec.Code, scanRec.Body.String())
		}
		var state struct {
			Candidates []struct {
				BackendID string `json:"backend_id"`
			} `json:"candidates"`
		}
		_ = json.Unmarshal(scanRec.Body.Bytes(), &state)
		if len(state.Candidates) != 2 {
			t.Fatalf("两台歧义设备必须各自保留，不得自动合并：got=%d", len(state.Candidates))
		}
		inspRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", map[string]any{"generation": generation})
		if inspRec.Code != http.StatusOK || !strings.Contains(inspRec.Body.String(), string(model.CodeIdentityAmbiguous)) {
			t.Fatalf("歧义诊断必须原样透传：%d %s", inspRec.Code, inspRec.Body.String())
		}
	})

	t.Run("绑定与校准支持自定义VCP与LG协议且禁止非法提交与重放", func(t *testing.T) {
		f := newFake()
		_, srv := setupServer(t, f, "zh-CN")
		_ = callJSON(t, srv, http.MethodGet, "/api/v1/displays", nil)
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", map[string]any{"generation": generation})
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", map[string]any{"generation": generation})

		// 缺少确认不得绑定或生成提交
		noConfirm := callJSON(t, srv, http.MethodPost, "/api/v1/displays/bind", map[string]any{
			"generation": generation, "name": "新显示器", "backend_id": "native-left", "confirmed": false,
		})
		if noConfirm.Code != http.StatusBadRequest || f.saved != 0 {
			t.Fatalf("缺确认必须被拒：%d saved=%d", noConfirm.Code, f.saved)
		}

		// 过期运行代禁止开始校准
		staleGen := callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", map[string]any{
			"generation": "stale-gen", "target_id": "work", "port_name": "DP1", "protocol": "vcp", "value": 15,
		})
		if staleGen.Code != http.StatusConflict {
			t.Fatalf("过期运行代必须返回 409：%d", staleGen.Code)
		}

		// 自定义非 0x60 VCP 码不再被静默覆盖为 0x60（应进入 scheme.Validate 并指向 vcp_code）
		customVCP := callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", map[string]any{
			"generation": generation, "target_id": "work", "port_name": "Custom", "protocol": "vcp", "vcp_code": 0xF4, "value": 15,
		})
		if customVCP.Code != http.StatusBadRequest {
			t.Fatalf("非标准 VCP 码应透传给核心校验而非静默改成 0x60：%d %s", customVCP.Code, customVCP.Body.String())
		}
		var errResp api.ErrorResponse
		_ = json.Unmarshal(customVCP.Body.Bytes(), &errResp)
		if errResp.Field != "vcp_code" {
			t.Fatalf("错误字段应为 vcp_code：%+v", errResp)
		}

		// 取消校准零副作用
		lgOK := callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", map[string]any{
			"generation": generation, "target_id": "work", "port_name": "LG HDMI", "protocol": "lg_input_alt", "value": 0x90,
		})
		if lgOK.Code != http.StatusOK {
			t.Fatalf("LG 协议校准失败：%d %s", lgOK.Code, lgOK.Body.String())
		}
		cancelRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/calibration/cancel", nil)
		if cancelRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("取消校准不得保存：%d saved=%d", cancelRec.Code, f.saved)
		}

		// 完整两阶段 Prepare -> Apply -> 禁止重放 Apply -> Query 原 CommitID
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", map[string]any{
			"generation": generation, "target_id": "work", "port_name": "HDMI 1", "protocol": "vcp", "vcp_code": 0x60, "value": 17,
		})
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/calibration/prepare", map[string]any{
			"generation": generation, "session_id": "cal-18", "confirmed": true,
		})
		if prepRec.Code != http.StatusOK || f.saved != 0 {
			t.Fatalf("Prepare 仅接收不得落盘：%d saved=%d %s", prepRec.Code, f.saved, prepRec.Body.String())
		}
		var prepState struct {
			Commit struct {
				ID model.RequestID `json:"id"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(prepRec.Body.Bytes(), &prepState)
		if prepState.Commit.ID == "" {
			t.Fatalf("Prepare 必须返回 commit.id：%s", prepRec.Body.String())
		}

		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", map[string]any{
			"generation": generation, "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusOK || f.saved != 1 {
			t.Fatalf("显式 Apply 应落盘一次：%d saved=%d %s", applyRec.Code, f.saved, applyRec.Body.String())
		}

		// 重放 Apply 必须被拒绝且不会再次落盘
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", map[string]any{
			"generation": generation, "commit_id": prepState.Commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("重复 Apply 必须被拒：%d saved=%d", replayRec.Code, f.saved)
		}

		queryRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", map[string]any{"commit_id": prepState.Commit.ID})
		if queryRec.Code != http.StatusOK {
			t.Fatalf("查询原提交状态失败：%d %s", queryRec.Code, queryRec.Body.String())
		}
	})

	t.Run("Prepare和Apply应答丢失只查询原ID不重发", func(t *testing.T) {
		f := newFake()
		f.prepareLost = true
		_, srv := setupServer(t, f, "zh-CN")
		_ = callJSON(t, srv, http.MethodGet, "/api/v1/displays", nil)
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", map[string]any{"generation": generation})
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", map[string]any{"generation": generation})
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", map[string]any{
			"generation": generation, "target_id": "work", "port_name": "DP1", "protocol": "vcp", "value": 15,
		})
		prepRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/calibration/prepare", map[string]any{
			"generation": generation, "session_id": "cal-18", "confirmed": true,
		})
		if prepRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("Prepare 断连应返回 503：%d", prepRec.Code)
		}
		if f.commit == nil || f.commit.ID == "" {
			t.Fatal("后端应已记录原 commit_id")
		}
		// 只能查询原 commit_id，不能直接跳过核对重发 Apply
		queryRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", map[string]any{"commit_id": f.commit.ID})
		if queryRec.Code != http.StatusOK {
			t.Fatalf("查询丢失应答的原 commit 失败：%d %s", queryRec.Code, queryRec.Body.String())
		}

		// Apply 应答丢失后同样只能查询原 ID，不能重发 Apply
		f.applyLost = true
		applyRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", map[string]any{
			"generation": generation, "commit_id": f.commit.ID, "confirmed": true,
		})
		if applyRec.Code != http.StatusServiceUnavailable || f.saved != 1 {
			t.Fatalf("Apply 断连应返回 503 并保留单次保存：%d saved=%d", applyRec.Code, f.saved)
		}
		replayRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", map[string]any{
			"generation": generation, "commit_id": f.commit.ID, "confirmed": true,
		})
		if replayRec.Code != http.StatusConflict || f.saved != 1 {
			t.Fatalf("Apply 未知后绝不能重发 Apply：%d saved=%d", replayRec.Code, f.saved)
		}
		queryAfter := callJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", map[string]any{"commit_id": f.commit.ID})
		if queryAfter.Code != http.StatusOK {
			t.Fatalf("查询 Apply 未知的原 commit 失败：%d %s", queryAfter.Code, queryAfter.Body.String())
		}
	})

	t.Run("单屏试切逐步确认与在途停止且绝不调用概览Switch", func(t *testing.T) {
		f := newFake()
		f.trialState = model.StateSent
		_, srv := setupServer(t, f, "zh-CN")
		_ = callJSON(t, srv, http.MethodGet, "/api/v1/displays", nil)
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", map[string]any{"generation": generation})
		_ = callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", map[string]any{"generation": generation})

		startRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", map[string]any{
			"generation": generation, "target_id": "work", "confirmed": true,
		})
		if startRec.Code != http.StatusOK || f.hardware != 0 {
			t.Fatalf("试切开始不应立即写硬件：%d hw=%d %s", startRec.Code, f.hardware, startRec.Body.String())
		}
		stepRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/step", map[string]any{
			"generation": generation, "session_id": "trial-18", "confirmed": true,
		})
		if stepRec.Code != http.StatusOK || f.hardware != 1 {
			t.Fatalf("试切步进应发送一次硬件切源：%d hw=%d %s", stepRec.Code, f.hardware, stepRec.Body.String())
		}
		confirmRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/confirm", map[string]any{
			"request_id": "trial-req-18", "display_id": "left", "confirmed": true,
		})
		if confirmRec.Code != http.StatusOK {
			t.Fatalf("人工画面确认失败：%d %s", confirmRec.Code, confirmRec.Body.String())
		}
		stopRec := callJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/stop", map[string]any{
			"generation": generation, "session_id": "trial-18",
		})
		if stopRec.Code != http.StatusOK || f.directSwitches != 0 {
			t.Fatalf("停止试切失败或绕过管理试切：%d direct=%d", stopRec.Code, f.directSwitches)
		}
	})

	t.Run("通用VCP读写支持零值并拒绝缺值与非法码", func(t *testing.T) {
		f := newFake()
		_, srv := setupServer(t, f, "zh-CN")

		getRec := callJSON(t, srv, http.MethodGet, "/api/v1/displays/left/vcp?code=0x10", nil)
		if getRec.Code != http.StatusOK {
			t.Fatalf("VCP GET 失败：%d %s", getRec.Code, getRec.Body.String())
		}
		var getResp struct {
			Result model.VCPResult `json:"result"`
		}
		_ = json.Unmarshal(getRec.Body.Bytes(), &getResp)
		if getResp.Result.Observation == nil || getResp.Result.Observation.Value != 70 {
			t.Fatalf("VCP 初始读值不匹配：%+v", getResp)
		}

		// 显式写入 value == 0（最低亮度 / 静音）必须成功保留 0 值！
		zeroRec := callJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", map[string]any{
			"code": 0x10, "value": 0,
		})
		if zeroRec.Code != http.StatusOK {
			t.Fatalf("VCP 写入 value=0 失败：%d %s", zeroRec.Code, zeroRec.Body.String())
		}
		var setResp struct {
			Result model.VCPResult `json:"result"`
		}
		_ = json.Unmarshal(zeroRec.Body.Bytes(), &setResp)
		if setResp.Result.Value == nil || *setResp.Result.Value != 0 || f.vcpValues[0x10] != 0 {
			t.Fatalf("VCP 0 值必须原样持久化至后端：resp=%+v stored=%d", setResp, f.vcpValues[0x10])
		}

		// 缺少 value 字段必须返回 400
		missingVal := callJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", map[string]any{"code": 0x10})
		if missingVal.Code != http.StatusBadRequest {
			t.Fatalf("缺少 value 必须返回 400：%d", missingVal.Code)
		}

		// code=0 必须返回 400
		badCode := callJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", map[string]any{"code": 0, "value": 50})
		if badCode.Code != http.StatusBadRequest {
			t.Fatalf("code=0 必须返回 400：%d", badCode.Code)
		}
	})

	t.Run("诊断中心运行与脱敏导出不得泄露序列号路径和令牌", func(t *testing.T) {
		f := newFake()
		_, srv := setupServer(t, f, "zh-CN")

		// 初始 GET 诊断概览
		diagGet := callJSON(t, srv, http.MethodGet, "/api/v1/diagnostics", nil)
		if diagGet.Code != http.StatusOK {
			t.Fatalf("diagnostics get=%d %s", diagGet.Code, diagGet.Body.String())
		}

		// 运行后端全局诊断与单屏诊断
		runBackend := callJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/run", map[string]any{"generation": generation})
		if runBackend.Code != http.StatusOK {
			t.Fatalf("diagnostics run backend=%d %s", runBackend.Code, runBackend.Body.String())
		}
		runDisplay := callJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/run", map[string]any{
			"generation": generation, "display_id": "left",
		})
		if runDisplay.Code != http.StatusOK {
			t.Fatalf("diagnostics run display=%d %s", runDisplay.Code, runDisplay.Body.String())
		}

		// 导出脱敏 JSON 报告：禁止泄露序列号、I2C/设备路径、会话令牌、自定义显示器名
		expRec := callJSON(t, srv, http.MethodGet, "/api/v1/diagnostics/export", nil)
		if expRec.Code != http.StatusOK {
			t.Fatalf("diagnostics export=%d %s", expRec.Code, expRec.Body.String())
		}
		exported := expRec.Body.String()
		for _, secret := range []string{"SN-PRIVATE-LEFT", "/dev/i2c-left", srv.Token(), "左侧工作屏", "工作屏"} {
			if strings.Contains(exported, secret) {
				t.Fatalf("脱敏诊断导出泄露了敏感信息 %q：\n%s", secret, exported)
			}
		}
		if !strings.Contains(exported, `"redacted": true`) {
			t.Fatalf("脱敏诊断导出缺少 redacted 标记：\n%s", exported)
		}
	})
}

func TestSettingsProductDevicesLanguage(t *testing.T) {
	f := newFake()
	svc, srv := setupServer(t, f, "en")
	if err := svc.Language().SetPreference("zh-CN"); err != nil {
		t.Fatal(err)
	}
	boot := callJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", nil)
	if boot.Code != http.StatusOK || !strings.Contains(boot.Body.String(), `"locale":"zh-CN"`) {
		t.Fatalf("切换语言后 bootstrap 应立即返回中文词典：%d %s", boot.Code, boot.Body.String())
	}
}
