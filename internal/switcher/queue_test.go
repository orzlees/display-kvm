package switcher

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/config"
	"github.com/orzlee/displayKvm/internal/model"
)

type recordedWrite struct {
	device model.Device
	scheme model.InputScheme
}

// 每次枚举都使旧引用失效，模拟Windows后端的代次约束；仅断言SetInput互斥
// 无法发现诊断枚举在发送期间破坏当前引用的问题，因此所有后端入口都计入并发检查。
type fakeBackend struct {
	mu         sync.Mutex
	generation int
	active     int
	concurrent bool
	stale      bool
	writes     []recordedWrite
	reads      map[string]int
	readHook   func(context.Context, model.Device, model.InputScheme, int) (model.InputObservation, error)
	writeHook  func(context.Context, model.Device, model.InputScheme) (model.WriteReceipt, error)
	capsHook   func(model.Device) (model.DeviceCapabilities, error)
	enumHook   func(context.Context, int) error
}

func (f *fakeBackend) Name() string { return "fake" }

func (f *fakeBackend) enter(device *model.Device) (func(), error) {
	f.mu.Lock()
	f.active++
	f.concurrent = f.concurrent || f.active > 1
	var err error
	if device != nil && device.BackendID != fmt.Sprintf("%d:%s", f.generation, device.Identity.Path) {
		f.stale = true
		err = model.NewError(model.CodeNotFound, "设备引用已过期", nil)
	}
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}, err
}

func (f *fakeBackend) Enumerate(ctx context.Context) ([]model.Device, error) {
	leave, _ := f.enter(nil)
	defer leave()
	f.mu.Lock()
	f.generation++
	generation, hook := f.generation, f.enumHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, generation); err != nil {
			return nil, err
		}
	}
	devices := make([]model.Device, 0, 2)
	for _, name := range []string{"left", "right"} {
		devices = append(devices, model.Device{
			BackendID: fmt.Sprintf("%d:/%s", generation, name),
			Identity:  model.IdentityHints{Manufacturer: "m", ProductCode: "p", Serial: name, Path: "/" + name},
		})
	}
	return devices, nil
}

func (f *fakeBackend) Capabilities(ctx context.Context, device model.Device) (model.DeviceCapabilities, error) {
	leave, err := f.enter(&device)
	defer leave()
	if err != nil {
		return model.DeviceCapabilities{}, err
	}
	if f.capsHook != nil {
		return f.capsHook(device)
	}
	return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP}, CanReadInput: true}, nil
}

func (f *fakeBackend) ReadInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.InputObservation, error) {
	leave, err := f.enter(&device)
	defer leave()
	if err != nil {
		return model.InputObservation{}, err
	}
	f.mu.Lock()
	if f.reads == nil {
		f.reads = make(map[string]int)
	}
	f.reads[device.Identity.Path]++
	call := f.reads[device.Identity.Path]
	f.mu.Unlock()
	if f.readHook != nil {
		return f.readHook(ctx, device, scheme, call)
	}
	value := scheme.Value
	return model.InputObservation{Value: &value, ObservedAt: time.Now()}, nil
}

func (f *fakeBackend) SetInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.WriteReceipt, error) {
	leave, err := f.enter(&device)
	defer leave()
	if err != nil {
		return model.WriteReceipt{}, err
	}
	f.mu.Lock()
	f.writes = append(f.writes, recordedWrite{device, scheme})
	f.mu.Unlock()
	if f.writeHook != nil {
		return f.writeHook(ctx, device, scheme)
	}
	return model.WriteReceipt{SentAt: time.Now()}, nil
}

func switchConfig() config.Config {
	return config.Config{
		Version: config.CurrentVersion,
		Displays: []model.Display{
			{ID: "left", Identity: model.IdentityHints{Serial: "left"}, Binding: &model.Binding{Path: "/left"}},
			{ID: "right", Identity: model.IdentityHints{Serial: "right"}, Binding: &model.Binding{Path: "/right"}},
		},
		InputSchemes: []model.InputScheme{
			{ID: "left-port", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17},
			{ID: "right-port", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 22},
		},
		Targets: []model.Target{{ID: "work", Inputs: []model.TargetInput{{DisplayID: "left", SchemeID: "left-port"}, {DisplayID: "right", SchemeID: "right-port"}}}},
		Groups:  []model.Group{{ID: "desk", DisplayIDs: []model.DisplayID{"left", "right"}}},
	}
}

func newTestQueue(t *testing.T, f *fakeBackend, cfg config.Config) *Queue {
	t.Helper()
	q, err := New(f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.Close() })
	return q
}

func onlyLeft(id model.RequestID) model.SwitchRequest {
	return model.SwitchRequest{ID: id, TargetID: "work", DisplayIDs: []model.DisplayID{"left"}}
}

func checkedSwitch(t *testing.T, q *Queue, req model.SwitchRequest) model.SwitchResult {
	t.Helper()
	result, err := q.Switch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("结果不满足公共契约: %v", err)
	}
	return result
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(2 * time.Second):
		t.Fatal("等待队列清理或结果超时")
		var zero T
		return zero
	}
}

func writeCount(f *fakeBackend) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

func awaitQueued(t *testing.T, q *Queue, count int) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		q.mu.Lock()
		pending := len(q.jobs)
		q.mu.Unlock()
		if pending >= count {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("诊断操作未全部进入共享队列")
		}
	}
}

func TestMappingSnapshotAndCachedResultIsolation(t *testing.T) {
	f := &fakeBackend{}
	cfg := switchConfig()
	q := newTestQueue(t, f, cfg)
	// 构造后编辑原切片及嵌套指针，不能改变队列已接收的配置快照。
	cfg.Displays[0].Binding.Path = "/wrong"
	cfg.Targets[0].Inputs[0].SchemeID = "right-port"
	cfg.Groups[0].DisplayIDs[0] = "right"
	cfg.InputSchemes[0].Value = 99
	req := model.SwitchRequest{ID: "mapping", TargetID: "work", GroupID: "desk"}
	result := checkedSwitch(t, q, req)
	if len(result.Displays) != 2 || result.Displays[0].DisplayID != "left" || result.Displays[1].DisplayID != "right" {
		t.Fatalf("分组顺序或逐屏集合错误: %+v", result)
	}
	for i, value := range []uint16{17, 22} {
		if result.Displays[i].DesiredValue != value || result.Displays[i].State != model.StateConfirmed || f.writes[i].scheme.Value != value {
			t.Fatalf("未使用各屏独立映射: %+v", result.Displays[i])
		}
	}
	*result.Displays[0].Observation.Value = 999
	*result.Displays[0].SentAt = time.Time{}
	cached := checkedSwitch(t, q, req)
	if cached.Displays[0].State != model.StateConfirmed || *cached.Displays[0].Observation.Value != 17 || writeCount(f) != 2 {
		t.Fatal("返回值污染去重缓存或相同ID重复写入")
	}
}

