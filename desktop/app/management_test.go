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

type stubManagementClient struct {
	mu              sync.Mutex
	cfgFn           func(call int) (config.Config, error)
	cfgCalls        int
	enumerateFn     func(ctx context.Context) ([]model.Device, error)
	switchFn        func(ctx context.Context, req model.SwitchRequest) (model.SwitchResult, error)
	managementFn    func(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error)
}

func (c *stubManagementClient) Configuration() (config.Config, error) {
	c.mu.Lock()
	c.cfgCalls++
	call := c.cfgCalls
	fn := c.cfgFn
	c.mu.Unlock()
	if fn != nil {
		return fn(call)
	}
	return config.Config{}, nil
}

func (c *stubManagementClient) Enumerate(ctx context.Context) ([]model.Device, error) {
	c.mu.Lock()
	fn := c.enumerateFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return []model.Device{{BackendID: "physical", Name: "左屏", Identity: model.IdentityHints{Manufacturer: "ABC", Serial: "one", Path: "/dev/i2c-1"}}}, nil
}

func (c *stubManagementClient) Switch(ctx context.Context, req model.SwitchRequest) (model.SwitchResult, error) {
	c.mu.Lock()
	fn := c.switchFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return model.SwitchResult{RequestID: req.ID}, nil
}

func (c *stubManagementClient) Management(ctx context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
	c.mu.Lock()
	fn := c.managementFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return model.ManagementResponse{Generation: "run-one"}, nil
}

func validTestConfig(t *testing.T) config.Config {
	t.Helper()
	obsVal := uint16(17)
	now := time.Now().UTC().Truncate(time.Second)
	cfg := config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{
				ID:       "left",
				Name:     "左屏",
				Identity: model.IdentityHints{Manufacturer: "ABC", Serial: "one"},
				Binding:  &model.Binding{Path: "/dev/i2c-1"},
			},
		},
		InputSchemes: []model.InputScheme{
			{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
		},
		Targets: []model.Target{
			{
				ID:     "work",
				Name:   "工作机",
				Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "hdmi"}},
			},
		},
		Groups: []model.Group{
			{ID: "desk", Name: "桌面组", DisplayIDs: []model.DisplayID{"left"}},
		},
		Calibrations: []config.CalibrationMetadata{
			{
				DisplayID:        "left",
				TargetID:         "work",
				PortName:         "HDMI-1",
				Scheme:           model.InputScheme{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
				Basis:            "readback",
				Observation:      &model.InputObservation{Value: &obsVal, ObservedAt: now},
				ObservationIssue: model.NewError(model.CodeUnreachable, "历史读回异常", nil),
				ConfirmedAt:      &now,
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("测试配置无效: %v", err)
	}
	return cfg
}

func newConnectedStubService(t *testing.T, stub *stubManagementClient) *Service {
	t.Helper()
	svc := New(func() (Client, error) { return stub, nil })
	t.Cleanup(svc.Close)
	if err := svc.Reconnect(context.Background()); err != nil {
		t.Fatalf("Reconnect 失败: %v", err)
	}
	return svc
}

func TestServiceSubscribeChangesMulticastAndIdempotentCancel(t *testing.T) {
	svc := New(nil)
	defer svc.Close()

	sub1, cancel1 := svc.SubscribeChanges()
	defer cancel1()
	sub2, cancel2 := svc.SubscribeChanges()
	defer cancel2()
	legacy := svc.Changes()

	if err := svc.SetAppearance("dark"); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]<-chan struct{}{"legacy": legacy, "sub1": sub1, "sub2": sub2} {
		select {
		case <-ch:
		default:
			t.Fatalf("%s 未收到首次状态变更通知", name)
		}
	}

	// 幂等重复取消 sub1：不 panic、不关闭通道、后续不再接收通知。
	cancel1()
	cancel1()
	select {
	case _, ok := <-sub1:
		if !ok {
			t.Fatal("取消订阅不得关闭通知通道")
		}
		t.Fatal("取消订阅后不应收到伪通知")
	default:
	}

	if err := svc.SetAppearance("light"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-sub1:
		if !ok {
			t.Fatal("已取消通道被意外关闭")
		}
		t.Fatal("已取消订阅者不应继续收到后续通知")
	default:
	}
	for name, ch := range map[string]<-chan struct{}{"legacy": legacy, "sub2": sub2} {
		select {
		case <-ch:
		default:
			t.Fatalf("活跃订阅者 %s 在另一订阅取消后未收到通知", name)
		}
	}

	// 并发高频订阅/取消/外观切换，-race 下零数据竞争。
	var wg sync.WaitGroup
	modes := []string{"system", "dark", "light"}
	for worker := 0; worker < 6; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				ch, cancel := svc.SubscribeChanges()
				_ = svc.SetAppearance(modes[(id+i)%len(modes)])
				select {
				case <-ch:
				default:
				}
				cancel()
				cancel()
			}
		}(worker)
	}
	wg.Wait()
}

