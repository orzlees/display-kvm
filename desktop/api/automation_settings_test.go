package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/automation"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/logging"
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

type settingsDaemonStub struct {
	mu            sync.Mutex
	gen           model.RuntimeGeneration
	writer        *settings.Writer
	snapshot      settings.Snapshot
	historyStore  *settings.HistoryStore
	activeRuntime settings.RuntimeSettings
	blockCh       chan struct{}
	enteredCh     chan struct{}
	updateCalls   int
}

func (c *settingsDaemonStub) Configuration() (config.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot.Document.Configuration, nil
}
func (c *settingsDaemonStub) Enumerate(context.Context) ([]model.Device, error) {
	return []model.Device{}, nil
}
func (c *settingsDaemonStub) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *settingsDaemonStub) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if req.Action == model.ManagementDiagnose {
		c.mu.Lock()
		entered, block := c.enteredCh, c.blockCh
		c.mu.Unlock()
		if block != nil {
			if entered != nil {
				select {
				case entered <- struct{}{}:
				default:
				}
			}
			<-block
		}
		return model.ManagementResponse{Generation: c.gen}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	resp := model.ManagementResponse{Generation: c.gen}
	switch req.Action {
	case model.ManagementSnapshotAction:
		cfgRaw, _ := json.Marshal(c.snapshot.Document.Configuration)
		resp.Snapshot = &model.ManagementSnapshot{
			Generation:    c.gen,
			Configuration: cfgRaw,
			Rules:         json.RawMessage(`{"version":1,"rules":[]}`),
		}
		return resp, nil
	case model.ManagementHistoryList:
		items := []model.ManagementHistoryEntry{}
		if c.historyStore != nil {
			entries, err := c.historyStore.List(c.snapshot.Path)
			if err != nil {
				return resp, err
			}
			for _, e := range entries {
				items = append(items, model.ManagementHistoryEntry{
					ID: e.ID, CreatedAt: e.CreatedAt, Source: e.Source, Summary: e.Summary, Revision: string(e.Revision),
				})
			}
		}
		data, _ := json.Marshal(model.ManagementHistoryListResponse{
			MaxSteps:     c.snapshot.Document.EffectiveHistoryMaxSteps(),
			Enabled:      c.snapshot.Document.EffectiveHistoryMaxSteps() > 0,
			SettingsPath: c.snapshot.Path,
			Items:        items,
		})
		resp.Data = data
		return resp, nil
	case model.ManagementSettingsSet:
		c.updateCalls++
		var patch model.ManagementSettingsUpdateRequest
		if err := model.DecodeJSON(req.Data, &patch); err != nil {
			return resp, err
		}
		before := c.snapshot.Document
		cand := before
		runtimeChanged := false
		if patch.Language != nil {
			cand.Desktop.Language = *patch.Language
		}
		if patch.Theme != nil {
			cand.Desktop.Theme = *patch.Theme
		}
		if patch.HistoryMaxSteps != nil {
			cand.SetHistoryMaxSteps(*patch.HistoryMaxSteps)
		}
		if patch.Hotkeys != nil {
			hks := make([]settings.HotkeyBinding, 0, len(*patch.Hotkeys))
			for _, b := range *patch.Hotkeys {
				hks = append(hks, settings.HotkeyBinding{
					ID: b.ID, Enabled: b.Enabled, Accelerator: b.Accelerator, Action: b.Action,
				})
			}
			cand.Desktop.Hotkeys = hks
		}
		if patch.ToolPath != nil {
			cand.Runtime.ToolPath = *patch.ToolPath
			runtimeChanged = true
		}
		if patch.BusctlPath != nil {
			cand.Runtime.BusctlPath = *patch.BusctlPath
			runtimeChanged = true
		}
		if patch.UdevadmPath != nil {
			cand.Runtime.UdevadmPath = *patch.UdevadmPath
			runtimeChanged = true
		}
		if err := cand.Validate(); err != nil {
			return resp, err
		}
		if runtimeChanged && cand.Runtime != c.activeRuntime {
			return resp, model.NewError(model.CodeInvalidConfig, "在线运行工具路径与后台 activeRuntime 不一致", nil)
		}
		saved, err := c.writer.Save(ctx, cand, c.snapshot.Revision)
		if err != nil || saved.Snapshot == nil {
			return resp, err
		}
		c.snapshot = *saved.Snapshot
		data, _ := json.Marshal(model.ManagementSettingsUpdateResult{
			SettingsPath:    c.snapshot.Path,
			HistoryMaxSteps: c.snapshot.Document.EffectiveHistoryMaxSteps(),
		})
		resp.Data = data
		return resp, nil
	case model.ManagementPrepareConfig:
		var cfg config.Config
		if err := json.Unmarshal(req.Data, &cfg); err != nil {
			return resp, err
		}
		c.snapshot.Document.Configuration = cfg
		resp.Commit = &model.CommitStatus{
			ID:                 req.CommitID,
			Kind:               req.Action,
			Phase:              model.CommitAccepted,
			PreparedGeneration: c.gen,
		}
		return resp, nil
	case model.ManagementApplyCommit:
		saved, err := c.writer.Save(ctx, c.snapshot.Document, c.snapshot.Revision)
		if err != nil || saved.Snapshot == nil {
			return resp, err
		}
		c.snapshot = *saved.Snapshot
		c.gen += "-next"
		tVal := true
		resp.Generation = c.gen
		resp.Commit = &model.CommitStatus{
			ID:                  req.CommitID,
			Kind:                model.ManagementPrepareConfig,
			Phase:               model.CommitApplied,
			EffectiveGeneration: c.gen,
			Saved:               &tVal,
			Effective:           &tVal,
		}
		return resp, nil
	default:
		return resp, model.NewError(model.CodeUnsupportedOperation, "unsupported", nil)
	}
}

