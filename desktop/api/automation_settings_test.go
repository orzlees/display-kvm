package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/scheduler"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestRulesUSBPresentAndAbsentIntersectionAndSimulator(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// 1. GET /api/v1/rules reports usb_state_available=true and intersection fields (without usb.path since fakeClient usb_removed omits it!)
	rec := doJSON(t, srv, http.MethodGet, "/api/v1/rules", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rules get=%d %s", rec.Code, rec.Body.String())
	}
	var state struct {
		USBStateAvailable    bool     `json:"usb_state_available"`
		USBStateFilterFields []string `json:"usb_state_filter_fields"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &state)
	if !state.USBStateAvailable {
		t.Fatal("expected usb_state_available=true")
	}
	for _, f := range state.USBStateFilterFields {
		if f == "usb.path" {
			t.Fatalf("usb.path is not in intersection of usb_added & usb_removed: %v", state.USBStateFilterFields)
		}
	}

	// 2. usb_present=true AND usb_present=false (usb_absent) using intersection fields (vendor_id, product_id) SUCCEED!
	present := true
	absent := false
	vid, pid := uint16(0x1234), uint16(0x5678)
	validRules := []automation.Rule{
		{
			ID:      "dock-present",
			Enabled: true,
			When: automation.Condition{
				USBPresent: &present,
				USB:        &automation.USBMatch{VendorID: &vid, ProductID: &pid},
			},
			Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		},
		{
			ID:      "dock-absent",
			Enabled: true,
			When: automation.Condition{
				USBPresent: &absent,
				USB:        &automation.USBMatch{VendorID: &vid},
			},
			Action: model.SwitchRequest{TargetID: "pc", DisplayIDs: []model.DisplayID{"left"}},
		},
	}
	valRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", srv.Token(), map[string]any{
		"generation": "gen-1", "rules": validRules,
	})
	if valRec.Code != http.StatusOK {
		t.Fatalf("expected usb_present/usb_absent validation to succeed, got %d: %s", valRec.Code, valRec.Body.String())
	}

	// 3. usb_present using field outside intersection (usb.path) MUST be rejected!
	outOfIntersection := []automation.Rule{{
		ID:      "bad-path",
		Enabled: true,
		When: automation.Condition{
			USBPresent: &present,
			USB:        &automation.USBMatch{Path: "/sys/bus/usb/1-1"},
		},
		Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
	}}
	badFieldRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", srv.Token(), map[string]any{
		"generation": "gen-1", "rules": outOfIntersection,
	})
	if badFieldRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for field outside FilterFields intersection, got %d: %s", badFieldRec.Code, badFieldRec.Body.String())
	}

	// 4. Prepare + Apply succeeds
	prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/prepare", srv.Token(), map[string]any{
		"generation": "gen-1", "rules": validRules,
	})
	if prepRec.Code != http.StatusOK {
		t.Fatalf("rules prepare=%d %s", prepRec.Code, prepRec.Body.String())
	}
	var prepResp model.ManagementResponse
	_ = json.Unmarshal(prepRec.Body.Bytes(), &prepResp)
	appRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": prepResp.Commit.ID, "confirmed": true,
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("rules apply=%d %s", appRec.Code, appRec.Body.String())
	}
	// Apply 后共享 Service 主动断开，需显式重连再继续只读模拟或查询。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/reconnect", srv.Token(), nil); rec.Code != http.StatusOK {
		t.Fatalf("reconnect after apply=%d %s", rec.Code, rec.Body.String())
	}

	// 5. Event simulator preview
	simRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/preview", srv.Token(), map[string]any{
		"generation": "gen-1",
		"event": map[string]any{
			"id": "sim-1", "kind": "resume", "source": "simulator", "observed_at": "2026-12-01T10:00:00Z",
		},
	})
	if simRec.Code != http.StatusOK {
		t.Fatalf("rules preview=%d %s", simRec.Code, simRec.Body.String())
	}

	// 6. Disabling EventUSBRemoved blocks usb_present rule creation
	fc.mu.Lock()
	fc.capabilities[1].Available = false
	fc.capabilities[1].Reason = "usb remove unavailable"
	fc.mu.Unlock()
	noRemRec := doJSON(t, srv, http.MethodPost, "/api/v1/rules/validate", srv.Token(), map[string]any{
		"generation": "gen-1", "rules": validRules,
	})
	if noRemRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when usb_removed unavailable, got %d", noRemRec.Code)
	}
}

func TestSchedulesDirectActionEventOnlyAndTimezonePreview(t *testing.T) {
	srv, _, fc, _, _, _ := newTestServer(t)

	// Seed a schedule with direct Action pointer to verify reflect.DeepEqual matching in GET /api/v1/schedules!
	fc.mu.Lock()
	fc.schedules = []scheduler.Schedule{
		{
			ID:       "morning-mac",
			Enabled:  true,
			Time:     "09:00",
			Timezone: "Asia/Shanghai",
			Action:   &model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		},
		{
			ID:       "evening-event",
			Enabled:  true,
			Time:     "18:30",
			Timezone: "UTC",
		},
	}
	fc.mu.Unlock()

	rec := doJSON(t, srv, http.MethodGet, "/api/v1/schedules", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("schedules get=%d %s", rec.Code, rec.Body.String())
	}

	// Preview next fire time
	pvOK := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/preview", srv.Token(), map[string]any{
		"time": "09:00", "timezone": "Asia/Shanghai",
	})
	if pvOK.Code != http.StatusOK {
		t.Fatalf("schedule preview=%d %s", pvOK.Code, pvOK.Body.String())
	}
	pvBad := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/preview", srv.Token(), map[string]any{
		"time": "09:00", "timezone": "Local",
	})
	if pvBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for Local timezone, got %d", pvBad.Code)
	}

	// Invalid direct action target rejected by ValidateSchedulesWithConfig
	badSched := []scheduler.Schedule{{
		ID: "bad-target", Enabled: true, Time: "09:00", Timezone: "UTC",
		Action: &model.SwitchRequest{TargetID: "no-such-target"},
	}}
	valBad := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/validate", srv.Token(), map[string]any{
		"generation": "gen-1", "schedules": badSched,
	})
	if valBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid schedule action target, got %d", valBad.Code)
	}

	// Prepare + Apply valid direct-action + event-only schedules
	prepRec := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/prepare", srv.Token(), map[string]any{
		"generation": "gen-1", "schedules": fc.schedules,
	})
	if prepRec.Code != http.StatusOK {
		t.Fatalf("schedules prepare=%d %s", prepRec.Code, prepRec.Body.String())
	}
	var prepResp model.ManagementResponse
	_ = json.Unmarshal(prepRec.Body.Bytes(), &prepResp)
	appRec := doJSON(t, srv, http.MethodPost, "/api/v1/schedules/apply", srv.Token(), map[string]any{
		"generation": "gen-1", "commit_id": prepResp.Commit.ID, "confirmed": true,
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("schedules apply=%d %s", appRec.Code, appRec.Body.String())
	}
}

func TestDiagnosticsRunAndSanitizedExport(t *testing.T) {
	srv, _, _, _, _, _ := newTestServer(t)

	// Run backend + display diagnostics
	runBackend := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/run", srv.Token(), map[string]any{})
	if runBackend.Code != http.StatusOK {
		t.Fatalf("diagnostics run backend=%d %s", runBackend.Code, runBackend.Body.String())
	}
	runDisplay := doJSON(t, srv, http.MethodPost, "/api/v1/diagnostics/run", srv.Token(), map[string]any{"display_id": "left"})
	if runDisplay.Code != http.StatusOK {
		t.Fatalf("diagnostics run display=%d %s", runDisplay.Code, runDisplay.Body.String())
	}

	// Export MUST redact serials, device paths, and tokens!
	expRec := doJSON(t, srv, http.MethodGet, "/api/v1/diagnostics/export", "", nil)
	if expRec.Code != http.StatusOK {
		t.Fatalf("diagnostics export=%d %s", expRec.Code, expRec.Body.String())
	}
	body := expRec.Body.String()
	for _, forbidden := range []string{"SN-SECRET-001", "SN-SECRET-002", "/dev/i2c-1", srv.Token(), "Left Monitor"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("sanitized export leaked %q:\n%s", forbidden, body)
		}
	}
	if !strings.Contains(body, `"redacted": true`) {
		t.Fatalf("expected redacted: true in export:\n%s", body)
	}
}

func TestHotkeysAndSettingsRuntimeIsolationAndOverwriteConfirmation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "settings.json")
	existingPath := filepath.Join(dir, "existing.json")
	toolPath := filepath.Join(dir, "m1ddc")

	fc := newFakeClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{}
	hk := &fakeHotkeys{}
	sb := newFakeSettingsBackend()

	// Seed active settings document with a custom Runtime.ToolPath
	doc := settings.NewDocument()
	doc.Configuration = fc.cfg
	doc.Runtime.ToolPath = toolPath
	doc.Desktop.Language = "en"
	doc.Desktop.Theme = "light"
	sb.state.ConfigPath = cfgPath
	sb.state.ProfileExists = true
	sb.documents[cfgPath] = settings.Snapshot{Path: cfgPath, Revision: "rev-1", Document: doc}
	sb.documents[existingPath] = settings.Snapshot{Path: existingPath, Revision: "rev-existing", Document: settings.NewDocument()}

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

	// 1. GET /api/v1/settings MUST NOT leak runtime tool paths!
	getSet := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	if getSet.Code != http.StatusOK {
		t.Fatalf("settings get=%d %s", getSet.Code, getSet.Body.String())
	}
	encodedToolPath, err := json.Marshal(toolPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(getSet.Body.String(), string(encodedToolPath)) || strings.Contains(getSet.Body.String(), "tool_path") {
		t.Fatalf("GET /api/v1/settings leaked runtime paths: %s", getSet.Body.String())
	}

	// 2. PUT /api/v1/settings rejects runtime fields and preserves Runtime.ToolPath on save!
	badPut := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"tool_path": "/tmp/evil"})
	if badPut.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when tool_path sent to /api/v1/settings, got %d", badPut.Code)
	}
	putSet := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"language": "zh-CN", "theme": "dark", "desktop_enabled": true,
	})
	if putSet.Code != http.StatusOK {
		t.Fatalf("settings put=%d %s", putSet.Code, putSet.Body.String())
	}
	if sb.documents[cfgPath].Document.Runtime.ToolPath != toolPath {
		t.Fatalf("normal settings save wiped Runtime.ToolPath: got %q want %q", sb.documents[cfgPath].Document.Runtime.ToolPath, toolPath)
	}
	if sb.documents[cfgPath].Document.Desktop.Theme != "dark" || len(host.themes) == 0 || host.themes[len(host.themes)-1] != "dark" {
		t.Fatalf("theme was not persisted and synced to host: doc=%q host=%v", sb.documents[cfgPath].Document.Desktop.Theme, host.themes)
	}

	// 3. Separate /api/v1/settings/runtime reads & updates runtime paths without touching Desktop settings
	getRT := doJSON(t, srv, http.MethodGet, "/api/v1/settings/runtime", "", nil)
	if getRT.Code != http.StatusOK {
		t.Fatalf("runtime get failed: %d %s", getRT.Code, getRT.Body.String())
	}
	var gotRT struct {
		Path    string                   `json:"path"`
		Runtime settings.RuntimeSettings `json:"runtime"`
	}
	if err := json.Unmarshal(getRT.Body.Bytes(), &gotRT); err != nil {
		t.Fatalf("runtime get decode failed: %v body=%s", err, getRT.Body.String())
	}
	if gotRT.Path != cfgPath || gotRT.Runtime.ToolPath != toolPath {
		t.Fatalf("runtime get mismatch: got path=%q tool=%q want path=%q tool=%q", gotRT.Path, gotRT.Runtime.ToolPath, cfgPath, toolPath)
	}
	newBusctl := filepath.Join(dir, "busctl")
	putRT := doJSON(t, srv, http.MethodPut, "/api/v1/settings/runtime", srv.Token(), map[string]any{"busctl_path": newBusctl})
	if putRT.Code != http.StatusOK {
		t.Fatalf("runtime put=%d %s", putRT.Code, putRT.Body.String())
	}
	savedDoc := sb.documents[cfgPath].Document
	if savedDoc.Runtime.ToolPath != toolPath || savedDoc.Runtime.BusctlPath != newBusctl || savedDoc.Desktop.Theme != "dark" {
		t.Fatalf("partial runtime update corrupted document: %+v", savedDoc)
	}

	// 4. Hotkeys PUT persists to document without clobbering Runtime/Theme & syncs HotkeyBridge + pause/resume
	putHK := doJSON(t, srv, http.MethodPut, "/api/v1/hotkeys", srv.Token(), map[string]any{
		"hotkeys": []settings.HotkeyBinding{{
			ID: "hk-mac", Enabled: true, Accelerator: "CmdOrCtrl+Alt+1",
			Action: model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		}},
	})
	if putHK.Code != http.StatusOK {
		t.Fatalf("hotkeys put=%d %s", putHK.Code, putHK.Body.String())
	}
	if len(sb.documents[cfgPath].Document.Desktop.Hotkeys) != 1 || sb.documents[cfgPath].Document.Runtime.ToolPath != toolPath {
		t.Fatalf("hotkeys save broke document: %+v", sb.documents[cfgPath].Document)
	}
	pauseRec := doJSON(t, srv, http.MethodPost, "/api/v1/hotkeys/pause", srv.Token(), nil)
	if pauseRec.Code != http.StatusOK || !hk.Paused() {
		t.Fatalf("hotkeys pause failed: %d paused=%v", pauseRec.Code, hk.Paused())
	}
	resumeRec := doJSON(t, srv, http.MethodPost, "/api/v1/hotkeys/resume", srv.Token(), nil)
	if resumeRec.Code != http.StatusOK || hk.Paused() {
		t.Fatalf("hotkeys resume failed: %d paused=%v", resumeRec.Code, hk.Paused())
	}

	// 5. Profile save-as onto existing file triggers overwrite confirmation (does NOT overwrite immediately!)
	saveAs := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), map[string]any{"path": existingPath})
	if saveAs.Code != http.StatusOK {
		t.Fatalf("profile save-as=%d %s", saveAs.Code, saveAs.Body.String())
	}
	var saveAsResp struct {
		OverwriteRequired bool `json:"overwrite_required"`
	}
	_ = json.Unmarshal(saveAs.Body.Bytes(), &saveAsResp)
	if !saveAsResp.OverwriteRequired {
		t.Fatalf("expected overwrite_required=true, got %s", saveAs.Body.String())
	}
	if sb.documents[existingPath].Revision != "rev-existing" {
		t.Fatal("existing file was overwritten before confirmation!")
	}
	confirmOW := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", srv.Token(), map[string]any{"confirmed": true})
	if confirmOW.Code != http.StatusOK {
		t.Fatalf("confirm overwrite=%d %s", confirmOW.Code, confirmOW.Body.String())
	}
	if sb.documents[existingPath].Revision == "rev-existing" {
		t.Fatal("confirm-overwrite did not save file")
	}

	// 6. Creating a brand-new profile file when target does not exist writes immediately without overwrite prompt
	freshPath := filepath.Join(dir, "fresh.json")
	newRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/new", srv.Token(), map[string]any{"path": freshPath})
	if newRec.Code != http.StatusOK {
		t.Fatalf("profile new=%d %s", newRec.Code, newRec.Body.String())
	}
	if _, ok := sb.documents[freshPath]; !ok {
		t.Fatal("expected fresh profile document to be saved")
	}
	// Reload works cleanly
	relRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/reload", srv.Token(), nil)
	if relRec.Code != http.StatusOK {
		t.Fatalf("profile reload=%d %s", relRec.Code, relRec.Body.String())
	}
}

type stubDialogBridge struct {
	onSave func(ctx context.Context, suggested string) (string, bool, error)
	onPick func(ctx context.Context, kind string) (string, bool, error)
}

func (d *stubDialogBridge) PickFile(ctx context.Context, kind string) (string, bool, error) {
	if d.onPick != nil {
		return d.onPick(ctx, kind)
	}
	return "", true, nil
}

func (d *stubDialogBridge) SaveFile(ctx context.Context, suggested string) (string, bool, error) {
	if d.onSave != nil {
		return d.onSave(ctx, suggested)
	}
	return "", true, nil
}

func TestSuggestedSettingsPathUnifiedAndPreCreatesDefaultDirOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	expectedDir := filepath.Join(home, ".config", "displaykvm")
	expectedPath := filepath.Join(expectedDir, "settings.json")

	fc := newFakeClient(t)
	svc := app.New(func() (app.Client, error) { return fc, nil })
	t.Cleanup(svc.Close)
	sb := newFakeSettingsBackend()

	var capturedSuggestions []string
	var dirExistedBeforeSave []bool
	dialogs := &stubDialogBridge{
		onSave: func(_ context.Context, suggested string) (string, bool, error) {
			capturedSuggestions = append(capturedSuggestions, suggested)
			info, err := os.Stat(filepath.Dir(suggested))
			dirExistedBeforeSave = append(dirExistedBeforeSave, err == nil && info.IsDir())
			// 用户取消对话框以仅验证建议路径与预创建目录逻辑
			return "", true, nil
		},
	}
	srv, err := api.NewServer(api.Options{
		Service:  svc,
		Settings: sb,
		Dialogs:  dialogs,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	// 1. 首次新建配置：建议路径为 ~/.config/displaykvm/settings.json，且调用 SaveFile 前目录已存在
	recNew := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/new", srv.Token(), nil)
	if recNew.Code != http.StatusOK {
		t.Fatalf("profile new=%d %s", recNew.Code, recNew.Body.String())
	}
	if len(capturedSuggestions) != 1 || capturedSuggestions[0] != expectedPath {
		t.Fatalf("expected unified suggestion %q, got %v", expectedPath, capturedSuggestions)
	}
	if !dirExistedBeforeSave[0] {
		t.Fatalf("expected %q to be pre-created before SaveFile dialog opens", expectedDir)
	}

	// 2. 加载一个自定义非默认路径（其父目录不存在）后点击 Save As：不应为自定义路径预建目录
	customMissingDir := filepath.Join(t.TempDir(), "custom-nonexistent")
	customPath := filepath.Join(customMissingDir, "work.json")
	sb.documents[customPath] = settings.Snapshot{Path: customPath, Revision: "r-custom", Document: settings.NewDocument()}
	openRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/open", srv.Token(), map[string]any{"path": customPath})
	if openRec.Code != http.StatusOK {
		t.Fatalf("profile open=%d %s", openRec.Code, openRec.Body.String())
	}
	saveAsRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), nil)
	if saveAsRec.Code != http.StatusOK {
		t.Fatalf("profile save-as=%d %s", saveAsRec.Code, saveAsRec.Body.String())
	}
	if len(capturedSuggestions) != 2 || capturedSuggestions[1] != customPath {
		t.Fatalf("expected custom suggestion %q, got %v", customPath, capturedSuggestions)
	}
	if dirExistedBeforeSave[1] {
		t.Fatalf("must NOT pre-create non-default custom directory %q", customMissingDir)
	}
	if _, err := os.Stat(customMissingDir); !os.IsNotExist(err) {
		t.Fatalf("custom directory %q should remain absent, stat err=%v", customMissingDir, err)
	}
}