func TestServiceSetAppearanceIdempotentNoRevisionBump(t *testing.T) {
	svc := New(nil)
	defer svc.Close()

	sub, cancel := svc.SubscribeChanges()
	defer cancel()

	// 初始为 system，重复设置 system 不应递增 revision 也不触发通知。
	before := svc.Snapshot().Revision
	if err := svc.SetAppearance("system"); err != nil {
		t.Fatalf("幂等 SetAppearance(system) 失败: %v", err)
	}
	if after := svc.Snapshot().Revision; after != before {
		t.Fatalf("同值 SetAppearance 不应递增 revision: before=%d after=%d", before, after)
	}
	select {
	case <-sub:
		t.Fatal("同值 SetAppearance 不应触发 SubscribeChanges 通知")
	default:
	}

	// 切换到 dark 应递增 revision 并触发通知；再次设置 dark 幂等早返回。
	if err := svc.SetAppearance("dark"); err != nil {
		t.Fatal(err)
	}
	mid := svc.Snapshot().Revision
	if mid != before+1 {
		t.Fatalf("变更 SetAppearance 应递增 revision: before=%d mid=%d", before, mid)
	}
	select {
	case <-sub:
	default:
		t.Fatal("变更 SetAppearance 应触发通知")
	}

	if err := svc.SetAppearance("dark"); err != nil {
		t.Fatal(err)
	}
	if after := svc.Snapshot().Revision; after != mid {
		t.Fatalf("重复设置 dark 不应递增 revision: mid=%d after=%d", mid, after)
	}
	select {
	case <-sub:
		t.Fatal("重复设置 dark 不应触发通知")
	default:
	}
}

func TestServiceConfigSnapshotDeepCopyIsolatesNestedPointers(t *testing.T) {
	cfg := validTestConfig(t)
	stub := &stubManagementClient{
		cfgFn: func(int) (config.Config, error) { return cfg, nil },
	}
	svc := newConnectedStubService(t, stub)

	snap1, _, ok := svc.ConfigSnapshot()
	if !ok {
		t.Fatal("已连接服务 ConfigSnapshot 应返回 ok=true")
	}
	// 篡改返回快照中的全部切片与嵌套指针。
	snap1.Displays[0].Name = "被篡改"
	snap1.Displays[0].Binding.Path = "/dev/mutated"
	snap1.InputSchemes[0].Value = 999
	snap1.Targets[0].Inputs[0].SchemeID = "mutated"
	snap1.Groups[0].DisplayIDs[0] = "mutated"
	*snap1.Calibrations[0].Observation.Value = 999
	snap1.Calibrations[0].ObservationIssue.Message = "被篡改错误"
	mutatedTime := time.Unix(12345, 0).UTC()
	*snap1.Calibrations[0].ConfirmedAt = mutatedTime

	snap2, _, ok := svc.ConfigSnapshot()
	if !ok {
		t.Fatal("二次 ConfigSnapshot 应返回 ok=true")
	}
	if snap2.Displays[0].Name != "左屏" || snap2.Displays[0].Binding == nil || snap2.Displays[0].Binding.Path != "/dev/i2c-1" {
		t.Fatalf("Displays 或 Binding 指针被污染: %+v", snap2.Displays[0])
	}
	if snap2.InputSchemes[0].Value != 17 {
		t.Fatalf("InputSchemes 切片被污染: %+v", snap2.InputSchemes[0])
	}
	if snap2.Targets[0].Inputs[0].SchemeID != "hdmi" {
		t.Fatalf("Targets[0].Inputs 切片被污染: %+v", snap2.Targets[0].Inputs)
	}
	if snap2.Groups[0].DisplayIDs[0] != "left" {
		t.Fatalf("Groups[0].DisplayIDs 切片被污染: %+v", snap2.Groups[0].DisplayIDs)
	}
	if snap2.Calibrations[0].Observation == nil || snap2.Calibrations[0].Observation.Value == nil || *snap2.Calibrations[0].Observation.Value != 17 {
		t.Fatalf("Calibrations[0].Observation.Value 嵌套指针被污染: %+v", snap2.Calibrations[0].Observation)
	}
	if snap2.Calibrations[0].ObservationIssue == nil || snap2.Calibrations[0].ObservationIssue.Message != "历史读回异常" {
		t.Fatalf("Calibrations[0].ObservationIssue 指针被污染: %+v", snap2.Calibrations[0].ObservationIssue)
	}
	if snap2.Calibrations[0].ConfirmedAt == nil || snap2.Calibrations[0].ConfirmedAt.Equal(mutatedTime) {
		t.Fatalf("Calibrations[0].ConfirmedAt 指针被污染: %+v", snap2.Calibrations[0].ConfirmedAt)
	}
}

