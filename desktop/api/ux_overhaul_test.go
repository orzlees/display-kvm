package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func TestDaemonStartEndpoint(t *testing.T) {
	srv, _, _, host, _, _ := newTestServer(t)

	// 1. Requires CSRF token
	unauth := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/start", "", nil)
	if unauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", unauth.Code)
	}

	// 2. Success returns WorkbenchResponse
	okRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/start", srv.Token(), nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("daemon/start failed: %d %s", okRec.Code, okRec.Body.String())
	}
	if host.startDaemonCnt != 1 {
		t.Fatalf("expected StartDaemon called once, got %d", host.startDaemonCnt)
	}
	var wb struct {
		View app.View `json:"view"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &wb); err != nil || !wb.View.Connected {
		t.Fatalf("expected connected workbench response, got err=%v wb=%+v", err, wb)
	}

	// 3. Unsupported host returns 501
	host.mu.Lock()
	host.startDaemonErr = errors.ErrUnsupported
	host.mu.Unlock()
	unsup := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/start", srv.Token(), nil)
	if unsup.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 on ErrUnsupported, got %d: %s", unsup.Code, unsup.Body.String())
	}

	// 4. Nil HostBridge returns 501 without panicking
	fc := newFakeClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	nilHostSrv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nilHostSrv.Close)
	nilRec := doJSON(t, nilHostSrv, http.MethodPost, "/api/v1/daemon/start", nilHostSrv.Token(), nil)
	if nilRec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 when HostBridge is nil, got %d: %s", nilRec.Code, nilRec.Body.String())
	}
}

func TestDaemonStopEndpoint(t *testing.T) {
	srv, svc, _, host, _, _ := newTestServer(t)

	// 1. Requires CSRF token
	unauth := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", "", nil)
	if unauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", unauth.Code)
	}

	// 2. Success returns stopped=true, already_stopped=false, message, daemon & workbench fields
	host.mu.Lock()
	host.stopDaemonFn = func(ctx context.Context) (bool, error) {
		return svc.StopDaemon(ctx)
	}
	host.mu.Unlock()
	okRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("daemon/stop failed: %d %s", okRec.Code, okRec.Body.String())
	}
	if host.stopDaemonCnt != 1 {
		t.Fatalf("expected StopDaemon called once, got %d", host.stopDaemonCnt)
	}
	var stopResp struct {
		Stopped        bool   `json:"stopped"`
		AlreadyStopped bool   `json:"already_stopped"`
		Message        string `json:"message"`
		Daemon         struct {
			Connected bool `json:"connected"`
		} `json:"daemon"`
		View          app.View `json:"view"`
		StartCommands []string `json:"start_commands"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &stopResp); err != nil {
		t.Fatalf("decode daemon/stop response: %v", err)
	}
	if !stopResp.Stopped || stopResp.AlreadyStopped || stopResp.Message == "" || stopResp.View.Connected || stopResp.Daemon.Connected || len(stopResp.StartCommands) == 0 {
		t.Fatalf("unexpected daemon/stop response: %+v", stopResp)
	}

	// 3. Already stopped returns 200 with already_stopped=true
	host.mu.Lock()
	host.stopDaemonFn = nil
	host.stopDaemonAlready = true
	host.stopDaemonErr = nil
	host.mu.Unlock()
	alreadyRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if alreadyRec.Code != http.StatusOK {
		t.Fatalf("already stopped failed: %d %s", alreadyRec.Code, alreadyRec.Body.String())
	}
	var alreadyResp struct {
		Stopped        bool   `json:"stopped"`
		AlreadyStopped bool   `json:"already_stopped"`
		Message        string `json:"message"`
	}
	if err := json.Unmarshal(alreadyRec.Body.Bytes(), &alreadyResp); err != nil || !alreadyResp.Stopped || !alreadyResp.AlreadyStopped || alreadyResp.Message == "" {
		t.Fatalf("unexpected already_stopped response: err=%v resp=%+v", err, alreadyResp)
	}

	// 4. Busy returns 409 Conflict
	host.mu.Lock()
	host.stopDaemonAlready = false
	host.stopDaemonErr = app.ErrBusy
	host.mu.Unlock()
	busyRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if busyRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on busy, got %d: %s", busyRec.Code, busyRec.Body.String())
	}

	// 5. Daemon applying commit (CodeBackendUnavailable) returns 409 preserving detail message
	host.mu.Lock()
	host.stopDaemonErr = model.NewError(model.CodeBackendUnavailable, "正在应用配置提交落盘，暂不可停止后台，请稍后重试", nil)
	host.mu.Unlock()
	applyingRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if applyingRec.Code != http.StatusConflict || !strings.Contains(applyingRec.Body.String(), "落盘") {
		t.Fatalf("expected 409 with applying message, got %d: %s", applyingRec.Code, applyingRec.Body.String())
	}

	// 6. Old external daemon (CodeUnsupportedOperation) returns 501 with clear Chinese upgrade hint
	host.mu.Lock()
	host.stopDaemonErr = model.NewError(model.CodeUnsupportedOperation, "当前后台版本不支持客户端远程停止，请升级 displaykvmd 或手动停止后台进程", nil)
	host.mu.Unlock()
	oldRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if oldRec.Code != http.StatusNotImplemented || !strings.Contains(oldRec.Body.String(), "升级") {
		t.Fatalf("expected 501 with upgrade hint, got %d: %s", oldRec.Code, oldRec.Body.String())
	}

	// 7. HostBridge ErrUnsupported returns 501
	host.mu.Lock()
	host.stopDaemonErr = errors.ErrUnsupported
	host.mu.Unlock()
	unsupRec := doJSON(t, srv, http.MethodPost, "/api/v1/daemon/stop", srv.Token(), nil)
	if unsupRec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 on ErrUnsupported, got %d: %s", unsupRec.Code, unsupRec.Body.String())
	}

	// 8. Nil HostBridge falls back safely to Service.StopDaemon without panicking
	fc := newFakeClient(t)
	nilSvc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(nilSvc.Close)
	if err := nilSvc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	nilHostSrv, err := api.NewServer(api.Options{Service: nilSvc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nilHostSrv.Close)
	nilRec := doJSON(t, nilHostSrv, http.MethodPost, "/api/v1/daemon/stop", nilHostSrv.Token(), nil)
	if nilRec.Code != http.StatusOK {
		t.Fatalf("expected 200 when HostBridge is nil (service fallback), got %d: %s", nilRec.Code, nilRec.Body.String())
	}
	if nilSvc.Snapshot().Connected {
		t.Fatal("expected service disconnected after nil-host daemon/stop")
	}
}

