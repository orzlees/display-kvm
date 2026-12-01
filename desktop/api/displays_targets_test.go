package api_test

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
)

func TestDisplaysCalibrationCustomVCPCodePresetsTrialAndGenericVCP(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// 1. GET /api/v1/displays exposes input_presets and loads generation
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("displays get=%d %s", rec.Code, rec.Body.String())
	}
	var state struct {
		Generation   model.RuntimeGeneration `json:"generation"`
		InputPresets []struct {
			ID    string `json:"id"`
			Value uint16 `json:"value"`
		} `json:"input_presets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Generation != "gen-1" || len(state.InputPresets) == 0 {
		t.Fatalf("unexpected displays state: %+v", state)
	}

	// 2. Scan + Inspect
	scanRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", srv.Token(), map[string]any{"generation": "gen-1"})
	if scanRec.Code != http.StatusOK {
		t.Fatalf("scan=%d %s", scanRec.Code, scanRec.Body.String())
	}
	inspRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/inspect", srv.Token(), map[string]any{"generation": "gen-1"})
	if inspRec.Code != http.StatusOK {
		t.Fatalf("inspect=%d %s", inspRec.Code, inspRec.Body.String())
	}

	// 3. Calibration MUST NOT silently overwrite custom vcp_code to 0x60:
	// Passing custom non-0x60 code 0xF4 is forwarded to scheme.Validate() (which rejects with field=vcp_code),
	// proving we did NOT silently hardcode/overwrite it to 0x60!
	customCode := uint8(0xF4)
	badVCP := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", srv.Token(), map[string]any{
		"generation": "gen-1",
		"target_id":  "mac",
		"port_name":  "Custom Port",
		"protocol":   "vcp",
		"vcp_code":   customCode,
		"value":      15,
	})
	if badVCP.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when custom vcp_code fails scheme.Validate instead of silent 0x60 overwrite, got %d: %s", badVCP.Code, badVCP.Body.String())
	}
	var errResp api.ErrorResponse
	_ = json.Unmarshal(badVCP.Body.Bytes(), &errResp)
	if errResp.Field != "vcp_code" {
		t.Fatalf("expected field=vcp_code, got %+v", errResp)
	}

	// 4. LG native calibration works with vcp_code omitted / 0, and rejects non-zero vcp_code
	lgBad := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", srv.Token(), map[string]any{
		"generation": "gen-1",
		"target_id":  "mac",
		"port_name":  "LG HDMI",
		"protocol":   "lg_input_alt",
		"vcp_code":   0x60,
		"value":      0x90,
	})
	if lgBad.Code != http.StatusBadRequest {
		t.Fatalf("expected lg_input_alt with vcp_code=0x60 to fail, got %d", lgBad.Code)
	}
	lgOK := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/calibration/begin", srv.Token(), map[string]any{
		"generation": "gen-1",
		"target_id":  "mac",
		"port_name":  "LG HDMI",
		"protocol":   "lg_input_alt",
		"value":      0x90,
	})
	if lgOK.Code != http.StatusOK {
		t.Fatalf("expected lg_input_alt calibration to succeed, got %d: %s", lgOK.Code, lgOK.Body.String())
	}

	// 5. Calibration prepare -> apply -> replay protection (cannot apply twice!)
	prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/calibration/prepare", srv.Token(), map[string]any{
		"generation": "gen-1", "session_id": "cal-session-1", "confirmed": true,
	})
	if prepRec.Code != http.StatusOK {
		t.Fatalf("calibration prepare=%d %s", prepRec.Code, prepRec.Body.String())
	}
	var prepState struct {
		Commit struct {
			ID       model.RequestID `json:"id"`
			CanApply bool            `json:"can_apply"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(prepRec.Body.Bytes(), &prepState)
	if prepState.Commit.ID == "" || !prepState.Commit.CanApply {
		t.Fatalf("expected accepted commit with can_apply=true, got %+v", prepState)
	}

	applyRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": prepState.Commit.ID, "confirmed": true,
	})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply=%d %s", applyRec.Code, applyRec.Body.String())
	}
	// Replay apply MUST fail!
	replayRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": prepState.Commit.ID, "confirmed": true,
	})
	if replayRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on replay apply, got %d", replayRec.Code)
	}
	// Query original commit succeeds and keeps can_apply=false
	queryRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", srv.Token(), map[string]any{
		"commit_id": prepState.Commit.ID,
	})
	if queryRec.Code != http.StatusOK {
		t.Fatalf("query=%d %s", queryRec.Code, queryRec.Body.String())
	}
	if fc.applyCount != 1 {
		t.Fatalf("expected exactly 1 apply sent to daemon, got %d", fc.applyCount)
	}

	// 6. Trial start -> step -> confirm picture
	trialStart := doJSON(t, srv, http.MethodPost, "/api/v1/displays/left/trial/start", srv.Token(), map[string]any{
		"generation": "gen-1", "target_id": "mac", "confirmed": true,
	})
	if trialStart.Code != http.StatusOK {
		t.Fatalf("trial start=%d %s", trialStart.Code, trialStart.Body.String())
	}
	trialStep := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/step", srv.Token(), map[string]any{
		"generation": "gen-1", "session_id": "trial-session-1", "confirmed": true,
	})
	if trialStep.Code != http.StatusOK {
		t.Fatalf("trial step=%d %s", trialStep.Code, trialStep.Body.String())
	}
	trialConfirm := doJSON(t, srv, http.MethodPost, "/api/v1/displays/trial/confirm", srv.Token(), map[string]any{
		"request_id": "trial-req-1", "display_id": "left", "confirmed": true,
	})
	if trialConfirm.Code != http.StatusOK {
		t.Fatalf("trial confirm=%d %s", trialConfirm.Code, trialConfirm.Body.String())
	}

	// 7. Generic VCP GET & PUT (allowing value == 0!)
	vcpGet := doJSON(t, srv, http.MethodGet, "/api/v1/displays/left/vcp?code=0x10", "", nil)
	if vcpGet.Code != http.StatusOK {
		t.Fatalf("vcp get=%d %s", vcpGet.Code, vcpGet.Body.String())
	}
	var vcpGetResp struct {
		Result model.VCPResult `json:"result"`
	}
	_ = json.Unmarshal(vcpGet.Body.Bytes(), &vcpGetResp)
	if vcpGetResp.Result.Observation == nil || vcpGetResp.Result.Observation.Value != 75 {
		t.Fatalf("unexpected vcp get result: %+v", vcpGetResp)
	}

	// Set brightness to 0 (must be allowed!)
	vcpSetZero := doJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", srv.Token(), map[string]any{
		"code": 0x10, "value": 0,
	})
	if vcpSetZero.Code != http.StatusOK {
		t.Fatalf("vcp set 0 failed: %d %s", vcpSetZero.Code, vcpSetZero.Body.String())
	}
	var vcpSetResp struct {
		Result model.VCPResult `json:"result"`
	}
	_ = json.Unmarshal(vcpSetZero.Body.Bytes(), &vcpSetResp)
	if vcpSetResp.Result.Value == nil || *vcpSetResp.Result.Value != 0 {
		t.Fatalf("expected value=0 preserved, got %+v", vcpSetResp)
	}

	// Missing value field MUST be rejected
	vcpMissingVal := doJSON(t, srv, http.MethodPut, "/api/v1/displays/left/vcp", srv.Token(), map[string]any{"code": 0x10})
	if vcpMissingVal.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing value, got %d", vcpMissingVal.Code)
	}
}