func TestManagementDeterministicRejectionKeepsConnectedAndNoOrphanCommit(t *testing.T) {
	cfg := validTestConfig(t)
	deterministicCases := []struct {
		name string
		err  *model.Error
	}{
		{name: "BackendUnavailable_NonRetryable", err: &model.Error{Code: model.CodeBackendUnavailable, Message: "后台排空中", Retryable: false}},
		{name: "BackendUnavailable_Retryable", err: &model.Error{Code: model.CodeBackendUnavailable, Message: "后台换代中", Retryable: true}},
		{name: "InvalidRequest", err: model.NewError(model.CodeInvalidRequest, "参数错误", nil)},
		{name: "InvalidConfig", err: model.NewError(model.CodeInvalidConfig, "配置冲突", nil)},
		{name: "UnsupportedOperation", err: model.NewError(model.CodeUnsupportedOperation, "不支持", nil)},
		{name: "NotFound", err: model.NewError(model.CodeNotFound, "提交不存在", nil)},
		{name: "PermissionDenied", err: model.NewError(model.CodePermissionDenied, "权限不足", nil)},
		{name: "UnsupportedVersion", err: model.NewError(model.CodeUnsupportedVersion, "版本不支持", nil)},
		{name: "UnsupportedProtocol", err: model.NewError(model.CodeUnsupportedProtocol, "协议不支持", nil)},
		{name: "IdentityAmbiguous", err: model.NewError(model.CodeIdentityAmbiguous, "身份冲突", nil)},
	}

	for _, tc := range deterministicCases {
		for _, action := range []model.ManagementAction{model.ManagementApplyCommit, model.ManagementPrepareConfig} {
			t.Run(tc.name+"_"+string(action), func(t *testing.T) {
				stub := &stubManagementClient{
					cfgFn: func(int) (config.Config, error) { return cfg, nil },
					managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
						return model.ManagementResponse{}, tc.err
					},
				}
				svc := newConnectedStubService(t, stub)
				req := model.ManagementRequest{
					Action:             action,
					ExpectedGeneration: "run-one",
					CommitID:           "commit-run-one-01",
				}
				if action == model.ManagementPrepareConfig {
					req.Data = json.RawMessage(`{"version":3}`)
				}
				if _, err := svc.Management(context.Background(), req); !errors.Is(err, tc.err) {
					t.Fatalf("期望返回确定性拒绝 %v，实际 %v", tc.err, err)
				}
				svc.mu.Lock()
				connected := svc.connected
				commit := svc.managementCommit
				svc.mu.Unlock()
				if !connected {
					t.Fatalf("%s 下确定性拒绝 %s 不得置断连接", action, tc.name)
				}
				if commit != nil {
					t.Fatalf("%s 下确定性拒绝 %s 不得写孤儿 CommitUnknown: %+v", action, tc.name, commit)
				}
				view := svc.Snapshot()
				if view.ConnectionDiagnostic != nil {
					t.Fatalf("确定性拒绝不得污染 ConnectionDiagnostic: %+v", view.ConnectionDiagnostic)
				}
				if view.MessageDiagnostic == nil || view.MessageDiagnostic.Code != tc.err.Code {
					t.Fatalf("MessageDiagnostic 应保留拒绝错误码 %s，实际 %+v", tc.err.Code, view.MessageDiagnostic)
				}
			})
		}
	}

	// 负向：写操作 ApplyCommit 遇调用方 ctx.Canceled 或线缆 CodeCanceled，因可能已发帧必须置断连且写 CommitUnknown。
	for _, tc := range []struct {
		name string
		call func(ctx context.Context) (model.ManagementResponse, error)
		ctx  func() context.Context
	}{
		{
			name: "CallerContextCanceled",
			ctx: func() context.Context {
				c, cancel := context.WithCancel(context.Background())
				cancel()
				return c
			},
			call: func(ctx context.Context) (model.ManagementResponse, error) {
				return model.ManagementResponse{}, context.Canceled
			},
		},
		{
			name: "WireCodeCanceled",
			ctx:  context.Background,
			call: func(ctx context.Context) (model.ManagementResponse, error) {
				return model.ManagementResponse{}, &model.Error{Code: model.CodeCanceled, Message: "请求已取消"}
			},
		},
	} {
		t.Run("ApplyCommit_"+tc.name, func(t *testing.T) {
			stub := &stubManagementClient{
				cfgFn: func(int) (config.Config, error) { return cfg, nil },
				managementFn: func(ctx context.Context, _ model.ManagementRequest) (model.ManagementResponse, error) {
					return tc.call(ctx)
				},
			}
			svc := newConnectedStubService(t, stub)
			if _, err := svc.Management(tc.ctx(), model.ManagementRequest{
				Action:             model.ManagementApplyCommit,
				ExpectedGeneration: "run-one",
				CommitID:           "commit-run-one-cancel",
			}); err == nil {
				t.Fatal("取消应返回错误")
			}
			svc.mu.Lock()
			connected := svc.connected
			commit := svc.managementCommit
			svc.mu.Unlock()
			if connected {
				t.Fatalf("%s 写操作取消必须置断连", tc.name)
			}
			if commit == nil || commit.ID != "commit-run-one-cancel" || commit.Phase != model.CommitUnknown {
				t.Fatalf("%s 写操作取消必须记录 CommitUnknown: %+v", tc.name, commit)
			}
		})
	}
	// 负向：写操作 ApplyCommit / PrepareConfig 若后台返回 err == nil 但响应缺 Generation 等导致本地 Validate 失败，
	// 不可被误判为确定性拒绝，必须置断连（Apply）并记录 CommitUnknown。
	for _, action := range []model.ManagementAction{model.ManagementApplyCommit, model.ManagementPrepareConfig} {
		t.Run(string(action)+"_InvalidResponseNotDeterministicRejection", func(t *testing.T) {
			stub := &stubManagementClient{
				cfgFn: func(int) (config.Config, error) { return cfg, nil },
				managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
					return model.ManagementResponse{}, nil // 缺 Generation，response.Validate() 返回 CodeInvalidRequest
				},
			}
			svc := newConnectedStubService(t, stub)
			req := model.ManagementRequest{
				Action:             action,
				ExpectedGeneration: "run-one",
				CommitID:           "commit-run-one-badresp",
			}
			if action == model.ManagementPrepareConfig {
				req.Data = json.RawMessage(`{"version":3}`)
			}
			_, err := svc.Management(context.Background(), req)
			if model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("缺失 Generation 的伪成功回包应返回 CodeInvalidRequest，实际 %v", err)
			}
			svc.mu.Lock()
			connected := svc.connected
			commit := svc.managementCommit
			svc.mu.Unlock()
			if action == model.ManagementApplyCommit && connected {
				t.Fatalf("ApplyCommit 收到非法回包后必须置断连，不可误判为确定性拒绝")
			}
			if commit == nil || commit.ID != "commit-run-one-badresp" || commit.Phase != model.CommitUnknown {
				t.Fatalf("%s 收到非法回包后必须记录 CommitUnknown: %+v", action, commit)
			}
		})
	}
}

