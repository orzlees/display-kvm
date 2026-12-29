package windows

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/orzlee/displayKvm/internal/backend"
	"github.com/orzlee/displayKvm/internal/model"
)

type vcpCall struct {
	handle uintptr
	code   uint8
	value  uint32
}

type fakeTransport struct {
	logical        []LogicalMonitor
	physical       map[string][]PhysicalMonitor
	enumerateErr   error
	openErrors     map[string]error
	destroyErrors  map[uintptr]error
	readErr        error
	writeErr       error
	readValue      uint32
	enumerateCalls int
	openCalls      int
	destroyed      map[uintptr]int
	reads          []vcpCall
	writes         []vcpCall
	onOpen         func()
	onRead         func()
	onWrite        func()
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		logical: []LogicalMonitor{{ID: "logical-a", Handle: 1}},
		physical: map[string][]PhysicalMonitor{
			"logical-a": {{
				ID: "physical-a", Handle: 101, Name: "LG test monitor",
				Identity: model.IdentityHints{Serial: "serial-a"},
				Capabilities: model.DeviceCapabilities{
					Protocols: []model.InputProtocol{model.ProtocolVCP}, CanReadInput: true,
				},
			}},
		},
		openErrors: make(map[string]error), destroyErrors: make(map[uintptr]error),
		destroyed: make(map[uintptr]int), readValue: 17,
	}
}

func (f *fakeTransport) EnumDisplayMonitors(context.Context) ([]LogicalMonitor, error) {
	f.enumerateCalls++
	return append([]LogicalMonitor(nil), f.logical...), f.enumerateErr
}

func (f *fakeTransport) GetPhysicalMonitors(_ context.Context, logical LogicalMonitor) ([]PhysicalMonitor, error) {
	f.openCalls++
	if f.onOpen != nil {
		f.onOpen()
	}
	return append([]PhysicalMonitor(nil), f.physical[logical.ID]...), f.openErrors[logical.ID]
}

func (f *fakeTransport) DestroyPhysicalMonitor(monitor PhysicalMonitor) error {
	f.destroyed[monitor.Handle]++
	return f.destroyErrors[monitor.Handle]
}

func (f *fakeTransport) GetVCPFeature(_ context.Context, monitor PhysicalMonitor, code uint8) (uint32, error) {
	f.reads = append(f.reads, vcpCall{handle: monitor.Handle, code: code})
	if f.onRead != nil {
		f.onRead()
	}
	return f.readValue, f.readErr
}

func (f *fakeTransport) SetVCPFeature(_ context.Context, monitor PhysicalMonitor, code uint8, value uint32) error {
	f.writes = append(f.writes, vcpCall{handle: monitor.Handle, code: code, value: value})
	if f.onWrite != nil {
		f.onWrite()
	}
	return f.writeErr
}

func standardScheme() model.InputScheme {
	return model.InputScheme{ID: "hdmi", Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 18}
}

func enumerateOne(t *testing.T, backend *Backend) model.Device {
	t.Helper()
	devices, err := backend.Enumerate(context.Background())
	if err != nil || len(devices) != 1 {
		t.Fatalf("枚举单设备：devices=%v err=%v", devices, err)
	}
	return devices[0]
}

func requireCode(t *testing.T, err error, code model.ErrorCode) {
	t.Helper()
	if actual := model.CodeOf(err); actual != code {
		t.Fatalf("错误分类=%q，期望%q：%v", actual, code, err)
	}
}

func TestStandardVCPUsesReacquiredPhysicalHandle(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	if transport.destroyed[101] != 1 {
		t.Fatal("枚举返回前未释放物理句柄")
	}
	// 相同对象重新打开时句柄可以变化，控制不能复用枚举时已经释放的句柄。
	transport.physical["logical-a"][0].Handle = 202
	observation, err := backend.ReadInput(context.Background(), device, standardScheme())
	if err != nil || observation.Value == nil || *observation.Value != 17 || observation.ObservedAt.IsZero() {
		t.Fatalf("读回没有保留真实观测：%+v err=%v", observation, err)
	}
	transport.physical["logical-a"][0].Handle = 303
	receipt, err := backend.SetInput(context.Background(), device, standardScheme())
	if err != nil || receipt.SentAt.IsZero() {
		t.Fatalf("成功提交缺少发送时间：%+v err=%v", receipt, err)
	}
	if len(transport.reads) != 1 || transport.reads[0] != (vcpCall{handle: 202, code: 0x60}) {
		t.Fatalf("读回参数错误：%+v", transport.reads)
	}
	if len(transport.writes) != 1 || transport.writes[0] != (vcpCall{handle: 303, code: 0x60, value: 18}) {
		t.Fatalf("写入参数错误：%+v", transport.writes)
	}
	for _, handle := range []uintptr{101, 202, 303} {
		if transport.destroyed[handle] != 1 {
			t.Fatalf("句柄%d释放次数=%d", handle, transport.destroyed[handle])
		}
	}
}