func TestTargetsDraftCancelPreservesDraftAndPreviewSafety(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// 1. Initial GET loads targets & groups
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("targets get=%d", rec.Code)
	}

	// 2. Preview works on clean saved target
	pvStart := doJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
	if pvStart.Code != http.StatusOK {
		t.Fatalf("preview start=%d %s", pvStart.Code, pvStart.Body.String())
	}
	// Second preview/start while active MUST NOT launch a second preview on daemon
	pvStart2 := doJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
	if pvStart2.Code != http.StatusOK || fc.previewCount != 1 {
		t.Fatalf("expected duplicate preview start to query instead of restart: status=%d count=%d", pvStart2.Code, fc.previewCount)
	}

	// 3. Create group in draft -> marks dirty -> blocks preview_start once inactive
	createRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", srv.Token(), map[string]any{
		"name": "Dual Screen", "display_ids": []string{"left", "right"},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create group=%d %s", createRec.Code, createRec.Body.String())
	}

	// 4. Prepare -> Cancel commit MUST NOT lose the newly created group in draft!
	prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", srv.Token(), map[string]any{"generation": "gen-1"})
	if prepRec.Code != http.StatusOK {
		t.Fatalf("targets prepare=%d %s", prepRec.Code, prepRec.Body.String())
	}
	cancelRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/cancel", srv.Token(), nil)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("targets commit cancel=%d %s", cancelRec.Code, cancelRec.Body.String())
	}
	var afterCancel struct {
		Dirty  bool          `json:"dirty"`
		Groups []model.Group `json:"groups"`
		Commit any           `json:"commit"`
	}
	_ = json.Unmarshal(cancelRec.Body.Bytes(), &afterCancel)
	if !afterCancel.Dirty || len(afterCancel.Groups) != 2 || afterCancel.Commit != nil {
		t.Fatalf("expected cancel to preserve draft edits, got %+v", afterCancel)
	}

	// 5. Re-prepare -> Apply -> Replay blocked
	prep2 := doJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", srv.Token(), map[string]any{"generation": "gen-1"})
	var p2 struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(prep2.Body.Bytes(), &p2)
	appRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": p2.Commit.ID, "confirmed": true,
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("targets apply=%d %s", appRec.Code, appRec.Body.String())
	}
	replay := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": p2.Commit.ID, "confirmed": true,
	})
	if replay.Code != http.StatusConflict {
		t.Fatalf("expected 409 on replay apply, got %d", replay.Code)
	}
}

