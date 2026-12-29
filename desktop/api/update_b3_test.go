package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type hostBridgeWithoutUpdate struct {
	mu         sync.Mutex
	stopCalls  int
	startCalls int
	emitted    []string
}

func (h *hostBridgeWithoutUpdate) SetTheme(string) error { return nil }
func (h *hostBridgeWithoutUpdate) EmitEvent(name string, _ any) {
	h.mu.Lock()
	h.emitted = append(h.emitted, name)
	h.mu.Unlock()
}
func (h *hostBridgeWithoutUpdate) StartDaemon(context.Context) error {
	h.mu.Lock()
	h.startCalls++
	h.mu.Unlock()
	return nil
}
func (h *hostBridgeWithoutUpdate) StopDaemon(context.Context) (bool, error) {
	h.mu.Lock()
	h.stopCalls++
	h.mu.Unlock()
	return false, nil
}

type recordingUpdateHostBridge struct {
	mu            sync.Mutex
	initDone      atomic.Bool
	stopCalls     int
	startCalls    int
	stopErr       error
	startErr      error
	quitCalled    chan time.Duration
	updatePayloads []updateViewResponse
}

func newRecordingUpdateHostBridge() *recordingUpdateHostBridge {
	return &recordingUpdateHostBridge{quitCalled: make(chan time.Duration, 1)}
}

func (b *recordingUpdateHostBridge) SetTheme(string) error { return nil }
func (b *recordingUpdateHostBridge) EmitEvent(name string, payload any) {
	if name != "desktop:update" {
		return
	}
	if v, ok := payload.(updateViewResponse); ok {
		b.mu.Lock()
		b.updatePayloads = append(b.updatePayloads, v)
		b.mu.Unlock()
	}
}
func (b *recordingUpdateHostBridge) StartDaemon(context.Context) error {
	b.mu.Lock()
	b.startCalls++
	err := b.startErr
	b.mu.Unlock()
	return err
}
func (b *recordingUpdateHostBridge) StopDaemon(context.Context) (bool, error) {
	b.mu.Lock()
	b.stopCalls++
	err := b.stopErr
	b.mu.Unlock()
	return false, err
}
func (b *recordingUpdateHostBridge) InitialDaemonConnectDone() bool { return b.initDone.Load() }
func (b *recordingUpdateHostBridge) RequestQuitForUpdate(delay time.Duration) {
	select {
	case b.quitCalled <- delay:
	default:
	}
}
func (b *recordingUpdateHostBridge) OpenReleaseURL(string) error { return nil }

func (b *recordingUpdateHostBridge) payloads() []updateViewResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]updateViewResponse, len(b.updatePayloads))
	copy(out, b.updatePayloads)
	return out
}

type customUpdateDaemonClient struct {
	mgmtFn func(context.Context, model.ManagementRequest) (model.ManagementResponse, error)
}

func (c *customUpdateDaemonClient) Configuration() (config.Config, error) {
	return config.Config{Version: config.CurrentVersion}, nil
}
func (c *customUpdateDaemonClient) Enumerate(context.Context) ([]model.Device, error) {
	return nil, nil
}
func (c *customUpdateDaemonClient) Switch(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
	return model.SwitchResult{}, nil
}
func (c *customUpdateDaemonClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	if c.mgmtFn != nil {
		return c.mgmtFn(ctx, req)
	}
	return model.ManagementResponse{Generation: "run-custom"}, nil
}

