package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/app"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type stubUpdateHostBridge struct {
	mu          sync.Mutex
	initDone    atomic.Bool
	stopCalls   int
	stopErr     error
	quitCalled  chan time.Duration
	openedURLs  []string
	emittedEvts []string
}

func newStubUpdateHostBridge() *stubUpdateHostBridge {
	return &stubUpdateHostBridge{quitCalled: make(chan time.Duration, 1)}
}

func (b *stubUpdateHostBridge) SetTheme(string) error { return nil }
func (b *stubUpdateHostBridge) EmitEvent(name string, _ any) {
	b.mu.Lock()
	b.emittedEvts = append(b.emittedEvts, name)
	b.mu.Unlock()
}
func (b *stubUpdateHostBridge) StartDaemon(context.Context) error { return nil }
func (b *stubUpdateHostBridge) StopDaemon(context.Context) (bool, error) {
	b.mu.Lock()
	b.stopCalls++
	err := b.stopErr
	b.mu.Unlock()
	return false, err
}
func (b *stubUpdateHostBridge) InitialDaemonConnectDone() bool { return b.initDone.Load() }
func (b *stubUpdateHostBridge) RequestQuitForUpdate(delay time.Duration) {
	select {
	case b.quitCalled <- delay:
	default:
	}
}
func (b *stubUpdateHostBridge) OpenReleaseURL(rawURL string) error {
	b.mu.Lock()
	b.openedURLs = append(b.openedURLs, rawURL)
	b.mu.Unlock()
	return nil
}

type stubUpdateDaemonClient struct {
	mu              sync.Mutex
	busy            bool
	busyReason      string
	status          update.State
	cfg             model.ManagementUpdateConfig
	lastTriggerMode string
	settingsSaved   int
}

func (c *stubUpdateDaemonClient) Configuration() (config.Config, error) {
	return config.Config{Version: config.CurrentVersion}, nil
}
func (c *stubUpdateDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return nil, nil
}
func (c *stubUpdateDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *stubUpdateDaemonClient) Management(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.CheckIntervalDays == 0 {
		c.cfg = model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1}
	}
	if c.status.Status == "" {
		c.status = update.NewIdleState()
	}
	switch req.Action {
	case model.ManagementUpdateGet, model.ManagementUpdateTrigger:
		if req.Action == model.ManagementUpdateTrigger {
			var tr model.ManagementUpdateTriggerRequest
			_ = model.DecodeJSON(req.Data, &tr)
			c.lastTriggerMode = tr.Mode
			c.status.Status = update.StatusChecking
		}
		rawSt, _ := json.Marshal(c.status)
		var dtoSt model.ManagementUpdateState
		_ = json.Unmarshal(rawSt, &dtoSt)
		data, _ := json.Marshal(model.ManagementUpdateStatusData{
			DaemonVersion:        "v26.01.01",
			UpdaterSchemaVersion: 1,
			Topology:             string(update.TopologyCoreOnly),
			TrustedKeyIDs:        []string{},
			BusyForRestart:       c.busy,
			BusyReason:           c.busyReason,
			Config:               c.cfg,
			State:                dtoSt,
		})
		return model.ManagementResponse{Generation: "run-1", Data: data}, nil
	case model.ManagementSettingsSet:
		var sr model.ManagementSettingsUpdateRequest
		_ = model.DecodeJSON(req.Data, &sr)
		if sr.Update != nil {
			if sr.Update.AutoCheck != nil {
				c.cfg.AutoCheck = *sr.Update.AutoCheck
			}
			if sr.Update.AutoInstall != nil {
				c.cfg.AutoInstall = *sr.Update.AutoInstall
			}
			if sr.Update.IncludePrerelease != nil {
				c.cfg.IncludePrerelease = *sr.Update.IncludePrerelease
			}
			if sr.Update.CheckIntervalDays != nil {
				c.cfg.CheckIntervalDays = *sr.Update.CheckIntervalDays
			}
		}
		c.settingsSaved++
		data, _ := json.Marshal(model.ManagementSettingsUpdateResult{HistoryMaxSteps: 10})
		return model.ManagementResponse{Generation: "run-1", Data: data}, nil
	case model.ManagementActionShutdown:
		return model.ManagementResponse{Generation: "run-1"}, nil
	default:
		return model.ManagementResponse{Generation: "run-1"}, nil
	}
}

type stubOfflineFetcher struct{}

func (stubOfflineFetcher) CheckLatestRelease(context.Context, update.CheckRequest) (update.CheckResult, error) {
	return update.CheckResult{NoFormalRelease: true}, nil
}
func (stubOfflineFetcher) FetchSmallAsset(context.Context, string, int64) ([]byte, error) {
	return nil, update.ErrAssetNotFound
}