func TestPreflightRejectsEntireSelectionBeforeWrite(t *testing.T) {
	t.Run("missing_mapping", func(t *testing.T) {
		f := &fakeBackend{}
		cfg := switchConfig()
		cfg.Targets[0].Inputs = cfg.Targets[0].Inputs[:1]
		q := newTestQueue(t, f, cfg)
		_, err := q.Switch(context.Background(), model.SwitchRequest{ID: "missing", TargetID: "work", GroupID: "desk"})
		if model.CodeOf(err) != model.CodeInvalidRequest || writeCount(f) != 0 {
			t.Fatalf("缺映射未整请求拒绝: %v", err)
		}
	})
	t.Run("ambiguous_identity", func(t *testing.T) {
		f := &fakeBackend{}
		cfg := switchConfig()
		cfg.Displays[1].Binding = nil
		cfg.Displays[1].Identity = model.IdentityHints{}
		q := newTestQueue(t, f, cfg)
		result := checkedSwitch(t, q, model.SwitchRequest{ID: "ambiguous", TargetID: "work"})
		if result.Error == nil || result.Error.Code != model.CodeIdentityAmbiguous || len(result.Displays) != 2 || writeCount(f) != 0 {
			t.Fatalf("歧义未阻止整请求: %+v", result)
		}
		for _, display := range result.Displays {
			if display.State != model.StateFailed || display.SentAt != nil {
				t.Fatal("身份拒绝被伪装成发送")
			}
		}
	})
}

func TestPartialFailureAndUncertainSubmission(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprint(uncertain), func(t *testing.T) {
			f := &fakeBackend{}
			if uncertain {
				f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
					if d.Identity.Path == "/right" {
						err := model.NewError(model.CodeTransport, "提交后连接中断", nil)
						err.Retryable = true
						return model.WriteReceipt{SentAt: time.Now()}, err
					}
					return model.WriteReceipt{SentAt: time.Now()}, nil
				}
			} else {
				f.capsHook = func(d model.Device) (model.DeviceCapabilities, error) {
					if d.Identity.Path == "/right" {
						return model.DeviceCapabilities{}, model.NewError(model.CodePermissionDenied, "明确在写入前拒绝", nil)
					}
					return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP}, CanReadInput: true}, nil
				}
			}
			q := newTestQueue(t, f, switchConfig())
			result := checkedSwitch(t, q, model.SwitchRequest{ID: "partial", TargetID: "work"})
			if result.Error != nil || result.Displays[0].State != model.StateConfirmed {
				t.Fatalf("其他屏成功证据丢失: %+v", result)
			}
			want, count := model.StateFailed, 1
			if uncertain {
				want, count = model.StateUnknown, 2
			}
			if result.Displays[1].State != want || result.Displays[1].SentAt != nil || writeCount(f) != count {
				t.Fatalf("失败被误判或执行重发/回滚: %+v", result)
			}
		})
	}
}

func TestLostChannelRetainsOldObservationAndBoundsReadRetries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      model.ErrorCode
		retryable bool
		wantState model.ExecutionState
		wantReads int
	}{
		{"unreachable", model.CodeUnreachable, true, model.StateSent, 4},
		{"unsupported_readback", model.CodeUnsupportedOperation, false, model.StateSent, 2},
		{"transport_error", model.CodeTransport, true, model.StateUnknown, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBackend{}
			oldTime := time.Now().Add(-time.Minute)
			f.readHook = func(ctx context.Context, d model.Device, s model.InputScheme, call int) (model.InputObservation, error) {
				if call == 1 {
					value := uint16(3)
					return model.InputObservation{Value: &value, ObservedAt: oldTime}, nil
				}
				err := model.NewError(tc.code, "写后读回失败", nil)
				err.Retryable = tc.retryable
				return model.InputObservation{}, err
			}
			q := newTestQueue(t, f, switchConfig())
			result := checkedSwitch(t, q, onlyLeft(model.RequestID("lost-"+tc.name)))
			d := result.Displays[0]
			if d.State != tc.wantState || d.SentAt == nil || d.Observation == nil || *d.Observation.Value != 3 || !d.Observation.ObservedAt.Equal(oldTime) {
				t.Fatalf("写后读回状态或历史事实不符: %+v", d)
			}
			if tc.wantState == model.StateSent && d.Error != nil {
				t.Fatalf("StateSent 不应附带错误: %+v", d)
			}
			if tc.wantState == model.StateUnknown && (d.Error == nil || d.Error.Code != tc.code) {
				t.Fatalf("未知传输异常应保留错误码: %+v", d)
			}
			if f.reads["/left"] != tc.wantReads || writeCount(f) != 1 {
				t.Fatalf("读重试次数不符或发生额外写入: reads=%d want=%d writes=%d", f.reads["/left"], tc.wantReads, writeCount(f))
			}
		})
	}
}

func TestConfirmationRequiresFreshMatchingObservation(t *testing.T) {
	for _, mode := range []string{"stale", "different", "no_read", "zero_receipt", "read_timeout"} {
		t.Run(mode, func(t *testing.T) {
			f := &fakeBackend{}
			switch mode {
			case "no_read":
				f.capsHook = func(model.Device) (model.DeviceCapabilities, error) {
					return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP}}, nil
				}
			case "zero_receipt":
				f.writeHook = func(context.Context, model.Device, model.InputScheme) (model.WriteReceipt, error) {
					return model.WriteReceipt{}, nil
				}
			case "read_timeout":
				f.readHook = func(ctx context.Context, d model.Device, s model.InputScheme, call int) (model.InputObservation, error) {
					if call == 1 {
						value := uint16(5)
						return model.InputObservation{Value: &value, ObservedAt: time.Now().Add(-time.Minute)}, nil
					}
					return model.InputObservation{}, context.DeadlineExceeded
				}
			default:
				f.readHook = func(ctx context.Context, d model.Device, s model.InputScheme, call int) (model.InputObservation, error) {
					value, observed := s.Value, time.Now()
					if mode == "stale" {
						observed = observed.Add(-time.Hour)
					} else {
						value++
					}
					return model.InputObservation{Value: &value, ObservedAt: observed}, nil
				}
			}
			q := newTestQueue(t, f, switchConfig())
			result := checkedSwitch(t, q, onlyLeft(model.RequestID(mode)))
			d := result.Displays[0]
			if mode == "no_read" {
				if d.State != model.StateSent || d.Error != nil || d.SentAt == nil || writeCount(f) != 1 {
					t.Fatalf("不支持读回且获有效写回执应为 StateSent: %+v", result)
				}
				return
			}
			if d.State != model.StateUnknown || d.Error == nil || writeCount(f) != 1 {
				t.Fatalf("不足证据被确认或重发: %+v", result)
			}
			if mode == "zero_receipt" && d.SentAt != nil {
				t.Fatal("零回执被补造发送证据")
			}
		})
	}
}