func prepareValidStagedFixture(t *testing.T, root string) (string, string) {
	t.Helper()
	stateDir := filepath.Join(root, "update")
	installDir := filepath.Join(root, "install")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stageDir := filepath.Join(installDir, update.StageDirPrefix+"v99.0.0-b3test")
	relayRel := "payload/displaykvmd"
	if runtime.GOOS == "windows" {
		relayRel = "payload/displaykvmd.exe"
	}
	relayFull := filepath.Join(stageDir, filepath.FromSlash(relayRel))
	if err := os.MkdirAll(filepath.Dir(relayFull), 0o700); err != nil {
		t.Fatal(err)
	}
	relayBytes := []byte("fake-relay-b3")
	if err := os.WriteFile(relayFull, relayBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(relayBytes)
	meta := update.StagedReadyMeta{
		SchemaVersion: update.StateSchemaVersion,
		Version:       "v99.0.0",
		Topology:      update.TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     stageDir,
		AssetNames:    []string{"displaykvm-v99.0.0-linux-amd64.tar.gz"},
		RelayRelPath:  relayRel,
		RelaySHA256:   hex.EncodeToString(sum[:]),
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	rawMeta, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(stageDir, update.StagedReadyFileName), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(update.StagedReadyPath(stateDir), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	return stateDir, installDir
}

func TestUpdateSSE_InitialAuthoritativeAndReconnectRefreshAndTimeoutFallback(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")

	var online atomic.Bool
	var blockGet atomic.Bool
	var mu sync.Mutex
	curVersion := "v99.1.0"
	daemonStub := &customUpdateDaemonClient{
		mgmtFn: func(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action != model.ManagementUpdateGet {
				return model.ManagementResponse{Generation: "run-sse"}, nil
			}
			if blockGet.Load() {
				<-ctx.Done()
				return model.ManagementResponse{}, ctx.Err()
			}
			mu.Lock()
			ver := curVersion
			mu.Unlock()
			raw, _ := json.Marshal(model.ManagementUpdateStatusData{
				DaemonVersion:        "v26.05.00",
				UpdaterSchemaVersion: 1,
				Topology:             string(update.TopologyCoreOnly),
				TrustedKeyIDs:        []string{},
				Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 7},
				State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusAvailable), TargetVersion: ver},
			})
			return model.ManagementResponse{Generation: "run-sse", Data: raw}, nil
		},
	}

	svc := app.New(func() (app.Client, error) {
		if !online.Load() {
			return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil)
		}
		return daemonStub, nil
	})
	defer svc.Close()
	online.Store(true)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	host := newRecordingUpdateHostBridge()
	srv, err := NewServer(Options{
		Service: svc,
		Host:    host,
		Update: &UpdateOptions{
			StateDir:           stateDir,
			InstallDir:         root,
			Client:             stubOfflineFetcher{},
			SSESnapshotTimeout: 60 * time.Millisecond,
			SupervisorInterval: 10 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 初连（cachedView == nil）：updateSnapshotForSSE 必须走权威构建并回写缓存，绝不返回假离线 idle。
	snap1 := srv.updateSnapshotForSSE(context.Background())
	if !snap1.DaemonConnected || snap1.ManagerSource != updateManagerSourceDaemon || snap1.State.TargetVersion != "v99.1.0" {
		t.Fatalf("SSE 初连快照应返回权威在线视图: %+v", snap1)
	}

	// 2. 权威源更新后，updateSnapshotForSSE 必须刷新缓存而非返回旧 cachedView。
	mu.Lock()
	curVersion = "v99.2.0"
	mu.Unlock()
	snap2 := srv.updateSnapshotForSSE(context.Background())
	if snap2.State.TargetVersion != "v99.2.0" {
		t.Fatalf("SSE 刷新快照应获取最新 v99.2.0，实际 %+v", snap2)
	}

	// 3. 权威源超时时优先回退最近 cachedView（v99.2.0），绝不降级成假离线 idle。
	blockGet.Store(true)
	snapFallback := srv.updateSnapshotForSSE(context.Background())
	blockGet.Store(false)
	if !snapFallback.DaemonConnected || snapFallback.State.TargetVersion != "v99.2.0" {
		t.Fatalf("SSE 超时应优先回退最近缓存 v99.2.0，实际 %+v", snapFallback)
	}

	// 4. 离线后再重连：superviseOfflineFallback 监听 svcChanges 必须自动广播刷新后的 desktop:update 帧。
	online.Store(false)
	_ = svc.Reconnect(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	sawOffline := false
	for time.Now().Before(deadline) {
		for _, p := range host.payloads() {
			if !p.DaemonConnected {
				sawOffline = true
				break
			}
		}
		if sawOffline {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawOffline {
		t.Fatalf("后台断开后应自动广播离线 desktop:update 帧，实际=%+v", host.payloads())
	}

	mu.Lock()
	curVersion = "v99.3.0"
	mu.Unlock()
	online.Store(true)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	sawReconnect := false
	for time.Now().Before(deadline) {
		for _, p := range host.payloads() {
			if p.DaemonConnected && p.State.TargetVersion == "v99.3.0" {
				sawReconnect = true
				break
			}
		}
		if sawReconnect {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawReconnect {
		t.Fatalf("后台重连后应自动广播刷新帧 v99.3.0，实际=%+v", host.payloads())
	}
}

func TestUpdateOfflineStageAsync_EarlyExitClearsFakeStaging(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")
	// 预置可用更新状态，并外部占用 update.lock 强制触发离线 stage 锁忙早退。
	if err := update.WriteStateAtomic(stateDir, update.State{
		SchemaVersion: update.StateSchemaVersion,
		Status:        update.StatusAvailable,
		TargetVersion: "v99.0.0",
	}); err != nil {
		t.Fatal(err)
	}
	lock, err := update.TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	host := newRecordingUpdateHostBridge()
	srv, err := NewServer(Options{
		Host: host,
		Update: &UpdateOptions{
			StateDir:    stateDir,
			InstallDir:  root,
			Client:      stubOfflineFetcher{},
			LockTimeout: 40 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/stage", bytes.NewBufferString(`{"force":true}`))
	req.Host = "localhost"
	req.Header.Set(TokenHeader, srv.Token())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/update/stage 失败: %d body=%s", rec.Code, rec.Body.String())
	}

	// 等待异步协程因锁忙早退并经 defer 刷回真实 available 状态并广播清除假 staging。
	deadline := time.Now().Add(2 * time.Second)
	cleared := false
	for time.Now().Before(deadline) {
		srv.updateMod.mu.Lock()
		cached := srv.updateMod.cachedView
		srv.updateMod.mu.Unlock()
		if cached != nil && cached.State.Status == update.StatusAvailable {
			cleared = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !cleared {
		srv.updateMod.mu.Lock()
		cached := srv.updateMod.cachedView
		srv.updateMod.mu.Unlock()
		t.Fatalf("离线早退后 cachedView 未清除假 staging 状态: %+v", cached)
	}
	payloads := host.payloads()
	if len(payloads) < 2 || payloads[len(payloads)-1].State.Status != update.StatusAvailable {
		t.Fatalf("离线早退 defer 必须广播真实权威状态清除 staging，实际广播=%+v", payloads)
	}
}

func TestUpdateOnlineTrigger_FollowUpBroadcastsTerminalStateAndDeduplicates(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	getCalls := 0
	daemonStub := &customUpdateDaemonClient{
		mgmtFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Action {
			case model.ManagementUpdateTrigger:
				raw, _ := json.Marshal(model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.05.00",
					UpdaterSchemaVersion: 1,
					Topology:             string(update.TopologyCoreOnly),
					TrustedKeyIDs:        []string{},
					TriggerSeq:           1,
					CompletedTriggerSeq:  0,
					Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusChecking)},
				})
				return model.ManagementResponse{Generation: "run-follow", Data: raw}, nil
			case model.ManagementUpdateGet:
				getCalls++
				st := string(update.StatusChecking)
				completed := uint64(0)
				if getCalls >= 2 {
					st = string(update.StatusAvailable)
					completed = 1
				}
				raw, _ := json.Marshal(model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.05.00",
					UpdaterSchemaVersion: 1,
					Topology:             string(update.TopologyCoreOnly),
					TrustedKeyIDs:        []string{},
					TriggerSeq:           1,
					CompletedTriggerSeq:  completed,
					Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: st, TargetVersion: "v99.4.0"},
				})
				return model.ManagementResponse{Generation: "run-follow", Data: raw}, nil
			default:
				return model.ManagementResponse{Generation: "run-follow"}, nil
			}
		},
	}

	svc := app.New(func() (app.Client, error) { return daemonStub, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	host := newRecordingUpdateHostBridge()
	srv, err := NewServer(Options{
		Service: svc,
		Host:    host,
		Update: &UpdateOptions{
			StateDir:         filepath.Join(root, "update"),
			InstallDir:       root,
			FollowUpInterval: 10 * time.Millisecond,
			FollowUpTimeout:  2 * time.Second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 连续触发两次，验证跟进协程去重且最终自动广播终态 available v99.4.0。
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/check", bytes.NewBufferString(`{"force":true}`))
		req.Host = "localhost"
		req.Header.Set(TokenHeader, srv.Token())
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/update/check 失败: %d", rec.Code)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	sawTerminal := false
	for time.Now().Before(deadline) {
		for _, p := range host.payloads() {
			if p.State.Status == update.StatusAvailable && p.State.TargetVersion == "v99.4.0" {
				sawTerminal = true
				break
			}
		}
		if sawTerminal {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawTerminal {
		t.Fatalf("在线触发后未自动跟进广播终态 available v99.4.0，实际=%+v", host.payloads())
	}
}

func TestUpdateApplyRestart_MissingBridge501_LegacyDaemonStop_AndRelayCompensation(t *testing.T) {
	t.Run("缺DesktopUpdateBridge时CanApplyRestart为false且返回501不杀后台不锁状态", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir, installDir := prepareValidStagedFixture(t, root)
		if err := update.WriteStateAtomic(stateDir, update.State{
			SchemaVersion: update.StateSchemaVersion,
			Status:        update.StatusStagedPendingRestart,
			TargetVersion: "v99.0.0",
		}); err != nil {
			t.Fatal(err)
		}

		noBridgeHost := &hostBridgeWithoutUpdate{}
		srv, err := NewServer(Options{
			Host: noBridgeHost,
			Update: &UpdateOptions{
				StateDir:       stateDir,
				InstallDir:     installDir,
				CurrentVersion: "v26.01.01",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		getReq := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/update", nil)
		getReq.Host = "localhost"
		getRec := httptest.NewRecorder()
		srv.ServeHTTP(getRec, getReq)
		var view updateViewResponse
		if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if view.CanApplyRestart {
			t.Fatal("缺少 DesktopUpdateBridge 时 can_apply_restart 必须为 false")
		}

		postReq := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
		postReq.Host = "localhost"
		postReq.Header.Set(TokenHeader, srv.Token())
		postRec := httptest.NewRecorder()
		srv.ServeHTTP(postRec, postReq)
		if postRec.Code != http.StatusNotImplemented {
			t.Fatalf("缺桥 apply-restart 应返回 501，实际 %d body=%s", postRec.Code, postRec.Body.String())
		}
		if noBridgeHost.stopCalls != 0 {
			t.Fatalf("缺桥时严禁调用 StopDaemon，实际 %d 次", noBridgeHost.stopCalls)
		}
		srv.updateMod.mu.Lock()
		stuck := srv.updateMod.applyingRestart
		srv.updateMod.mu.Unlock()
		if stuck {
			t.Fatal("缺桥 501 后严禁残留 applyingRestart=true")
		}
	})

	t.Run("旧版后台返回CodeUnsupportedOperation仍按在线态停服_超时则FailClosed报错", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir, installDir := prepareValidStagedFixture(t, root)

		var probeErr error
		daemonStub := &customUpdateDaemonClient{
			mgmtFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
				if req.Action == model.ManagementUpdateGet {
					return model.ManagementResponse{}, probeErr
				}
				return model.ManagementResponse{Generation: "run-old"}, nil
			},
		}
		// 故意不调用 svc.Reconnect，让 s.daemonConnected() 为 false，以验证探测错误区分逻辑。
		svc := app.New(func() (app.Client, error) { return daemonStub, nil })
		defer svc.Close()

		host := newRecordingUpdateHostBridge()
		relayStarted := false
		srv, err := NewServer(Options{
			Service: svc,
			Host:    host,
			Update: &UpdateOptions{
				StateDir:       stateDir,
				InstallDir:     installDir,
				CurrentVersion: "v26.01.01",
				QuitDelay:      10 * time.Millisecond,
				StartRelayFunc: func(string, []string) error {
					relayStarted = true
					return nil
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		// A. 非不可达错误（timeout）必须 Fail-Closed 早退，不杀后台不启动接力
		probeErr = model.NewError(model.CodeTimeout, "update_get timeout", context.DeadlineExceeded)
		req1 := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
		req1.Host = "localhost"
		req1.Header.Set(TokenHeader, srv.Token())
		rec1 := httptest.NewRecorder()
		srv.ServeHTTP(rec1, req1)
		if rec1.Code == http.StatusAccepted || host.stopCalls != 0 || relayStarted {
			t.Fatalf("非不可达错误必须早退拦截: code=%d stopCalls=%d relay=%v", rec1.Code, host.stopCalls, relayStarted)
		}

		// B. CodeUnsupportedOperation 表明旧版后台在线：必须置 daemonOnline=true 并先 StopDaemon
		probeErr = model.NewError(model.CodeUnsupportedOperation, "legacy daemon without update_get", nil)
		req2 := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
		req2.Host = "localhost"
		req2.Header.Set(TokenHeader, srv.Token())
		rec2 := httptest.NewRecorder()
		srv.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusAccepted {
			t.Fatalf("旧版后台场景 apply-restart 应返回 202，实际 %d body=%s", rec2.Code, rec2.Body.String())
		}
		if host.stopCalls != 1 || !relayStarted {
			t.Fatalf("遇 CodeUnsupportedOperation 必须先 StopDaemon 再启接力: stopCalls=%d relay=%v", host.stopCalls, relayStarted)
		}
	})

	t.Run("StopDaemon成功后StartVerifiedRelay失败必须补偿重启后台并复位applyingRestart", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir, installDir := prepareValidStagedFixture(t, root)

		daemonStub := &stubUpdateDaemonClient{
			status: update.State{SchemaVersion: 1, Status: update.StatusStagedPendingRestart, TargetVersion: "v99.0.0"},
		}
		svc := app.New(func() (app.Client, error) { return daemonStub, nil })
		defer svc.Close()
		if err := svc.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}

		host := newRecordingUpdateHostBridge()
		var failRelay atomic.Bool
		failRelay.Store(true)
		srv, err := NewServer(Options{
			Service: svc,
			Host:    host,
			Update: &UpdateOptions{
				StateDir:       stateDir,
				InstallDir:     installDir,
				CurrentVersion: "v26.01.01",
				QuitDelay:      10 * time.Millisecond,
				StartRelayFunc: func(string, []string) error {
					if failRelay.Load() {
						return errors.New("spawn relay failed")
					}
					return nil
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Close()

		req1 := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
		req1.Host = "localhost"
		req1.Header.Set(TokenHeader, srv.Token())
		rec1 := httptest.NewRecorder()
		srv.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusInternalServerError {
			t.Fatalf("接力失败应返回 500，实际 %d body=%s", rec1.Code, rec1.Body.String())
		}
		if host.stopCalls != 1 || host.startCalls != 1 {
			t.Fatalf("StopDaemon 后接力失败必须补偿调用 StartDaemon 1 次: stop=%d start=%d", host.stopCalls, host.startCalls)
		}

		// 确认 applyingRestart 已复位，重试可成功进入 202
		failRelay.Store(false)
		req2 := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/update/apply-restart", nil)
		req2.Host = "localhost"
		req2.Header.Set(TokenHeader, srv.Token())
		rec2 := httptest.NewRecorder()
		srv.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusAccepted {
			t.Fatalf("复位 applyingRestart 后重试应返回 202，实际 %d body=%s", rec2.Code, rec2.Body.String())
		}
	})
}

func TestUpdateConfigPut_NonActiveProfileDoesNotOverwriteOnlineCachedConfig(t *testing.T) {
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
	activePath := filepath.Join(root, "active-settings.json")
	otherPath := filepath.Join(root, "other-settings.json")
	for _, p := range []string{activePath, otherPath} {
		doc := settings.NewDocument()
		doc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1})
		w, wErr := store.OpenWriter(context.Background(), p)
		if wErr != nil {
			t.Fatal(wErr)
		}
		if _, sErr := w.Save(context.Background(), doc, ""); sErr != nil {
			w.Close()
			t.Fatal(sErr)
		}
		w.Close()
	}

	daemonStub := &customUpdateDaemonClient{
		mgmtFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			switch req.Action {
			case model.ManagementHistoryList:
				raw, _ := json.Marshal(model.ManagementHistoryListResponse{SettingsPath: activePath, MaxSteps: 10})
				return model.ManagementResponse{Generation: "run-nonactive", Data: raw}, nil
			case model.ManagementUpdateGet:
				raw, _ := json.Marshal(model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.05.00",
					UpdaterSchemaVersion: 1,
					SettingsPath:         activePath,
					Topology:             string(update.TopologyCoreOnly),
					TrustedKeyIDs:        []string{},
					Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusIdle)},
				})
				return model.ManagementResponse{Generation: "run-nonactive", Data: raw}, nil
			default:
				return model.ManagementResponse{Generation: "run-nonactive"}, nil
			}
		},
	}
	svc := app.New(func() (app.Client, error) { return daemonStub, nil })
	defer svc.Close()
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 启动后端指向非激活档案 otherPath（与后台活跃 activePath 不同）
	srv, err := NewServer(Options{
		Service:  svc,
		Settings: &updateTestStartupBackend{store: store, settingsPath: otherPath},
		Host:     newRecordingUpdateHostBridge(),
		Update:   &UpdateOptions{StateDir: filepath.Join(root, "update"), InstallDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	req := httptest.NewRequest(http.MethodPut, "http://localhost/api/v1/update/config", bytes.NewBufferString(`{"check_interval_days":15}`))
	req.Host = "localhost"
	req.Header.Set(TokenHeader, srv.Token())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("编辑非激活档案 PUT /api/v1/update/config 失败: %d body=%s", rec.Code, rec.Body.String())
	}

	// 非激活档案本身落盘为 15 天，但在线视图缓存 Config 必须保持后台活跃配置 1 天。
	snap, err := store.ReadFile(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Document.EffectiveUpdateSettings().CheckIntervalDays != 15 {
		t.Fatalf("非激活档案未落盘为 15 天: %+v", snap.Document.EffectiveUpdateSettings())
	}
	srv.updateMod.mu.Lock()
	cached := srv.updateMod.cachedView
	srv.updateMod.mu.Unlock()
	if cached == nil || cached.ManagerSource != updateManagerSourceDaemon || cached.Config.CheckIntervalDays != 1 {
		t.Fatalf("编辑非激活档案严禁覆写在线视图缓存 Config: %+v", cached)
	}
}
