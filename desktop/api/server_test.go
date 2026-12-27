package api_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

// fakeClient 实现 app.Client 与 appclient.ManagementClient，用于全链路纯 Go API 契约测试。
type fakeClient struct {
	mu               sync.Mutex
	cfg              config.Config
	devices          []model.Device
	generation       model.RuntimeGeneration
	rules            []automation.Rule
	schedules        []scheduler.Schedule
	capabilities     []model.EventCapability
	records          []automation.Record
	commits          map[model.RequestID]model.CommitStatus
	vcpValues        map[string]uint16
	vcpMax           uint16
	trialStepHit     chan struct{}
	trialRelease     chan struct{}
	trialResults     []model.SwitchResult
	trialStopped     bool
	previewID        string
	previewState     model.InputPreviewStatus
	requests         []model.ManagementRequest
	switchReqs       []model.SwitchRequest
	applyCount       int
	prepareCount     int
	previewCount     int
	hotReloadOnApply bool
	hotReloadSeq     int
	preparedData     map[model.RequestID]json.RawMessage
	vcpGetErr        map[string]error
	snapshotErr      error
	inputTestErr     error
	inputTestIgnore  bool
	inputTestReqs    []model.ManagementInputTestRequest
	trialStopErr     error
	diagDisplayCount int
	vcpGetCount      int
}