func TestInFlightDedupAndIndependentWaiterCancellation(t *testing.T) {
	f := &fakeBackend{}
	started, release := make(chan struct{}, 1), make(chan struct{})
	f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
		started <- struct{}{}
		select {
		case <-release:
			return model.WriteReceipt{SentAt: time.Now()}, nil
		case <-ctx.Done():
			return model.WriteReceipt{}, ctx.Err()
		}
	}
	q := newTestQueue(t, f, switchConfig())
	req := onlyLeft("shared")
	owner := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(context.Background(), req)
		owner <- r
	}()
	await(t, started)
	different := req
	different.DisplayIDs = []model.DisplayID{"right"}
	if _, err := q.Switch(context.Background(), different); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("相同ID不同内容未拒绝: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := q.Switch(waitCtx, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("在途重复等待者应共享执行并独立结束等待: %v", err)
	}
	other := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(context.Background(), req)
		other <- r
	}()
	close(release)
	for _, ch := range []chan model.SwitchResult{owner, other} {
		if r := await(t, ch); len(r.Displays) != 1 || r.Displays[0].State != model.StateConfirmed {
			t.Fatalf("重复等待者取消影响原请求: %+v", r)
		}
	}
	if writeCount(f) != 1 {
		t.Fatal("在途相同请求重复发送")
	}
}

func TestQueueBudgetExpiresWithoutWaitingForActiveWrite(t *testing.T) {
	f := &fakeBackend{}
	started, release := make(chan struct{}, 1), make(chan struct{})
	f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return model.WriteReceipt{}, ctx.Err()
		case <-release:
			return model.WriteReceipt{SentAt: time.Now()}, nil
		}
	}
	q := newTestQueue(t, f, switchConfig())
	active := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(context.Background(), onlyLeft("active"))
		active <- r
	}()
	await(t, started)
	queued := onlyLeft("queued")
	queued.TimeoutMillis = 50
	expired := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(context.Background(), queued)
		expired <- r
	}()
	r := await(t, expired)
	if r.Error == nil || r.Error.Code != model.CodeTimeout || len(r.Displays) != 1 || r.Displays[0].State != model.StateFailed || writeCount(f) != 1 {
		t.Fatalf("排队预算被刷新或取消后发送: %+v", r)
	}
	close(release)
	await(t, active)
	checkedSwitch(t, q, queued)
	if writeCount(f) != 1 {
		t.Fatal("缓存中的超时请求被重新发送")
	}
}

func TestOwnerCancellationPreservesPartialResultsAndCloseCleansUp(t *testing.T) {
	f := &fakeBackend{}
	started := make(chan struct{}, 1)
	f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
		started <- struct{}{}
		<-ctx.Done()
		return model.WriteReceipt{}, ctx.Err()
	}
	q := newTestQueue(t, f, switchConfig())
	results := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(context.Background(), model.SwitchRequest{ID: "closing", TargetID: "work"})
		results <- r
	}()
	await(t, started)
	closed := make(chan error, 1)
	go func() { closed <- q.Close() }()
	if err := await(t, closed); err != nil {
		t.Fatal(err)
	}
	r := await(t, results)
	if err := r.Validate(); err != nil || len(r.Displays) != 2 || r.Displays[0].State != model.StateUnknown || r.Displays[1].State != model.StateFailed || writeCount(f) != 1 {
		t.Fatalf("取消后丢失逐屏依据或继续发送: %+v, %v", r, err)
	}
	if _, err := q.Enumerate(context.Background()); model.CodeOf(err) != model.CodeBackendUnavailable {
		t.Fatalf("关闭后仍允许访问后端: %v", err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCallerCancellationStopsUnsentDisplays(t *testing.T) {
	f := &fakeBackend{}
	started := make(chan struct{}, 1)
	f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
		started <- struct{}{}
		<-ctx.Done()
		return model.WriteReceipt{}, ctx.Err()
	}
	q := newTestQueue(t, f, switchConfig())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan model.SwitchResult, 1)
	go func() {
		r, _ := q.Switch(ctx, model.SwitchRequest{ID: "caller-cancel", TargetID: "work"})
		results <- r
	}()
	await(t, started)
	cancel()
	r := await(t, results)
	if err := r.Validate(); err != nil || len(r.Displays) != 2 || r.Displays[0].State != model.StateUnknown || r.Displays[1].State != model.StateFailed || writeCount(f) != 1 {
		t.Fatalf("调用者取消后继续发送或丢失部分结果: %+v, %v", r, err)
	}
	if r.Error == nil || !errors.Is(r.Error, context.Canceled) || !errors.Is(r.Displays[0].Error, context.Canceled) {
		t.Fatal("逐屏取消未保留context根因")
	}
}

func TestSafeReadRetriesAndPreservesObservationOnError(t *testing.T) {
	f := &fakeBackend{}
	f.enumHook = func(ctx context.Context, generation int) error {
		if generation == 1 {
			err := model.NewError(model.CodeTransport, "枚举暂时失败", nil)
			err.Retryable = true
			return err
		}
		return nil
	}
	observedAt := time.Now()
	f.readHook = func(ctx context.Context, d model.Device, s model.InputScheme, call int) (model.InputObservation, error) {
		err := model.NewError(model.CodeTransport, "读回后清理失败", nil)
		err.Retryable = true
		if call == 1 {
			value := uint16(7)
			return model.InputObservation{Value: &value, ObservedAt: observedAt}, err
		}
		return model.InputObservation{}, err
	}
	q := newTestQueue(t, f, switchConfig())
	observation, err := q.ReadInput(context.Background(), "left", switchConfig().InputSchemes[0])
	if model.CodeOf(err) != model.CodeTransport || observation.Value == nil || *observation.Value != 7 || !observation.ObservedAt.Equal(observedAt) || f.generation != 2 || f.reads["/left"] != 3 || writeCount(f) != 0 {
		t.Fatalf("安全重试丢失观测或越界: %+v, %v", observation, err)
	}
}

func TestDiagnosticsAndConcurrentSwitchesShareOneOwner(t *testing.T) {
	f := &fakeBackend{}
	started, release := make(chan struct{}, 1), make(chan struct{})
	var first sync.Once
	f.writeHook = func(ctx context.Context, d model.Device, s model.InputScheme) (model.WriteReceipt, error) {
		blocked := false
		first.Do(func() {
			blocked = true
			started <- struct{}{}
		})
		if blocked {
			select {
			case <-ctx.Done():
				return model.WriteReceipt{}, ctx.Err()
			case <-release:
			}
		}
		return model.WriteReceipt{SentAt: time.Now()}, nil
	}
	q := newTestQueue(t, f, switchConfig())
	finished := make(chan error, 24)
	go func() {
		_, err := q.Switch(context.Background(), onlyLeft("first"))
		finished <- err
	}()
	await(t, started)
	go func() {
		_, err := q.Enumerate(context.Background())
		finished <- err
	}()
	go func() {
		_, err := q.Capabilities(context.Background(), "right")
		finished <- err
	}()
	go func() {
		_, err := q.ReadInput(context.Background(), "right", switchConfig().InputSchemes[1])
		finished <- err
	}()
	for i := 0; i < 20; i++ {
		go func(i int) {
			_, err := q.Switch(context.Background(), onlyLeft(model.RequestID(fmt.Sprintf("parallel-%d", i))))
			finished <- err
		}(i)
	}
	awaitQueued(t, q, 23)
	close(release)
	for i := 0; i < 24; i++ {
		if err := await(t, finished); err != nil {
			t.Fatal(err)
		}
	}
	if f.concurrent || f.stale || writeCount(f) != 21 {
		t.Fatalf("诊断与写入争用或使用旧引用: concurrent=%v stale=%v writes=%d", f.concurrent, f.stale, writeCount(f))
	}
}