func TestInvalidSchemeAndVendorPolicyPerformNoIO(t *testing.T) {
	tests := []struct {
		name   string
		scheme model.InputScheme
		code   model.ErrorCode
	}{
		{"missing-id", model.InputScheme{Protocol: model.ProtocolVCP, VCPCode: 0x60, Value: 17}, model.CodeInvalidRequest},
		{"wrong-vcp", model.InputScheme{ID: "x", Protocol: model.ProtocolVCP, VCPCode: 0x10, Value: 17}, model.CodeInvalidRequest},
		{"zero-value", model.InputScheme{ID: "x", Protocol: model.ProtocolVCP, VCPCode: 0x60}, model.CodeInvalidRequest},
		{"unknown-protocol", model.InputScheme{ID: "x", Protocol: "gpu-private", Value: 17}, model.CodeUnsupportedProtocol},
		{"invalid-lg-code", model.InputScheme{ID: "x", Protocol: model.ProtocolLGInputAlt, VCPCode: 0x60, Value: 17}, model.CodeInvalidRequest},
		{"explicit-lg-no-fallback", model.InputScheme{ID: "x", Protocol: model.ProtocolLGInputAlt, Value: 17}, model.CodeUnsupportedProtocol},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transport := newFakeTransport()
			backend := New(transport)
			_, err := backend.ReadInput(context.Background(), model.Device{}, test.scheme)
			requireCode(t, err, test.code)
			receipt, err := backend.SetInput(context.Background(), model.Device{}, test.scheme)
			requireCode(t, err, test.code)
			if !receipt.SentAt.IsZero() || transport.enumerateCalls != 0 || transport.openCalls != 0 || len(transport.reads) != 0 || len(transport.writes) != 0 {
				t.Fatal("方案拒绝前发生了设备I/O或产生发送证据")
			}
		})
	}
}

func TestMultiplePhysicalMonitorsReleaseOnPartialFailure(t *testing.T) {
	transport := newFakeTransport()
	second := transport.physical["logical-a"][0]
	second.ID, second.Handle = "physical-b", 102
	transport.physical["logical-a"] = append(transport.physical["logical-a"], second)
	transport.logical = append(transport.logical, LogicalMonitor{ID: "logical-b", Handle: 2})
	third := second
	third.ID, third.Handle = "physical-c", 103
	transport.physical["logical-b"] = []PhysicalMonitor{third}
	partialFailure := errors.New("physical enumeration partially failed")
	transport.openErrors["logical-b"] = partialFailure
	devices, err := New(transport).Enumerate(context.Background())
	requireCode(t, err, model.CodeTransport)
	if len(devices) != 0 || !errors.Is(err, partialFailure) {
		t.Fatalf("枚举失败未保留原因或泄漏半份设备：%v %v", devices, err)
	}
	for _, handle := range []uintptr{101, 102, 103} {
		if transport.destroyed[handle] != 1 {
			t.Fatalf("部分失败后句柄%d释放次数=%d", handle, transport.destroyed[handle])
		}
	}
}