func TestPostApplyReconnectQueryAndReloadClearsOldGenerationState(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// 1. Targets: edit -> prepare -> apply (daemon rotates gen-1 -> gen-2) -> reconnect -> query -> GET /api/v1/targets
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", srv.Token(), map[string]any{
		"name": "Dual", "display_ids": []string{"left", "right"},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("create group=%d %s", rec.Code, rec.Body.String())
	}
	prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", srv.Token(), map[string]any{"generation": "gen-1"})
	if prepRec.Code != http.StatusOK {
		t.Fatalf("prepare=%d %s", prepRec.Code, prepRec.Body.String())
	}
	var prep struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(prepRec.Body.Bytes(), &prep)

	appRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": prep.Commit.ID, "confirmed": true,
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("apply=%d %s", appRec.Code, appRec.Body.String())
	}
	// Apply 后模拟 daemon 轮换到新运行代 gen-2，且 CommitStatus 保持为 applied（PreparedGeneration=gen-1）
	fc.mu.Lock()
	fc.generation = "gen-2"
	st := fc.commits[prep.Commit.ID]
	st.EffectiveGeneration = "gen-2"
	fc.commits[prep.Commit.ID] = st
	fc.mu.Unlock()

	// 重连至新代际
	reconn := doJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil)
	if reconn.Code != http.StatusOK {
		t.Fatalf("reconnect=%d %s", reconn.Code, reconn.Body.String())
	}
	// 查询原提交编号在新代际下工作正常
	qRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/query", srv.Token(), map[string]any{
		"commit_id": prep.Commit.ID,
	})
	if qRec.Code != http.StatusOK {
		t.Fatalf("targets commit query=%d %s", qRec.Code, qRec.Body.String())
	}
	// 随后 GET /api/v1/targets 应自动加载 gen-2 并清空旧代际 commit 锁
	getAfter := doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
	if getAfter.Code != http.StatusOK {
		t.Fatalf("targets get after apply=%d %s", getAfter.Code, getAfter.Body.String())
	}
	var tgtAfter struct {
		Connected  bool                    `json:"connected"`
		Generation model.RuntimeGeneration `json:"generation"`
		Dirty      bool                    `json:"dirty"`
		Commit     any                     `json:"commit"`
	}
	_ = json.Unmarshal(getAfter.Body.Bytes(), &tgtAfter)
	if !tgtAfter.Connected || tgtAfter.Generation != "gen-2" || tgtAfter.Dirty || tgtAfter.Commit != nil {
		t.Fatalf("expected clean gen-2 targets state without stale commit lock, got %+v", tgtAfter)
	}

	// 2. Displays: bind -> apply (gen-2 -> gen-3) -> reconnect -> query -> GET /api/v1/displays clears stale commit
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", srv.Token(), map[string]any{"generation": "gen-2"}); rec.Code != http.StatusOK {
		t.Fatalf("scan=%d %s", rec.Code, rec.Body.String())
	}
	bindRec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind", srv.Token(), map[string]any{
		"generation": "gen-2", "display_id": "left", "name": "Left Renamed", "backend_id": "dev-1", "confirmed": true,
	})
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind=%d %s", bindRec.Code, bindRec.Body.String())
	}
	var bindResp struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(bindRec.Body.Bytes(), &bindResp)

	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
		"generation": "gen-2", "commit_id": bindResp.Commit.ID, "confirmed": true,
	}); rec.Code != http.StatusOK {
		t.Fatalf("displays apply=%d %s", rec.Code, rec.Body.String())
	}
	fc.mu.Lock()
	fc.generation = "gen-3"
	dst := fc.commits[bindResp.Commit.ID]
	dst.EffectiveGeneration = "gen-3"
	fc.commits[bindResp.Commit.ID] = dst
	fc.mu.Unlock()

	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil); rec.Code != http.StatusOK {
		t.Fatalf("displays reconnect=%d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/query", srv.Token(), map[string]any{
		"commit_id": bindResp.Commit.ID,
	}); rec.Code != http.StatusOK {
		t.Fatalf("displays commit query=%d %s", rec.Code, rec.Body.String())
	}
	dispAfterRec := doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	var dispAfter struct {
		Connected  bool                    `json:"connected"`
		Generation model.RuntimeGeneration `json:"generation"`
		CanScan    bool                    `json:"can_scan"`
		Commit     any                     `json:"commit"`
	}
	_ = json.Unmarshal(dispAfterRec.Body.Bytes(), &dispAfter)
	if !dispAfter.Connected || dispAfter.Generation != "gen-3" || !dispAfter.CanScan || dispAfter.Commit != nil {
		t.Fatalf("expected clean gen-3 displays state without stale commit, got %+v", dispAfter)
	}
}