func TestLogicalReadsResolveAgainstCompleteConfiguration(t *testing.T) {
	f := &fakeBackend{}
	cfg := switchConfig()
	for i := range cfg.Displays {
		cfg.Displays[i].Binding = nil
		cfg.Displays[i].Identity = model.IdentityHints{Manufacturer: "m", ProductCode: "p", Serial: "left", Path: "/left"}
	}
	q := newTestQueue(t, f, cfg)
	if _, err := q.ReadInput(context.Background(), "left", cfg.InputSchemes[0]); model.CodeOf(err) != model.CodeIdentityAmbiguous {
		t.Fatalf("只解析所选屏忽略全配置身份竞争: %v", err)
	}
	if len(f.reads) != 0 || writeCount(f) != 0 {
		t.Fatal("歧义读取触及目标设备")
	}
}

func TestDedupCapacityRejectsWithoutEvictingLiveResults(t *testing.T) {
	f := &fakeBackend{}
	q := newTestQueue(t, f, switchConfig())
	for i := 0; i < 256; i++ {
		checkedSwitch(t, q, onlyLeft(model.RequestID(fmt.Sprintf("cache-%d", i))))
	}
	if _, err := q.Switch(context.Background(), onlyLeft("overflow")); model.CodeOf(err) != model.CodeBackendUnavailable {
		t.Fatalf("缓存无界增长或提前逐出有效记录: %v", err)
	}
	checkedSwitch(t, q, onlyLeft("cache-0"))
	if writeCount(f) != 256 {
		t.Fatal("容量耗尽后重复执行已有ID")
	}
}

type recordedVCPWrite struct {
	device model.Device
	code   uint8
	value  uint16
}

type fakeVCPBackend struct {
	*fakeBackend
	vcpGetHook func(context.Context, model.Device, uint8, int) (model.VCPObservation, error)
	vcpSetHook func(context.Context, model.Device, uint8, uint16) error
	vcpReads   int
	vcpWrites  []recordedVCPWrite
}

func (f *fakeVCPBackend) GetVCP(ctx context.Context, device model.Device, code uint8) (model.VCPObservation, error) {
	leave, err := f.enter(&device)
	defer leave()
	if err != nil {
		return model.VCPObservation{}, err
	}
	f.mu.Lock()
	f.vcpReads++
	attempt := f.vcpReads
	f.mu.Unlock()
	if f.vcpGetHook != nil {
		return f.vcpGetHook(ctx, device, code, attempt)
	}
	maxVal := uint16(100)
	return model.VCPObservation{Code: code, Value: 0, MaxValue: &maxVal, ObservedAt: time.Now()}, nil
}

func (f *fakeVCPBackend) SetVCP(ctx context.Context, device model.Device, code uint8, value uint16) error {
	leave, err := f.enter(&device)
	defer leave()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.vcpWrites = append(f.vcpWrites, recordedVCPWrite{device: device, code: code, value: value})
	f.mu.Unlock()
	if f.vcpSetHook != nil {
		return f.vcpSetHook(ctx, device, code, value)
	}
	return nil
}

func TestQueueVCPRejectsBackendWithoutVCPController(t *testing.T) {
	f := &fakeBackend{}
	q := newTestQueue(t, f, switchConfig())
	if _, err := q.ReadVCP(context.Background(), model.VCPReadRequest{DisplayID: "left", Code: model.VCPBrightness}); model.CodeOf(err) != model.CodeUnsupportedOperation {
		t.Fatalf("未实现VCPController的后端ReadVCP应返回unsupported_operation：%v", err)
	}
	if _, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 0}); model.CodeOf(err) != model.CodeUnsupportedOperation {
		t.Fatalf("未实现VCPController的后端SetVCP应返回unsupported_operation：%v", err)
	}
	if f.generation != 0 {
		t.Fatalf("不支持VCP的后端不应触发枚举：generation=%d", f.generation)
	}
}

func newVCPTestQueue(t *testing.T, f *fakeVCPBackend, cfg config.Config) *Queue {
	t.Helper()
	q, err := New(f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.Close() })
	return q
}

func TestQueueVCPReadWriteValidationRetryAndZeroValue(t *testing.T) {
	base := &fakeBackend{}
	f := &fakeVCPBackend{fakeBackend: base}
	q := newVCPTestQueue(t, f, switchConfig())

	// 非法请求与未知显示器校验
	if _, err := q.ReadVCP(context.Background(), model.VCPReadRequest{DisplayID: "left", Code: 0}); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("Code==0应拒绝：%v", err)
	}
	if _, err := q.ReadVCP(context.Background(), model.VCPReadRequest{DisplayID: "missing", Code: model.VCPBrightness}); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("未配置显示器应返回not_found：%v", err)
	}
	if _, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "missing", Code: model.VCPBrightness, Value: 0}); model.CodeOf(err) != model.CodeNotFound {
		t.Fatalf("未配置显示器写入应返回not_found：%v", err)
	}

	// ReadVCP支持0值与可重试读错误
	f.vcpGetHook = func(_ context.Context, _ model.Device, code uint8, attempt int) (model.VCPObservation, error) {
		if attempt == 1 {
			err := model.NewError(model.CodeUnreachable, "瞬时不可达", nil)
			err.Retryable = true
			return model.VCPObservation{}, err
		}
		maxVal := uint16(100)
		return model.VCPObservation{Code: code, Value: 0, MaxValue: &maxVal, ObservedAt: time.Now()}, nil
	}
	readRes, err := q.ReadVCP(context.Background(), model.VCPReadRequest{DisplayID: "left", Code: model.VCPBrightness})
	if err != nil || readRes.DisplayID != "left" || readRes.Code != model.VCPBrightness || readRes.Observation == nil || readRes.Observation.Value != 0 || readRes.Observation.MaxValue == nil || *readRes.Observation.MaxValue != 100 {
		t.Fatalf("ReadVCP结果异常：%+v err=%v", readRes, err)
	}
	if f.vcpReads != 2 {
		t.Fatalf("可重试读错误应重试一次后成功，实际读取次数=%d", f.vcpReads)
	}

	// SetVCP允许0值且返回SentAt与Value
	setRes, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPVolume, Value: 0})
	if err != nil || setRes.DisplayID != "left" || setRes.Code != model.VCPVolume || setRes.Value == nil || *setRes.Value != 0 || setRes.SentAt == nil || setRes.SentAt.IsZero() {
		t.Fatalf("SetVCP(0)结果异常：%+v err=%v", setRes, err)
	}
	if len(f.vcpWrites) != 1 || f.vcpWrites[0].code != model.VCPVolume || f.vcpWrites[0].value != 0 || f.vcpWrites[0].device.Identity.Path != "/left" {
		t.Fatalf("SetVCP未按resolveDevice写入目标设备：%+v", f.vcpWrites)
	}

	// SetVCP绝不自动重试可重试传输错误
	f.vcpSetHook = func(context.Context, model.Device, uint8, uint16) error {
		err := model.NewError(model.CodeTransport, "写超时", nil)
		err.Retryable = true
		return err
	}
	if _, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPContrast, Value: 50}); model.CodeOf(err) != model.CodeTransport {
		t.Fatalf("SetVCP错误应原样返回：%v", err)
	}
	if len(f.vcpWrites) != 2 {
		t.Fatalf("SetVCP禁止自动重试，期望仅执行1次写入，总写入=%d", len(f.vcpWrites))
	}
}