type countingSaveStartupBackend struct {
	mu        sync.Mutex
	inner     startup.Backend
	state     startup.State
	saveCalls int
	fileCalls int
	forceUnk  bool
}

func (b *countingSaveStartupBackend) Read(context.Context) (startup.State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state, nil
}
func (b *countingSaveStartupBackend) Save(_ context.Context, req startup.SaveRequest) (startup.SaveResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saveCalls++
	if req.ConfigPath != nil {
		b.state.ConfigPath = *req.ConfigPath
		b.state.ProfileExists = true
	}
	if req.ServiceEnabled != nil {
		b.state.Service.Enabled = *req.ServiceEnabled
	}
	if req.DesktopEnabled != nil {
		b.state.Desktop.Enabled = *req.DesktopEnabled
	}
	return startup.SaveResult{
		Configuration: startup.Outcome{Attempted: req.ConfigPath != nil, Succeeded: req.ConfigPath != nil},
		Service:       startup.Outcome{Attempted: req.ServiceEnabled != nil, Succeeded: req.ServiceEnabled != nil},
		Desktop:       startup.Outcome{Attempted: req.DesktopEnabled != nil, Succeeded: req.DesktopEnabled != nil},
	}, nil
}
func (b *countingSaveStartupBackend) ReadDocument(ctx context.Context, path string) (settings.Snapshot, error) {
	return b.inner.ReadDocument(ctx, path)
}
func (b *countingSaveStartupBackend) SaveDocument(ctx context.Context, path string, doc settings.Document, expected settings.Revision) (settings.SaveResult, error) {
	b.mu.Lock()
	b.fileCalls++
	unk := b.forceUnk
	b.mu.Unlock()
	if unk {
		return settings.SaveResult{Saved: nil}, errors.New("simulated unknown write")
	}
	return b.inner.SaveDocument(ctx, path, doc, expected)
}

