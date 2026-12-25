package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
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

type hookableClient struct {
	base   *fakeClient
	manage func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error)
}

func (c *hookableClient) Configuration() (config.Config, error) { return c.base.Configuration() }
func (c *hookableClient) Enumerate(ctx context.Context) ([]model.Device, error) {
	return c.base.Enumerate(ctx)
}
func (c *hookableClient) Switch(ctx context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
	return c.base.Switch(ctx, req)
}
func (c *hookableClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if c.manage != nil {
		return c.manage(ctx, req, c.base.Management)
	}
	return c.base.Management(ctx, req)
}

func newHookedTestServer(t *testing.T, fn func(context.Context, model.ManagementRequest, func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error)) (*api.Server, *app.Service, *fakeClient, *hookableClient) {
	t.Helper()
	fc := newFakeClient(t)
	hc := &hookableClient{base: fc, manage: fn}
	svc := app.New(func() (app.Client, error) { return hc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv, err := api.NewServer(api.Options{Service: svc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv, svc, fc, hc
}

func TestTargetsLockFreeAndConcurrentOps(t *testing.T) {
	t.Run("阻塞IPC期间并发读小于50ms且不污染预览状态并拦截并发写", func(t *testing.T) {
		hit := make(chan struct{})
		release := make(chan struct{})
		var blockSave atomic.Bool
		srv, _, fc, _ := newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig && blockSave.Load() {
				select {
				case <-hit:
				default:
					close(hit)
				}
				select {
				case <-release:
				case <-ctx.Done():
					return model.ManagementResponse{}, ctx.Err()
				}
			}
			return next(ctx, req)
		})
		if rec := doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil); rec.Code != http.StatusOK {
			t.Fatalf("init get=%d %s", rec.Code, rec.Body.String())
		}

		blockSave.Store(true)
		saveDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			saveDone <- doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), map[string]any{
				"generation": "gen-1",
				"targets":    fc.cfg.Targets,
				"groups":     append(append([]model.Group{}, fc.cfg.Groups...), model.Group{ID: "g2", Name: "G2", DisplayIDs: []model.DisplayID{"left"}}),
			})
		}()
		<-hit

		start := time.Now()
		getRec := doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
		getDur := time.Since(start)
		if getRec.Code != http.StatusOK || getDur >= 50*time.Millisecond {
			t.Fatalf("GET /targets during busy save: code=%d dur=%v body=%s", getRec.Code, getDur, getRec.Body.String())
		}

		start = time.Now()
		pvRec := doJSON(t, srv, http.MethodGet, "/api/v1/targets/preview/status", "", nil)
		pvDur := time.Since(start)
		if pvRec.Code != http.StatusOK || pvDur >= 50*time.Millisecond {
			t.Fatalf("GET /targets/preview/status during busy save: code=%d dur=%v body=%s", pvRec.Code, pvDur, pvRec.Body.String())
		}
		var pv struct {
			Unknown bool `json:"unknown"`
			Error   any  `json:"error"`
		}
		if err := json.Unmarshal(pvRec.Body.Bytes(), &pv); err != nil {
			t.Fatal(err)
		}
		if pv.Unknown || pv.Error != nil {
			t.Fatalf("expected clean preview view during busy IPC, got %+v", pv)
		}

		writeRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", srv.Token(), map[string]any{
			"name": "Concurrent", "display_ids": []string{"left"},
		})
		if writeRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for concurrent draft write, got %d %s", writeRec.Code, writeRec.Body.String())
		}

		close(release)
		saveRec := <-saveDone
		if saveRec.Code != http.StatusOK {
			t.Fatalf("save=%d %s", saveRec.Code, saveRec.Body.String())
		}
	})

	t.Run("慢快照挂起preview/start期间双击与保存均返409且仅发1次启动", func(t *testing.T) {
		snapHit := make(chan struct{})
		snapRelease := make(chan struct{})
		var blockSnap atomic.Bool
		srv, _, fc, _ := newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementSnapshotAction && blockSnap.Load() {
				select {
				case <-snapHit:
				default:
					close(snapHit)
				}
				<-snapRelease
			}
			return next(ctx, req)
		})
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets/preview/status", "", nil)

		blockSnap.Store(true)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- doJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		}()
		<-snapHit

		dup := doJSON(t, srv, http.MethodPost, "/api/v1/targets/preview/start", srv.Token(), map[string]any{"target_id": "mac"})
		if dup.Code != http.StatusConflict {
			t.Fatalf("expected 409 on concurrent preview/start, got %d %s", dup.Code, dup.Body.String())
		}
		save := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), map[string]any{
			"generation": "gen-1", "targets": fc.cfg.Targets, "groups": fc.cfg.Groups,
		})
		if save.Code != http.StatusConflict {
			t.Fatalf("expected 409 on concurrent targets/save during preview/start, got %d %s", save.Code, save.Body.String())
		}

		close(snapRelease)
		res := <-done
		if res.Code != http.StatusOK || fc.previewCount != 1 {
			t.Fatalf("expected 200 and 1 preview start, got code=%d count=%d body=%s", res.Code, fc.previewCount, res.Body.String())
		}
	})

	t.Run("并发首次GET与Reload不回退版本", func(t *testing.T) {
		firstHit := make(chan struct{})
		firstRelease := make(chan struct{})
		var snapCalls atomic.Int32
		srv, _, fc, _ := newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementSnapshotAction && snapCalls.Add(1) == 1 {
				close(firstHit)
				<-firstRelease
				resp, err := next(ctx, req)
				if err == nil && resp.Snapshot != nil {
					resp.Snapshot.Generation = "gen-old"
					resp.Generation = "gen-old"
				}
				return resp, err
			}
			return next(ctx, req)
		})

		getDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			getDone <- doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
		}()
		<-firstHit

		fc.mu.Lock()
		fc.generation = "gen-new"
		fc.mu.Unlock()
		reRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/reload", srv.Token(), nil)
		// 注意：慢首次 GET 正在占 s.service.busy，等放行或校验不回退。
		if reRec.Code != http.StatusOK && reRec.Code != http.StatusConflict && reRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unexpected reload status=%d %s", reRec.Code, reRec.Body.String())
		}
		close(firstRelease)
		<-getDone

		reRec2 := doJSON(t, srv, http.MethodPost, "/api/v1/targets/reload", srv.Token(), nil)
		if reRec2.Code != http.StatusOK {
			t.Fatalf("reload2=%d %s", reRec2.Code, reRec2.Body.String())
		}
		var state struct {
			Generation model.RuntimeGeneration `json:"generation"`
			Revision   uint64                  `json:"revision"`
		}
		_ = json.Unmarshal(reRec2.Body.Bytes(), &state)
		if state.Generation != "gen-new" || state.Revision == 0 {
			t.Fatalf("expected gen-new without rollback, got %+v", state)
		}
	})

	t.Run("一键保存拒绝自愈与Apply确定性拒绝及504保持锁定", func(t *testing.T) {
		var mode atomic.Int32 // 0=normal 1=prepReject 2=applyRetryable 3=applyFailed 4=applyApplying
		var fc *fakeClient
		var srv *api.Server
		srv, _, fc, _ = newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			m := mode.Load()
			if req.Action == model.ManagementPrepareConfig && m == 1 {
				return model.ManagementResponse{}, model.NewError(model.CodeInvalidRequest, "prepare rejected", nil)
			}
			if req.Action == model.ManagementApplyCommit {
				switch m {
				case 2:
					err := model.NewError(model.CodeBackendUnavailable, "busy", nil)
					err.Retryable = true
					return model.ManagementResponse{}, err
				case 3:
					st := model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitFailed, PreparedGeneration: "gen-1", Error: model.NewError(model.CodeIO, "disk full", nil)}
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				case 4:
					st := model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitApplying, PreparedGeneration: "gen-1"}
					fc.mu.Lock()
					fc.commits[req.CommitID] = st
					fc.mu.Unlock()
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				}
			}
			if req.Action == model.ManagementCommitStatus && m == 4 {
				fc.mu.Lock()
				st := fc.commits[req.CommitID]
				fc.mu.Unlock()
				return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
			}
			return next(ctx, req)
		})
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
		payload := map[string]any{"generation": "gen-1", "targets": fc.cfg.Targets, "groups": fc.cfg.Groups}

		// 1. Prepare deterministic rejection clears lock
		mode.Store(1)
		if rec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), payload); rec.Code != http.StatusBadRequest {
			t.Fatalf("prep reject=%d %s", rec.Code, rec.Body.String())
		}
		// 2. ApplyCommit retryable rejection -> 409 retryable:true and clears lock
		mode.Store(2)
		rec2 := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), payload)
		if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), `"retryable":true`) {
			t.Fatalf("apply retryable=%d %s", rec2.Code, rec2.Body.String())
		}
		// 3. ApplyCommit CommitFailed clears lock
		mode.Store(3)
		if rec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), payload); rec.Code != http.StatusInternalServerError {
			t.Fatalf("apply failed=%d %s", rec.Code, rec.Body.String())
		}
		// 4. Retry immediately succeeds 200
		mode.Store(0)
		if rec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), payload); rec.Code != http.StatusOK {
			t.Fatalf("immediate retry save=%d %s", rec.Code, rec.Body.String())
		}
		// 5. CommitApplying timeout -> 504 retryable:true AND keeps m.commit locked
		mode.Store(4)
		body, _ := json.Marshal(payload)
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		httpReq := httptest.NewRequest(http.MethodPost, "/api/v1/targets/save", bytes.NewReader(body)).WithContext(ctx)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set(api.TokenHeader, srv.Token())
		rec5 := httptest.NewRecorder()
		srv.ServeHTTP(rec5, httpReq)
		if rec5.Code != http.StatusGatewayTimeout {
			t.Fatalf("expected 504 on CommitApplying timeout, got %d %s", rec5.Code, rec5.Body.String())
		}
		mode.Store(0)
		blocked := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), payload)
		if blocked.Code != http.StatusConflict {
			t.Fatalf("expected 409 lock kept after 504 CommitApplying, got %d %s", blocked.Code, blocked.Body.String())
		}
	})

	t.Run("两阶段Apply拒绝与超时后同代CommitAccepted恢复及孤儿解锁", func(t *testing.T) {
		var applyErr atomic.Pointer[error]
		var orphanUnknown atomic.Bool
		var keepAccepted atomic.Bool
		srv, _, fc, _ := newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementApplyCommit {
				if p := applyErr.Load(); p != nil && *p != nil {
					return model.ManagementResponse{}, *p
				}
			}
			if req.Action == model.ManagementCommitStatus {
				if orphanUnknown.Load() {
					st := model.CommitStatus{ID: req.CommitID, Phase: model.CommitUnknown, Kind: ""}
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				}
				if keepAccepted.Load() {
					st := model.CommitStatus{ID: req.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitAccepted, PreparedGeneration: "gen-1"}
					return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
				}
			}
			return next(ctx, req)
		})
		_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
		_ = doJSON(t, srv, http.MethodPost, "/api/v1/targets/groups", srv.Token(), map[string]any{"name": "G2", "display_ids": []string{"left"}})
		prep := doJSON(t, srv, http.MethodPost, "/api/v1/targets/prepare", srv.Token(), map[string]any{"generation": "gen-1"})
		var p struct {
			Commit struct {
				ID model.RequestID `json:"id"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(prep.Body.Bytes(), &p)

		// Apply hits app.ErrBusy -> 409 retryable:true, restores applySent=false & CommitAccepted
		busyErr := error(app.ErrBusy)
		applyErr.Store(&busyErr)
		appBusy := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": p.Commit.ID, "confirmed": true,
		})
		if appBusy.Code != http.StatusConflict || !strings.Contains(appBusy.Body.String(), `"retryable":true`) {
			t.Fatalf("expected 409 retryable on app.ErrBusy, got %d %s", appBusy.Code, appBusy.Body.String())
		}
		// 注意：桩直接从 client.Management 返回 app.ErrBusy 时 desktop/app 会保守置 connected=false（真实链路 app.ErrBusy 在发包前置锁返回不会断连），此处补重连以续测超时恢复路径。
		if rec := doJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil); rec.Code != http.StatusOK {
			t.Fatalf("reconnect after mocked ErrBusy=%d %s", rec.Code, rec.Body.String())
		}

		// Apply hits CodeTimeout -> 503, then commit/query returns same-gen CommitAccepted -> resets applySent=false
		timeoutErr := error(model.NewError(model.CodeTimeout, "timeout before daemon", nil))
		applyErr.Store(&timeoutErr)
		appTO := doJSON(t, srv, http.MethodPost, "/api/v1/targets/apply", srv.Token(), map[string]any{
			"generation": "gen-1", "commit_id": p.Commit.ID, "confirmed": true,
		})
		if appTO.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on apply timeout, got %d %s", appTO.Code, appTO.Body.String())
		}
		// While unknown, orphan response must NOT unlock because applySent==true
		orphanUnknown.Store(true)
		_ = doJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil)
		qOrphanLocked := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/query", srv.Token(), map[string]any{"commit_id": p.Commit.ID})
		if qOrphanLocked.Code != http.StatusOK {
			t.Fatalf("orphan query when applySent=true=%d %s", qOrphanLocked.Code, qOrphanLocked.Body.String())
		}
		var lockedView struct {
			Commit any `json:"commit"`
		}
		_ = json.Unmarshal(qOrphanLocked.Body.Bytes(), &lockedView)
		if lockedView.Commit == nil {
			t.Fatal("must NOT unlock orphan when applySent==true")
		}
		orphanUnknown.Store(false)

		// Now daemon reports CommitAccepted -> resets applySent=false -> cancel works
		keepAccepted.Store(true)
		qAcc := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/query", srv.Token(), map[string]any{"commit_id": p.Commit.ID})
		if qAcc.Code != http.StatusOK {
			t.Fatalf("query accepted=%d %s", qAcc.Code, qAcc.Body.String())
		}
		keepAccepted.Store(false)
		cancelRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/cancel", srv.Token(), nil)
		if cancelRec.Code != http.StatusOK {
			t.Fatalf("expected cancel 200 after CommitAccepted recovery, got %d %s", cancelRec.Code, cancelRec.Body.String())
		}

		// Orphan unlock when applySent==false (Prepare timeout)
		var prepTimeout atomic.Bool
		prepTimeout.Store(true)
		fc.mu.Lock()
		fc.commits = make(map[model.RequestID]model.CommitStatus)
		fc.mu.Unlock()
		srv2, _, _, _ := newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
			if req.Action == model.ManagementPrepareConfig && prepTimeout.Load() {
				return model.ManagementResponse{}, model.NewError(model.CodeTimeout, "prepare timeout", nil)
			}
			if req.Action == model.ManagementCommitStatus && prepTimeout.Load() {
				st := model.CommitStatus{ID: req.CommitID, Phase: model.CommitUnknown, Kind: ""}
				return model.ManagementResponse{Generation: "gen-1", Commit: &st}, nil
			}
			return next(ctx, req)
		})
		_ = doJSON(t, srv2, http.MethodGet, "/api/v1/targets", "", nil)
		_ = doJSON(t, srv2, http.MethodPost, "/api/v1/targets/groups", srv2.Token(), map[string]any{"name": "Orphan", "display_ids": []string{"left"}})
		pTO := doJSON(t, srv2, http.MethodPost, "/api/v1/targets/prepare", srv2.Token(), map[string]any{"generation": "gen-1"})
		if pTO.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on prepare timeout, got %d", pTO.Code)
		}
		getWithCommit := doJSON(t, srv2, http.MethodGet, "/api/v1/targets", "", nil)
		var gw struct {
			Commit struct {
				ID model.RequestID `json:"id"`
			} `json:"commit"`
		}
		_ = json.Unmarshal(getWithCommit.Body.Bytes(), &gw)
		qUnlock := doJSON(t, srv2, http.MethodPost, "/api/v1/targets/commit/query", srv2.Token(), map[string]any{"commit_id": gw.Commit.ID})
		if qUnlock.Code != http.StatusOK {
			t.Fatalf("expected 200 orphan unlock (not 502), got %d %s", qUnlock.Code, qUnlock.Body.String())
		}
		var unlocked struct {
			Commit any `json:"commit"`
		}
		_ = json.Unmarshal(qUnlock.Body.Bytes(), &unlocked)
		if unlocked.Commit != nil {
			t.Fatalf("expected commit cleared after same-gen orphan unlock, got %+v", unlocked.Commit)
		}
	})
}

func TestTargetsCommitQuerySyncsDraftAndPresence(t *testing.T) {
	var dropApply atomic.Bool
	dropApply.Store(true)
	var fc *fakeClient
	var srv *api.Server
	srv, _, fc, _ = newHookedTestServer(t, func(ctx context.Context, req model.ManagementRequest, next func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)) (model.ManagementResponse, error) {
		if req.Action == model.ManagementApplyCommit && dropApply.Load() {
			// 模拟后台已落盘并切换至 gen-2，但应答在传输层丢失。
			resp, err := next(ctx, req)
			if err == nil && resp.Commit != nil {
				fc.mu.Lock()
				if raw := fc.preparedData[req.CommitID]; len(raw) > 0 {
					if loaded, loadErr := config.Load(bytes.NewReader(raw)); loadErr == nil {
						fc.cfg = loaded
					}
				}
				yes := true
				fc.generation = "gen-2"
				st := *resp.Commit
				st.Phase = model.CommitApplied
				st.EffectiveGeneration = "gen-2"
				st.Saved = &yes
				st.Effective = &yes
				fc.commits[req.CommitID] = st
				fc.mu.Unlock()
			}
			return model.ManagementResponse{}, errors.New("connection lost during apply")
		}
		return next(ctx, req)
	})
	_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)

	newGroups := append(append([]model.Group{}, fc.cfg.Groups...), model.Group{ID: "desk-2", Name: "Desk 2", DisplayIDs: []model.DisplayID{"right"}})
	saveRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/save", srv.Token(), map[string]any{
		"generation": "gen-1",
		"targets":    fc.cfg.Targets,
		"groups":     newGroups,
	})
	if saveRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on dropped apply, got %d %s", saveRec.Code, saveRec.Body.String())
	}
	getLocked := doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
	var locked struct {
		Commit struct {
			ID model.RequestID `json:"id"`
		} `json:"commit"`
	}
	_ = json.Unmarshal(getLocked.Body.Bytes(), &locked)
	if locked.Commit.ID == "" {
		t.Fatal("expected pending commit ID preserved")
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = doJSON(t, srv, http.MethodGet, "/api/v1/targets", "", nil)
			}
		}
	}()

	qRec := doJSON(t, srv, http.MethodPost, "/api/v1/targets/commit/query", srv.Token(), map[string]any{"commit_id": locked.Commit.ID})
	close(stop)
	wg.Wait()
	if qRec.Code != http.StatusOK {
		t.Fatalf("commit/query=%d %s", qRec.Code, qRec.Body.String())
	}
	var syncedView struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Dirty      bool                    `json:"dirty"`
		Groups     []model.Group           `json:"groups"`
		Presence   map[string]struct {
			Stale bool `json:"stale"`
		} `json:"presence"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &syncedView); err != nil {
		t.Fatal(err)
	}
	if syncedView.Generation != "gen-2" || syncedView.Dirty || len(syncedView.Groups) != 2 {
		t.Fatalf("expected draft/base/gen synced to gen-2 with 2 groups, got %+v", syncedView)
	}
	for id, p := range syncedView.Presence {
		if p.Stale {
			t.Fatalf("expected presence[%s].stale=false after CommitQuery HotReloadSync", id)
		}
	}
}