func newFakeClient(t *testing.T) *fakeClient {
	t.Helper()
	cfg, err := config.Load(strings.NewReader(`{
		"version": 3,
		"displays": [
			{"id":"left","name":"Left Monitor","identity":{"manufacturer":"DEL","product_code":"1001","serial":"SN-SECRET-001","path":"/dev/i2c-1"},"binding":{"path":"/dev/i2c-1"}},
			{"id":"right","name":"Right Monitor","identity":{"manufacturer":"LGD","product_code":"1002","serial":"SN-SECRET-002","path":"/dev/i2c-2"},"binding":{"path":"/dev/i2c-2"}}
		],
		"input_schemes": [
			{"id":"dp1","protocol":"vcp","vcp_code":96,"value":15},
			{"id":"hdmi1","protocol":"vcp","vcp_code":96,"value":17}
		],
		"targets": [
			{"id":"mac","name":"Mac Studio","inputs":[{"display_id":"left","scheme_id":"dp1"},{"display_id":"right","scheme_id":"dp1"}]},
			{"id":"pc","name":"Workstation PC","inputs":[{"display_id":"left","scheme_id":"hdmi1"}]}
		],
		"groups": [
			{"id":"desk","name":"Main Desk","display_ids":["left","right"]}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	return &fakeClient{
		cfg: cfg,
		devices: []model.Device{
			{BackendID: "dev-1", Name: "Left Monitor", Identity: model.IdentityHints{Manufacturer: "DEL", ProductCode: "1001", Serial: "SN-SECRET-001", Path: "/dev/i2c-1"}},
			{BackendID: "dev-2", Name: "Right Monitor", Identity: model.IdentityHints{Manufacturer: "LGD", ProductCode: "1002", Serial: "SN-SECRET-002", Path: "/dev/i2c-2"}},
		},
		generation: "gen-1",
		rules:      []automation.Rule{},
		schedules:  []scheduler.Schedule{},
		capabilities: []model.EventCapability{
			{Kind: model.EventUSBAdded, Available: true, FilterFields: []string{"source", "usb.vendor_id", "usb.product_id", "usb.serial", "usb.path"}},
			{Kind: model.EventUSBRemoved, Available: true, FilterFields: []string{"source", "usb.vendor_id", "usb.product_id", "usb.serial"}},
			{Kind: model.EventResume, Available: true, FilterFields: []string{"source"}},
			{Kind: model.EventTimer, Available: true, FilterFields: []string{"source", "name"}},
		},
		records:   []automation.Record{},
		commits:   make(map[model.RequestID]model.CommitStatus),
		vcpValues: map[string]uint16{vcpKey("left", 0x10): 75, vcpKey("left", 0x62): 40},
		vcpMax:    100,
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

func (f *fakeClient) Switch(_ context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchReqs = append(f.switchReqs, req)
	now := time.Now().UTC()
	val := uint16(15)
	var displays []model.DisplayResult
	ids := req.DisplayIDs
	if req.GroupID != "" {
		for _, g := range f.cfg.Groups {
			if g.ID == req.GroupID {
				ids = g.DisplayIDs
			}
		}
	}
	for _, id := range ids {
		sent := now
		obs := &model.InputObservation{Value: &val, ObservedAt: now.Add(time.Millisecond)}
		displays = append(displays, model.DisplayResult{
			DisplayID:    id,
			State:        model.StateConfirmed,
			DesiredValue: val,
			SentAt:       &sent,
			Observation:  obs,
		})
	}
	return model.SwitchResult{RequestID: req.ID, Displays: displays}, nil
}

func (f *fakeClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	gen := f.generation
	f.mu.Unlock()

	resp := model.ManagementResponse{Generation: gen}
	switch req.Action {
	case model.ManagementSnapshotAction:
		f.mu.Lock()
		if f.snapshotErr != nil {
			err := f.snapshotErr
			f.mu.Unlock()
			return resp, err
		}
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
			Capabilities:    append([]model.EventCapability{}, f.capabilities...),
			Timer:           model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		}
		f.mu.Unlock()

	case model.ManagementDiagnose:
		var d model.ManagementDiagnoseData
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		if d.DisplayID == "" {
			bd := diagnostics.BackendDiagnostic{Available: true, Devices: append([]model.Device(nil), f.devices...)}
			resp.Data, _ = json.Marshal(bd)
		} else {
			f.diagDisplayCount++
			var found model.Display
			for _, disp := range f.cfg.Displays {
				if disp.ID == d.DisplayID {
					found = disp
				}
			}
			diag := diagnostics.Diagnostic{
				Display:         found,
				Candidates:      append([]model.Device(nil), f.devices[:1]...),
				Capabilities:    model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt}, CanReadInput: true},
				InputConfidence: diagnostics.BasisManual,
				CanCalibrate:    true,
			}
			resp.Data, _ = json.Marshal(diag)
		}
		f.mu.Unlock()

	case model.ManagementCalibrationBegin:
		var d model.ManagementCalibrationBeginData
		_ = json.Unmarshal(req.Data, &d)
		ev, _ := json.Marshal(diagnostics.CalibrationEvidence{
			DisplayID: d.DisplayID,
			TargetID:  d.TargetID,
			PortName:  d.PortName,
			Scheme:    d.Scheme,
			Basis:     diagnostics.BasisManual,
		})
		resp.Session = &model.CalibrationSession{
			ID:         "cal-session-1",
			Kind:       "calibration",
			Generation: gen,
			ExpiresAt:  time.Now().Add(5 * time.Minute),
			Evidence:   ev,
		}

	case model.ManagementTrialBegin:
		var d model.ManagementTrialBeginData
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.trialResults = nil
		f.trialStopped = false
		f.mu.Unlock()
		prog, _ := json.Marshal(diagnostics.TrialProgress{Total: len(d.Requests), Next: 0, Results: []model.SwitchResult{}})
		resp.Session = &model.CalibrationSession{
			ID:         "trial-session-1",
			Kind:       "trial",
			Generation: gen,
			ExpiresAt:  time.Now().Add(5 * time.Minute),
			Progress:   prog,
		}

	case model.ManagementTrialStep:
		f.mu.Lock()
		hit, release := f.trialStepHit, f.trialRelease
		f.mu.Unlock()
		if hit != nil {
			close(hit)
			select {
			case <-release:
			case <-ctx.Done():
				return resp, model.NewError(model.CodeCanceled, "canceled", ctx.Err())
			}
		}
		now := time.Now().UTC()
		res := model.SwitchResult{
			RequestID: "trial-req-1",
			Displays: []model.DisplayResult{{
				DisplayID:    "left",
				State:        model.StateSent,
				DesiredValue: 15,
				SentAt:       &now,
			}},
		}
		f.mu.Lock()
		f.trialResults = []model.SwitchResult{res}
		stopped := f.trialStopped
		f.mu.Unlock()
		prog, _ := json.Marshal(diagnostics.TrialProgress{Total: 1, Next: 1, Stopped: stopped, Results: []model.SwitchResult{res}})
		resp.Session = &model.CalibrationSession{
			ID:         req.SessionID,
			Kind:       "trial",
			Generation: gen,
			ExpiresAt:  time.Now().Add(5 * time.Minute),
			Progress:   prog,
		}

	case model.ManagementTrialStop:
		f.mu.Lock()
		stopErr := f.trialStopErr
		if stopErr != nil {
			f.mu.Unlock()
			return resp, stopErr
		}
		f.trialStopped = true
		if f.trialRelease != nil {
			select {
			case <-f.trialRelease:
			default:
				close(f.trialRelease)
			}
		}
		results := append([]model.SwitchResult{}, f.trialResults...)
		f.mu.Unlock()
		prog, _ := json.Marshal(diagnostics.TrialProgress{Total: 1, Next: len(results), Stopped: true, Results: results})
		resp.Session = &model.CalibrationSession{
			ID:         req.SessionID,
			Kind:       "trial",
			Generation: gen,
			ExpiresAt:  time.Now().Add(5 * time.Minute),
			Progress:   prog,
		}

	case model.ManagementPrepareConfig, model.ManagementPrepareCalibration, model.ManagementPrepareRules, model.ManagementPrepareSchedules:
		f.mu.Lock()
		f.prepareCount++
		if f.preparedData == nil {
			f.preparedData = make(map[model.RequestID]json.RawMessage)
		}
		if len(req.Data) > 0 {
			f.preparedData[req.CommitID] = append(json.RawMessage(nil), req.Data...)
		}
		status := model.CommitStatus{
			ID:                 req.CommitID,
			Kind:               req.Action,
			Phase:              model.CommitAccepted,
			PreparedGeneration: gen,
		}
		f.commits[req.CommitID] = status
		f.mu.Unlock()
		resp.Commit = &status

	case model.ManagementApplyCommit:
		f.mu.Lock()
		f.applyCount++
		st := f.commits[req.CommitID]
		yes := true
		if f.hotReloadOnApply {
			// 模拟真实常驻 displaykvmd：Apply 首次回执 returning CommitApplying，后台在同连接下切换至新代际，
			// 随后的 CommitStatus 经 reloadDone 屏障直接返回 CommitApplied + 新 EffectiveGeneration。
			applying := st
			applying.Phase = model.CommitApplying
			f.hotReloadSeq++
			nextGen := model.RuntimeGeneration("gen-hot-" + string(rune('0'+f.hotReloadSeq)))
			if raw := f.preparedData[req.CommitID]; len(raw) > 0 {
				switch st.Kind {
				case model.ManagementPrepareConfig:
					if loaded, err := config.Load(bytes.NewReader(raw)); err == nil {
						f.cfg = loaded
					}
				case model.ManagementPrepareRules:
					if loaded, err := automation.LoadRules(bytes.NewReader(raw)); err == nil {
						f.rules = loaded
					}
				case model.ManagementPrepareSchedules:
					if loaded, err := scheduler.LoadSchedules(bytes.NewReader(raw)); err == nil {
						f.schedules = loaded
					}
				}
			}
			f.generation = nextGen
			st.Phase = model.CommitApplied
			st.EffectiveGeneration = nextGen
			st.Saved = &yes
			st.Effective = &yes
			f.commits[req.CommitID] = st
			f.mu.Unlock()
			resp.Commit = &applying
			break
		}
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

	case model.ManagementVCPGet:
		var d model.VCPReadRequest
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.vcpGetCount++
		k := vcpKey(d.DisplayID, d.Code)
		if err := f.vcpGetErr[k]; err != nil {
			f.mu.Unlock()
			return resp, err
		}
		val := f.vcpValues[k]
		maxVal := f.vcpMax
		f.mu.Unlock()
		res := model.VCPResult{
			DisplayID: d.DisplayID,
			Code:      d.Code,
			Observation: &model.VCPObservation{
				Code:       d.Code,
				Value:      val,
				MaxValue:   &maxVal,
				ObservedAt: time.Now().UTC(),
			},
		}
		resp.Data, _ = json.Marshal(res)

	case model.ManagementVCPSet:
		var d model.VCPWriteRequest
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.vcpValues[vcpKey(d.DisplayID, d.Code)] = d.Value
		f.mu.Unlock()
		now := time.Now().UTC()
		val := d.Value
		res := model.VCPResult{
			DisplayID: d.DisplayID,
			Code:      d.Code,
			Value:     &val,
			SentAt:    &now,
		}
		resp.Data, _ = json.Marshal(res)

	case model.ManagementActionInputTest:
		var d model.ManagementInputTestRequest
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.inputTestReqs = append(f.inputTestReqs, d)
		if f.inputTestErr != nil {
			err := f.inputTestErr
			f.mu.Unlock()
			return resp, err
		}
		ignore := f.inputTestIgnore
		k := vcpKey(d.DisplayID, 0x60)
		beforeVal, hasBefore := f.vcpValues[k]
		if d.Scheme.Protocol == model.ProtocolVCP && !ignore {
			f.vcpValues[k] = d.Scheme.Value
		}
		afterVal := f.vcpValues[k]
		f.mu.Unlock()
		now := time.Now().UTC()
		res := model.ManagementInputTestResponse{
			DisplayID: d.DisplayID,
			Scheme:    d.Scheme,
			State:     model.StateSent,
			SentAt:    &now,
		}
		if d.Scheme.Protocol == model.ProtocolVCP {
			if hasBefore && beforeVal > 0 {
				bv := beforeVal
				res.BeforeValue = &bv
			}
			if afterVal > 0 {
				ov := afterVal
				res.ObservedValue = &ov
				res.Observation = &model.InputObservation{
					Value:      &ov,
					ObservedAt: now.Add(time.Millisecond),
				}
				if ov == d.Scheme.Value {
					res.State = model.StateConfirmed
				} else {
					res.State = model.StateSent
					res.ReadbackUnchanged = true
				}
			}
		}
		resp.Data, _ = json.Marshal(res)

	case model.ManagementPreviewStart:
		var d model.ManagementPreviewStartData
		_ = json.Unmarshal(req.Data, &d)
		f.mu.Lock()
		f.previewCount++
		f.previewID = "preview-1"
		hold := time.Now().Add(5 * time.Second).UTC()
		f.previewState = model.InputPreviewStatus{
			State:     "running",
			Phase:     "holding",
			TargetID:  d.Request.TargetID,
			StartedAt: time.Now().UTC(),
			HoldUntil: &hold,
			Displays: []model.InputPreviewDisplayResult{{
				DisplayID:     d.Request.DisplayIDs[0],
				TargetInput:   15,
				SwitchStatus:  "verified",
				RestoreStatus: "pending",
			}},
		}
		st := f.previewState
		f.mu.Unlock()
		resp.Session = &model.CalibrationSession{ID: "preview-1", Kind: "input_preview", Generation: gen, ExpiresAt: time.Now().Add(time.Minute)}
		resp.Data, _ = json.Marshal(st)

	case model.ManagementPreviewStatus:
		f.mu.Lock()
		pid := f.previewID
		st := f.previewState
		f.mu.Unlock()
		if pid != "" {
			resp.Session = &model.CalibrationSession{ID: pid, Kind: "input_preview", Generation: gen, ExpiresAt: time.Now().Add(time.Minute)}
			resp.Data, _ = json.Marshal(st)
		}

	case model.ManagementRuleRecords:
		f.mu.Lock()
		resp.Data, _ = json.Marshal(f.records)
		f.mu.Unlock()

	case model.ManagementPreviewRules:
		resp.Data, _ = json.Marshal([]automation.Decision{{RuleID: "r1", Reason: "matched"}})

	case model.ManagementSchedulesState:
		f.mu.Lock()
		docBytes, _ := json.Marshal(struct {
			Version   int                  `json:"version"`
			Schedules []scheduler.Schedule `json:"schedules"`
		}{1, f.schedules})
		statuses := make([]scheduler.ScheduleStatus, 0, len(f.schedules))
		next := time.Now().Add(time.Hour).UTC()
		for _, item := range f.schedules {
			st := scheduler.ScheduleStatus{Schedule: item, MissedPolicy: "skip"}
			if item.Enabled {
				ts := next
				st.NextTrigger = &ts
			}
			statuses = append(statuses, st)
		}
		statusBytes, _ := json.Marshal(struct {
			Items []scheduler.ScheduleStatus `json:"items"`
		}{Items: statuses})
		resp.Data, _ = json.Marshal(model.ManagementSchedulesData{
			Document: docBytes,
			Writable: true,
			Statuses: statusBytes,
			Timer:    model.TimerRuntimeState{Configured: true, Running: true, ResumeAvailable: true, SkipGuaranteed: true},
		})
		f.mu.Unlock()

	case model.ManagementActionShutdown:
		// 兼容旧测试夹具：显式放行远程停止动作。

	default:
		return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported management action", nil)
	}
	return resp, nil
}

func vcpKey(id model.DisplayID, code uint8) string {
	return string(id) + ":" + string([]byte{byte('0' + code/100), byte('0' + (code/10)%10), byte('0' + code%10)})
}

type fakeHost struct {
	mu                sync.Mutex
	themes            []string
	events            []string
	startDaemonCnt    int
	startDaemonErr    error
	stopDaemonCnt     int
	stopDaemonAlready bool
	stopDaemonErr     error
	stopDaemonFn      func(context.Context) (bool, error)
}

func (h *fakeHost) SetTheme(theme string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.themes = append(h.themes, theme)
	return nil
}

func (h *fakeHost) EmitEvent(name string, _ any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, name)
}

func (h *fakeHost) StartDaemon(_ context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.startDaemonCnt++
	return h.startDaemonErr
}

func (h *fakeHost) StopDaemon(ctx context.Context) (bool, error) {
	h.mu.Lock()
	h.stopDaemonCnt++
	fn := h.stopDaemonFn
	already := h.stopDaemonAlready
	err := h.stopDaemonErr
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return already, err
}

type fakeHotkeys struct {
	mu       sync.Mutex
	paused   bool
	statuses []api.HotkeyStatus
}

func (h *fakeHotkeys) Statuses() []api.HotkeyStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]api.HotkeyStatus{}, h.statuses...)
}

func (h *fakeHotkeys) Sync(bindings []settings.HotkeyBinding) []api.HotkeyStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]api.HotkeyStatus, 0, len(bindings))
	for _, b := range bindings {
		st := api.HotkeyStatusActive
		if !b.Enabled {
			st = api.HotkeyStatusDisabled
		}
		out = append(out, api.HotkeyStatus{ID: b.ID, Accelerator: b.Accelerator, Enabled: b.Enabled, State: st})
	}
	h.statuses = out
	return append([]api.HotkeyStatus{}, out...)
}

func (h *fakeHotkeys) Pause() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paused = true
	return nil
}

func (h *fakeHotkeys) Resume() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paused = false
	return nil
}

func (h *fakeHotkeys) Paused() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.paused
}

type fakeSettingsBackend struct {
	mu        sync.Mutex
	state     startup.State
	documents map[string]settings.Snapshot
	saves     []startup.SaveRequest
	saveErr   error
}

func newFakeSettingsBackend() *fakeSettingsBackend {
	return &fakeSettingsBackend{
		state: startup.State{
			ConfigKnown: true,
			Version:     "v1",
			Service:     startup.LoginState{Supported: true, Known: true, Enabled: false},
			Desktop:     startup.LoginState{Supported: true, Known: true, Enabled: false},
		},
		documents: make(map[string]settings.Snapshot),
	}
}

func (b *fakeSettingsBackend) Read(context.Context) (startup.State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, nil
}

func (b *fakeSettingsBackend) Save(_ context.Context, req startup.SaveRequest) (startup.SaveResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saves = append(b.saves, req)
	if b.saveErr != nil {
		return startup.SaveResult{}, b.saveErr
	}
	res := startup.SaveResult{}
	if req.ConfigPath != nil {
		b.state.ConfigPath = *req.ConfigPath
		b.state.ProfileExists = true
		res.Configuration = startup.Outcome{Attempted: true, Succeeded: true}
	}
	if req.ServiceEnabled != nil {
		b.state.Service.Enabled = *req.ServiceEnabled
		res.Service = startup.Outcome{Attempted: true, Succeeded: true}
	}
	if req.DesktopEnabled != nil {
		b.state.Desktop.Enabled = *req.DesktopEnabled
		res.Desktop = startup.Outcome{Attempted: true, Succeeded: true}
	}
	return res, nil
}

func (b *fakeSettingsBackend) ReadDocument(_ context.Context, path string) (settings.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snap, ok := b.documents[path]
	if !ok {
		return settings.Snapshot{}, os.ErrNotExist
	}
	return snap, nil
}

func (b *fakeSettingsBackend) SaveDocument(_ context.Context, path string, doc settings.Document, rev settings.Revision) (settings.SaveResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if existing, ok := b.documents[path]; ok && rev != "" && existing.Revision != rev {
		saved := false
		return settings.SaveResult{Saved: &saved}, model.NewError(model.CodeInvalidRequest, "revision mismatch", nil)
	}
	nextRev := settings.Revision("rev-next")
	if existing, ok := b.documents[path]; ok {
		nextRev = existing.Revision + "+1"
	}
	snap := settings.Snapshot{Path: path, Revision: nextRev, Document: doc}
	b.documents[path] = snap
	saved := true
	return settings.SaveResult{Saved: &saved, Snapshot: &snap}, nil
}

func newTestServer(t *testing.T) (*api.Server, *app.Service, *fakeClient, *fakeHost, *fakeHotkeys, *fakeSettingsBackend) {
	t.Helper()
	fc := newFakeClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 排空 Reconnect 触发的遗留首帧信号，避免 NewServer 启动订阅后竞态消费。
drain:
	for {
		select {
		case <-svc.Changes():
		default:
			break drain
		}
	}
	host := &fakeHost{}
	hk := &fakeHotkeys{}
	sb := newFakeSettingsBackend()
	srv, err := api.NewServer(api.Options{
		Service:  svc,
		Settings: sb,
		Host:     host,
		Hotkeys:  hk,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, svc, fc, host, hk, sb
}

func doJSON(t *testing.T, h http.Handler, method, target, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			rdr = strings.NewReader(v)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set(api.TokenHeader, token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBootstrapSecurityAndSPAFallback(t *testing.T) {
	srv, _, _, _, _, _ := newTestServer(t)

	// 1. Bootstrap issues token, i18n catalog, platform, theme, daemon & workbench
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	var boot struct {
		Token    string `json:"token"`
		Platform string `json:"platform"`
		Theme    string `json:"theme"`
		Language struct {
			Preference string   `json:"preference"`
			Supported  []string `json:"supported"`
		} `json:"language"`
		I18n struct {
			Messages map[string]string `json:"messages"`
		} `json:"i18n"`
		Daemon struct {
			Connected bool `json:"connected"`
		} `json:"daemon"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	if boot.Token == "" || boot.Token != srv.Token() || boot.Platform == "" || len(boot.I18n.Messages) == 0 || !boot.Daemon.Connected {
		t.Fatalf("unexpected bootstrap payload: %+v", boot)
	}

	// 2. Missing / wrong CSRF token is rejected on mutating endpoints
	for _, tok := range []string{"", "wrong-token"} {
		rec := doJSON(t, srv, http.MethodPost, "/api/v1/refresh", tok, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("token=%q expected 403, got %d", tok, rec.Code)
		}
		var errResp api.ErrorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
		if errResp.Code != model.CodeAuthenticationFailed {
			t.Fatalf("expected authentication_failed, got %+v", errResp)
		}
	}

	// 3. Unknown JSON fields are strictly rejected
	rec = doJSON(t, srv, http.MethodPost, "/api/v1/switch", srv.Token(), `{"kind":"display","unknown_field":123}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown field, got %d: %s", rec.Code, rec.Body.String())
	}
	var errResp api.ErrorResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp.Code != model.CodeInvalidRequest || errResp.Error == "" {
		t.Fatalf("unexpected error envelope: %+v", errResp)
	}

	// 4. SPA fallback vs /api/ 404 vs /wails/ 404
	spaRec := httptest.NewRecorder()
	srv.ServeHTTP(spaRec, httptest.NewRequest(http.MethodGet, "/automation/rules", nil))
	if spaRec.Code != http.StatusOK || !strings.Contains(spaRec.Body.String(), "DisplayKVM") {
		t.Fatalf("expected SPA fallback index.html, got %d %q", spaRec.Code, spaRec.Body.String())
	}

	api404 := doJSON(t, srv, http.MethodGet, "/api/v1/nonexistent", "", nil)
	if api404.Code != http.StatusNotFound || !strings.Contains(api404.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 404 for unknown /api route, got %d ct=%s", api404.Code, api404.Header().Get("Content-Type"))
	}

	wailsRec := httptest.NewRecorder()
	srv.ServeHTTP(wailsRec, httptest.NewRequest(http.MethodGet, "/wails/runtime.js", nil))
	if wailsRec.Code != http.StatusNotFound {
		t.Fatalf("expected /wails/* untouched (404), got %d", wailsRec.Code)
	}
}

func TestSameOriginGuardMatchesWailsAndRejectsCrossOrigin(t *testing.T) {
	srv, _, _, _, _, _ := newTestServer(t)

	// Allowed origins
	allowed := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"wails-macos", func(r *http.Request) {
			r.Host = "localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "wails://localhost")
			r.Header.Set("Referer", "wails://localhost/settings")
		}},
		{"wails-windows-http", func(r *http.Request) {
			r.Host = "wails.localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "http://wails.localhost")
		}},
		{"localhost-dev", func(r *http.Request) {
			r.Host = "localhost:5173"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "http://localhost:5173")
		}},
		{"loopback-ip", func(r *http.Request) {
			r.Host = "127.0.0.1:5173"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "http://127.0.0.1:5173")
		}},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/hotkeys/pause", nil)
			req.Header.Set(api.TokenHeader, srv.Token())
			tc.mutate(req)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Rejected origins
	rejected := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"cross-site-header", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{"evil-origin", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
		{"null-origin", func(r *http.Request) { r.Header.Set("Origin", "null") }},
		{"wails-with-port", func(r *http.Request) {
			r.Host = "localhost:8080"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "wails://localhost:8080")
		}},
		{"mixed-origin-referer", func(r *http.Request) {
			r.Host = "localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "http://localhost")
			r.Header.Set("Referer", "wails://localhost/")
		}},
		{"tls-spoofing-wails", func(r *http.Request) {
			r.Host = "localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.TLS = &tls.ConnectionState{}
			r.Header.Set("Origin", "wails://localhost")
		}},
		{"userinfo-in-origin", func(r *http.Request) {
			r.Host = "localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "wails://attacker@localhost")
		}},
	}
	for _, tc := range rejected {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/hotkeys/pause", nil)
			req.Header.Set(api.TokenHeader, srv.Token())
			tc.mutate(req)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// GET /api/v1/bootstrap 与 GET /api/v1/events 同样受同源门禁保护，同时放行空 Origin 与 Wails/localhost GET。
	for _, path := range []string{"/api/v1/bootstrap", "/api/v1/events"} {
		t.Run("reject-get/"+strings.TrimPrefix(path, "/api/v1/")+"/cross-site", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s with cross-site expected 403, got %d: %s", path, rec.Code, rec.Body.String())
			}
		})
		t.Run("reject-get/"+strings.TrimPrefix(path, "/api/v1/")+"/evil-origin", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
			req.Header.Set("Origin", "https://evil.example")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s with evil origin expected 403, got %d: %s", path, rec.Code, rec.Body.String())
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"empty-origin", func(*http.Request) {}},
		{"wails-macos", func(r *http.Request) {
			r.Host = "localhost"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "wails://localhost")
		}},
		{"localhost", func(r *http.Request) {
			r.Host = "127.0.0.1:5173"
			r.URL.Scheme, r.URL.Host = "", ""
			r.Header.Set("Origin", "http://127.0.0.1:5173")
		}},
	} {
		t.Run("allow-get/bootstrap/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/bootstrap", nil)
			tc.mutate(req)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/bootstrap (%s) expected 200, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestBootstrapDefaultThemeIdempotent(t *testing.T) {
	srv, _, _, host, _, _ := newTestServer(t)

	// 首次引导确保默认 theme=system
	rec1 := doJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", "", nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("bootstrap 1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var b1 struct {
		Theme     string `json:"theme"`
		Workbench struct {
			View app.View `json:"view"`
		} `json:"workbench"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &b1); err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	evBefore := len(host.events)
	host.mu.Unlock()

	rec2 := doJSON(t, srv, http.MethodGet, "/api/v1/bootstrap", "", nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("bootstrap 2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var b2 struct {
		Theme     string `json:"theme"`
		Workbench struct {
			View app.View `json:"view"`
		} `json:"workbench"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &b2); err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	evAfter := len(host.events)
	host.mu.Unlock()

	if b1.Theme != "system" || b2.Theme != "system" {
		t.Fatalf("expected default theme=system, got %q and %q", b1.Theme, b2.Theme)
	}
	if b2.Workbench.View.Revision != b1.Workbench.View.Revision {
		t.Fatalf("repeated bootstrap with default system theme bumped revision: %d -> %d", b1.Workbench.View.Revision, b2.Workbench.View.Revision)
	}
	if evAfter != evBefore {
		t.Fatalf("repeated bootstrap emitted extra host events: %d -> %d", evBefore, evAfter)
	}
}

func TestWorkbenchSwitchConfirmAndSSE(t *testing.T) {
	srv, svc, _, _, _, _ := newTestServer(t)

	// Start real HTTP test server to verify SSE streaming
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	reader := bufio.NewReader(sseResp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "event: ready") {
		t.Fatalf("expected SSE ready event, got %q err=%v", line, err)
	}
	_, _ = reader.ReadString('\n')
	_, _ = reader.ReadString('\n')

	// Broadcast custom event and verify SSE receives it (skip any buffered initial desktop:state from Reconnect)
	srv.Broadcast("desktop:theme", map[string]string{"theme": "dark"})
	gotTheme := false
	for range 4 {
		evLine, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("expected desktop:theme SSE event, read err=%v", err)
		}
		if strings.TrimSpace(evLine) == "event: desktop:theme" {
			gotTheme = true
			break
		}
		// Drain data + blank line of other event
		_, _ = reader.ReadString('\n')
		_, _ = reader.ReadString('\n')
	}
	if !gotTheme {
		t.Fatal("expected desktop:theme SSE event within 4 frames")
	}

	// Workbench GET + Switch + Confirm
	wbRec := doJSON(t, srv, http.MethodGet, "/api/v1/workbench", "", nil)
	if wbRec.Code != http.StatusOK {
		t.Fatalf("workbench status=%d", wbRec.Code)
	}
	var wb struct {
		View   app.View `json:"view"`
		Groups []struct {
			ID      string `json:"id"`
			Targets []struct {
				TargetID      string `json:"target_id"`
				Ready         bool   `json:"ready"`
				BlockedReason string `json:"blocked_reason"`
			} `json:"targets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(wbRec.Body.Bytes(), &wb); err != nil {
		t.Fatal(err)
	}
	if len(wb.Groups) != 1 || len(wb.Groups[0].Targets) != 1 || !wb.Groups[0].Targets[0].Ready {
		t.Fatalf("expected group card ready for mac, got %+v", wb.Groups)
	}

	// Stale generation is rejected
	staleRec := doJSON(t, srv, http.MethodPost, "/api/v1/switch", srv.Token(), map[string]any{
		"kind": "group", "group_id": "desk", "target_id": "mac", "generation": wb.View.Generation + 99,
	})
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale generation, got %d", staleRec.Code)
	}

	// Valid switch -> 202 Accepted
	swRec := doJSON(t, srv, http.MethodPost, "/api/v1/switch", srv.Token(), map[string]any{
		"kind": "group", "group_id": "desk", "target_id": "mac", "generation": wb.View.Generation,
	})
	if swRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", swRec.Code, swRec.Body.String())
	}

	// Wait until switch completes
	deadline := time.Now().Add(2 * time.Second)
	var reqID model.RequestID
	for time.Now().Before(deadline) {
		snap := svc.Snapshot()
		if !snap.Busy && snap.RequestID != "" {
			reqID = snap.RequestID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == "" {
		t.Fatal("switch did not finish")
	}

	// Confirm "I see the picture"
	confRec := doJSON(t, srv, http.MethodPost, "/api/v1/switch/confirm", srv.Token(), map[string]any{
		"request_id": reqID, "display_id": "left",
	})
	if confRec.Code != http.StatusOK {
		t.Fatalf("confirm failed: %d %s", confRec.Code, confRec.Body.String())
	}
	if !svc.Snapshot().Results[0].ManualConfirmed {
		t.Fatal("expected manualConfirmed=true after confirm")
	}
}

func TestWriteErrorPreservesExplicit4xxFallbackStatus(t *testing.T) {
	srv, svc, fc, _, _, _ := newTestServer(t)

	// 1. 409 fallback + *model.Error{Code: CodeNotFound} 必须保持 409，不能降级覆盖为 404。
	fc.mu.Lock()
	fc.devices = fc.devices[:1]
	fc.mu.Unlock()
	if err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	snap := svc.Snapshot()
	switchRec := doJSON(t, srv, http.MethodPost, "/api/v1/switch", srv.Token(), map[string]any{
		"kind": "group", "group_id": "desk", "target_id": "mac", "generation": snap.Generation,
	})
	if switchRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 preserved for CodeNotFound with 409 fallback, got %d: %s", switchRec.Code, switchRec.Body.String())
	}
	var switchErr api.ErrorResponse
	if err := json.Unmarshal(switchRec.Body.Bytes(), &switchErr); err != nil {
		t.Fatal(err)
	}
	if switchErr.Code != model.CodeNotFound {
		t.Fatalf("expected code=%s, got %+v", model.CodeNotFound, switchErr)
	}

	// 2. 503 fallback + *model.Error{Code: CodeInvalidRequest} 仍应还原为 400。
	fc.mu.Lock()
	fc.snapshotErr = model.NewError(model.CodeInvalidRequest, "invalid snapshot request", nil)
	fc.mu.Unlock()
	rulesRec := doJSON(t, srv, http.MethodGet, "/api/v1/rules", "", nil)
	if rulesRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 restored for CodeInvalidRequest with 503 fallback, got %d: %s", rulesRec.Code, rulesRec.Body.String())
	}
	var rulesErr api.ErrorResponse
	if err := json.Unmarshal(rulesRec.Body.Bytes(), &rulesErr); err != nil {
		t.Fatal(err)
	}
	if rulesErr.Code != model.CodeInvalidRequest {
		t.Fatalf("expected code=%s, got %+v", model.CodeInvalidRequest, rulesErr)
	}
}