func TestQueueVCPSerializesWithSwitchAndEnumerate(t *testing.T) {
	base := &fakeBackend{}
	f := &fakeVCPBackend{fakeBackend: base}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	base.writeHook = func(ctx context.Context, _ model.Device, _ model.InputScheme) (model.WriteReceipt, error) {
		blocked := false
		once.Do(func() {
			blocked = true
			close(started)
		})
		if blocked {
			select {
			case <-ctx.Done():
				return model.WriteReceipt{}, ctx.Err()
			case <-release:
			}
		}
		return model.WriteReceipt{SentAt: time.Now()}, nil
	}
	q := newVCPTestQueue(t, f, switchConfig())
	finished := make(chan error, 12)
	go func() {
		_, err := q.Switch(context.Background(), onlyLeft("vcp-serial-first"))
		finished <- err
	}()
	await(t, started)
	for i := 0; i < 5; i++ {
		go func() {
			_, err := q.ReadVCP(context.Background(), model.VCPReadRequest{DisplayID: "left", Code: model.VCPBrightness})
			finished <- err
		}()
		go func() {
			_, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 0})
			finished <- err
		}()
	}
	go func() {
		_, err := q.Enumerate(context.Background())
		finished <- err
	}()
	awaitQueued(t, q, 11)
	close(release)
	for i := 0; i < 12; i++ {
		if err := await(t, finished); err != nil {
			t.Fatal(err)
		}
	}
	if base.concurrent || base.stale {
		t.Fatalf("VCP操作与Switch/Enumerate存在并发争用或陈旧句柄：concurrent=%v stale=%v", base.concurrent, base.stale)
	}
}

func TestQueueTestInputProtocolsReadbackAndDegradation(t *testing.T) {
	t.Run("VCP confirmed with before and observed values", func(t *testing.T) {
		f := &fakeBackend{}
		current := uint16(15)
		f.capsHook = func(model.Device) (model.DeviceCapabilities, error) {
			return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt}, CanReadInput: true}, nil
		}
		f.readHook = func(_ context.Context, _ model.Device, _ model.InputScheme, _ int) (model.InputObservation, error) {
			v := current
			return model.InputObservation{Value: &v, ObservedAt: time.Now()}, nil
		}
		f.writeHook = func(_ context.Context, _ model.Device, scheme model.InputScheme) (model.WriteReceipt, error) {
			current = scheme.Value
			return model.WriteReceipt{SentAt: time.Now()}, nil
		}
		q := newTestQueue(t, f, switchConfig())
		scheme := model.InputScheme{ID: "test-hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}
		res, err := q.TestInput(context.Background(), "left", scheme)
		if err != nil {
			t.Fatalf("TestInput VCP失败：%v", err)
		}
		if res.State != model.StateConfirmed || res.ReadbackUnchanged ||
			res.BeforeValue == nil || *res.BeforeValue != 15 ||
			res.ObservedValue == nil || *res.ObservedValue != 17 || res.SentAt == nil {
			t.Fatalf("VCP确认结果不符：%+v", res)
		}
	})

	t.Run("VCP readback unchanged marks ReadbackUnchanged", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(_ context.Context, _ model.Device, _ model.InputScheme, _ int) (model.InputObservation, error) {
			// 模拟LG显示器静默忽略VCP 0x60写入，写后读回仍为旧端口15
			v := uint16(15)
			return model.InputObservation{Value: &v, ObservedAt: time.Now()}, nil
		}
		q := newTestQueue(t, f, switchConfig())
		scheme := model.InputScheme{ID: "test-hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}
		res, err := q.TestInput(context.Background(), "left", scheme)
		if err != nil {
			t.Fatalf("TestInput VCP未变场景不应返回错误：%v", err)
		}
		if res.State != model.StateSent || !res.ReadbackUnchanged ||
			res.BeforeValue == nil || *res.BeforeValue != 15 ||
			res.ObservedValue == nil || *res.ObservedValue != 15 {
			t.Fatalf("写后读回仍为旧端口应判StateSent+ReadbackUnchanged：%+v", res)
		}
	})

	t.Run("VCP post-write readback failure degrades to StateSent", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(_ context.Context, _ model.Device, _ model.InputScheme, call int) (model.InputObservation, error) {
			if call == 1 {
				v := uint16(15)
				return model.InputObservation{Value: &v, ObservedAt: time.Now()}, nil
			}
			return model.InputObservation{}, model.NewError(model.CodeUnreachable, "切走后DDC通道断开", nil)
		}
		q := newTestQueue(t, f, switchConfig())
		scheme := model.InputScheme{ID: "test-hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}
		res, err := q.TestInput(context.Background(), "left", scheme)
		if err != nil {
			t.Fatalf("写后读回失败应降级为StateSent而非判失败：%v", err)
		}
		if res.State != model.StateSent || res.ReadbackUnchanged || res.ObservedValue != nil || res.BeforeValue == nil || *res.BeforeValue != 15 {
			t.Fatalf("写后失联降级结果不符：%+v", res)
		}
	})

	t.Run("LG input_alt works without target and without readback", func(t *testing.T) {
		for _, canRead := range []bool{false, true} {
			f := &fakeBackend{}
			f.capsHook = func(model.Device) (model.DeviceCapabilities, error) {
				return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt}, CanReadInput: canRead}, nil
			}
			f.readHook = func(_ context.Context, _ model.Device, scheme model.InputScheme, _ int) (model.InputObservation, error) {
				if scheme.Protocol == model.ProtocolLGInputAlt {
					return model.InputObservation{}, model.NewError(model.CodeUnsupportedOperation, "LG不支持读回", nil)
				}
				v := uint16(15)
				return model.InputObservation{Value: &v, ObservedAt: time.Now()}, nil
			}
			cfg := switchConfig()
			cfg.Targets = nil
			cfg.Groups = nil
			q := newTestQueue(t, f, cfg)
			scheme := model.InputScheme{ID: "lg-dp1", Protocol: model.ProtocolLGInputAlt, Value: 208}
			res, err := q.TestInput(context.Background(), "left", scheme)
			if err != nil {
				t.Fatalf("canRead=%v LG单屏测试失败：%v", canRead, err)
			}
			if res.State != model.StateSent || res.ReadbackUnchanged || res.ObservedValue != nil || res.SentAt == nil {
				t.Fatalf("canRead=%v LG单屏测试结果不符：%+v", canRead, res)
			}
			if len(f.writes) != 1 || f.writes[0].scheme != scheme {
				t.Fatalf("canRead=%v LG单屏测试未执行SetInput：%+v", canRead, f.writes)
			}
		}
	})

	t.Run("unsupported protocol rejects before SetInput", func(t *testing.T) {
		f := &fakeBackend{}
		q := newTestQueue(t, f, switchConfig())
		scheme := model.InputScheme{ID: "lg-dp1", Protocol: model.ProtocolLGInputAlt, Value: 208}
		if _, err := q.TestInput(context.Background(), "left", scheme); model.CodeOf(err) != model.CodeUnsupportedProtocol {
			t.Fatalf("不支持的协议应返回unsupported_protocol，得到%v", err)
		}
		if len(f.writes) != 0 {
			t.Fatalf("拒绝不支持协议后不得写入：%d", len(f.writes))
		}
	})

	t.Run("Switch with CanReadInput false or LG read unsupported returns StateSent", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			id      model.RequestID
			canRead bool
		}{
			{"CanReadInput false", "lg-switch-no-read", false},
			{"LG ReadInput unsupported", "lg-switch-unsupported", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := &fakeBackend{}
				f.capsHook = func(model.Device) (model.DeviceCapabilities, error) {
					return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolLGInputAlt}, CanReadInput: tc.canRead}, nil
				}
				f.readHook = func(context.Context, model.Device, model.InputScheme, int) (model.InputObservation, error) {
					return model.InputObservation{}, model.NewError(model.CodeUnsupportedOperation, "LG不支持读回", nil)
				}
				cfg := switchConfig()
				cfg.InputSchemes[0] = model.InputScheme{ID: "left-port", Protocol: model.ProtocolLGInputAlt, Value: 208}
				q := newTestQueue(t, f, cfg)
				res := checkedSwitch(t, q, onlyLeft(tc.id))
				if len(res.Displays) != 1 || res.Displays[0].State != model.StateSent || res.Displays[0].Error != nil {
					t.Fatalf("不可读协议切屏应返回StateSent而非StateUnknown：%+v", res.Displays)
				}
			})
		}
	})
}