func TestHotReloadSyncDeterministicRejectionAndCallerCancelBoundary(t *testing.T) {
	cfg := validTestConfig(t)

	t.Run("configOK且后台确定性拒绝保持在线且无连接诊断", func(t *testing.T) {
		stub := &stubManagementClient{
			cfgFn: func(int) (config.Config, error) { return cfg, nil },
			managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
				return model.ManagementResponse{}, &model.Error{Code: model.CodeBackendUnavailable, Message: "后台排空中", Retryable: true}
			},
		}
		svc := newConnectedStubService(t, stub)
		err := svc.HotReloadSync(context.Background())
		if model.CodeOf(err) != model.CodeBackendUnavailable {
			t.Fatalf("期望 CodeBackendUnavailable，实际 %v", err)
		}
		view := svc.Snapshot()
		if !view.Connected || view.ConnectionDiagnostic != nil {
			t.Fatalf("HotReloadSync 确定性拒绝应保持在线且无 ConnectionDiagnostic: connected=%v connDiag=%+v", view.Connected, view.ConnectionDiagnostic)
		}
		if view.MessageDiagnostic == nil || view.MessageDiagnostic.Code != model.CodeBackendUnavailable {
			t.Fatalf("MessageDiagnostic 应记录拒绝诊断: %+v", view.MessageDiagnostic)
		}
	})

	t.Run("configOK且调用方取消返回线缆CodeCanceled保持在线且无连接诊断", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		stub := &stubManagementClient{
			cfgFn: func(int) (config.Config, error) { return cfg, nil },
			managementFn: func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
				cancel()
				return model.ManagementResponse{}, &model.Error{Code: model.CodeCanceled, Message: "客户端取消"}
			},
		}
		svc := newConnectedStubService(t, stub)
		err := svc.HotReloadSync(ctx)
		if model.CodeOf(err) != model.CodeCanceled {
			t.Fatalf("期望 CodeCanceled，实际 %v", err)
		}
		view := svc.Snapshot()
		if !view.Connected || view.ConnectionDiagnostic != nil {
			t.Fatalf("调用方取消 HotReloadSync 应保持在线且无 ConnectionDiagnostic: connected=%v connDiag=%+v", view.Connected, view.ConnectionDiagnostic)
		}
		if view.MessageDiagnostic == nil || view.MessageDiagnostic.Code != model.CodeCanceled {
			t.Fatalf("MessageDiagnostic 应记录 CodeCanceled: %+v", view.MessageDiagnostic)
		}
	})

	t.Run("本地配置读取或校验异常(!configOK)必须置断连", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			cfgFn func(call int) (config.Config, error)
		}{
			{
				name: "HeadPermissionDenied",
				cfgFn: func(call int) (config.Config, error) {
					if call <= 2 {
						return cfg, nil
					}
					return config.Config{}, model.NewError(model.CodePermissionDenied, "无权读取本地配置", nil)
				},
			},
			{
				name: "HeadInvalidConfig",
				cfgFn: func(call int) (config.Config, error) {
					if call <= 2 {
						return cfg, nil
					}
					return config.Config{Version: 999}, nil
				},
			},
			{
				name: "TailPermissionDenied",
				cfgFn: func(call int) (config.Config, error) {
					// Reconnect 调 2 次，HotReloadSync 首部第 3 次成功、尾部第 4 次失败。
					if call == 4 {
						return config.Config{}, model.NewError(model.CodePermissionDenied, "尾部配置不可读", nil)
					}
					return cfg, nil
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stub := &stubManagementClient{cfgFn: tc.cfgFn}
				svc := newConnectedStubService(t, stub)
				if err := svc.HotReloadSync(context.Background()); err == nil {
					t.Fatal("期望本地配置异常返回错误")
				}
				view := svc.Snapshot()
				if view.Connected || view.ConnectionDiagnostic == nil {
					t.Fatalf("%s 本地配置异常必须置断连并附 ConnectionDiagnostic: connected=%v connDiag=%+v", tc.name, view.Connected, view.ConnectionDiagnostic)
				}
			})
		}
	})

	t.Run("未取消ctx下遇CodeTimeout或CodeTransport或无故CodeCanceled必须置断连", func(t *testing.T) {
		for _, errCase := range []*model.Error{
			model.NewError(model.CodeTimeout, "内部超时", nil),
			model.NewError(model.CodeTransport, "传输断开", nil),
			model.NewError(model.CodeCanceled, "未取消上下文下的后台取消", nil),
		} {
			t.Run(string(errCase.Code), func(t *testing.T) {
				stub := &stubManagementClient{
					cfgFn: func(int) (config.Config, error) { return cfg, nil },
					enumerateFn: func(context.Context) ([]model.Device, error) {
						return nil, errCase
					},
				}
				// Reconnect 先正常枚举，之后切为故障枚举。
				var failEnum bool
				stub.enumerateFn = func(context.Context) ([]model.Device, error) {
					if failEnum {
						return nil, errCase
					}
					return []model.Device{{BackendID: "physical", Name: "左屏", Identity: model.IdentityHints{Manufacturer: "ABC", Serial: "one"}}}, nil
				}
				svc := newConnectedStubService(t, stub)
				failEnum = true
				if err := svc.HotReloadSync(context.Background()); err == nil {
					t.Fatal("期望失败")
				}
				view := svc.Snapshot()
				if view.Connected || view.ConnectionDiagnostic == nil {
					t.Fatalf("未取消 ctx 下 %s 必须置断连: connected=%v connDiag=%+v", errCase.Code, view.Connected, view.ConnectionDiagnostic)
				}
			})
		}
	})
}