func TestSuccessfulMultiMonitorEnumerationClosesAllHandles(t *testing.T) {
	transport := newFakeTransport()
	second := transport.physical["logical-a"][0]
	second.ID, second.Handle, second.Identity.Serial = "physical-b", 102, "serial-b"
	transport.physical["logical-a"] = append(transport.physical["logical-a"], second)
	backend := New(transport)
	devices, err := backend.Enumerate(context.Background())
	if err != nil || len(devices) != 2 || devices[0].BackendID == devices[1].BackendID {
		t.Fatalf("多物理屏枚举错误：%v %v", devices, err)
	}
	if transport.destroyed[101] != 1 || transport.destroyed[102] != 1 {
		t.Fatalf("多物理屏句柄未闭合：%v", transport.destroyed)
	}
	if _, err = backend.SetInput(context.Background(), devices[1], standardScheme()); err != nil {
		t.Fatal(err)
	}
	if len(transport.writes) != 1 || transport.writes[0].handle != 102 || transport.destroyed[101] != 2 || transport.destroyed[102] != 2 {
		t.Fatalf("控制错误物理屏或遗留其他句柄：writes=%v closed=%v", transport.writes, transport.destroyed)
	}
}

func TestTransportErrorsPreserveClassificationAndCause(t *testing.T) {
	tests := []struct {
		name  string
		cause error
		code  model.ErrorCode
	}{
		{"permission", fs.ErrPermission, model.CodePermissionDenied},
		{"unreachable", model.NewError(model.CodeUnreachable, "设备通路断开", nil), model.CodeUnreachable},
		{"unavailable", model.NewError(model.CodeBackendUnavailable, "传输不可用", nil), model.CodeBackendUnavailable},
		{"unsupported", errors.ErrUnsupported, model.CodeUnsupportedOperation},
		{"canceled", fmt.Errorf("native wait: %w", context.Canceled), model.CodeCanceled},
		{"timeout", context.DeadlineExceeded, model.CodeTimeout},
		{"transport", errors.New("native failure"), model.CodeTransport},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transport := newFakeTransport()
			backend := New(transport)
			device := enumerateOne(t, backend)
			transport.writeErr = test.cause
			receipt, err := backend.SetInput(context.Background(), device, standardScheme())
			requireCode(t, err, test.code)
			if !errors.Is(err, test.cause) || !receipt.SentAt.IsZero() || len(transport.writes) != 1 || transport.destroyed[101] != 2 {
				t.Fatalf("失败丢失原因、伪造发送证据、盲重试或未释放：receipt=%v err=%v writes=%v closed=%v", receipt, err, transport.writes, transport.destroyed)
			}
		})
	}
}

func TestPrimaryAndCleanupFailuresRemainDiagnosable(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	writeFailure, cleanupFailure := errors.New("write may have been submitted"), errors.New("destroy failed")
	transport.writeErr, transport.destroyErrors[101] = writeFailure, cleanupFailure
	receipt, err := backend.SetInput(context.Background(), device, standardScheme())
	if !errors.Is(err, writeFailure) || !errors.Is(err, cleanupFailure) || !receipt.SentAt.IsZero() || transport.destroyed[101] != 2 {
		t.Fatalf("主错误或释放错误被吞掉：receipt=%v err=%v closed=%v", receipt, err, transport.destroyed)
	}
	transport.writeErr = nil
	receipt, err = backend.SetInput(context.Background(), device, standardScheme())
	if !errors.Is(err, cleanupFailure) || !receipt.SentAt.IsZero() || len(transport.writes) != 2 {
		t.Fatalf("发送后释放失败被报告为成功：receipt=%v err=%v", receipt, err)
	}
}

func TestCleanupFailureStillClosesRemainingPhysicalMonitors(t *testing.T) {
	transport := newFakeTransport()
	second := transport.physical["logical-a"][0]
	second.ID, second.Handle = "physical-b", 102
	transport.physical["logical-a"] = append(transport.physical["logical-a"], second)
	firstFailure, secondFailure := errors.New("destroy first failed"), errors.New("destroy second failed")
	transport.destroyErrors[101], transport.destroyErrors[102] = firstFailure, secondFailure
	devices, err := New(transport).Enumerate(context.Background())
	if len(devices) != 0 || !errors.Is(err, firstFailure) || !errors.Is(err, secondFailure) || transport.destroyed[101] != 1 || transport.destroyed[102] != 1 {
		t.Fatalf("释放失败阻止后续清理或丢失原因：devices=%v err=%v closed=%v", devices, err, transport.destroyed)
	}
}