func TestReadInputZeroesIllegalZeroObservation(t *testing.T) {
	t.Run("zero_with_nil_error", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(context.Context, model.Device, model.InputScheme, int) (model.InputObservation, error) {
			zero := uint16(0)
			return model.InputObservation{Value: &zero, ObservedAt: time.Now()}, nil
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		obs, err := q.ReadInput(context.Background(), "left", switchConfig().InputSchemes[0])
		if model.CodeOf(err) != model.CodeTransport || obs.Value != nil || !obs.ObservedAt.IsZero() {
			t.Fatalf("非法0值观测未归零: obs=%+v err=%v", obs, err)
		}
	})

	t.Run("zero_with_error", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(context.Context, model.Device, model.InputScheme, int) (model.InputObservation, error) {
			zero := uint16(0)
			return model.InputObservation{Value: &zero, ObservedAt: time.Now()}, model.NewError(model.CodeUnreachable, "读取失败", nil)
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		obs, err := q.ReadInput(context.Background(), "left", switchConfig().InputSchemes[0])
		if model.CodeOf(err) != model.CodeUnreachable || obs.Value != nil || !obs.ObservedAt.IsZero() {
			t.Fatalf("带错误0值观测未归零: obs=%+v err=%v", obs, err)
		}
	})

	t.Run("valid_latest_retained_over_later_zero", func(t *testing.T) {
		f := &fakeBackend{}
		t1 := time.Now().Add(-time.Second)
		f.readHook = func(_ context.Context, _ model.Device, _ model.InputScheme, call int) (model.InputObservation, error) {
			if call == 1 {
				v := uint16(7)
				err := model.NewError(model.CodeTransport, "瞬时异常", nil)
				err.Retryable = true
				return model.InputObservation{Value: &v, ObservedAt: t1}, err
			}
			zero := uint16(0)
			return model.InputObservation{Value: &zero, ObservedAt: time.Now()}, nil
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		obs, err := q.ReadInput(context.Background(), "left", switchConfig().InputSchemes[0])
		if model.CodeOf(err) != model.CodeTransport || obs.Value == nil || *obs.Value != 7 || !obs.ObservedAt.Equal(t1) {
			t.Fatalf("后续0值应保留此前合法latest: obs=%+v err=%v", obs, err)
		}
	})
}

func TestWriteAndUnknownErrorsClearRetryable(t *testing.T) {
	retryableTransport := func(msg string) *model.Error {
		err := model.NewError(model.CodeTransport, msg, nil)
		err.Retryable = true
		return err
	}

	t.Run("switch_state_unknown_clears_retryable", func(t *testing.T) {
		f := &fakeBackend{}
		f.writeHook = func(context.Context, model.Device, model.InputScheme) (model.WriteReceipt, error) {
			return model.WriteReceipt{}, retryableTransport("写结果未知")
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		res := checkedSwitch(t, q, onlyLeft("unknown-write-retryable"))
		if res.Displays[0].State != model.StateUnknown || res.Displays[0].Error == nil || res.Displays[0].Error.Retryable {
			t.Fatalf("StateUnknown写错误不得标记Retryable=true: %+v", res.Displays[0])
		}
	})

	t.Run("switch_state_unknown_readback_clears_retryable", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(_ context.Context, _ model.Device, _ model.InputScheme, call int) (model.InputObservation, error) {
			if call == 1 {
				v := uint16(18)
				return model.InputObservation{Value: &v, ObservedAt: time.Now()}, nil
			}
			return model.InputObservation{}, retryableTransport("读回异常")
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		res := checkedSwitch(t, q, onlyLeft("unknown-readback-retryable"))
		if res.Displays[0].State != model.StateUnknown || res.Displays[0].Error == nil || res.Displays[0].Error.Retryable {
			t.Fatalf("StateUnknown读回错误不得标记Retryable=true: %+v", res.Displays[0])
		}
	})

	t.Run("setvcp_clears_retryable_on_all_failures", func(t *testing.T) {
		for _, mode := range []string{"resolve_device", "set_error"} {
			t.Run(mode, func(t *testing.T) {
				base := &fakeBackend{}
				f := &fakeVCPBackend{fakeBackend: base}
				if mode == "resolve_device" {
					base.enumHook = func(context.Context, int) error { return retryableTransport("枚举暂败") }
				} else {
					f.vcpSetHook = func(context.Context, model.Device, uint8, uint16) error { return retryableTransport("写暂败") }
				}
				q := newVCPTestQueue(t, f, switchConfig())
				q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
				_, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 50})
				var me *model.Error
				if !errors.As(err, &me) || me.Code != model.CodeTransport || me.Retryable {
					t.Fatalf("SetVCP(%s)失败不得标记Retryable=true: %+v", mode, err)
				}
			})
		}
	})

	t.Run("test_input_clears_retryable_on_all_failures", func(t *testing.T) {
		for _, mode := range []string{"resolve_device", "caps_error", "set_error"} {
			t.Run(mode, func(t *testing.T) {
				f := &fakeBackend{}
				switch mode {
				case "resolve_device":
					f.enumHook = func(context.Context, int) error { return retryableTransport("枚举暂败") }
				case "caps_error":
					f.capsHook = func(model.Device) (model.DeviceCapabilities, error) {
						return model.DeviceCapabilities{}, retryableTransport("能力暂败")
					}
				case "set_error":
					f.writeHook = func(context.Context, model.Device, model.InputScheme) (model.WriteReceipt, error) {
						return model.WriteReceipt{}, retryableTransport("写暂败")
					}
				}
				q := newTestQueue(t, f, switchConfig())
				q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
				_, err := q.TestInput(context.Background(), "left", switchConfig().InputSchemes[0])
				var me *model.Error
				if !errors.As(err, &me) || me.Code != model.CodeTransport || me.Retryable {
					t.Fatalf("TestInput(%s)失败不得标记Retryable=true: %+v", mode, err)
				}
			})
		}
	})

	t.Run("read_only_preserves_retryable", func(t *testing.T) {
		f := &fakeBackend{}
		f.readHook = func(context.Context, model.Device, model.InputScheme, int) (model.InputObservation, error) {
			return model.InputObservation{}, retryableTransport("只读暂败")
		}
		q := newTestQueue(t, f, switchConfig())
		q.readRetryWaits = [readAttempts - 1]time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		_, err := q.ReadInput(context.Background(), "left", switchConfig().InputSchemes[0])
		var me *model.Error
		if !errors.As(err, &me) || me.Code != model.CodeTransport || !me.Retryable {
			t.Fatalf("纯只读失败应保留原Retryable=true语义: %+v", err)
		}
	})
}