func TestDisplayDiagnosticCacheProbeAllHotReloadRetentionAndWorkbenchProjection(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)
	fc.mu.Lock()
	fc.hotReloadOnApply = true
	// Left monitor (LG ULTRAGEAR): VCP 0x60 = 15 (DisplayPort 1)
	fc.vcpValues[vcpKey("left", 0x60)] = 15
	// Right monitor (AOC U2790B): DDC read failure
	fc.vcpGetErr = map[string]error{
		vcpKey("right", 0x60): model.NewError(model.CodeTransport, "DDC communication failure", nil),
	}
	fc.mu.Unlock()

	// 1. probe-all succeeds even though right monitor fails DDC; left gets "DisplayPort 1 (15)"
	probeRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{})
	if probeRec.Code != http.StatusOK {
		t.Fatalf("probe-all=%d %s", probeRec.Code, probeRec.Body.String())
	}
	var dispResp struct {
		Generation  model.RuntimeGeneration                            `json:"generation"`
		Diagnostics map[model.DisplayID]*api.DisplayDiagnosticSnapshot `json:"diagnostics"`
		Displays    []struct {
			ID                model.DisplayID `json:"id"`
			MatchStatus       string          `json:"match_status"`
			DDCStatus         string          `json:"ddc_status"`
			DDCMessage        string          `json:"ddc_message"`
			CurrentInputValue *uint16         `json:"current_input_value"`
			CurrentInputLabel string          `json:"current_input_label"`
		} `json:"displays"`
	}
	if err := json.Unmarshal(probeRec.Body.Bytes(), &dispResp); err != nil {
		t.Fatal(err)
	}
	for _, d := range dispResp.Displays {
		if d.MatchStatus != "matched" {
			t.Fatalf("expected connected display %s match_status=matched, got %q", d.ID, d.MatchStatus)
		}
	}
	leftDiag := dispResp.Diagnostics["left"]
	rightDiag := dispResp.Diagnostics["right"]
	if leftDiag == nil || leftDiag.DDCStatus != "ok" || !leftDiag.Readable || leftDiag.CurrentInputLabel != "DisplayPort 1 (15)" || leftDiag.CurrentInputValue == nil || *leftDiag.CurrentInputValue != 15 {
		t.Fatalf("expected left diagnostic ok + DisplayPort 1 (15), got %+v", leftDiag)
	}
	if rightDiag == nil || rightDiag.DDCStatus != "error" || rightDiag.Readable || rightDiag.DDCMessage == "" {
		t.Fatalf("expected right diagnostic error with message, got %+v", rightDiag)
	}

	// 2. Second probe-all without force skips cached displays (zero additional DiagnoseDisplay calls)
	fc.mu.Lock()
	beforeCount := fc.diagDisplayCount
	fc.mu.Unlock()
	cachedRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{})
	if cachedRec.Code != http.StatusOK {
		t.Fatalf("cached probe-all=%d", cachedRec.Code)
	}
	fc.mu.Lock()
	afterCached := fc.diagDisplayCount
	fc.mu.Unlock()
	if afterCached != beforeCount {
		t.Fatalf("expected cached probe-all to skip daemon probes, before=%d after=%d", beforeCount, afterCached)
	}

	// 3. probe-all with force=true re-probes all displays
	forceRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/probe-all", srv.Token(), map[string]any{"force": true})
	if forceRec.Code != http.StatusOK {
		t.Fatalf("force probe-all=%d", forceRec.Code)
	}
	fc.mu.Lock()
	afterForce := fc.diagDisplayCount
	fc.mu.Unlock()
	if afterForce != beforeCount+2 {
		t.Fatalf("expected force probe-all to re-probe 2 displays, before=%d after=%d", beforeCount, afterForce)
	}

	// 4. Workbench exposes current_input_label & ddc_status
	wbRec := doJSON(t, srv, http.MethodGet, "/api/v1/workbench", "", nil)
	if wbRec.Code != http.StatusOK {
		t.Fatalf("workbench=%d", wbRec.Code)
	}
	var wb struct {
		Displays []struct {
			ID                model.DisplayID `json:"id"`
			DDCStatus         string          `json:"ddc_status"`
			CurrentInputLabel string          `json:"current_input_label"`
		} `json:"displays"`
	}
	if err := json.Unmarshal(wbRec.Body.Bytes(), &wb); err != nil {
		t.Fatal(err)
	}
	foundLeft := false
	for _, d := range wb.Displays {
		if d.ID == "left" {
			foundLeft = true
			if d.DDCStatus != "ok" || d.CurrentInputLabel != "DisplayPort 1 (15)" {
				t.Fatalf("workbench left missing cached port: %+v", d)
			}
		}
	}
	if !foundLeft {
		t.Fatal("left display missing in workbench")
	}

	// 5. Generation hot-reload (via 1-click scheme save) MUST retain cached diagnostics!
	schemeRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/schemes", srv.Token(), map[string]any{
		"name":     "USB-C",
		"protocol": "vcp",
		"value":    27,
	})
	if schemeRec.Code != http.StatusOK {
		t.Fatalf("scheme upsert=%d %s", schemeRec.Code, schemeRec.Body.String())
	}
	var afterReload struct {
		Generation  model.RuntimeGeneration                            `json:"generation"`
		Diagnostics map[model.DisplayID]*api.DisplayDiagnosticSnapshot `json:"diagnostics"`
	}
	if err := json.Unmarshal(schemeRec.Body.Bytes(), &afterReload); err != nil {
		t.Fatal(err)
	}
	if afterReload.Generation != "gen-hot-1" {
		t.Fatalf("expected hot-reloaded generation gen-hot-1, got %q", afterReload.Generation)
	}
	if afterReload.Diagnostics["left"] == nil || afterReload.Diagnostics["left"].CurrentInputLabel != "DisplayPort 1 (15)" {
		t.Fatalf("diagnostic cache was wiped across hot-reload! got %+v", afterReload.Diagnostics)
	}
	if afterReload.Diagnostics["right"] == nil || afterReload.Diagnostics["right"].DDCStatus != "error" {
		t.Fatalf("right diagnostic cache was wiped across hot-reload! got %+v", afterReload.Diagnostics)
	}
}

