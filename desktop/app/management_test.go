package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coreclient "github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

// 此夹具仅提供后台应答边界；Service、发现配置、核心客户端、帧校验和连接
// 失效均使用生产路径，不在页面或测试中重写桌面连接/门禁逻辑。
type managementServer struct {
	t             *testing.T
	root          string
	instance      *ipc.Instance
	cfg           config.Config
	mu            sync.Mutex
	address       string
	generation    model.RuntimeGeneration
	failApply     bool
	shutdownErr   error
	shutdownCount int
	devices       []model.Device
	devicesSet    bool
	settingsErr   error
	requests      []model.ManagementRequest
	stepEntered   chan struct{}
	stepRelease   chan struct{}
	cancel        context.CancelFunc
	done          chan error
}

func newManagementServer(t *testing.T) *managementServer {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(strings.NewReader(`{"version":2,"displays":[{"id":"left","name":"左屏","identity":{"manufacturer":"ABC","serial":"one"}}],"input_schemes":[{"id":"hdmi","protocol":"vcp","vcp_code":96,"value":17}],"targets":[{"id":"work","name":"工作机","inputs":[{"display_id":"left","scheme_id":"hdmi"}]}],"groups":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := ipc.Acquire(root)
	if err != nil {
		t.Fatal(err)
	}
	server := &managementServer{t: t, root: root, instance: instance, cfg: cfg}
	server.start("run-one")
	t.Cleanup(func() {
		server.stop()
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return server
}

func (s *managementServer) stop() {
	if s.cancel != nil {
		s.cancel()
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			s.t.Error("协议夹具未停止")
		}
		s.cancel = nil
	}
}
func (s *managementServer) start(generation model.RuntimeGeneration) {
	s.mu.Lock()
	s.generation = generation
	cfg := s.cfg
	s.mu.Unlock()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	endpoint, err := s.instance.PublishRuntime(listener.Addr().String(), cfg)
	if err != nil {
		listener.Close()
		s.t.Fatal(err)
	}
	s.mu.Lock()
	s.address = listener.Addr().String()
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan error, 1)
	go func() { s.done <- ipc.Serve(ctx, listener, endpoint.Token, s.handle) }()
}

func (s *managementServer) hotReload(generation model.RuntimeGeneration, nextCfg config.Config) {
	s.mu.Lock()
	addr := s.address
	s.mu.Unlock()
	if _, err := s.instance.PublishRuntime(addr, nextCfg); err != nil {
		s.t.Fatal(err)
	}
	s.mu.Lock()
	s.generation = generation
	s.cfg = nextCfg
	s.mu.Unlock()
}

func (s *managementServer) handle(ctx context.Context, request model.Request) model.Response {
	response := model.Response{Version: model.ProtocolVersion, ID: request.ID, Operation: request.Operation}
	switch request.Operation {
	case model.OperationEnumerate:
		s.mu.Lock()
		custom := s.devicesSet
		devs := append([]model.Device(nil), s.devices...)
		s.mu.Unlock()
		if custom {
			response.Devices = devs
		} else {
			response.Devices = []model.Device{{BackendID: "physical", Name: "左屏", Identity: model.IdentityHints{Manufacturer: "ABC", Serial: "one"}}}
		}
	case model.OperationManagementCapabilities:
		response.Accepted = true
	case model.OperationManagement:
		s.mu.Lock()
		s.requests = append(s.requests, *request.Management)
		generation := s.generation
		cfg := s.cfg
		failApply := s.failApply
		entered, release := s.stepEntered, s.stepRelease
		s.mu.Unlock()
		management := model.ManagementResponse{Generation: generation}
		switch request.Management.Action {
		case model.ManagementSnapshotAction:
			var encoded bytes.Buffer
			if err := config.Encode(&encoded, cfg); err != nil {
				response.Error = ipc.PublicError(err)
				return response
			}
			management.Snapshot = &model.ManagementSnapshot{Generation: generation, Configuration: encoded.Bytes(), Rules: json.RawMessage(`{"version":1,"rules":[]}`)}
		case model.ManagementApplyCommit:
			if failApply {
				response.Error = model.NewError(model.CodeTransport, "模拟Apply阶段传输断开", nil)
				return response
			}
			management.Commit = &model.CommitStatus{ID: request.Management.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitApplying, PreparedGeneration: "run-one"}
		case model.ManagementCommitStatus:
			value := true
			management.Commit = &model.CommitStatus{ID: request.Management.CommitID, Kind: model.ManagementPrepareConfig, Phase: model.CommitApplied, PreparedGeneration: "run-one", EffectiveGeneration: generation, Saved: &value, Effective: &value}
		case model.ManagementTrialStep:
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				response.Error = model.NewError(model.CodeCanceled, "试切等待已取消", nil)
				return response
			}
		case model.ManagementTrialStop:
			close(release)
		case model.ManagementActionShutdown:
			s.mu.Lock()
			s.shutdownCount++
			shErr := s.shutdownErr
			s.mu.Unlock()
			if shErr != nil {
				response.Error = ipc.PublicError(shErr)
				return response
			}
		case model.ManagementActionInputTest:
			var req model.ManagementInputTestRequest
			if err := model.DecodeJSON(request.Management.Data, &req); err != nil {
				response.Error = ipc.PublicError(err)
				return response
			}
			now := time.Now().UTC()
			res := model.ManagementInputTestResponse{
				DisplayID: req.DisplayID,
				Scheme:    req.Scheme,
				State:     model.StateSent,
				SentAt:    &now,
			}
			if req.Scheme.Protocol == model.ProtocolVCP {
				before := uint16(15)
				obsVal := req.Scheme.Value
				res.BeforeValue = &before
				res.ObservedValue = &obsVal
				res.Observation = &model.InputObservation{Value: &obsVal, ObservedAt: now.Add(time.Millisecond)}
				res.State = model.StateConfirmed
			}
			encoded, err := json.Marshal(res)
			if err != nil {
				response.Error = ipc.PublicError(err)
				return response
			}
			management.Data = encoded
		case model.ManagementSettingsSet:
			s.mu.Lock()
			stErr := s.settingsErr
			s.mu.Unlock()
			if stErr != nil {
				response.Error = ipc.PublicError(stErr)
				return response
			}
			var req model.ManagementSettingsUpdateRequest
			if err := model.DecodeJSON(request.Management.Data, &req); err != nil {
				response.Error = ipc.PublicError(err)
				return response
			}
			steps := model.HistoryDefaultMaxSteps
			if req.HistoryMaxSteps != nil {
				steps = *req.HistoryMaxSteps
			}
			encoded, err := json.Marshal(model.ManagementSettingsUpdateResult{
				SettingsPath:    filepath.Join(s.root, "settings.json"),
				HistoryMaxSteps: steps,
			})
			if err != nil {
				response.Error = ipc.PublicError(err)
				return response
			}
			management.Data = encoded
		}
		response.Management = &management
	default:
		response.Error = model.NewError(model.CodeUnsupportedOperation, "夹具未提供此操作", nil)
	}
	return response
}

func TestManagementServiceResidentHotReloadZeroDisconnect(t *testing.T) {
	server := newManagementServer(t)
	connects := 0
	service := New(func() (Client, error) { connects++; return coreclient.Connect(server.root) })
	defer service.Close()
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.ManagementSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	before := service.generation
	service.mu.Unlock()

	// 监控整个热重载过程，确保 s.connected 从未闪烁为 false。
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	var sawDisconnect bool
	go func() {
		defer close(watchDone)
		for {
			select {
			case <-service.Changes():
				if !service.Snapshot().Connected {
					sawDisconnect = true
				}
			case <-stopWatch:
				return
			}
		}
	}()

	id, err := coreclient.NewCommitID(snapshot.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementApplyCommit, ExpectedGeneration: snapshot.Generation, CommitID: id}); err != nil {
		t.Fatal(err)
	}
	if !service.Snapshot().Connected {
		t.Fatal("常驻热重载 Apply 成功后不得置断连接")
	}

	// 同地址、同令牌热重载到 run-two 并更新配置。
	nextCfg := server.cfg
	nextCfg.Targets = append([]model.Target(nil), server.cfg.Targets...)
	nextCfg.Targets[0].Name = "热重载工作机"
	server.hotReload("run-two", nextCfg)

	// 直接使用现有活连接查询原 CommitID 并 HotReloadSync，零重连、零重放。
	result, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementCommitStatus, ExpectedGeneration: snapshot.Generation, CommitID: id})
	if err != nil || result.Commit == nil || result.Commit.ID != id || result.Generation != "run-two" || result.Commit.Phase != model.CommitApplied {
		t.Fatalf("热重载后应无需重连直接查询原ID: %+v %v", result, err)
	}
	if err := service.HotReloadSync(context.Background()); err != nil {
		t.Fatalf("HotReloadSync失败: %v", err)
	}
	close(stopWatch)
	<-watchDone

	if sawDisconnect {
		t.Fatal("常驻热重载过程中出现 Connected=false 闪烁")
	}
	cfgSnapshot, genAfter, ok := service.ConfigSnapshot()
	if !ok || genAfter <= before || len(cfgSnapshot.Targets) != 1 || cfgSnapshot.Targets[0].Name != "热重载工作机" {
		t.Fatalf("HotReloadSync未同步最新配置与代际: ok=%v before=%d after=%d cfg=%+v", ok, before, genAfter, cfgSnapshot)
	}
	if service.ManagementGeneration() != "run-two" || connects != 1 {
		t.Fatalf("常驻热重载应保持单次连接并更新管理代: gen=%s connects=%d", service.ManagementGeneration(), connects)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	applies, prepares := 0, 0
	for _, request := range server.requests {
		if request.Action == model.ManagementApplyCommit {
			applies++
		}
		if request.Action == model.ManagementPrepareConfig {
			prepares++
		}
	}
	if applies != 1 || prepares != 0 {
		t.Fatalf("热重载同步不能重放 Prepare/Apply: %d/%d", prepares, applies)
	}
}

func TestManagementServiceReconnectAndQueryOriginalCommitAcrossGeneration(t *testing.T) {
	server := newManagementServer(t)
	connects := 0
	service := New(func() (Client, error) { connects++; return coreclient.Connect(server.root) })
	defer service.Close()
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.ManagementSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	before := service.generation
	service.mu.Unlock()
	id, err := coreclient.NewCommitID(snapshot.Generation)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟真实传输失败/后台崩溃：必须置断连接、记录 CommitUnknown、禁止隐式新建连接并要求显式重连查询。
	server.mu.Lock()
	server.failApply = true
	server.mu.Unlock()
	if _, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementApplyCommit, ExpectedGeneration: snapshot.Generation, CommitID: id}); err == nil {
		t.Fatal("模拟传输错误时 Apply 应返回错误")
	}
	service.mu.Lock()
	connected := service.connected
	commit := service.managementCommit
	service.mu.Unlock()
	if connected {
		t.Fatal("Apply 遇到真实传输失败后必须置断连接并要求显式只读重连")
	}
	if commit == nil || commit.ID != id || commit.Phase != model.CommitUnknown {
		t.Fatalf("Apply 传输失败后必须保留原 CommitID 的 CommitUnknown 状态: %+v", commit)
	}
	if _, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementCommitStatus, CommitID: id}); err == nil {
		t.Fatal("断开状态不应暗中新建客户端")
	}
	if connects != 1 {
		t.Fatal("Apply失败不能自动重连或重发")
	}
	server.mu.Lock()
	server.failApply = false
	server.mu.Unlock()
	server.stop()
	server.start("run-two")
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementCommitStatus, ExpectedGeneration: snapshot.Generation, CommitID: id})
	if err != nil || result.Commit == nil || result.Commit.ID != id || result.Generation != "run-two" || result.Commit.Phase != model.CommitApplied {
		t.Fatalf("旧代原ID应可查询: %+v %v", result, err)
	}
	service.mu.Lock()
	connected, after, managementGeneration := service.connected, service.generation, service.managementGeneration
	service.mu.Unlock()
	if !connected || after <= before || managementGeneration != "run-two" || connects != 2 {
		t.Fatalf("同Service未更新共享代: connected=%v before=%d after=%d generation=%s connects=%d", connected, before, after, managementGeneration, connects)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	applies, prepares := 0, 0
	for _, request := range server.requests {
		if request.Action == model.ManagementApplyCommit {
			applies++
		}
		if request.Action == model.ManagementPrepareConfig {
			prepares++
		}
	}
	if applies != 1 || prepares != 0 {
		t.Fatalf("重连查询不能Prepare/Apply重放: %d/%d", prepares, applies)
	}
}

func TestManagementServiceSharedBusyAndSameSessionStop(t *testing.T) {
	server := newManagementServer(t)
	server.stepEntered, server.stepRelease = make(chan struct{}), make(chan struct{})
	service := New(func() (Client, error) { return coreclient.Connect(server.root) })
	defer service.Close()
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementTrialStep, ExpectedGeneration: "run-one", SessionID: "session-one", Confirmed: true})
		done <- err
	}()
	select {
	case <-server.stepEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("未进入真实IPC调用")
	}
	if err := service.Reconnect(context.Background()); err == nil {
		t.Fatal("共享busy期间不得重连")
	}
	if err := service.BeginSwitch(Selection{}); err == nil {
		t.Fatal("管理试切与概览切换必须共用门禁")
	}
	if _, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementTrialStop, ExpectedGeneration: "run-one", SessionID: "session-other"}); err == nil {
		t.Fatal("其他会话不能穿透busy门禁")
	}
	if _, err := service.Management(context.Background(), model.ManagementRequest{Action: model.ManagementTrialStop, ExpectedGeneration: "run-one", SessionID: "session-one"}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop后Step未退出")
	}
	service.mu.Lock()
	busy := service.busy
	service.mu.Unlock()
	if busy {
		t.Fatal("Step结束后共享门禁未释放")
	}
}

func TestManagementServiceTestDisplayInput(t *testing.T) {
	server := newManagementServer(t)
	service := New(func() (Client, error) { return coreclient.Connect(server.root) })
	defer service.Close()
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.ManagementSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// 1. lg_input_alt 单屏直测返回 StateSent
	lgScheme := model.InputScheme{ID: "test-lg", Protocol: model.ProtocolLGInputAlt, Value: 208}
	lgRes, gen, err := service.TestDisplayInput(context.Background(), snapshot.Generation, "left", lgScheme)
	if err != nil {
		t.Fatalf("TestDisplayInput lg_input_alt 失败: %v", err)
	}
	if gen != snapshot.Generation || lgRes.State != model.StateSent || lgRes.DisplayID != "left" || lgRes.Scheme != lgScheme || lgRes.SentAt == nil {
		t.Fatalf("lg_input_alt 响应不符: gen=%q res=%+v", gen, lgRes)
	}

	// 2. 标准 VCP 单屏直测返回 StateConfirmed
	vcpScheme := model.InputScheme{ID: "test-vcp", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}
	vcpRes, _, err := service.TestDisplayInput(context.Background(), snapshot.Generation, "left", vcpScheme)
	if err != nil {
		t.Fatalf("TestDisplayInput vcp 失败: %v", err)
	}
	if vcpRes.State != model.StateConfirmed || vcpRes.ObservedValue == nil || *vcpRes.ObservedValue != 17 || vcpRes.BeforeValue == nil || *vcpRes.BeforeValue != 15 {
		t.Fatalf("vcp 响应不符: %+v", vcpRes)
	}

	// 3. 非法方案在发往后台前本地拒绝
	if _, _, err := service.TestDisplayInput(context.Background(), snapshot.Generation, "left", model.InputScheme{ID: "bad", Protocol: model.ProtocolLGInputAlt, VCPCode: 0x60, Value: 208}); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("非法方案应被本地拒绝: %v", err)
	}
}

func TestManagementServiceStopDaemonAndRecoverableDisconnect(t *testing.T) {
	t.Run("在线停止重置为可恢复离线态并允许重新连接", func(t *testing.T) {
		server := newManagementServer(t)
		service := New(func() (Client, error) { return coreclient.Connect(server.root) })
		defer service.Close()
		if err := service.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := service.ManagementSnapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		before := service.Snapshot()
		if !before.Connected || service.ManagementGeneration() == "" {
			t.Fatalf("停止前应处于在线且持有运行代状态: %+v gen=%q", before, service.ManagementGeneration())
		}

		// 清空既有通知，验证 StopDaemon 收到 ACK 后触发 Changes 通知。
		select {
		case <-service.Changes():
		default:
		}

		alreadyStopped, err := service.StopDaemon(context.Background())
		if err != nil || alreadyStopped {
			t.Fatalf("在线 StopDaemon 应返回 alreadyStopped=false, nil，得到 alreadyStopped=%v err=%v", alreadyStopped, err)
		}
		select {
		case <-service.Changes():
		default:
			t.Fatal("StopDaemon 收到 ACK 后应立即触发 Changes 通知")
		}

		after := service.Snapshot()
		if after.Connected || after.Generation <= before.Generation || service.ManagementGeneration() != "" {
			t.Fatalf("StopDaemon 后应清理在线态与管理运行代并递增本地代际: before=%+v after=%+v gen=%q", before, after, service.ManagementGeneration())
		}
		service.mu.Lock()
		closed, clientNil := service.closed, service.client == nil
		service.mu.Unlock()
		if closed || !clientNil {
			t.Fatalf("可恢复离线重置必须保持 closed=false 且 client=nil: closed=%v clientNil=%v", closed, clientNil)
		}

		// 可恢复验证：后续仍可重新 Reconnect。
		if err := service.Reconnect(context.Background()); err != nil {
			t.Fatalf("离线重置后应允许重新连接: %v", err)
		}
		if !service.Snapshot().Connected {
			t.Fatal("重新连接后应恢复在线状态")
		}
	})

	t.Run("离线探测外部后台与不可达幂等返回", func(t *testing.T) {
		server := newManagementServer(t)
		// 尚未 Reconnect（处于离线态），但外部后台正在运行 -> 探测并发送 shutdown。
		service := New(func() (Client, error) { return coreclient.Connect(server.root) })
		defer service.Close()
		alreadyStopped, err := service.StopDaemon(context.Background())
		if err != nil || alreadyStopped {
			t.Fatalf("离线探测到外部后台应成功停止: alreadyStopped=%v err=%v", alreadyStopped, err)
		}
		server.mu.Lock()
		count := server.shutdownCount
		server.mu.Unlock()
		if count != 1 {
			t.Fatalf("期望收到 1 次 shutdown RPC，实际 %d", count)
		}

		// 外部后台不可达时幂等返回 alreadyStopped=true。
		offlineSvc := New(func() (Client, error) {
			return nil, model.NewError(model.CodeDaemonUnavailable, "后台未运行", nil)
		})
		defer offlineSvc.Close()
		alreadyStopped, err = offlineSvc.StopDaemon(context.Background())
		if err != nil || !alreadyStopped {
			t.Fatalf("外部后台不可达时应返回 alreadyStopped=true, nil: alreadyStopped=%v err=%v", alreadyStopped, err)
		}
	})

	t.Run("忙碌门禁与旧版不支持提示", func(t *testing.T) {
		server := newManagementServer(t)
		server.stepEntered, server.stepRelease = make(chan struct{}), make(chan struct{})
		service := New(func() (Client, error) { return coreclient.Connect(server.root) })
		defer service.Close()
		if err := service.Reconnect(context.Background()); err != nil {
			t.Fatal(err)
		}

		stepDone := make(chan error, 1)
		go func() {
			_, err := service.Management(context.Background(), model.ManagementRequest{
				Action:             model.ManagementTrialStep,
				ExpectedGeneration: "run-one",
				SessionID:          "session-busy",
				Confirmed:          true,
			})
			stepDone <- err
		}()
		select {
		case <-server.stepEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("未进入试切忙碌阶段")
		}
		if _, err := service.StopDaemon(context.Background()); !errors.Is(err, ErrBusy) {
			t.Fatalf("忙碌期间 StopDaemon 必须返回 ErrBusy，得到: %v", err)
		}
		close(server.stepRelease)
		<-stepDone

		// 旧版外部后台返回 CodeUnsupportedOperation 时返回清晰中文提示。
		server.mu.Lock()
		server.shutdownErr = model.NewError(model.CodeUnsupportedOperation, "不支持的管理操作", nil)
		server.mu.Unlock()
		_, err := service.StopDaemon(context.Background())
		if model.CodeOf(err) != model.CodeUnsupportedOperation || !strings.Contains(err.Error(), "升级") {
			t.Fatalf("旧版不支持应返回明确中文升级/手动停止提示，得到: %v", err)
		}
	})
}

func TestManagementServiceUpdateSettingsAndDevicesSnapshotState(t *testing.T) {
	server := newManagementServer(t)
	service := New(func() (Client, error) { return coreclient.Connect(server.root) })
	defer service.Close()

	// 1. 未连接时 DevicesSnapshotState 返回 (nil, false)。
	if devs, ok := service.DevicesSnapshotState(); ok || devs != nil {
		t.Fatalf("未连接时应返回 (nil, false)，实际 ok=%v devs=%+v", ok, devs)
	}

	// 2. 已连接但真实枚举为 0 台显示器时返回 non-nil []model.Device{} 与 true。
	server.mu.Lock()
	server.devicesSet = true
	server.devices = []model.Device{}
	server.mu.Unlock()
	if err := service.Reconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if devs, ok := service.DevicesSnapshotState(); !ok || devs == nil || len(devs) != 0 {
		t.Fatalf("已连接 0 设备应返回 ([], true)，实际 ok=%v devs=%#v", ok, devs)
	}

	// 3. 已连接且有 N 台设备时返回副本与 true。
	server.mu.Lock()
	server.devices = []model.Device{{BackendID: "p1", Name: "主屏"}}
	server.mu.Unlock()
	if err := service.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	devs, ok := service.DevicesSnapshotState()
	if !ok || len(devs) != 1 || devs[0].BackendID != "p1" {
		t.Fatalf("已连接 1 设备应返回副本与 true，实际 ok=%v devs=%+v", ok, devs)
	}
	devs[0].BackendID = "mutated"
	if check, _ := service.DevicesSnapshotState(); check[0].BackendID != "p1" {
		t.Fatalf("DevicesSnapshotState 必须返回独立副本，内部状态被污染: %+v", check)
	}

	// 4. UpdateSettings 正向透传与负向本地校验。
	lang := "en"
	steps := 12
	res, err := service.UpdateSettings(context.Background(), model.ManagementSettingsUpdateRequest{
		Language:        &lang,
		HistoryMaxSteps: &steps,
	})
	if err != nil {
		t.Fatalf("UpdateSettings 正向调用失败: %v", err)
	}
	if res.SettingsPath == "" || res.HistoryMaxSteps != 12 {
		t.Fatalf("UpdateSettings 返回值不符: %+v", res)
	}
	if _, err := service.UpdateSettings(context.Background(), model.ManagementSettingsUpdateRequest{}); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("空设置补丁应在本地拒绝: %v", err)
	}

	// 5. 共享 busy 期间 UpdateSettings 返回 ErrBusy。
	server.mu.Lock()
	server.stepEntered, server.stepRelease = make(chan struct{}), make(chan struct{})
	server.mu.Unlock()
	stepDone := make(chan error, 1)
	go func() {
		_, sErr := service.Management(context.Background(), model.ManagementRequest{
			Action:             model.ManagementTrialStep,
			ExpectedGeneration: "run-one",
			SessionID:          "session-settings-busy",
			Confirmed:          true,
		})
		stepDone <- sErr
	}()
	select {
	case <-server.stepEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("未进入试切忙碌阶段")
	}
	if _, err := service.UpdateSettings(context.Background(), model.ManagementSettingsUpdateRequest{Language: &lang}); !errors.Is(err, ErrBusy) {
		t.Fatalf("忙碌期间 UpdateSettings 应返回 ErrBusy，实际: %v", err)
	}
	close(server.stepRelease)
	<-stepDone
}