func TestSetVCPIgnoresCancelAfterNilReturn(t *testing.T) {
	base := &fakeBackend{}
	f := &fakeVCPBackend{fakeBackend: base}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.vcpSetHook = func(context.Context, model.Device, uint8, uint16) error {
		cancel()
		return nil
	}
	q := newVCPTestQueue(t, f, switchConfig())
	res, err := q.SetVCP(ctx, model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 55})
	if err != nil || res.SentAt == nil || res.SentAt.IsZero() || res.Value == nil || *res.Value != 55 {
		t.Fatalf("SetVCP返回nil后不得因ctx取消覆写已生效写入: res=%+v err=%v", res, err)
	}
}

func TestCanceledQueuedJobsFreeSlotsAndDoNotFalseFull(t *testing.T) {
	f := &fakeBackend{}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	f.enumHook = func(context.Context, int) error {
		blocked := false
		once.Do(func() {
			blocked = true
			entered <- struct{}{}
		})
		if blocked {
			<-release
		}
		return nil
	}
	q := newTestQueue(t, f, switchConfig())
	activeDone := make(chan error, 1)
	go func() {
		_, err := q.Enumerate(context.Background())
		activeDone <- err
	}()
	await(t, entered)

	cancels := make([]context.CancelFunc, 0, queueCapacity)
	queuedDone := make([]chan error, 0, queueCapacity)
	for i := 0; i < queueCapacity; i++ {
		jctx, cancel := context.WithCancel(context.Background())
		cancels = append(cancels, cancel)
		ch := make(chan error, 1)
		queuedDone = append(queuedDone, ch)
		go func(ctx context.Context, out chan error) {
			_, err := q.Enumerate(ctx)
			out <- err
		}(jctx, ch)
	}
	awaitQueued(t, q, queueCapacity)

	for _, cancel := range cancels {
		cancel()
	}
	for _, ch := range queuedDone {
		if err := await(t, ch); model.CodeOf(err) != model.CodeCanceled {
			t.Fatalf("排队取消应返回canceled: %v", err)
		}
	}

	q.mu.Lock()
	remaining := len(q.jobs)
	capacity := cap(q.jobs)
	hasNonNilTail := false
	backing := q.jobs[:capacity]
	for i := range backing {
		if backing[i] != nil {
			hasNonNilTail = true
			break
		}
	}
	q.mu.Unlock()
	if remaining != 0 || capacity != queueCapacity || hasNonNilTail {
		t.Fatalf("取消摘除后队列状态异常: len=%d cap=%d nonNilTail=%v", remaining, capacity, hasNonNilTail)
	}

	// 第65个作业在释放前即可成功入队，且释放后正常完成。
	nextDone := make(chan error, 1)
	go func() {
		_, err := q.Enumerate(context.Background())
		nextDone <- err
	}()
	awaitQueued(t, q, 1)
	close(release)
	if err := await(t, activeDone); err != nil {
		t.Fatal(err)
	}
	if err := await(t, nextDone); err != nil {
		t.Fatalf("64个排队取消作业释放槽位后第65个请求应正常执行: %v", err)
	}
}

func TestDefaultReadRetryWaitsAndBackoffTiming(t *testing.T) {
	f := &fakeBackend{}
	attempts := 0
	f.enumHook = func(context.Context, int) error {
		attempts++
		err := model.NewError(model.CodeTransport, "枚举暂败", nil)
		err.Retryable = true
		return err
	}
	q := newTestQueue(t, f, switchConfig())
	wantWaits := [readAttempts - 1]time.Duration{50 * time.Millisecond, 150 * time.Millisecond}
	if q.readRetryWaits != wantWaits {
		t.Fatalf("默认readRetryWaits不符: got=%v want=%v", q.readRetryWaits, wantWaits)
	}
	start := time.Now()
	_, err := q.Enumerate(context.Background())
	elapsed := time.Since(start)
	if model.CodeOf(err) != model.CodeTransport || attempts != readAttempts {
		t.Fatalf("重试次数或错误不符: attempts=%d err=%v", attempts, err)
	}
	if elapsed < 180*time.Millisecond {
		t.Fatalf("默认DDC退避总时长过短: elapsed=%v", elapsed)
	}
}

func TestCloneConfigDeepCopiesCalibrations(t *testing.T) {
	val := uint16(17)
	origConfirmedAt := time.Now().Round(time.Second)
	confirmedAt := origConfirmedAt
	cfg := switchConfig()
	cfg.Calibrations = []config.CalibrationMetadata{{
		DisplayID:        "left",
		TargetID:         "work",
		PortName:         "HDMI 1",
		Scheme:           cfg.InputSchemes[0],
		Basis:            "readback",
		Observation:      &model.InputObservation{Value: &val, ObservedAt: origConfirmedAt},
		ObservationIssue: model.NewError(model.CodeTransport, "原问题", nil),
		ConfirmedAt:      &confirmedAt,
	}}
	cloned := cloneConfig(cfg)
	cfg.Calibrations[0].PortName = "DP 2"
	*cfg.Calibrations[0].Observation.Value = 99
	cfg.Calibrations[0].ObservationIssue.Message = "已改问题"
	*cfg.Calibrations[0].ConfirmedAt = origConfirmedAt.Add(time.Hour)

	got := cloned.Calibrations[0]
	if got.PortName != "HDMI 1" || got.Observation == nil || got.Observation.Value == nil || *got.Observation.Value != 17 || got.ObservationIssue == nil || got.ObservationIssue.Message != "原问题" || got.ConfirmedAt == nil || !got.ConfirmedAt.Equal(origConfirmedAt) {
		t.Fatalf("cloneConfig未深拷贝Calibrations: %+v", got)
	}
}

