package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/ipc"
	"github.com/orzlee/displayKvm/internal/model"
)

type managementPendingWrite struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *managementPendingWrite) Write(data []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Write(data)
}

func TestManagementDrainWaitsForResponseAndRestoresAdmissionOnFailure(t *testing.T) {
	for _, mode := range []string{"delivered", "write-failed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			queue := &fakeQueue{}
			service, err := New(queue)
			if err != nil {
				t.Fatal(err)
			}
			if err := service.RegisterManagement(func(context.Context, model.ManagementRequest) (model.ManagementResponse, error) {
				return model.ManagementResponse{Generation: "run-test"}, nil
			}, nil); err != nil {
				t.Fatal(err)
			}
			service.life = context.Background()
			probe := model.Request{Version: model.ProtocolVersion, ID: "pending-probe", Token: strings.Repeat("A", 43), Operation: model.OperationManagementCapabilities}
			if response := service.handle(context.Background(), probe); response.Error != nil || !response.Accepted {
				t.Fatalf("同步处理失败: %+v", response)
			}
			if service.responses != 0 {
				t.Fatal("直接调用无callback泄漏响应计数")
			}
			server, peer := net.Pipe()
			defer peer.Close()
			writing, served := make(chan struct{}), make(chan struct{})
			life, stop := context.WithCancel(context.Background())
			defer stop()
			go func() {
				defer close(served)
				ipc.ServeConn(life, &managementPendingWrite{Conn: server, started: writing}, probe.Token, service.handle)
			}()
			_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
			data, _ := json.Marshal(probe)
			if err := ipc.WriteFrame(peer, data); err != nil {
				t.Fatal(err)
			}
			select {
			case <-writing:
			case <-time.After(3 * time.Second):
				t.Fatal("未进入阻塞写帧")
			}
			drainCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			drained := make(chan error, 1)
			go func() { drained <- service.Drain(drainCtx) }()
			// 仅等待可观测的准入状态，排空完成仍由真实帧通知决定。
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			deadline := time.NewTimer(3 * time.Second)
			defer deadline.Stop()
			for {
				service.mu.Lock()
				gated := service.draining
				service.mu.Unlock()
				if gated {
					break
				}
				select {
				case <-tick.C:
				case <-deadline.C:
					t.Fatal("排空门禁未建立")
				}
			}
			if response := service.handle(context.Background(), probe); response.Error != nil || !response.Accepted {
				t.Fatal("能力探测必须保持可用")
			}
			status := model.Request{Operation: model.OperationManagement, Management: &model.ManagementRequest{Action: model.ManagementCommitStatus, CommitID: "commit-run-test-a"}}
			if response := service.handle(context.Background(), status); response.Error != nil {
				t.Fatalf("同ID查询被门禁阻止: %v", response.Error)
			}
			request := model.SwitchRequest{ID: "gated-switch", TargetID: "work"}
			if response := service.handle(context.Background(), model.Request{Operation: model.OperationSwitch, Switch: &request}); response.Error == nil || response.Error.Code != model.CodeBackendUnavailable {
				t.Fatal("排空期新Switch没有明确拒绝")
			}
			if _, err := service.switchRequest(context.Background(), request); model.CodeOf(err) != model.CodeBackendUnavailable {
				t.Fatal("排空期自动化仍能新发硬件操作")
			}
			if queue.switches.Load() != 0 {
				t.Fatal("拒绝请求触及队列")
			}
			select {
			case err := <-drained:
				t.Fatalf("帧尚未读出就完成Drain: %v", err)
			default:
			}
			if mode == "cancelled" {
				cancel()
				select {
				case err := <-drained:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("排空取消结果: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("取消未解除等待")
				}
			}
			if mode == "write-failed" {
				peer.Close()
			} else {
				body, err := ipc.ReadFrame(peer)
				if err != nil {
					t.Fatal(err)
				}
				response, err := model.DecodeResponse(body)
				if err != nil || !response.Accepted || response.ID != probe.ID {
					t.Fatalf("最终应答不完整: %+v %v", response, err)
				}
			}
			if mode != "cancelled" {
				select {
				case err := <-drained:
					if (err == nil) != (mode == "delivered") {
						t.Fatalf("Drain未对应写帧结果: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("最终帧未释放Drain")
				}
			}
			select {
			case <-served:
			case <-time.After(3 * time.Second):
				t.Fatal("真实ServeConn未退出")
			}
			service.mu.Lock()
			pending, gated := service.responses, service.draining
			service.mu.Unlock()
			if pending != 0 || gated != (mode == "delivered") {
				t.Fatalf("计数或门禁泄漏: pending=%d gated=%v", pending, gated)
			}
			if mode != "delivered" {
				if _, err := service.switchRequest(context.Background(), request); err != nil || queue.switches.Load() != 1 || queue.closed.Load() {
					t.Fatalf("失败后旧队列未恢复: %v", err)
				}
			}
		})
	}
}

func TestManagementDaemonDispatchAndCapabilityProjection(t *testing.T) {
	queue := &fakeQueue{}
	service, err := New(queue)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	if err := service.RegisterManagement(func(_ context.Context, request model.ManagementRequest) (model.ManagementResponse, error) {
		calls.Add(1)
		return model.ManagementResponse{Generation: "run-real", Data: []byte(`{"action":"` + string(request.Action) + `"}`)}, nil
	}, func(caps []model.EventCapability) []model.EventCapability {
		// 回调不能持Daemon内部锁调用，否则这里的状态读取会死锁。
		service.mu.Lock()
		service.mu.Unlock() //nolint:staticcheck // SA2001: 验证回调未持 Daemon 内部锁
		for i := range caps {
			if caps[i].Kind == model.EventTimer {
				caps[i].Available = true
				caps[i].Reason = "实际装配日程"
			}
		}
		return caps
	}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	token := strings.Repeat("A", 43)
	go func() { done <- service.Run(ctx, listener, token) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("后台未结束")
		}
	}()
	endpoint := model.Endpoint{Version: model.EndpointVersion, ProtocolVersion: model.ProtocolVersion, Network: "tcp4", Address: listener.Addr().String(), Token: token, PID: 1, StartedAt: time.Now().UTC()}
	connection, err := client.NewWithTransport(endpoint, (&net.Dialer{}).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	response, err := connection.Management(context.Background(), model.ManagementRequest{Action: model.ManagementSnapshotAction})
	if err != nil || response.Generation != "run-real" || calls.Load() != 1 {
		t.Fatalf("真实协议未分派: %+v %v", response, err)
	}
	caps, err := connection.EventCapabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	available := false
	for _, capability := range caps {
		if capability.Kind == model.EventTimer {
			available = capability.Available
		}
	}
	if !available {
		t.Fatal("旧能力接口必须得到同一运行实例投影")
	}
	if queue.switches.Load() != 0 {
		t.Fatal("管理查询不能切换设备")
	}
	if err := service.RegisterManagement(nil, nil); err == nil {
		t.Fatal("运行中不得改管理入口")
	}
}

func TestRunEmbeddedLifecycleHandleDrainAndQueueClose(t *testing.T) {
	queue := &fakeQueue{}
	service, err := New(queue)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	if err := service.RegisterManagement(func(_ context.Context, request model.ManagementRequest) (model.ManagementResponse, error) {
		calls.Add(1)
		return model.ManagementResponse{Generation: "run-embedded", Data: []byte(`{"action":"` + string(request.Action) + `"}`)}, nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- service.RunEmbedded(ctx) }()
	select {
	case <-service.Ready():
	case err := <-done:
		t.Fatalf("RunEmbedded提前退出: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("RunEmbedded未就绪")
	}
	resp := service.Handle(context.Background(), model.Request{
		Version:    model.ProtocolVersion,
		ID:         "embedded-1",
		Operation:  model.OperationManagement,
		Management: &model.ManagementRequest{Action: model.ManagementSnapshotAction},
	})
	if resp.Error != nil || resp.Management == nil || resp.Management.Generation != "run-embedded" || calls.Load() != 1 {
		t.Fatalf("RunEmbedded Handle分发异常: %+v calls=%d", resp, calls.Load())
	}
	if err := service.Drain(context.Background()); err != nil {
		t.Fatalf("RunEmbedded Drain失败: %v", err)
	}
	if rejected := service.Handle(context.Background(), model.Request{
		Version:   model.ProtocolVersion,
		ID:        "embedded-2",
		Operation: model.OperationEnumerate,
	}); rejected.Error == nil || rejected.Error.Code != model.CodeBackendUnavailable {
		t.Fatalf("Drain后应拒绝新枚举请求: %+v", rejected)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunEmbedded退出结果=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunEmbedded未退出")
	}
	if !queue.closed.Load() {
		t.Fatal("RunEmbedded退出后必须关闭唯一Queue")
	}
}

type blockingSwitchQueue struct {
	entered chan struct{}
	release chan struct{}
	err     error
	once    sync.Once
}

func (q *blockingSwitchQueue) Switch(ctx context.Context, r model.SwitchRequest) (model.SwitchResult, error) {
	q.once.Do(func() { close(q.entered) })
	select {
	case <-q.release:
		return model.SwitchResult{RequestID: r.ID}, q.err
	case <-ctx.Done():
		return model.SwitchResult{}, ctx.Err()
	}
}
func (*blockingSwitchQueue) Enumerate(context.Context) ([]model.Device, error) { return nil, nil }
func (*blockingSwitchQueue) Close() error                                      { return nil }

func TestDrainWaitsForAutomationSwitchWithoutPollutingDrainErr(t *testing.T) {
	queue := &blockingSwitchQueue{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		err:     errors.New("business ddc write failed"),
	}
	service, err := New(queue)
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	service.life = context.Background()
	service.mu.Unlock()

	switchDone := make(chan error, 1)
	go func() {
		_, err := service.switchRequest(context.Background(), model.SwitchRequest{ID: "auto-sw", TargetID: "desk"})
		switchDone <- err
	}()
	select {
	case <-queue.entered:
	case <-time.After(time.Second):
		t.Fatal("自动化切换未进入队列")
	}

	drained := make(chan error, 1)
	go func() { drained <- service.Drain(context.Background()) }()

	deadline := time.After(time.Second)
	for {
		service.mu.Lock()
		draining := service.draining
		inFlight := service.automationInFlight
		service.mu.Unlock()
		if draining && inFlight == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("Drain 门禁或 automationInFlight 未建立: draining=%v inFlight=%d", draining, inFlight)
		case <-time.After(time.Millisecond):
		}
	}

	// Drain must not finish while automation switch is still in flight.
	select {
	case err := <-drained:
		t.Fatalf("在途自动化切换尚未结束就完成 Drain: %v", err)
	default:
	}

	// ManagementTrialStop exemption stays strictly tied to d.responses > 0 (not automationInFlight).
	stopReq := model.Request{
		Operation: model.OperationManagement,
		Management: &model.ManagementRequest{
			Action:             model.ManagementTrialStop,
			ExpectedGeneration: "gen-1",
			SessionID:          "sess-1",
		},
	}
	if resp := service.handle(context.Background(), stopReq); resp.Error == nil || resp.Error.Code != model.CodeBackendUnavailable {
		t.Fatalf("d.responses==0 时 ManagementTrialStop 不应获豁免: %+v", resp)
	}

	// Release business error; Drain must succeed with nil (business error must NOT pollute d.drain.err).
	close(queue.release)
	if err := <-switchDone; err == nil {
		t.Fatal("switchRequest 应保留业务错误")
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("自动化业务错误污染了 Drain 结果: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("自动化切换结束后 Drain 未释放")
	}
	service.mu.Lock()
	inFlight, gated := service.automationInFlight, service.draining
	service.mu.Unlock()
	if inFlight != 0 || !gated {
		t.Fatalf("排空后状态异常: inFlight=%d gated=%v", inFlight, gated)
	}
}

func TestDrainResponseAndAutomationFinishConcurrentlyWithoutDoubleClose(t *testing.T) {
	queue := &blockingSwitchQueue{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	service, err := New(queue)
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	service.life = context.Background()
	service.responses = 1
	service.mu.Unlock()

	switchDone := make(chan struct{})
	go func() {
		defer close(switchDone)
		_, _ = service.switchRequest(context.Background(), model.SwitchRequest{ID: "auto-race", TargetID: "desk"})
	}()
	<-queue.entered

	drained := make(chan error, 1)
	go func() { drained <- service.Drain(context.Background()) }()
	deadline := time.After(time.Second)
	for {
		service.mu.Lock()
		ready := service.drain != nil
		service.mu.Unlock()
		if ready {
			break
		}
		select {
		case <-deadline:
			t.Fatal("Drain 未建立")
		case <-time.After(time.Millisecond):
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		service.responseComplete(nil)
	}()
	go func() {
		defer wg.Done()
		close(queue.release)
		<-switchDone
	}()
	wg.Wait()

	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("并发完成应无错释放 Drain: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("并发完成后 Drain 未释放")
	}
}

func TestHandleAndEmitPayloadValidationGuards(t *testing.T) {
	service, err := New(&fakeQueue{})
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	service.life = context.Background()
	service.input = make(chan model.Event, 4)
	service.consumers = 1
	service.mu.Unlock()

	sw := model.SwitchRequest{ID: "sw-1", TargetID: "desk"}
	mgmt := model.ManagementRequest{Action: model.ManagementSnapshotAction}
	ev := model.Event{ID: "ev-1", Kind: model.EventCustom, Source: "cli", Name: "desk", ObservedAt: time.Now()}

	invalidCases := []struct {
		name string
		req  model.Request
		code model.ErrorCode
	}{
		{"switch nil", model.Request{Operation: model.OperationSwitch}, model.CodeInvalidRequest},
		{"switch with event", model.Request{Operation: model.OperationSwitch, Switch: &sw, Event: &ev}, model.CodeInvalidRequest},
		{"switch with management", model.Request{Operation: model.OperationSwitch, Switch: &sw, Management: &mgmt}, model.CodeInvalidRequest},
		{"switch id mismatch", model.Request{ID: "other", Operation: model.OperationSwitch, Switch: &sw}, model.CodeInvalidRequest},
		{"management nil", model.Request{Operation: model.OperationManagement}, model.CodeInvalidRequest},
		{"management with switch", model.Request{Operation: model.OperationManagement, Management: &mgmt, Switch: &sw}, model.CodeInvalidRequest},
		{"emit nil", model.Request{Operation: model.OperationEmitEvent}, model.CodeInvalidRequest},
		{"emit with switch", model.Request{Operation: model.OperationEmitEvent, Event: &ev, Switch: &sw}, model.CodeInvalidRequest},
		{"enumerate with switch", model.Request{Operation: model.OperationEnumerate, Switch: &sw}, model.CodeInvalidRequest},
		{"event caps with event", model.Request{Operation: model.OperationEventCapabilities, Event: &ev}, model.CodeInvalidRequest},
		{"mgmt caps with mgmt", model.Request{Operation: model.OperationManagementCapabilities, Management: &mgmt}, model.CodeInvalidRequest},
		{"unknown op", model.Request{Operation: model.Operation("bogus")}, model.CodeUnsupportedOperation},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := service.handle(context.Background(), tc.req)
			if resp.Error == nil || resp.Error.Code != tc.code {
				t.Fatalf("%s: 预期错误码 %s, 实际=%+v", tc.name, tc.code, resp)
			}
		})
	}

	// Non-custom event and malformed custom event are rejected by emit when consumers > 0.
	usbEv := model.Event{ID: "u-1", Kind: model.EventUSBAdded, Source: "cli", ObservedAt: time.Now(), USB: &model.USBDevice{VendorID: 1}}
	if err := service.emit(context.Background(), usbEv); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("有消费者时 emit 非 custom 应被拒绝: %v", err)
	}
	if err := service.emit(context.Background(), model.Event{Kind: model.EventCustom}); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("有消费者时 emit 非法 custom 应被拒绝: %v", err)
	}
	if err := service.emit(context.Background(), ev); err != nil {
		t.Fatalf("合法 custom 事件应被接受: %v", err)
	}

	// Omitting Version/Token on handle remains compatible with existing unit tests.
	if resp := service.handle(context.Background(), model.Request{Operation: model.OperationSwitch, Switch: &sw}); resp.Error != nil || resp.SwitchResult == nil {
		t.Fatalf("省略 Version/Token 的合法 Switch 应兼容通过: %+v", resp)
	}
}