func TestReadFailureHasNoInventedObservation(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	readFailure := model.NewError(model.CodeUnreachable, "切走输入后通路失联", nil)
	transport.readErr = readFailure
	observation, err := backend.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeUnreachable)
	if !errors.Is(err, readFailure) || observation.Value != nil || !observation.ObservedAt.IsZero() || len(transport.reads) != 1 || transport.destroyed[101] != 2 {
		t.Fatalf("失败被当作读回成功或没有释放：observation=%v err=%v closed=%v", observation, err, transport.destroyed)
	}
}

func TestEnumerationFailureDoesNotPublishDevices(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	oldDevice := enumerateOne(t, backend)
	cleanupFailure := errors.New("enumeration close failed")
	transport.destroyErrors[101] = cleanupFailure
	devices, err := backend.Enumerate(context.Background())
	if !errors.Is(err, cleanupFailure) || len(devices) != 0 {
		t.Fatalf("释放失败仍发布设备：devices=%v err=%v", devices, err)
	}
	before := transport.enumerateCalls
	_, err = backend.SetInput(context.Background(), oldDevice, standardScheme())
	requireCode(t, err, model.CodeNotFound)
	if transport.enumerateCalls != before {
		t.Fatal("失效的枚举周期仍进行了设备I/O")
	}
	transport.enumerateErr = fs.ErrPermission
	_, err = backend.Enumerate(context.Background())
	requireCode(t, err, model.CodePermissionDenied)
}

func TestCancellationBeforeAndDuringAcquisition(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := backend.Enumerate(ctx)
	requireCode(t, err, model.CodeCanceled)
	if transport.enumerateCalls != 0 {
		t.Fatal("已取消仍调用枚举")
	}
	device := enumerateOne(t, backend)
	ctx, cancel = context.WithCancel(context.Background())
	transport.onOpen = cancel
	_, err = backend.ReadInput(ctx, device, standardScheme())
	if !errors.Is(err, context.Canceled) || transport.destroyed[101] != 2 || len(transport.reads) != 0 {
		t.Fatalf("取得句柄时取消没有停止读回或清理：err=%v closed=%v", err, transport.destroyed)
	}
}

func TestCancellationAfterSynchronousIOWaitsForReturnAndCleansUp(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	ctx, cancel := context.WithCancel(context.Background())
	transport.onWrite = func() {
		cancel()
		if transport.destroyed[101] != 1 {
			t.Fatal("同步调用尚未返回就释放了使用中的句柄")
		}
	}
	receipt, err := backend.SetInput(ctx, device, standardScheme())
	if !errors.Is(err, context.Canceled) || !receipt.SentAt.IsZero() || len(transport.writes) != 1 || transport.destroyed[101] != 2 {
		t.Fatalf("取消后发送不确定性或清理错误：receipt=%v err=%v closed=%v", receipt, err, transport.destroyed)
	}
	ctx, cancel = context.WithCancel(context.Background())
	transport.onRead = cancel
	observation, err := backend.ReadInput(ctx, device, standardScheme())
	if !errors.Is(err, context.Canceled) || observation.Value == nil || *observation.Value != 17 || observation.ObservedAt.IsZero() || transport.destroyed[101] != 3 {
		t.Fatalf("读回后取消丢失有效观测或未清理：observation=%v err=%v", observation, err)
	}
}

func TestDeviceCapabilitiesAndReadUnsupported(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	transport.physical["logical-a"][0].Capabilities = model.DeviceCapabilities{
		Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt},
	}
	capabilities, err := backend.Capabilities(context.Background(), device)
	if err != nil || len(capabilities.Protocols) != 1 || capabilities.Protocols[0] != model.ProtocolVCP || capabilities.CanReadInput {
		t.Fatalf("能力没有按已实现策略约束：%v %v", capabilities, err)
	}
	_, err = backend.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeUnsupportedOperation)
	if len(transport.reads) != 0 {
		t.Fatal("不支持读回仍发送读回命令")
	}
	transport.physical["logical-a"][0].Capabilities = model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolLGInputAlt}, CanReadInput: true}
	capabilities, err = backend.Capabilities(context.Background(), device)
	if err != nil || len(capabilities.Protocols) != 0 || capabilities.CanReadInput || capabilities.UnavailableReason == "" {
		t.Fatalf("无策略设备缺少不可用说明：%v %v", capabilities, err)
	}
	_, err = backend.SetInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeUnsupportedProtocol)
	if len(transport.writes) != 0 {
		t.Fatal("未报告VCP能力仍进行了发送")
	}
}