func TestReadAndSwitchCancelTimeoutMessagesDecoupled(t *testing.T) {
	t.Run("read_canceled_before_enqueue", func(t *testing.T) {
		q := newTestQueue(t, &fakeBackend{}, switchConfig())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := q.Enumerate(ctx)
		if model.CodeOf(err) != model.CodeCanceled || err.Error() != "canceled: "+singleCanceledMsg {
			t.Fatalf("只读入队前取消文案不符: %v", err)
		}
	})

	t.Run("read_canceled_in_retry_read", func(t *testing.T) {
		f := &fakeBackend{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.enumHook = func(context.Context, int) error {
			cancel()
			err := model.NewError(model.CodeTransport, "瞬时异常", nil)
			err.Retryable = true
			return err
		}
		q := newTestQueue(t, f, switchConfig())
		_, err := q.Enumerate(ctx)
		if model.CodeOf(err) != model.CodeCanceled || err.Error() != "canceled: "+singleCanceledMsg {
			t.Fatalf("只读重试取消文案不应包含多屏逐屏事实: %v", err)
		}
	})

	t.Run("read_timeout_in_retry_read", func(t *testing.T) {
		f := &fakeBackend{}
		f.enumHook = func(context.Context, int) error {
			err := model.NewError(model.CodeTransport, "瞬时异常", nil)
			err.Retryable = true
			return err
		}
		q := newTestQueue(t, f, switchConfig())
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := q.Enumerate(ctx)
		if model.CodeOf(err) != model.CodeTimeout || err.Error() != "timeout: "+singleTimeoutMsg {
			t.Fatalf("只读重试超时文案不应包含多屏逐屏事实: %v", err)
		}
	})

	t.Run("switch_keeps_per_display_messages", func(t *testing.T) {
		f := &fakeBackend{}
		started := make(chan struct{}, 1)
		f.writeHook = func(ctx context.Context, _ model.Device, _ model.InputScheme) (model.WriteReceipt, error) {
			started <- struct{}{}
			<-ctx.Done()
			return model.WriteReceipt{}, ctx.Err()
		}
		q := newTestQueue(t, f, switchConfig())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan model.SwitchResult, 1)
		go func() {
			r, _ := q.Switch(ctx, model.SwitchRequest{ID: "switch-cancel-msg", TargetID: "work"})
			done <- r
		}()
		await(t, started)
		cancel()
		r := await(t, done)
		if r.Error == nil || r.Error.Message != switchCanceledMsg {
			t.Fatalf("多屏Switch取消文案应保留逐屏事实: %+v", r.Error)
		}
		// 复用新队列验证排队超时保留逐屏事实文案
		f2 := &fakeBackend{}
		started2, release2 := make(chan struct{}, 1), make(chan struct{})
		f2.writeHook = func(ctx context.Context, _ model.Device, _ model.InputScheme) (model.WriteReceipt, error) {
			started2 <- struct{}{}
			select {
			case <-ctx.Done():
				return model.WriteReceipt{}, ctx.Err()
			case <-release2:
				return model.WriteReceipt{SentAt: time.Now()}, nil
			}
		}
		q2 := newTestQueue(t, f2, switchConfig())
		activeDone := make(chan model.SwitchResult, 1)
		go func() {
			r, _ := q2.Switch(context.Background(), onlyLeft("switch-timeout-active"))
			activeDone <- r
		}()
		await(t, started2)
		req := onlyLeft("switch-timeout-queued")
		req.TimeoutMillis = 40
		r2, _ := q2.Switch(context.Background(), req)
		close(release2)
		await(t, activeDone)
		if r2.Error == nil || r2.Error.Message != switchTimeoutMsg {
			t.Fatalf("多屏Switch超时文案应保留逐屏事实: %+v", r2.Error)
		}
	})
}

func TestSingleOpErrorDoesNotSelfNestSameCode(t *testing.T) {
	countModelErrLayers := func(err error) int {
		layers := 0
		for cur := err; cur != nil; cur = errors.Unwrap(cur) {
			if _, ok := cur.(*model.Error); ok {
				layers++
			}
		}
		return layers
	}

	root := errors.New("i2c bus busy")
	makeRetryable := func(msg string) *model.Error {
		err := model.NewError(model.CodeTransport, msg, root)
		err.Field = "vcp"
		err.Retryable = true
		return err
	}

	t.Run("setvcp_single_layer_and_preserves_contract", func(t *testing.T) {
		orig := makeRetryable("写失败")
		base := &fakeBackend{}
		f := &fakeVCPBackend{fakeBackend: base}
		f.vcpSetHook = func(context.Context, model.Device, uint8, uint16) error { return orig }
		q := newVCPTestQueue(t, f, switchConfig())
		_, err := q.SetVCP(context.Background(), model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 40})
		var me *model.Error
		if !errors.As(err, &me) {
			t.Fatalf("期望 *model.Error: %v", err)
		}
		if layers := countModelErrLayers(err); layers != 1 {
			t.Fatalf("SetVCP 错误存在多余 *model.Error 自嵌套: layers=%d err=%#v unwrap=%#v", layers, err, errors.Unwrap(err))
		}
		if me.Code != model.CodeTransport || me.Message != "写失败" || me.Field != "vcp" || me.Retryable || !errors.Is(err, root) {
			t.Fatalf("SetVCP 错误契约异常: %#v", me)
		}
		if !orig.Retryable {
			t.Fatal("不应原地修改后端返回的原 *model.Error")
		}
	})

	t.Run("test_input_single_layer_and_preserves_contract", func(t *testing.T) {
		orig := makeRetryable("切源失败")
		f := &fakeBackend{}
		f.writeHook = func(context.Context, model.Device, model.InputScheme) (model.WriteReceipt, error) {
			return model.WriteReceipt{}, orig
		}
		q := newTestQueue(t, f, switchConfig())
		_, err := q.TestInput(context.Background(), "left", switchConfig().InputSchemes[0])
		var me *model.Error
		if !errors.As(err, &me) {
			t.Fatalf("期望 *model.Error: %v", err)
		}
		if layers := countModelErrLayers(err); layers != 1 {
			t.Fatalf("TestInput 错误存在多余 *model.Error 自嵌套: layers=%d err=%#v unwrap=%#v", layers, err, errors.Unwrap(err))
		}
		if me.Code != model.CodeTransport || me.Message != "切源失败" || me.Field != "vcp" || me.Retryable || !errors.Is(err, root) {
			t.Fatalf("TestInput 错误契约异常: %#v", me)
		}
		if !orig.Retryable {
			t.Fatal("不应原地修改后端返回的原 *model.Error")
		}
	})

	t.Run("join_with_canceled_preserves_chain_and_single_wrapper", func(t *testing.T) {
		orig := makeRetryable("写失败")
		ctx, cancel := context.WithCancel(context.Background())
		base := &fakeBackend{}
		f := &fakeVCPBackend{fakeBackend: base}
		f.vcpSetHook = func(context.Context, model.Device, uint8, uint16) error {
			cancel()
			return orig
		}
		q := newVCPTestQueue(t, f, switchConfig())
		_, err := q.SetVCP(ctx, model.VCPWriteRequest{DisplayID: "left", Code: model.VCPBrightness, Value: 40})
		var me *model.Error
		if !errors.As(err, &me) || me.Code != model.CodeCanceled || me.Retryable {
			t.Fatalf("SetVCP 复合取消错误契约异常: %#v", err)
		}
		if me.Message != singleCanceledMsg {
			t.Fatalf("取消文案应为 singleCanceledMsg，实际=%q", me.Message)
		}
		if !errors.Is(err, context.Canceled) || !errors.Is(err, root) {
			t.Fatalf("复合错误丢失原因链: %v", err)
		}
		if layers := countModelErrLayers(err); layers != 1 {
			t.Fatalf("复合错误外层应仅有 1 层 *model.Error: layers=%d", layers)
		}
	})
}