func TestZombieTrialClearedOnHotReloadAndExpiredStop(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// Start a trial session
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	_ = doJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", srv.Token(), map[string]any{"generation": "gen-1"})
	startRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", srv.Token(), map[string]any{
		"generation": "gen-1", "target_id": "mac", "confirmed": true,
	})
	if startRec.Code != http.StatusOK {
		t.Fatalf("trial start=%d %s", startRec.Code, startRec.Body.String())
	}

	// 1. Daemon returns expired/invalid_request on trial/stop -> MUST clear zombie trial and return 200 OK
	fc.mu.Lock()
	fc.trialStopErr = model.NewError(model.CodeInvalidRequest, "试切会话不存在或已过期", nil)
	fc.mu.Unlock()

	stopRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/stop", srv.Token(), map[string]any{
		"session_id": "trial-session-1",
	})
	if stopRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK clearing zombie trial, got %d: %s", stopRec.Code, stopRec.Body.String())
	}
	var afterStop struct {
		CanScan bool `json:"can_scan"`
		Trial   any  `json:"trial"`
	}
	_ = json.Unmarshal(stopRec.Body.Bytes(), &afterStop)
	if !afterStop.CanScan || afterStop.Trial != nil {
		t.Fatalf("expected clean state with trial=nil can_scan=true, got %+v", afterStop)
	}

	// 2. Stopping when already nil is idempotent 200 OK
	stopNil := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/stop", srv.Token(), nil)
	if stopNil.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when stopping nil trial, got %d: %s", stopNil.Code, stopNil.Body.String())
	}

	// 3. Start another trial, then rotate daemon generation -> GET /api/v1/displays clears zombie trial!
	fc.mu.Lock()
	fc.trialStopErr = nil
	fc.mu.Unlock()
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", srv.Token(), map[string]any{
		"generation": "gen-1", "target_id": "mac", "confirmed": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("second trial start=%d %s", rec.Code, rec.Body.String())
	}
	fc.mu.Lock()
	fc.generation = "gen-2"
	fc.mu.Unlock()
	getRec := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("displays get=%d", getRec.Code)
	}
	var afterGen struct {
		Generation model.RuntimeGeneration `json:"generation"`
		CanScan    bool                    `json:"can_scan"`
		Trial      any                     `json:"trial"`
	}
	_ = json.Unmarshal(getRec.Body.Bytes(), &afterGen)
	if afterGen.Generation != "gen-2" || !afterGen.CanScan || afterGen.Trial != nil {
		t.Fatalf("expected generation change to clear zombie trial, got %+v", afterGen)
	}
}