func TestDeviceCycleAndIdentityMustStillMatch(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	oldDevice := enumerateOne(t, backend)
	device := enumerateOne(t, backend)
	if oldDevice.BackendID == device.BackendID {
		t.Fatal("新的枚举周期复用了旧设备ID")
	}
	before := transport.enumerateCalls
	_, err := backend.SetInput(context.Background(), oldDevice, standardScheme())
	requireCode(t, err, model.CodeNotFound)
	if transport.enumerateCalls != before {
		t.Fatal("旧设备引用触发了I/O")
	}
	transport.physical["logical-a"][0].Identity.Serial = "replacement"
	_, err = backend.SetInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeUnreachable)
	if len(transport.writes) != 0 || transport.destroyed[101] != 3 {
		t.Fatal("对象替换后仍写入或没有释放重新取得的句柄")
	}
	// 同一传输交给另一后端实例，也不能让旧实例的临时ID通过检查。
	other := New(transport)
	otherDevice := enumerateOne(t, other)
	if otherDevice.BackendID == device.BackendID {
		t.Fatal("不同后端实例生成了相同临时设备ID")
	}
}

func TestMissingObjectDoesNotSelectAnotherMonitor(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	transport.physical["logical-a"][0].ID = "different-object"
	_, err := backend.SetInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeUnreachable)
	if len(transport.writes) != 0 || transport.destroyed[101] != 2 {
		t.Fatalf("原对象消失后选择了其他候选或未释放：writes=%v closed=%v", transport.writes, transport.destroyed)
	}
}

func TestDuplicateIdentityAndHandleNeverDoubleDestroy(t *testing.T) {
	for _, duplicateHandle := range []bool{false, true} {
		t.Run(fmt.Sprint(duplicateHandle), func(t *testing.T) {
			transport := newFakeTransport()
			second := transport.physical["logical-a"][0]
			if !duplicateHandle {
				second.Handle = 102
			}
			transport.physical["logical-a"] = append(transport.physical["logical-a"], second)
			_, err := New(transport).Enumerate(context.Background())
			if err == nil || transport.destroyed[101] != 1 || (!duplicateHandle && transport.destroyed[102] != 1) {
				t.Fatalf("重复资源/标识未拒绝或释放次数错误：err=%v closed=%v", err, transport.destroyed)
			}
		})
	}
}

func TestOutOfRangeReadAndMissingTransport(t *testing.T) {
	transport := newFakeTransport()
	backend := New(transport)
	device := enumerateOne(t, backend)
	transport.readValue = 65536
	observation, err := backend.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	if observation.Value != nil || transport.destroyed[101] != 2 {
		t.Fatal("越界值被截断为有效读回或句柄未释放")
	}
	_, err = New(nil).Enumerate(context.Background())
	requireCode(t, err, model.CodeBackendUnavailable)
}

func TestVCPControllerWorksWithLegacyTransportAndWithoutMCCS60(t *testing.T) {
	transport := newFakeTransport()
	// 故意清空Capabilities.Protocols，验证通用VCP不强依赖MCCS 0x60能力声明。
	transport.physical["logical-a"][0].Capabilities = model.DeviceCapabilities{
		UnavailableReason: "显示器MCCS能力未声明VCP 0x60",
	}
	b := New(transport)
	device := enumerateOne(t, b)

	transport.readValue = 0
	obs, err := b.GetVCP(context.Background(), device, model.VCPBrightness)
	if err != nil || obs.Code != model.VCPBrightness || obs.Value != 0 || obs.MaxValue != nil || obs.ObservedAt.IsZero() {
		t.Fatalf("无vcpMaxTransport与无0x60声明时仍应支持读取0值：%+v err=%v", obs, err)
	}
	if err := b.SetVCP(context.Background(), device, model.VCPBrightness, 0); err != nil {
		t.Fatalf("通用VCP写入0值应成功：%v", err)
	}
	if len(transport.writes) != 1 || transport.writes[0].code != model.VCPBrightness || transport.writes[0].value != 0 {
		t.Fatalf("写入记录不符：%+v", transport.writes)
	}
	transport.readErr = errors.ErrUnsupported
	if _, err := b.GetVCP(context.Background(), device, model.VCPVolume); model.CodeOf(err) != model.CodeUnsupportedOperation {
		t.Fatalf("驱动不支持应映射为unsupported_operation，得到：%v", err)
	}
	if _, err := b.GetVCP(context.Background(), device, 0); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("0特性码应被拒绝：%v", err)
	}
	if err := b.SetVCP(context.Background(), device, 0, 10); model.CodeOf(err) != model.CodeInvalidRequest {
		t.Fatalf("0特性码写入应被拒绝：%v", err)
	}
	if transport.destroyed[101] != 4 {
		t.Fatalf("每次枚举与VCP操作均须释放物理句柄：destroyed=%v", transport.destroyed)
	}
}