func TestSettingsOnlineRealWriterLockAndActivePathGuards(t *testing.T) {
	ctx := context.Background()
	rawRoot := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(realRoot, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(realRoot, "history")})
	if err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(realRoot, "settings.json")
	rawActivePath := filepath.Join(rawRoot, "settings.json")
	fakeTool := filepath.Join(realRoot, "ddc-tool")
	if err := os.WriteFile(fakeTool, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	initDoc := settings.NewDocument()
	initDoc.Desktop.Language = "zh-CN"
	initDoc.Desktop.Theme = "light"
	initDoc.Runtime.ToolPath = fakeTool
	initDoc.Configuration.Displays = []model.Display{{ID: "main", Name: "Main"}}
	initDoc.Configuration.InputSchemes = []model.InputScheme{{ID: "dp1", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 15}}
	initDoc.Configuration.Targets = []model.Target{{ID: "desk", Name: "Desk", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "dp1"}}}}

	// 全程真实持有 settings.Writer 排他锁模拟在线 displaykvmd。
	writer, err := store.OpenWriter(ctx, activePath)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	savedInit, err := writer.Save(ctx, initDoc, "")
	if err != nil || savedInit.Snapshot == nil {
		t.Fatalf("写入初始配置失败: %v", err)
	}

	daemonCli := &settingsDaemonStub{
		gen:           "gen-1",
		writer:        writer,
		snapshot:      *savedInit.Snapshot,
		historyStore:  histStore,
		activeRuntime: initDoc.Runtime,
	}
	svc := app.New(func() (app.Client, error) { return daemonCli, nil })
	defer svc.Close()
	if err := svc.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{}
	hk := &fakeHotkeys{}
	// 故意置 state.ConfigPath 为空，验证 m.path 保持与未展开软链路径比对。
	sb := &countingSaveStartupBackend{
		inner: &realFileStartupBackend{store: store, settingsPath: ""},
		state: startup.State{
			ConfigKnown: true,
			ConfigPath:  "",
			Service:     startup.LoginState{Supported: true, Known: true, Enabled: true},
			Desktop:     startup.LoginState{Supported: true, Known: true, Enabled: true},
		},
	}
	srv, err := api.NewServer(api.Options{
		Service:      svc,
		Settings:     sb,
		Host:         host,
		Hotkeys:      hk,
		HistoryStore: histStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 通过未展开软链路径打开配置文件。
	openRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/open", srv.Token(), map[string]any{"path": rawActivePath})
	if openRec.Code != http.StatusOK {
		t.Fatalf("profile/open 失败: %d %s", openRec.Code, openRec.Body.String())
	}
	var openView struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.Unmarshal(openRec.Body.Bytes(), &openView); err != nil {
		t.Fatal(err)
	}
	getInit := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var initView struct {
		Revision   uint64 `json:"revision"`
		ConfigPath string `json:"config_path"`
	}
	if err := json.Unmarshal(getInit.Body.Bytes(), &initView); err != nil {
		t.Fatal(err)
	}
	if initView.ConfigPath == "" || initView.ConfigPath != openView.ConfigPath {
		t.Fatalf("GET /settings 不应抹掉或替换已打开 m.path: got=%q want=%q", initView.ConfigPath, openView.ConfigPath)
	}

	// 仅变更 Configuration 并触发 reloadPersistedDocument：m.revision 不应递增。
	cfgOnlyDoc := daemonCli.snapshot.Document
	cfgOnlyDoc.Configuration.Targets = append(cfgOnlyDoc.Configuration.Targets, model.Target{
		ID: "laptop", Name: "Laptop", Inputs: []model.TargetInput{{DisplayID: "main", SchemeID: "dp1"}},
	})
	savedCfgOnly, err := writer.Save(ctx, cfgOnlyDoc, daemonCli.snapshot.Revision)
	if err != nil || savedCfgOnly.Snapshot == nil {
		t.Fatal(err)
	}
	daemonCli.mu.Lock()
	daemonCli.snapshot = *savedCfgOnly.Snapshot
	daemonCli.mu.Unlock()

	getAfterCfg := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var afterCfgView struct {
		Revision   uint64 `json:"revision"`
		ConfigPath string `json:"config_path"`
	}
	if err := json.Unmarshal(getAfterCfg.Body.Bytes(), &afterCfgView); err != nil {
		t.Fatal(err)
	}
	if afterCfgView.Revision != initView.Revision || afterCfgView.ConfigPath != initView.ConfigPath {
		t.Fatalf("仅 Configuration 变动不应递增 revision 或清空 m.path: before=%+v after=%+v", initView, afterCfgView)
	}

	// 1. 携带初始 revision 在线 PUT /settings（主题+步数）返 200 并同步宿主主题。
	putSet := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"revision":          initView.Revision,
		"theme":             "dark",
		"history_max_steps": 12,
	})
	if putSet.Code != http.StatusOK {
		t.Fatalf("在线持锁 PUT /settings 应返 200: got=%d body=%s", putSet.Code, putSet.Body.String())
	}
	if len(host.themes) == 0 || host.themes[len(host.themes)-1] != "dark" {
		t.Fatalf("在线保存后宿主主题未热同步: %v", host.themes)
	}

	// 2. 在线 PUT /hotkeys 引用新目标 laptop 应返 200。
	putHK := doJSON(t, srv, http.MethodPut, "/api/v1/hotkeys", srv.Token(), map[string]any{
		"hotkeys": []settings.HotkeyBinding{{
			ID: "hk-laptop", Enabled: true, Accelerator: "Ctrl+Alt+2",
			Action: model.SwitchRequest{TargetID: "laptop"},
		}},
	})
	if putHK.Code != http.StatusOK {
		t.Fatalf("在线持锁 PUT /hotkeys 引用新目标应返 200: got=%d body=%s", putHK.Code, putHK.Body.String())
	}

	// 3. 在线 PUT /settings/runtime 等价 activeRuntime 返 200；异路径/不存在路径返 400 invalid_config 且磁盘零污染。
	okRT := doJSON(t, srv, http.MethodPut, "/api/v1/settings/runtime", srv.Token(), map[string]any{"tool_path": fakeTool})
	if okRT.Code != http.StatusOK {
		t.Fatalf("等价 activeRuntime PUT /runtime 应返 200: got=%d body=%s", okRT.Code, okRT.Body.String())
	}
	badRT := doJSON(t, srv, http.MethodPut, "/api/v1/settings/runtime", srv.Token(), map[string]any{"tool_path": filepath.Join(realRoot, "missing-tool")})
	if badRT.Code != http.StatusBadRequest {
		t.Fatalf("异路径 PUT /runtime 应返 400: got=%d body=%s", badRT.Code, badRT.Body.String())
	}
	var badRTErr struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(badRT.Body.Bytes(), &badRTErr); err != nil || badRTErr.Code != string(model.CodeInvalidConfig) {
		t.Fatalf("异路径错误码应为 invalid_config: got=%+v", badRTErr)
	}

	// 4. 在线 save-as 覆盖后台活动路径（含未展开软链）返 409 且不置 file_unknown；另存新路径返 200 且含新目标 laptop。
	blockedSaveAs := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), map[string]any{"path": rawActivePath})
	if blockedSaveAs.Code != http.StatusConflict {
		t.Fatalf("在线 save-as 覆盖活动路径应返 409: got=%d body=%s", blockedSaveAs.Code, blockedSaveAs.Body.String())
	}
	afterBlocked := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var afterBlockedView struct {
		FileUnknown bool `json:"file_unknown"`
	}
	if err := json.Unmarshal(afterBlocked.Body.Bytes(), &afterBlockedView); err != nil || afterBlockedView.FileUnknown {
		t.Fatalf("在线拦截覆盖活动路径不得置 file_unknown: view=%+v err=%v", afterBlockedView, err)
	}
	exportPath := filepath.Join(realRoot, "exported.json")
	okSaveAs := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), map[string]any{"path": exportPath})
	if okSaveAs.Code != http.StatusOK {
		t.Fatalf("在线 save-as 另存新路径应返 200: got=%d body=%s", okSaveAs.Code, okSaveAs.Body.String())
	}
	exportedSnap, err := store.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	hasLaptop := false
	for _, tgt := range exportedSnap.Document.Configuration.Targets {
		if tgt.ID == "laptop" {
			hasLaptop = true
		}
	}
	if !hasLaptop {
		t.Fatalf("导出配置应包含新目标 laptop: %+v", exportedSnap.Document.Configuration.Targets)
	}

	// 5. 外部修改当前绑定 activePath 的 Desktop.Theme 后 GET /settings 递增 revision，携带旧 revision PUT 返回 409。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/open", srv.Token(), map[string]any{"path": rawActivePath}); rec.Code != http.StatusOK {
		t.Fatalf("重开 activePath 失败: %d %s", rec.Code, rec.Body.String())
	}
	beforeExt := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var beforeExtView struct {
		Revision uint64 `json:"revision"`
	}
	_ = json.Unmarshal(beforeExt.Body.Bytes(), &beforeExtView)
	extDoc := daemonCli.snapshot.Document
	extDoc.Desktop.Theme = "system"
	savedExt, err := writer.Save(ctx, extDoc, daemonCli.snapshot.Revision)
	if err != nil || savedExt.Snapshot == nil {
		t.Fatal(err)
	}
	daemonCli.mu.Lock()
	daemonCli.snapshot = *savedExt.Snapshot
	daemonCli.mu.Unlock()

	afterExt := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil)
	var afterExtView struct {
		Revision    uint64 `json:"revision"`
		FileUnknown bool   `json:"file_unknown"`
	}
	_ = json.Unmarshal(afterExt.Body.Bytes(), &afterExtView)
	if afterExtView.Revision <= beforeExtView.Revision || afterExtView.FileUnknown {
		t.Fatalf("外部改 Desktop.Theme 后应递增 revision 且 file_unknown=false: before=%+v after=%+v", beforeExtView, afterExtView)
	}
	stalePut := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"revision": beforeExtView.Revision,
		"theme":    "light",
	})
	if stalePut.Code != http.StatusConflict {
		t.Fatalf("旧 revision PUT /settings 应返回 409: got=%d body=%s", stalePut.Code, stalePut.Body.String())
	}
}