func TestOneClickSaveAndTestEndpoints(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)
	fc.mu.Lock()
	fc.hotReloadOnApply = true
	fc.devices = append(fc.devices, model.Device{
		BackendID: "dev-3",
		Name:      "LG ULTRAGEAR",
		Identity:  model.IdentityHints{Manufacturer: "GSM", ProductCode: "5B7F", Serial: "LG-003", Path: "/dev/i2c-3"},
	})
	fc.vcpValues[vcpKey("display-lg", 0x60)] = 15
	fc.mu.Unlock()

	// 1. POST /api/v1/displays/quick-bind binds + hot-reloads + immediately probes into cache!
	qbRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/quick-bind", srv.Token(), map[string]any{
		"display_id": "display-lg",
		"backend_id": "dev-3",
		"name":       "LG ULTRAGEAR",
	})
	if qbRec.Code != http.StatusOK {
		t.Fatalf("quick-bind=%d %s", qbRec.Code, qbRec.Body.String())
	}
	var qbResp struct {
		Generation  model.RuntimeGeneration                            `json:"generation"`
		Displays    []struct{ ID model.DisplayID }                     `json:"displays"`
		Diagnostics map[model.DisplayID]*api.DisplayDiagnosticSnapshot `json:"diagnostics"`
	}
	_ = json.Unmarshal(qbRec.Body.Bytes(), &qbResp)
	if qbResp.Generation != "gen-hot-1" || len(qbResp.Displays) != 3 {
		t.Fatalf("unexpected quick-bind state: gen=%q displays=%d", qbResp.Generation, len(qbResp.Displays))
	}
	if qbResp.Diagnostics["display-lg"] == nil || qbResp.Diagnostics["display-lg"].CurrentInputLabel != "DisplayPort 1 (15)" {
		t.Fatalf("expected quick-bind to auto-probe new display into cache, got %+v", qbResp.Diagnostics["display-lg"])
	}

	// 2. POST /api/v1/displays/{id}/schemes & DELETE /api/v1/displays/{id}/schemes/{schemeId}
	upRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/display-lg/schemes", srv.Token(), map[string]any{
		"scheme_id": "lg-hdmi2",
		"name":      "HDMI 2",
		"protocol":  "vcp",
		"value":     18,
	})
	if upRec.Code != http.StatusOK {
		t.Fatalf("scheme upsert=%d %s", upRec.Code, upRec.Body.String())
	}
	// Referenced scheme dp1 MUST be rejected with 409 Conflict
	delRef := doJSON(t, srv, http.MethodDelete, "/api/v1/displays/left/schemes/dp1", srv.Token(), nil)
	if delRef.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting referenced scheme dp1, got %d: %s", delRef.Code, delRef.Body.String())
	}
	// Unreferenced scheme lg-hdmi2 deletes cleanly in 1 click
	delOK := doJSON(t, srv, http.MethodDelete, "/api/v1/displays/display-lg/schemes/lg-hdmi2", srv.Token(), nil)
	if delOK.Code != http.StatusOK {
		t.Fatalf("delete scheme=%d %s", delOK.Code, delOK.Body.String())
	}

	// 3. POST /api/v1/displays/{id}/test-input (standard VCP 0x60 without needing a target!)
	testRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/display-lg/test-input", srv.Token(), map[string]any{
		"protocol": "vcp",
		"value":    17,
	})
	if testRec.Code != http.StatusOK {
		t.Fatalf("test-input=%d %s", testRec.Code, testRec.Body.String())
	}
	var testResp struct {
		DisplayID         model.DisplayID      `json:"display_id"`
		State             model.ExecutionState `json:"state"`
		CurrentInputLabel string               `json:"current_input_label"`
		Message           string               `json:"message"`
	}
	_ = json.Unmarshal(testRec.Body.Bytes(), &testResp)
	if testResp.DisplayID != "display-lg" || testResp.State != model.StateConfirmed || testResp.CurrentInputLabel != "HDMI 1 (17)" {
		t.Fatalf("unexpected test-input response: %+v", testResp)
	}

	// 4. POST /api/v1/targets/save with auto_schemes
	tSave := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), map[string]any{
		"auto_schemes": []model.InputScheme{
			{ID: "preset-usbc", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 27},
		},
		"targets": []model.Target{
			{ID: "mac", Name: "Mac Studio", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "dp1"}, {DisplayID: "display-lg", SchemeID: "preset-usbc"}}},
			{ID: "pc", Name: "Workstation PC", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi1"}}},
		},
		"groups": []model.Group{
			{ID: "desk", Name: "Main Desk", DisplayIDs: []model.DisplayID{"left", "display-lg"}},
		},
	})
	if tSave.Code != http.StatusOK {
		t.Fatalf("targets/save=%d %s", tSave.Code, tSave.Body.String())
	}
	var tView struct {
		Dirty        bool                `json:"dirty"`
		InputSchemes []model.InputScheme `json:"input_schemes"`
		Targets      []model.Target      `json:"targets"`
	}
	_ = json.Unmarshal(tSave.Body.Bytes(), &tView)
	if tView.Dirty || len(tView.Targets) != 2 {
		t.Fatalf("unexpected targets/save view: %+v", tView)
	}
	hasAutoScheme := false
	for _, sc := range tView.InputSchemes {
		if sc.ID == "preset-usbc" && sc.Value == 27 {
			hasAutoScheme = true
		}
	}
	if !hasAutoScheme {
		t.Fatalf("expected auto_schemes preset-usbc saved, got %+v", tView.InputSchemes)
	}

	// 5. POST /api/v1/rules/save
	rSave := doJSON(t, srv, http.MethodPost, "/api/v1/rules/save", srv.Token(), map[string]any{
		"rules": []automation.Rule{{
			ID:      "wake-mac-1click",
			Enabled: true,
			When:    automation.Condition{Kind: model.EventResume},
			Action:  model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}},
	})
	if rSave.Code != http.StatusOK {
		t.Fatalf("rules/save=%d %s", rSave.Code, rSave.Body.String())
	}
	var rView struct {
		Rules []automation.Rule `json:"rules"`
	}
	_ = json.Unmarshal(rSave.Body.Bytes(), &rView)
	if len(rView.Rules) != 1 || rView.Rules[0].ID != "wake-mac-1click" {
		t.Fatalf("unexpected rules/save view: %+v", rView)
	}

	// 6. POST /api/v1/schedules/save
	sSave := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), map[string]any{
		"schedules": []scheduler.Schedule{{
			ID:       "morning-1click",
			Enabled:  true,
			Time:     "09:00",
			Timezone: "UTC",
			Action:   &model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}},
	})
	if sSave.Code != http.StatusOK {
		t.Fatalf("schedules/save=%d %s", sSave.Code, sSave.Body.String())
	}
	var sView struct {
		Schedules []scheduler.Schedule `json:"schedules"`
	}
	_ = json.Unmarshal(sSave.Body.Bytes(), &sView)
	if len(sView.Schedules) != 1 || sView.Schedules[0].ID != "morning-1click" {
		t.Fatalf("unexpected schedules/save view: %+v", sView)
	}

	// Invalid schedule target rejected cleanly with 400
	badSched := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/save", srv.Token(), map[string]any{
		"schedules": []scheduler.Schedule{{
			ID:       "bad-sched",
			Enabled:  true,
			Time:     "09:00",
			Timezone: "UTC",
			Action:   &model.SwitchRequest{TargetID: "nonexistent"},
		}},
	})
	if badSched.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid schedule target, got %d: %s", badSched.Code, badSched.Body.String())
	}
}