func TestReadInputRejectsZeroWhileGetVCPAllowsZero(t *testing.T) {
	transport := newFakeTransport()
	b := New(transport)
	device := enumerateOne(t, b)
	transport.readValue = 0

	obs, err := b.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	var classified *model.Error
	if !errors.As(err, &classified) || classified.Retryable {
		t.Fatalf("ReadInput读回0值必须不可重试：%v", err)
	}
	if obs.Value != nil || !obs.ObservedAt.IsZero() {
		t.Fatalf("ReadInput读回0值不得构造观测：%+v", obs)
	}

	vcpObs, err := b.GetVCP(context.Background(), device, model.VCPBrightness)
	if err != nil || vcpObs.Value != 0 {
		t.Fatalf("GetVCP必须仍允许0值：%+v err=%v", vcpObs, err)
	}
}

type fakeLGTransport struct {
	*fakeTransport
	checkErr error
	setErr   error
}

func (f *fakeLGTransport) checkLGInput(context.Context, PhysicalMonitor) error { return f.checkErr }
func (f *fakeLGTransport) setLGInput(context.Context, PhysicalMonitor, uint16) error {
	return f.setErr
}

func TestCapabilitiesLGChecksIdentityAndDoesNotSwallowPermissionError(t *testing.T) {
	t.Run("binding-mismatch-skips-lg-protocol", func(t *testing.T) {
		base := newFakeTransport()
		base.physical["logical-a"][0].Capabilities = model.DeviceCapabilities{}
		base.physical["logical-a"][0].lgEDIDHash = "hash-old"
		transport := &fakeLGTransport{fakeTransport: base}
		b := New(transport)
		device := enumerateOne(t, b)

		// 扫描返回的 EDID hash 或路由与绑定不一致时，不得追加 ProtocolLGInputAlt。
		base.physical["logical-a"][0].lgEDIDHash = "hash-new"
		caps, err := b.Capabilities(context.Background(), device)
		if err != nil || len(caps.Protocols) != 0 || caps.UnavailableReason == "" {
			t.Fatalf("LG绑定不一致不应宣称LG能力：caps=%+v err=%v", caps, err)
		}
	})

	t.Run("empty-binding-hash-still-surfaces-permission-error", func(t *testing.T) {
		base := newFakeTransport()
		base.physical["logical-a"][0].Capabilities = model.DeviceCapabilities{}
		base.physical["logical-a"][0].lgEDIDHash = ""
		transport := &fakeLGTransport{
			fakeTransport: base,
			checkErr:      nativeError("RegQueryValueExW(EDID内容)", syscall.Errno(5)),
		}
		b := New(transport)
		device := enumerateOne(t, b)

		caps, err := b.Capabilities(context.Background(), device)
		requireCode(t, err, model.CodePermissionDenied)
		if caps.UnavailableReason == "" {
			t.Fatalf("Capabilities失败必须返回非空UnavailableReason：%+v err=%v", caps, err)
		}
	})
}