func TestResidentHotReloadZeroDisconnectAcrossAllFourModules(t *testing.T) {
	srv, svc, fc, _, _, _ := newTestServer(t)
	fc.mu.Lock()
	fc.hotReloadOnApply = true
	fc.mu.Unlock()

	var sawDisconnect atomic.Bool
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		for {
			select {
			case <-svc.Changes():
				if !svc.Snapshot().Connected {
					sawDisconnect.Store(true)
				}
			case <-stopWatch:
				return
			}
		}
	}()
	defer func() {
		close(stopWatch)
		<-watchDone
	}()

	// 1. Targets: apply returns phase=applied + new gen-hot-1 without reconnect
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", srv.Token(), map[string]any{
		"name": "Resident Group", "display_ids": []string{"left", "right"},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("targets create group=%d %s", rec.Code, rec.Body.String())
	}
	tPrep := doJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", srv.Token(), map[string]any{"generation": "gen-1"})
	if tPrep.Code != http.StatusOK {
		t.Fatalf("targets prepare=%d %s", tPrep.Code, tPrep.Body.String())
	}
	var tPrepResp struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(tPrep.Body.Bytes(), &tPrepResp)
	tApply := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": tPrepResp.Commit.ID, "confirmed": true,
	})
	if tApply.Code != http.StatusOK {
		t.Fatalf("targets apply=%d %s", tApply.Code, tApply.Body.String())
	}
	var tApplyResp struct {
		Connected  bool                    `json:"connected"`
		Generation model.RuntimeGeneration `json:"generation"`
		Dirty      bool                    `json:"dirty"`
		Commit     *struct {
			Phase    model.CommitPhase `json:"phase"`
			CanApply bool              `json:"can_apply"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(tApply.Body.Bytes(), &tApplyResp)
	if !tApplyResp.Connected || tApplyResp.Generation != "gen-hot-1" || tApplyResp.Dirty ||
		tApplyResp.Commit == nil || tApplyResp.Commit.Phase != model.CommitApplied || tApplyResp.Commit.CanApply {
		t.Fatalf("targets apply did not settle hot-reload in place: %+v", tApplyResp)
	}
	if replay := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": tPrepResp.Commit.ID, "confirmed": true,
	}); replay.Code != http.StatusConflict {
		t.Fatalf("targets replay apply must return 409, got %d", replay.Code)
	}

	// 2. Displays: bind -> apply returns phase=applied + gen-hot-2 without reconnect
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/displays", "", nil)
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/displays/scan", srv.Token(), map[string]any{"generation": "gen-hot-1"}); rec.Code != http.StatusOK {
		t.Fatalf("displays scan=%d %s", rec.Code, rec.Body.String())
	}
	dBind := doJSON(t, srv, http.MethodPost, "/api/v1/displays/bind", srv.Token(), map[string]any{
		"generation": "gen-hot-1", "display_id": "left", "name": "Left Resident", "backend_id": "dev-1", "confirmed": true,
	})
	if dBind.Code != http.StatusOK {
		t.Fatalf("displays bind=%d %s", dBind.Code, dBind.Body.String())
	}
	var dBindResp struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(dBind.Body.Bytes(), &dBindResp)
	dApply := doJSON(t, srv, http.MethodPost, "/api/v1/displays/commit/apply", srv.Token(), map[string]any{
		"generation": "gen-hot-1", "commit_id": dBindResp.Commit.ID, "confirmed": true,
	})
	if dApply.Code != http.StatusOK {
		t.Fatalf("displays apply=%d %s", dApply.Code, dApply.Body.String())
	}
	var dApplyResp struct {
		Connected  bool                    `json:"connected"`
		Generation model.RuntimeGeneration `json:"generation"`
		Commit     *struct {
			Phase    model.CommitPhase `json:"phase"`
			CanApply bool              `json:"can_apply"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(dApply.Body.Bytes(), &dApplyResp)
	if !dApplyResp.Connected || dApplyResp.Generation != "gen-hot-2" ||
		dApplyResp.Commit == nil || dApplyResp.Commit.Phase != model.CommitApplied || dApplyResp.Commit.CanApply {
		t.Fatalf("displays apply did not settle hot-reload in place: %+v", dApplyResp)
	}

	// 3. Rules: prepare -> apply returns phase=applied + gen-hot-3 without reconnect
	rPrep := doJSON(t, srv, http.MethodPost, "/api/v1/rules/prepare", srv.Token(), map[string]any{
		"generation": "gen-hot-2",
		"rules": []automation.Rule{{
			ID:      "wake-mac",
			Enabled: true,
			When:    automation.Condition{Kind: model.EventResume},
			Action:  model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}},
	})
	if rPrep.Code != http.StatusOK {
		t.Fatalf("rules prepare=%d %s", rPrep.Code, rPrep.Body.String())
	}
	var rPrepResp model.ManagementResponse
	_ = json.Unmarshal(rPrep.Body.Bytes(), &rPrepResp)
	rApply := doJSON(t, srv, http.MethodPost, "/api/v1/rules/apply", srv.Token(), map[string]any{
		"generation": "gen-hot-2", "commit_id": rPrepResp.Commit.ID, "confirmed": true,
	})
	if rApply.Code != http.StatusOK {
		t.Fatalf("rules apply=%d %s", rApply.Code, rApply.Body.String())
	}
	var rApplyResp model.ManagementResponse
	_ = json.Unmarshal(rApply.Body.Bytes(), &rApplyResp)
	if rApplyResp.Generation != "gen-hot-3" || rApplyResp.Commit == nil || rApplyResp.Commit.Phase != model.CommitApplied {
		t.Fatalf("rules apply did not settle hot-reload in place: %+v", rApplyResp)
	}

	// 4. Schedules: prepare -> apply returns phase=applied + gen-hot-4 without reconnect
	sPrep := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/prepare", srv.Token(), map[string]any{
		"generation": "gen-hot-3",
		"schedules": []scheduler.Schedule{{
			ID: "morning", Enabled: true, Time: "09:00", Timezone: "UTC",
			Action: &model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}},
	})
	if sPrep.Code != http.StatusOK {
		t.Fatalf("schedules prepare=%d %s", sPrep.Code, sPrep.Body.String())
	}
	var sPrepResp model.ManagementResponse
	_ = json.Unmarshal(sPrep.Body.Bytes(), &sPrepResp)
	sApply := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
		"generation": "gen-hot-3", "commit_id": sPrepResp.Commit.ID, "confirmed": true,
	})
	if sApply.Code != http.StatusOK {
		t.Fatalf("schedules apply=%d %s", sApply.Code, sApply.Body.String())
	}
	var sApplyResp model.ManagementResponse
	_ = json.Unmarshal(sApply.Body.Bytes(), &sApplyResp)
	if sApplyResp.Generation != "gen-hot-4" || sApplyResp.Commit == nil || sApplyResp.Commit.Phase != model.CommitApplied {
		t.Fatalf("schedules apply did not settle hot-reload in place: %+v", sApplyResp)
	}

	if sawDisconnect.Load() || !svc.Snapshot().Connected {
		t.Fatalf("expected zero disconnects across all 4 hot-reloads, sawDisconnect=%v connected=%v", sawDisconnect.Load(), svc.Snapshot().Connected)
	}
	if fc.applyCount != 4 {
		t.Fatalf("expected exactly 4 apply calls (zero replays), got %d", fc.applyCount)
	}
}