func TestDisplayInputTestLGDirectReadbackUnchangedAndErrorPropagation(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)
	fc.mu.Lock()
	fc.hotReloadOnApply = true
	// 移除全部 Targets，确保 lg_input_alt 与 vcp 均可在无任何目标绑定时直接测试。
	fc.cfg.Targets = nil
	fc.cfg.Groups = nil
	fc.vcpValues[vcpKey("left", 0x60)] = 15
	fc.mu.Unlock()

	// 1. lg_input_alt 在无任何 Target 绑定时直接调用 test-input 返回 200 + StateSent
	lgRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/test-input", srv.Token(), map[string]any{
		"protocol": "lg_input_alt",
		"value":    208,
	})
	if lgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for unbound lg_input_alt test-input, got %d: %s", lgRec.Code, lgRec.Body.String())
	}
	var lgResp struct {
		DisplayID         model.DisplayID      `json:"display_id"`
		State             model.ExecutionState `json:"state"`
		SentAt            string               `json:"sent_at"`
		ReadbackUnchanged bool                 `json:"readback_unchanged"`
		CurrentInputLabel string               `json:"current_input_label"`
		Message           string               `json:"message"`
	}
	if err := json.Unmarshal(lgRec.Body.Bytes(), &lgResp); err != nil {
		t.Fatal(err)
	}
	if lgResp.DisplayID != "left" || lgResp.State != model.StateSent || lgResp.SentAt == "" || lgResp.ReadbackUnchanged || !strings.Contains(lgResp.Message, "lg_input_alt") {
		t.Fatalf("unexpected lg_input_alt test-input response: %+v", lgResp)
	}

	// 2. VCP 写后读回仍为旧端口（如 LG 静默忽略标准 VCP 0x60）时返回清晰中文建议提示
	fc.mu.Lock()
	fc.vcpValues[vcpKey("left", 0x60)] = 15
	fc.inputTestIgnore = true
	fc.mu.Unlock()

	unchangedRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/test-input", srv.Token(), map[string]any{
		"protocol": "vcp",
		"value":    17,
	})
	if unchangedRec.Code != http.StatusOK {
		t.Fatalf("vcp readback unchanged test-input=%d %s", unchangedRec.Code, unchangedRec.Body.String())
	}
	var unchangedResp struct {
		DisplayID         model.DisplayID      `json:"display_id"`
		State             model.ExecutionState `json:"state"`
		ObservedValue     *uint16              `json:"observed_value"`
		ReadbackUnchanged bool                 `json:"readback_unchanged"`
		CurrentInputLabel string               `json:"current_input_label"`
		Message           string               `json:"message"`
	}
	if err := json.Unmarshal(unchangedRec.Body.Bytes(), &unchangedResp); err != nil {
		t.Fatal(err)
	}
	if unchangedResp.State != model.StateSent || !unchangedResp.ReadbackUnchanged ||
		unchangedResp.ObservedValue == nil || *unchangedResp.ObservedValue != 15 ||
		unchangedResp.CurrentInputLabel != "DisplayPort 1 (15)" ||
		!strings.Contains(unchangedResp.Message, "lg_input_alt") {
		t.Fatalf("unexpected readback-unchanged response: %+v", unchangedResp)
	}

	// 3. 后端 DDC communication failure 原样透传至测试结果 Message
	fc.mu.Lock()
	fc.inputTestIgnore = false
	fc.inputTestErr = model.NewError(model.CodeTransport, "m1ddc发送输入切换失败：DDC communication failure: I/O timeout（命令执行错误不能证明输入切换未发送）", nil)
	fc.mu.Unlock()

	errRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/test-input", srv.Token(), map[string]any{
		"protocol": "lg_input_alt",
		"value":    208,
	})
	if errRec.Code != http.StatusOK {
		t.Fatalf("error test-input=%d %s", errRec.Code, errRec.Body.String())
	}
	var errResp struct {
		State   model.ExecutionState `json:"state"`
		Message string               `json:"message"`
	}
	if err := json.Unmarshal(errRec.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.State != model.StateFailed || !strings.Contains(errResp.Message, "DDC communication failure") {
		t.Fatalf("expected DDC communication failure in failed response, got %+v", errResp)
	}
}