func TestRetryableSemanticsAndTransportErrorDetails(t *testing.T) {
	transport := newFakeTransport()
	b := New(transport)
	device := enumerateOne(t, b)

	// 只读原始未包装传输错误 -> Retryable=true
	rawErr := errors.New("transient i2c bus busy")
	transport.readErr = rawErr
	_, err := b.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	var mErr *model.Error
	if !errors.As(err, &mErr) || !mErr.Retryable {
		t.Fatalf("只读瞬时CodeTransport应为Retryable=true：%#v", mErr)
	}

	// 只读 GetVCP 携带 Field 的不可重试 CodeTransport -> 保留 Field、Retryable=false、去重复前缀
	nonRetry := model.NewError(model.CodeTransport, "malformed reply", nil)
	nonRetry.Field = "vcp_value"
	transport.readErr = nonRetry
	_, err = b.GetVCP(context.Background(), device, model.VCPBrightness)
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable || mErr.Field != "vcp_value" {
		t.Fatalf("只读不可重试错误未保留Retryable=false或Field：%#v", mErr)
	}
	if strings.Contains(mErr.Message, "transport: ") {
		t.Fatalf("transportError未消除重复code:前缀：%q", mErr.Message)
	}

	// 写阶段 SetInput / SetVCP 即使内层标记 Retryable=true，外层也必须强制清零为 false
	transport.readErr = nil
	retryableInner := model.NewError(model.CodeTransport, "transient write glitch", nil)
	retryableInner.Retryable = true
	transport.writeErr = retryableInner
	_, err = b.SetInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable {
		t.Fatalf("SetInput写阶段严禁置Retryable=true：%#v", mErr)
	}
	err = b.SetVCP(context.Background(), device, model.VCPBrightness, 50)
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable {
		t.Fatalf("SetVCP写阶段严禁置Retryable=true：%#v", mErr)
	}

	// monitors.close() 即使发生在只读路径，也必须恒置 Retryable=false
	transport.writeErr = nil
	transport.destroyErrors[101] = errors.New("destroy boom")
	_, err = b.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable {
		t.Fatalf("monitors.close()失败严禁置Retryable=true：%#v", mErr)
	}

	// 双错同时发生时：首错 readErr (Retryable=true) 与 destroyErrors 合并，外层 errors.As 命中首个 *model.Error 也必须为 Retryable=false。
	readCause := errors.New("transient read failure")
	destroyCause := errors.New("destroy handle failure")
	readOrig := model.NewError(model.CodeTransport, "transient read", readCause)
	readOrig.Field = "vcp_input"
	readOrig.Retryable = true
	transport.readErr = readOrig
	transport.destroyErrors[101] = destroyCause
	_, err = b.ReadInput(context.Background(), device, standardScheme())
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable || mErr.Field != "vcp_input" {
		t.Fatalf("readErr与destroyErrors同时非空时必须清零Retryable并保留Field：%#v", mErr)
	}
	if !errors.Is(err, readCause) || !errors.Is(err, destroyCause) {
		t.Fatalf("双错合并不得丢失任一cause链：%v", err)
	}
	if !readOrig.Retryable {
		t.Fatalf("不得直接修改原始入参 *model.Error 指针的 Retryable 字段")
	}

	// withDevice: readErr (Retryable=true) 与 cancelErr 同时非空时也必须清零首错 Retryable。
	transport.destroyErrors = make(map[uintptr]error)
	ctx, cancel := context.WithCancel(context.Background())
	transport.onRead = cancel
	_, err = b.ReadInput(ctx, device, standardScheme())
	transport.onRead = nil
	if !errors.As(err, &mErr) || mErr.Retryable || mErr.Field != "vcp_input" {
		t.Fatalf("readErr与cancelErr同时非空时必须清零Retryable并保留Field：%#v", mErr)
	}
	if !errors.Is(err, readCause) || !errors.Is(err, context.Canceled) {
		t.Fatalf("readErr与cancelErr合并不得丢失任一cause链：%v", err)
	}

	// scanMonitors: openErr (Retryable=true) 与 destroyErrors 同时非空时也必须清零首错 Retryable。
	openCause := errors.New("transient open failure")
	openOrig := model.NewError(model.CodeTransport, "transient open", openCause)
	openOrig.Field = "physical_open"
	openOrig.Retryable = true
	transport.readErr = nil
	transport.openErrors["logical-a"] = openOrig
	transport.destroyErrors[101] = destroyCause
	_, err = b.Enumerate(context.Background())
	requireCode(t, err, model.CodeTransport)
	if !errors.As(err, &mErr) || mErr.Retryable || mErr.Field != "physical_open" {
		t.Fatalf("scanMonitors双错合并时必须清零Retryable并保留Field：%#v", mErr)
	}
	if !errors.Is(err, openCause) || !errors.Is(err, destroyCause) || !openOrig.Retryable {
		t.Fatalf("scanMonitors双错合并应保留cause链且不改原指针：%v orig=%#v", err, openOrig)
	}

	// withoutRetry 直接调用不修改原指针，保留 Field 和原 cause 链。
	direct := model.NewError(model.CodeTransport, "direct transient", readCause)
	direct.Field = "f1"
	direct.Retryable = true
	cloned := backend.WithoutRetry(direct)
	var clonedErr *model.Error
	if !errors.As(cloned, &clonedErr) || clonedErr == direct || clonedErr.Retryable || !direct.Retryable || clonedErr.Field != "f1" || !errors.Is(cloned, readCause) {
		t.Fatalf("withoutRetry 必须克隆而非原地修改：direct=%#v cloned=%#v", direct, clonedErr)
	}
}

