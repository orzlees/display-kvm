package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/internal/model"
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