func TestSettingsOnlineBusyPassthroughAndConfirmOverwriteRace(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	activePath := filepath.Join(root, "settings.json")
	otherPath := filepath.Join(root, "other.json")
	initDoc := settings.NewDocument()
	initDoc.Desktop.Theme = "light"
	w, err := store.OpenWriter(ctx, activePath)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	savedInit, err := w.Save(ctx, initDoc, "")
	if err != nil || savedInit.Snapshot == nil {
		t.Fatal(err)
	}
	wOther, err := store.OpenWriter(ctx, otherPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wOther.Save(ctx, initDoc, ""); err != nil {
		wOther.Close()
		t.Fatal(err)
	}
	wOther.Close()

	daemonCli := &settingsDaemonStub{
		gen:       "gen-busy",
		writer:    w,
		snapshot:  *savedInit.Snapshot,
		enteredCh: make(chan struct{}, 1),
		blockCh:   make(chan struct{}),
	}
	svc := app.New(func() (app.Client, error) { return daemonCli, nil })
	defer svc.Close()

	sb := &countingSaveStartupBackend{
		inner: &realFileStartupBackend{store: store, settingsPath: activePath},
		state: startup.State{
			ConfigKnown:   true,
			ConfigPath:    activePath,
			ProfileExists: true,
			Service:       startup.LoginState{Supported: true, Known: true, Enabled: true},
			Desktop:       startup.LoginState{Supported: true, Known: true, Enabled: true},
		},
	}
	srv, err := api.NewServer(api.Options{
		Service:  svc,
		Settings: sb,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 离线阶段先建立 pendingPath = otherPath（避免此时触发在线活动路径检查）。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), map[string]any{"path": otherPath}); rec.Code != http.StatusOK {
		t.Fatalf("预置 pending overwrite 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := svc.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}

	// 启动慢 IPC 占住 svc busy 互斥。
	doneSlow := make(chan struct{})
	go func() {
		defer close(doneSlow)
		_, _ = svc.Management(ctx, model.ManagementRequest{
			Action:             model.ManagementDiagnose,
			ExpectedGeneration: "gen-busy",
		})
	}()
	<-daemonCli.enteredCh

	// 忙态期间并发 PUT /settings、save-as(活动路径)、confirm-overwrite 均返回 409 retryable:true 且零本地写盘。
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"put-settings", http.MethodPut, "/api/v1/settings", map[string]any{"theme": "dark"}},
		{"save-as-active", http.MethodPost, "/api/v1/settings/profile/save-as", map[string]any{"path": activePath}},
		{"confirm-overwrite", http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", map[string]any{"confirmed": true}},
	} {
		rec := doJSON(t, srv, tc.method, tc.path, srv.Token(), tc.body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s 忙态应返 409: got=%d body=%s", tc.name, rec.Code, rec.Body.String())
		}
		var er struct {
			Retryable bool `json:"retryable"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil || !er.Retryable {
			t.Fatalf("%s 忙态应标 retryable=true: body=%s", tc.name, rec.Body.String())
		}
	}
	sb.mu.Lock()
	localWrites := sb.fileCalls
	sb.mu.Unlock()
	if localWrites != 0 {
		t.Fatalf("忙态期间绝不允许吞错退回本地 SaveDocument 写盘: calls=%d", localWrites)
	}

	// 释放忙态后重试 confirm-overwrite（非活动路径）应成功。
	close(daemonCli.blockCh)
	<-doneSlow
	confirmRec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", srv.Token(), map[string]any{"confirmed": true})
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("解除忙态后 confirm-overwrite 应保留 pending 并成功: got=%d body=%s", confirmRec.Code, confirmRec.Body.String())
	}

	// confirm-overwrite 目标为在线活动路径时应拦截返 409 且不置 file_unknown。
	svc.Close()
	svcActive := app.New(func() (app.Client, error) { return daemonCli, nil })
	defer svcActive.Close()
	srvActive, err := api.NewServer(api.Options{
		Service:  svcActive,
		Settings: sb,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srvActive.Close()
	if rec := doJSON(t, srvActive, http.MethodPost, "/api/v1/settings/profile/save-as", srvActive.Token(), map[string]any{"path": activePath}); rec.Code != http.StatusOK {
		t.Fatalf("离线预置 pending activePath 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := svcActive.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	confirmActive := doJSON(t, srvActive, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", srvActive.Token(), map[string]any{"confirmed": true})
	if confirmActive.Code != http.StatusConflict {
		t.Fatalf("confirm-overwrite 覆盖在线活动路径应返 409: got=%d body=%s", confirmActive.Code, confirmActive.Body.String())
	}
	getActiveAfter := doJSON(t, srvActive, http.MethodGet, "/api/v1/settings", "", nil)
	var activeAfterView struct {
		FileUnknown bool `json:"file_unknown"`
	}
	if err := json.Unmarshal(getActiveAfter.Body.Bytes(), &activeAfterView); err != nil || activeAfterView.FileUnknown {
		t.Fatalf("confirm-overwrite 拦截活动路径不得置 file_unknown: view=%+v err=%v", activeAfterView, err)
	}

	// 并发 confirm-overwrite 与 cancel-overwrite 零 panic，且落败方返 409。
	if rec := doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/save-as", srv.Token(), map[string]any{"path": otherPath}); rec.Code != http.StatusOK {
		t.Fatalf("重设 pending overwrite 失败: %d %s", rec.Code, rec.Body.String())
	}
	var wg sync.WaitGroup
	wg.Add(2)
	codes := make([]int, 2)
	go func() {
		defer wg.Done()
		codes[0] = doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/confirm-overwrite", srv.Token(), map[string]any{"confirmed": true}).Code
	}()
	go func() {
		defer wg.Done()
		codes[1] = doJSON(t, srv, http.MethodPost, "/api/v1/settings/profile/cancel-overwrite", srv.Token(), nil).Code
	}()
	wg.Wait()
	if codes[0] != http.StatusOK && codes[0] != http.StatusConflict {
		t.Fatalf("并发 confirm-overwrite 异常状态码: %d", codes[0])
	}
}

func TestSettingsOfflineBaselineRefreshAndFileUnknownDisableEscape(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := settings.NewStore(settings.Options{
		Environment: func() (settings.Environment, error) {
			return settings.Environment{ConfigDir: filepath.Join(root, "env"), UID: os.Getuid()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(root, "settings.json")
	doc := settings.NewDocument()
	doc.Desktop.Theme = "light"
	doc.Logging = settings.LoggingSettings{
		Dir:           filepath.Join(root, "logs"),
		Level:         logging.LevelWarn,
		MaxSizeMB:     10,
		AutoClean:     true,
		RetentionDays: 7,
	}
	w, err := store.OpenWriter(ctx, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := w.Save(ctx, doc, "")
	w.Close()
	if err != nil || saved.Snapshot == nil {
		t.Fatal(err)
	}

	sb := &countingSaveStartupBackend{
		inner: &realFileStartupBackend{store: store, settingsPath: settingsPath},
		state: startup.State{
			ConfigKnown:   true,
			ConfigPath:    settingsPath,
			ProfileExists: true,
			Service:       startup.LoginState{Supported: true, Known: true, Enabled: true},
			Desktop:       startup.LoginState{Supported: true, Known: true, Enabled: true},
		},
	}
	srv, err := api.NewServer(api.Options{Settings: sb})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 先加载内存快照。
	if rec := doJSON(t, srv, http.MethodGet, "/api/v1/settings", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("初始 GET /settings 失败: %d", rec.Code)
	}

	// 外部修改磁盘两次，随后离线依次调用 PUT /hotkeys、PUT /logging、PUT /settings/history/config 均应 200 无假 409。
	bumpDisk := func(theme string) {
		snap, err := store.ReadFile(settingsPath)
		if err != nil {
			t.Fatal(err)
		}
		next := snap.Document
		next.Desktop.Theme = theme
		w, err := store.OpenWriter(ctx, settingsPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Save(ctx, next, snap.Revision); err != nil {
			w.Close()
			t.Fatal(err)
		}
		w.Close()
	}

	bumpDisk("dark")
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/hotkeys", srv.Token(), map[string]any{"hotkeys": []settings.HotkeyBinding{}}); rec.Code != http.StatusOK {
		t.Fatalf("外部改盘后离线 PUT /hotkeys 应返 200: got=%d body=%s", rec.Code, rec.Body.String())
	}
	bumpDisk("system")
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/logging", srv.Token(), map[string]any{"level": "debug"}); rec.Code != http.StatusOK {
		t.Fatalf("外部改盘后离线 PUT /logging 应返 200: got=%d body=%s", rec.Code, rec.Body.String())
	}
	bumpDisk("light")
	if rec := doJSON(t, srv, http.MethodPut, "/api/v1/settings/history/config", srv.Token(), map[string]any{"max_steps": 8}); rec.Code != http.StatusOK {
		t.Fatalf("外部改盘后离线 PUT /history/config 应返 200: got=%d body=%s", rec.Code, rec.Body.String())
	}

	// 触发 fileUnknown != "" 状态。
	sb.mu.Lock()
	sb.forceUnk = true
	sb.mu.Unlock()
	unkRec := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"theme": "dark"})
	if unkRec.Code != http.StatusConflict {
		t.Fatalf("未知写结果应返 409: got=%d body=%s", unkRec.Code, unkRec.Body.String())
	}

	// fileUnknown != "" 时关闭自启（纯关闭与携带不变主题）应放行返 200。
	disableOnly := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"service_enabled": false})
	if disableOnly.Code != http.StatusOK {
		t.Fatalf("fileUnknown 下关闭自启应放行返 200: got=%d body=%s", disableOnly.Code, disableOnly.Body.String())
	}
	disableSamePref := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{
		"theme":           "light",
		"service_enabled": false,
	})
	if disableSamePref.Code != http.StatusOK {
		t.Fatalf("fileUnknown 下携带不变偏好关闭自启应放行返 200: got=%d body=%s", disableSamePref.Code, disableSamePref.Body.String())
	}

	// fileUnknown != "" 时修改文档（docChanged == true）必须返回 409。
	blockedDocEdit := doJSON(t, srv, http.MethodPut, "/api/v1/settings", srv.Token(), map[string]any{"theme": "dark"})
	if blockedDocEdit.Code != http.StatusConflict {
		t.Fatalf("fileUnknown 下修改文档应返 409: got=%d body=%s", blockedDocEdit.Code, blockedDocEdit.Body.String())
	}
}

func TestSettingsSoloUnknownUnsupportedAndHotkeysPauseBroadcast(t *testing.T) {
	// 1. solo 未知 service_enabled -> 503 backend_unavailable。
	sbUnknown := &countingSaveStartupBackend{
		inner: newFakeSettingsBackend(),
		state: startup.State{
			ConfigKnown: true,
			Service:     startup.LoginState{Supported: true, Known: false, Error: "status unknown"},
			Desktop:     startup.LoginState{Supported: true, Known: true, Enabled: true},
		},
	}
	srvUnk, err := api.NewServer(api.Options{Settings: sbUnknown})
	if err != nil {
		t.Fatal(err)
	}
	defer srvUnk.Close()
	recUnk := doJSON(t, srvUnk, http.MethodPut, "/api/v1/settings", srvUnk.Token(), map[string]any{"service_enabled": false})
	if recUnk.Code != http.StatusServiceUnavailable {
		t.Fatalf("solo 未知自启项应返 503: got=%d body=%s", recUnk.Code, recUnk.Body.String())
	}

	// 2. solo 不支持 service_enabled -> 501 unsupported_operation。
	sbUnsup := &countingSaveStartupBackend{
		inner: newFakeSettingsBackend(),
		state: startup.State{
			ConfigKnown: true,
			Service:     startup.LoginState{Supported: false, Known: false},
			Desktop:     startup.LoginState{Supported: true, Known: true, Enabled: true},
		},
	}
	srvUnsup, err := api.NewServer(api.Options{Settings: sbUnsup})
	if err != nil {
		t.Fatal(err)
	}
	defer srvUnsup.Close()
	recUnsup := doJSON(t, srvUnsup, http.MethodPut, "/api/v1/settings", srvUnsup.Token(), map[string]any{"service_enabled": true})
	if recUnsup.Code != http.StatusNotImplemented {
		t.Fatalf("solo 不支持自启项应返 501: got=%d body=%s", recUnsup.Code, recUnsup.Body.String())
	}

	// 3. hotkeys/pause 返回 statuses 且通过 SSE 广播 desktop:hotkeys。
	hk := &fakeHotkeys{}
	srvHK, err := api.NewServer(api.Options{
		Settings: newFakeSettingsBackend(),
		Hotkeys:  hk,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srvHK.Close()
	ts := httptest.NewServer(srvHK)
	defer ts.Close()

	sseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	eventCh := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		var acc strings.Builder
		for {
			n, readErr := sseResp.Body.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				if strings.Contains(acc.String(), "event: desktop:hotkeys") {
					eventCh <- acc.String()
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	time.Sleep(30 * time.Millisecond)

	pauseRec := doJSON(t, srvHK, http.MethodPost, "/api/v1/hotkeys/pause", srvHK.Token(), nil)
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("hotkeys/pause 失败: %d %s", pauseRec.Code, pauseRec.Body.String())
	}
	var pauseResp map[string]any
	if err := json.Unmarshal(pauseRec.Body.Bytes(), &pauseResp); err != nil {
		t.Fatal(err)
	}
	if _, ok := pauseResp["statuses"]; !ok {
		t.Fatalf("hotkeys/pause 响应应包含 statuses 字段: %s", pauseRec.Body.String())
	}
	select {
	case <-eventCh:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("hotkeys/pause 未广播 desktop:hotkeys SSE 事件")
	}
}