func TestScanMonitorsFiltersTargetAfterGlobalUniquenessCheck(t *testing.T) {
	transport := newFakeTransport()
	transport.logical = append(transport.logical, LogicalMonitor{ID: "logical-b", Handle: 2})
	second := transport.physical["logical-a"][0]
	second.ID, second.Handle = "physical-b", 102
	transport.physical["logical-b"] = []PhysicalMonitor{second}
	b := New(transport)
	devices, err := b.Enumerate(context.Background())
	if err != nil || len(devices) != 2 {
		t.Fatalf("枚举双屏失败：%v %+v", err, devices)
	}

	// 无关屏 logical-b 发生瞬时打开失败，不得连坐针对 logical-a 的读取。
	transport.openErrors["logical-b"] = errors.New("unrelated monitor transient error")
	openBefore := transport.openCalls
	obs, err := b.ReadInput(context.Background(), devices[0], standardScheme())
	if err != nil || obs.Value == nil || *obs.Value != 17 {
		t.Fatalf("无关屏故障连坐目标屏：%v %+v", err, obs)
	}
	if transport.openCalls-openBefore != 1 {
		t.Fatalf("定向扫描应仅打开目标逻辑屏，实际打开=%d", transport.openCalls-openBefore)
	}

	// 全量逻辑 ID 重复必须在跳过非目标屏前就被拒绝。
	transport.logical = append(transport.logical, LogicalMonitor{ID: "logical-b", Handle: 3})
	_, err = b.ReadInput(context.Background(), devices[0], standardScheme())
	requireCode(t, err, model.CodeIdentityAmbiguous)
}

type threadSafeFakeTransport struct {
	mu    sync.Mutex
	inner *fakeTransport
}

func (s *threadSafeFakeTransport) EnumDisplayMonitors(ctx context.Context) ([]LogicalMonitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.EnumDisplayMonitors(ctx)
}

func (s *threadSafeFakeTransport) GetPhysicalMonitors(ctx context.Context, logical LogicalMonitor) ([]PhysicalMonitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.GetPhysicalMonitors(ctx, logical)
}

func (s *threadSafeFakeTransport) DestroyPhysicalMonitor(monitor PhysicalMonitor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.DestroyPhysicalMonitor(monitor)
}

func (s *threadSafeFakeTransport) GetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8) (uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.GetVCPFeature(ctx, monitor, code)
}

func (s *threadSafeFakeTransport) SetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8, value uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.SetVCPFeature(ctx, monitor, code, value)
}

func TestWindowsBackendConcurrentInterleavingRace(t *testing.T) {
	transport := &threadSafeFakeTransport{inner: newFakeTransport()}
	b := New(transport)
	device := enumerateOne(t, b)
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				switch (id + j) % 5 {
				case 0:
					_, _ = b.Enumerate(ctx)
				case 1:
					_, _ = b.Capabilities(ctx, device)
				case 2:
					_, _ = b.ReadInput(ctx, device, standardScheme())
				case 3:
					_, _ = b.GetVCP(ctx, device, model.VCPBrightness)
				case 4:
					_ = b.SetVCP(ctx, device, model.VCPBrightness, 50)
				}
			}
		}(i)
	}
	wg.Wait()
}