func TestRunSwitchDeterministicRejectionVsCanceledAndTransport(t *testing.T) {
	cfg := validTestConfig(t)

	waitSwitchDone := func(t *testing.T, svc *Service, sub <-chan struct{}) View {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			view := svc.Snapshot()
			if !view.Busy {
				return view
			}
			select {
			case <-sub:
			case <-deadline:
				t.Fatal("等待 runSwitch 结束超时")
			}
		}
	}

	t.Run("确定性拒绝保持在线并写齐逐屏failed四元组与顶层诊断", func(t *testing.T) {
		rejectErr := &model.Error{Code: model.CodeBackendUnavailable, Message: "后台正在排空切换队列", Retryable: true}
		stub := &stubManagementClient{
			cfgFn: func(int) (config.Config, error) { return cfg, nil },
			switchFn: func(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
				return model.SwitchResult{}, rejectErr
			},
		}
		svc := newConnectedStubService(t, stub)
		sub, cancel := svc.SubscribeChanges()
		defer cancel()

		gen := svc.Snapshot().Generation
		if err := svc.BeginSwitch(Selection{Kind: "display", DisplayID: "left", TargetID: "work", Generation: gen}); err != nil {
			t.Fatalf("BeginSwitch 启动失败: %v", err)
		}
		view := waitSwitchDone(t, svc, sub)
		if !view.Connected || view.ConnectionDiagnostic != nil {
			t.Fatalf("确定性拒绝后必须保持 Connected=true 且无 ConnectionDiagnostic: connected=%v connDiag=%+v", view.Connected, view.ConnectionDiagnostic)
		}
		if len(view.Results) != 1 {
			t.Fatalf("期望 1 条逐屏结果，实际 %d", len(view.Results))
		}
		row := view.Results[0]
		if row.State != "failed" || row.Tone != "error" || row.Diagnostic == nil || row.Diagnostic.Code != model.CodeBackendUnavailable {
			t.Fatalf("逐屏四元组或诊断不符: %+v", row)
		}
		if view.MessageDiagnostic == nil || view.MessageDiagnostic.Code != model.CodeBackendUnavailable {
			t.Fatalf("顶层 MessageDiagnostic 应暴露 CodeBackendUnavailable（不得被 readback_notice 吞掉）: %+v", view.MessageDiagnostic)
		}
	})

	t.Run("取消或传输失败必须置断连且保留unknown状态", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{name: "ContextCanceled", err: context.Canceled},
			{name: "WireCodeCanceled", err: &model.Error{Code: model.CodeCanceled, Message: "切换已取消"}},
			{name: "CodeTransport", err: model.NewError(model.CodeTransport, "连接断开", nil)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stub := &stubManagementClient{
					cfgFn: func(int) (config.Config, error) { return cfg, nil },
					switchFn: func(context.Context, model.SwitchRequest) (model.SwitchResult, error) {
						return model.SwitchResult{}, tc.err
					},
				}
				svc := newConnectedStubService(t, stub)
				sub, cancel := svc.SubscribeChanges()
				defer cancel()

				gen := svc.Snapshot().Generation
				if err := svc.BeginSwitch(Selection{Kind: "display", DisplayID: "left", TargetID: "work", Generation: gen}); err != nil {
					t.Fatalf("BeginSwitch 启动失败: %v", err)
				}
				view := waitSwitchDone(t, svc, sub)
				if view.Connected || view.ConnectionDiagnostic == nil {
					t.Fatalf("%s 必须置断连并附 ConnectionDiagnostic: connected=%v connDiag=%+v", tc.name, view.Connected, view.ConnectionDiagnostic)
				}
				if len(view.Results) != 1 || view.Results[0].State != "unknown" {
					t.Fatalf("%s 下无法证明未发送，逐屏状态必须为 unknown: %+v", tc.name, view.Results)
				}
			})
		}
	})
}