func TestUpdateOfflineFallback_20sGracePeriodAndReconnectStop(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")
	hostBridge := newStubUpdateHostBridge()
	daemonStub := &stubUpdateDaemonClient{}
	var connectOK atomic.Bool

	svc := app.New(func() (app.Client, error) {
		if !connectOK.Load() {
			return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil)
		}
		return daemonStub, nil
	})
	defer svc.Close()

	var mu sync.Mutex
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	srv, err := NewServer(Options{
		Service: svc,
		Host:    hostBridge,
		Update: &UpdateOptions{
			StateDir:           stateDir,
			InstallDir:         root,
			Client:             stubOfflineFetcher{},
			NowFunc:            nowFn,
			OfflineGracePeriod: 20 * time.Second,
			SupervisorInterval: 10 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. <20s 且 initDone=false 时严禁激活离线兜底
	time.Sleep(40 * time.Millisecond)
	if srv.updateMod.IsOfflineSchedulerActive() {
		t.Fatal("冷启动宽限期内不应激活离线更新调度")
	}

	// 2. 过 20s 但 initDone 仍为 false，依旧不得激活
	advance(25 * time.Second)
	time.Sleep(40 * time.Millisecond)
	if srv.updateMod.IsOfflineSchedulerActive() {
		t.Fatal("首次连接尚未完成前不应激活离线更新调度")
	}

	// 3. initDone=true 且仍离线且 >=20s -> 激活离线兜底
	hostBridge.initDone.Store(true)
	deadline := time.Now().Add(time.Second)
	for !srv.updateMod.IsOfflineSchedulerActive() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !srv.updateMod.IsOfflineSchedulerActive() {
		t.Fatal("宽限期满且后台仍离线时应激活离线兜底调度")
	}

	// 4. 后台恢复连接 -> 立即停用本地离线兜底
	connectOK.Store(true)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for srv.updateMod.IsOfflineSchedulerActive() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if srv.updateMod.IsOfflineSchedulerActive() {
		t.Fatal("后台恢复在线后必须立即停用离线兜底调度")
	}
}

func TestUpdateREST_ApplyRestartBusyConflictAndSuccessAndOpenRelease(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")
	installDir := filepath.Join(root, "install")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 准备校验完好的 staged-ready.json 与接力助手文件
	stageDir := filepath.Join(installDir, update.StageDirPrefix+"v99.0.0-abc12345")
	relayRel := "payload/displaykvmd"
	if runtime.GOOS == "windows" {
		relayRel = "payload/displaykvmd.exe"
	}
	relayFull := filepath.Join(stageDir, filepath.FromSlash(relayRel))
	if err := os.MkdirAll(filepath.Dir(relayFull), 0o700); err != nil {
		t.Fatal(err)
	}
	relayBytes := []byte("fake-relay-binary")
	if err := os.WriteFile(relayFull, relayBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	relaySum := sha256.Sum256(relayBytes)
	meta := update.StagedReadyMeta{
		SchemaVersion: update.StateSchemaVersion,
		Version:       "v99.0.0",
		Topology:      update.TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     stageDir,
		AssetNames:    []string{"displaykvm-v99.0.0-linux-amd64.tar.gz"},
		RelayRelPath:  relayRel,
		RelaySHA256:   hex.EncodeToString(relaySum[:]),
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	rawMeta, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(stageDir, update.StagedReadyFileName), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(update.StagedReadyPath(stateDir), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	hostBridge := newStubUpdateHostBridge()
	daemonStub := &stubUpdateDaemonClient{
		busy:       true,
		busyReason: "active_preview",
		status:     update.State{SchemaVersion: 1, Status: update.StatusStagedPendingRestart, TargetVersion: "v99.0.0"},
	}
	svc := app.New(func() (app.Client, error) { return daemonStub, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	var relayStartedExe string
	var relayStartedArgs []string
	srv, err := NewServer(Options{
		Service: svc,
		Host:    hostBridge,
		Update: &UpdateOptions{
			StateDir:       stateDir,
			InstallDir:     installDir,
			CurrentVersion: "v26.01.01",
			QuitDelay:      20 * time.Millisecond,
			StartRelayFunc: func(exe string, args []string) error {
				relayStartedExe = exe
				relayStartedArgs = append([]string(nil), args...)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, "http://localhost"+path, &buf)
		req.Host = "localhost"
		if isMutatingMethod(method) {
			req.Header.Set(TokenHeader, srv.Token())
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. 后台忙态 -> 409 Conflict + retryable=true + busy_reason=active_preview
	rec := doReq(http.MethodPost, "/api/v1/update/apply-restart", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("忙态 apply-restart 应返回 409，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	var busyResp updateBusyErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &busyResp); err != nil {
		t.Fatal(err)
	}
	if !busyResp.Retryable || busyResp.BusyReason != "active_preview" {
		t.Fatalf("409 响应字段不符: %+v", busyResp)
	}
	if relayStartedExe != "" {
		t.Fatal("忙态拒绝时绝不能启动接力助手")
	}

	// 2. open-release 严格白名单与对抗样本拦截校验
	badURLs := []string{
		"https://evil.example/orzlees/display-kvm/releases",
		"https://github.com/orzlees/display-kvm-evil/releases",
		"https://github.com/orzlees/display-kvm-evil",
		"https://github.com/orzlees/display-kvm/../other",
		"https://github.com/orzlees/display-kvm/%2e%2e/other",
		"https://user@github.com/orzlees/display-kvm/releases",
		"http://github.com/orzlees/display-kvm/releases",
		"https://github.com/orzlees/display-kvm/releases\nfoo",
		"https://github.com/orzlees/display-kvm/releases tag",
	}
	for _, badURL := range badURLs {
		badRec := doReq(http.MethodPost, "/api/v1/update/open-release", map[string]string{"url": badURL})
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("对抗样本 %q 应返回 400，实际 %d body=%s", badURL, badRec.Code, badRec.Body.String())
		}
	}
	if len(hostBridge.openedURLs) != 0 {
		t.Fatalf("拦截对抗样本期间不应打开任何链接: %v", hostBridge.openedURLs)
	}
	okURL := "https://github.com/orzlees/display-kvm/releases/tag/v99.0.0"
	okRec := doReq(http.MethodPost, "/api/v1/update/open-release", map[string]string{"url": okURL})
	if okRec.Code != http.StatusOK || len(hostBridge.openedURLs) != 1 || hostBridge.openedURLs[0] != okURL {
		t.Fatalf("合法发布页链接应放行: code=%d opened=%v", okRec.Code, hostBridge.openedURLs)
	}

	// 3. PUT /api/v1/update/config 在线协同写后台并广播 desktop:update
	autoFalse := false
	days7 := 7
	cfgRec := doReq(http.MethodPut, "/api/v1/update/config", map[string]any{
		"auto_check": autoFalse, "check_interval_days": days7,
	})
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/update/config 失败: code=%d body=%s", cfgRec.Code, cfgRec.Body.String())
	}
	if daemonStub.settingsSaved != 1 || daemonStub.cfg.CheckIntervalDays != 7 {
		t.Fatalf("未走在线 settings_set 协同保存: saved=%d cfg=%+v", daemonStub.settingsSaved, daemonStub.cfg)
	}

	// 4. POST /api/v1/update/check 与 /stage
	chkRec := doReq(http.MethodPost, "/api/v1/update/check", map[string]bool{"force": true})
	if chkRec.Code != http.StatusOK || daemonStub.lastTriggerMode != model.UpdateTriggerModeCheckOnly {
		t.Fatalf("POST /api/v1/update/check 不符: code=%d mode=%q", chkRec.Code, daemonStub.lastTriggerMode)
	}
	stgRec := doReq(http.MethodPost, "/api/v1/update/stage", nil)
	if stgRec.Code != http.StatusOK || daemonStub.lastTriggerMode != model.UpdateTriggerModeStageInstall {
		t.Fatalf("POST /api/v1/update/stage 不符: code=%d mode=%q", stgRec.Code, daemonStub.lastTriggerMode)
	}

	// 5. 后台转空闲后 apply-restart：停后台 -> 启动校验接力助手 -> 202 Accepted -> 延迟触发 RequestQuitForUpdate
	daemonStub.mu.Lock()
	daemonStub.busy = false
	daemonStub.busyReason = ""
	daemonStub.mu.Unlock()

	rec = doReq(http.MethodPost, "/api/v1/update/apply-restart", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("正常 apply-restart 应返回 202，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if hostBridge.stopCalls != 1 {
		t.Fatalf("在线协调重启前应先调 StopDaemon 1 次，实际 %d", hostBridge.stopCalls)
	}
	if relayStartedExe == "" || len(relayStartedArgs) < 3 || relayStartedArgs[0] != update.FlagInternalUpdateRelay || relayStartedArgs[2] != update.RoleDesktop {
		t.Fatalf("接力助手参数不符: exe=%q args=%v", relayStartedExe, relayStartedArgs)
	}
	select {
	case delay := <-hostBridge.quitCalled:
		if delay != 20*time.Millisecond {
			t.Fatalf("退出延迟不符: %v", delay)
		}
	case <-time.After(time.Second):
		t.Fatal("202 Accepted 后未触发 RequestQuitForUpdate")
	}
}

func TestSettingsViewMetadataChanged_IncludesUpdateSettings(t *testing.T) {
	a := settings.NewDocument()
	b := settings.NewDocument()
	if settingsViewMetadataChanged(a, b) {
		t.Fatal("相同文档不应判定变更")
	}
	u := settings.DefaultUpdateSettings()
	u.CheckIntervalDays = 15
	b.SetUpdateSettings(u)
	if !settingsViewMetadataChanged(a, b) {
		t.Fatal("UpdateSettings 变更时 settingsViewMetadataChanged 必须返回 true")
	}
}
