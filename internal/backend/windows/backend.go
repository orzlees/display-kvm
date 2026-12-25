// Package windows提供可注入的Windows显示器协议后端，原生入口仅在Windows加载系统API。
package windows

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orzlee/displayKvm/internal/backend"
	"github.com/orzlee/displayKvm/internal/model"
)

// LogicalMonitor描述逻辑显示器，Handle仅供本次传输使用，不能释放为物理句柄。
// ID由传输提供，用于重新核验对象；不得仅从枚举数组下标或可复用的裸句柄生成。
type LogicalMonitor struct {
	ID     string
	Handle uintptr
}

// PhysicalMonitor中的Handle属于一次打开操作，必须由DestroyPhysicalMonitor释放。
// ID必须让传输在重新打开时核验同一物理对象，身份不足时应返回明确错误，不能猜测。
// Identity只是共享契约中的匹配线索；Capabilities必须来自传输实际提供的设备能力，
// 不能因系统为Windows、显示名含LG或存在VCP函数就宣称设备支持相应协议。
type PhysicalMonitor struct {
	ID            string
	Handle        uintptr
	Name          string
	Identity      model.IdentityHints
	Capabilities  model.DeviceCapabilities
	lgEDIDHash    string
	lgIdentityErr error
	lgRoute       lgMonitorRoute
}

// Transport隔离枚举、物理句柄与VCP调用，使非Windows宿主不必加载原生API。
// GetPhysicalMonitors即使返回错误，也必须返回已经取得的全部物理句柄供调用方清理；
// 单次打开返回的句柄不得与其他尚未关闭的打开操作共用所有权。
// 销毁操作故意不接收ctx：取消不能跳过清理。同步原生调用若无法抢占，必须等其
// 返回再清理，禁止另起协程后提前返回并释放仍在使用中的句柄。
// 传输应保留实际错误，按共享model.Error区分权限、通路、不可用及不支持；
// SetVCPFeature返回错误不保证未发送，后端不自动重试或转用厂商协议。
type Transport interface {
	EnumDisplayMonitors(ctx context.Context) ([]LogicalMonitor, error)
	GetPhysicalMonitors(ctx context.Context, monitor LogicalMonitor) ([]PhysicalMonitor, error)
	DestroyPhysicalMonitor(monitor PhysicalMonitor) error
	GetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8) (uint32, error)
	SetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8, value uint32) error
}

// vcpMaxTransport是Transport的可选扩展接口，用于在读取通用VCP特性时同时返回驱动上限值。
// 不修改基础Transport 5方法签名，以兼容仅实现GetVCPFeature的既有测试桩。
type vcpMaxTransport interface {
	GetVCPFeatureWithMax(ctx context.Context, monitor PhysicalMonitor, code uint8) (value, maximum uint32, err error)
}

// Backend只保存当前枚举周期的描述信息，不保存物理裸句柄。实际设备操作仍由上层
// 单一写入者串行调度；这里的锁仅保护枚举周期，不创建第二套队列或重试机制。
type Backend struct {
	transport  Transport
	instance   uint64
	mu         sync.RWMutex
	generation uint64
	bindings   map[string]deviceBinding
}

type monitorKey struct {
	logicalID  string
	physicalID string
}

type deviceBinding struct {
	key        monitorKey
	name       string
	identity   model.IdentityHints
	lgEDIDHash string
	lgRoute    lgMonitorRoute
}

type openedMonitor struct {
	key      monitorKey
	physical PhysicalMonitor
}

type monitorSet struct {
	transport Transport
	monitors  []openedMonitor
	closed    bool
}

var instanceSequence atomic.Uint64

var (
	_ backend.Backend       = (*Backend)(nil)
	_ backend.VCPController = (*Backend)(nil)
)

func New(transport Transport) *Backend {
	return &Backend{transport: transport, instance: instanceSequence.Add(1)}
}

// NewNative保留明确的原生构造边界，构造本身不加载DLL、不探测或操作显示器。
// Windows在实际调用时核验系统入口、目标身份与设备能力；注入测试通过或DLL存在
// 都不能替代实际能力证据。其他平台保持明确不可用，不注册跨平台原生实现。
func NewNative() *Backend {
	return New(newPlatformTransport())
}

func (b *Backend) Name() string { return "windows" }

func (b *Backend) Enumerate(ctx context.Context) ([]model.Device, error) {
	// 新的枚举尝试立即终结旧周期，包括枚举失败的情况。否则失败后仍可能用旧引用
	// 操作已经热插拔或替换的设备，不能退回旧列表或第一个候选。
	b.mu.Lock()
	b.generation++
	generation := b.generation
	b.bindings = nil
	b.mu.Unlock()

	monitors, err := b.scanMonitors(ctx, "", true)
	if err != nil {
		slog.Warn("Windows后端枚举显示器失败", "backend", b.Name(), "generation", generation, "code", model.CodeOf(err), "error", err)
		return nil, err
	}
	devices := make([]model.Device, 0, len(monitors.monitors))
	bindings := make(map[string]deviceBinding, len(monitors.monitors))
	for index, monitor := range monitors.monitors {
		id := fmt.Sprintf("windows:%d:%d:%d", b.instance, generation, index)
		devices = append(devices, model.Device{
			BackendID: id, Name: monitor.physical.Name, Identity: monitor.physical.Identity,
		})
		bindings[id] = deviceBinding{key: monitor.key, name: monitor.physical.Name, identity: monitor.physical.Identity, lgEDIDHash: monitor.physical.lgEDIDHash, lgRoute: monitor.physical.lgRoute}
	}
	// 只有完整枚举且全部清理成功后才发布新周期；释放失败不能变成半份成功设备列表。
	if err = errors.Join(monitors.close(), operationError(ctx, "结束Windows显示器枚举", nil, true)); err != nil {
		slog.Warn("Windows后端枚举后清理物理句柄失败", "backend", b.Name(), "generation", generation, "code", model.CodeOf(err), "error", err)
		return nil, err
	}
	b.mu.Lock()
	if b.generation != generation {
		b.mu.Unlock()
		return nil, model.NewError(model.CodeNotFound, "Windows显示器枚举周期已失效", nil)
	}
	b.bindings = bindings
	b.mu.Unlock()
	slog.Debug("Windows后端枚举显示器完成", "backend", b.Name(), "generation", generation, "displays", len(devices))
	return devices, nil
}

func (b *Backend) Capabilities(ctx context.Context, device model.Device) (capabilities model.DeviceCapabilities, err error) {
	// BackendID 含单调递增的 instance:generation:index，绑定快照写入后不可变；
	// 实际存在性与周期有效性仍由下方 withDevice 复核。
	b.mu.RLock()
	binding := b.bindings[device.BackendID]
	b.mu.RUnlock()
	err = b.withDevice(ctx, device, false, true, func(monitor PhysicalMonitor) error {
		capabilities = supportedCapabilities(monitor.Capabilities)
		if lg, ok := b.transport.(lgInputTransport); ok {
			// 必须先执行 checkLGInput，避免在 binding.lgEDIDHash 为空时提前跳过而吞掉
			// monitor.lgIdentityErr 中可能携带的 Errno(5) 等真实权限故障。
			checkErr := lg.checkLGInput(ctx, monitor)
			if checkErr == nil && (binding.lgEDIDHash == "" || monitor.lgEDIDHash != binding.lgEDIDHash || monitor.lgRoute != binding.lgRoute) {
				checkErr = lgUnsupported("LG显示实例EDID或源目标路由与当前枚举绑定不一致，需要重新枚举")
			}
			if checkErr == nil {
				capabilities.Protocols = append(capabilities.Protocols, model.ProtocolLGInputAlt)
				capabilities.UnavailableReason = ""
				// CanReadInput保留标准0x60读回能力。LG方案本身的ReadInput始终拒绝，
				// 既有预览在首次写前强制按目标方案预读，不能用标准读数替代私有读回。
			} else if len(capabilities.Protocols) != 0 {
				// ADL是独立的可选通路，探测失败不能撤销已核验的标准能力；
				// 明确LG提交会重做检查并返回原错误，不静默转成标准VCP或盲写。
			} else if model.CodeOf(checkErr) != model.CodeUnsupportedOperation {
				return checkErr
			} else if monitor.Capabilities.UnavailableReason == "" {
				// 原始标准诊断含失败阶段和系统码，不能被可选LG探测的不支持原因覆盖。
				// 仅无原始诊断时，用具体LG原因替代supportedCapabilities补入的通用提示。
				capabilities.UnavailableReason = checkErr.Error()
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("Windows后端探测显示器能力失败", "backend", b.Name(), "device_id", device.BackendID, "code", model.CodeOf(err), "error", err)
		return model.DeviceCapabilities{UnavailableReason: err.Error()}, err
	}
	return capabilities, nil
}

func (b *Backend) ReadInput(ctx context.Context, device model.Device, scheme model.InputScheme) (observation model.InputObservation, err error) {
	if err = b.validateScheme(scheme); err != nil {
		return observation, err
	}
	if scheme.Protocol == model.ProtocolLGInputAlt {
		return observation, lgUnsupported("LG私有输入协议未提供可靠读回，不能用于预览预读或确认")
	}
	err = b.withDevice(ctx, device, false, true, func(monitor PhysicalMonitor) error {
		if err := requireVCP(monitor, true); err != nil {
			return err
		}
		value, callErr := b.transport.GetVCPFeature(ctx, monitor, scheme.VCPCode)
		if callErr != nil {
			return operationError(ctx, "读取VCP 0x60", callErr, true)
		}
		if value == 0 || value > 65535 {
			return model.NewError(model.CodeTransport, "VCP读回超出有效输入值范围（1至65535），不能当作有效输入", nil)
		}
		current := uint16(value)
		observation = model.InputObservation{Value: &current, ObservedAt: time.Now()}
		slog.Debug("Windows后端读取显示器输入完成", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", current)
		// 同步读回已成功时，即使随后发现取消或释放失败，观测仍是有效历史事实。
		// 保留该值和原时间并同时返回错误，由上层决定是否可用于本次确认。
		return operationError(ctx, "完成VCP 0x60读回", nil, true)
	})
	if err != nil {
		slog.Warn("Windows后端读取显示器输入失败", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "code", model.CodeOf(err), "error", err)
	}
	return observation, err
}

func (b *Backend) SetInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.WriteReceipt, error) {
	if err := b.validateScheme(scheme); err != nil {
		return model.WriteReceipt{}, err
	}
	var sentAt time.Time
	err := b.withDevice(ctx, device, scheme.Protocol == model.ProtocolLGInputAlt, false, func(monitor PhysicalMonitor) error {
		if scheme.Protocol == model.ProtocolLGInputAlt {
			callErr := b.transport.(lgInputTransport).setLGInput(ctx, monitor, scheme.Value)
			if err := operationError(ctx, "提交LG 0x50/0xF4输入命令，失败时不能排除已经发送", callErr, false); err != nil {
				return err
			}
			sentAt = time.Now()
			return nil
		}
		if err := requireVCP(monitor, false); err != nil {
			return err
		}
		callErr := b.transport.SetVCPFeature(ctx, monitor, scheme.VCPCode, uint32(scheme.Value))
		if err := operationError(ctx, "提交VCP 0x60输入命令，失败时不能排除已经发送", callErr, false); err != nil {
			return err
		}
		sentAt = time.Now()
		return nil
	})
	if err != nil {
		// 提交后取消、传输失败或释放失败都可能已经改变输入。失败回执不是发送证据，
		// 也不能证明未发送；上层保留原错误并表达unknown，不能据此盲重试。
		slog.Warn("Windows后端提交显示器输入切换失败", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", scheme.Value, "code", model.CodeOf(err), "error", err)
		return model.WriteReceipt{}, err
	}
	// 成功仅证明本次传输提交；独立ReadInput才提供观测，不能在这里声称画面成功。
	slog.Info("Windows后端已提交显示器输入切换", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", scheme.Value)
	return model.WriteReceipt{SentAt: sentAt}, nil
}

// GetVCP读取通用DDC/CI VCP特性，显式允许value==0，且不强依赖MCCS能力串声明0x60：
// 部分显示器（如LG私有切屏机型）不声明标准0x60，但仍支持亮度/对比度/音量/静音DXVA2读写。
// 驱动明确返回不支持时由nativeError/transportError统一映射为unsupported_operation。
func (b *Backend) GetVCP(ctx context.Context, device model.Device, code uint8) (observation model.VCPObservation, err error) {
	if code == 0 {
		return model.VCPObservation{}, model.NewError(model.CodeInvalidRequest, "VCP特性码必须为1至255", nil)
	}
	err = b.withDevice(ctx, device, false, true, func(monitor PhysicalMonitor) error {
		var value, maximum uint32
		var hasMax bool
		var callErr error
		if maxTransport, ok := b.transport.(vcpMaxTransport); ok {
			value, maximum, callErr = maxTransport.GetVCPFeatureWithMax(ctx, monitor, code)
			hasMax = true
		} else {
			value, callErr = b.transport.GetVCPFeature(ctx, monitor, code)
		}
		if callErr != nil {
			return operationError(ctx, fmt.Sprintf("读取VCP 0x%02X", code), callErr, true)
		}
		if value > 65535 {
			return model.NewError(model.CodeTransport, "VCP读回超出uint16范围，不能截断", nil)
		}
		obs := model.VCPObservation{
			Code:       code,
			Value:      uint16(value),
			ObservedAt: time.Now(),
		}
		if hasMax && maximum > 0 {
			if maximum > 65535 {
				return model.NewError(model.CodeTransport, "VCP最大值超出uint16范围，不能截断", nil)
			}
			maxVal := uint16(maximum)
			obs.MaxValue = &maxVal
		}
		observation = obs
		slog.Debug("Windows后端读取VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", obs.Value, "has_max", obs.MaxValue != nil)
		return operationError(ctx, fmt.Sprintf("完成VCP 0x%02X读回", code), nil, true)
	})
	if err != nil {
		slog.Warn("Windows后端读取VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "code", model.CodeOf(err), "error", err)
	}
	return observation, err
}

// SetVCP写入通用DDC/CI VCP特性，显式允许value==0，不强依赖MCCS 0x60能力声明；
// 驱动明确返回不支持时统一映射为unsupported_operation。
func (b *Backend) SetVCP(ctx context.Context, device model.Device, code uint8, value uint16) error {
	if code == 0 {
		return model.NewError(model.CodeInvalidRequest, "VCP特性码必须为1至255", nil)
	}
	err := b.withDevice(ctx, device, false, false, func(monitor PhysicalMonitor) error {
		callErr := b.transport.SetVCPFeature(ctx, monitor, code, uint32(value))
		return operationError(ctx, fmt.Sprintf("写入VCP 0x%02X", code), callErr, false)
	})
	if err != nil {
		slog.Warn("Windows后端写入VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", value, "code", model.CodeOf(err), "error", err)
		return err
	}
	slog.Debug("Windows后端写入VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", value)
	return nil
}

func (b *Backend) validateScheme(scheme model.InputScheme) error {
	if err := scheme.Validate(); err != nil {
		return err
	}
	if scheme.Protocol == model.ProtocolLGInputAlt {
		if _, ok := b.transport.(lgInputTransport); !ok {
			return model.NewError(model.CodeUnsupportedProtocol, "当前Windows传输未提供LG alternate厂商协议，不能转为标准VCP", nil)
		}
	}
	return nil
}

func supportedCapabilities(reported model.DeviceCapabilities) model.DeviceCapabilities {
	result := model.DeviceCapabilities{UnavailableReason: reported.UnavailableReason}
	for _, protocol := range reported.Protocols {
		if protocol == model.ProtocolVCP {
			result.Protocols = []model.InputProtocol{model.ProtocolVCP}
			result.CanReadInput = reported.CanReadInput
			return result
		}
	}
	if result.UnavailableReason == "" {
		result.UnavailableReason = "设备未提供已实现的Windows输入控制协议"
	}
	return result
}

func requireVCP(monitor PhysicalMonitor, read bool) error {
	capabilities := supportedCapabilities(monitor.Capabilities)
	if len(capabilities.Protocols) == 0 {
		return model.NewError(model.CodeUnsupportedProtocol, "设备未报告标准VCP输入控制能力", nil)
	}
	if capabilities.UnavailableReason != "" {
		return model.NewError(model.CodeBackendUnavailable, "设备的Windows输入控制传输不可用", nil)
	}
	if read && !capabilities.CanReadInput {
		return model.NewError(model.CodeUnsupportedOperation, "设备不支持标准VCP输入读回", nil)
	}
	return nil
}

func (b *Backend) withDevice(ctx context.Context, device model.Device, requireLGIdentity bool, readonly bool, operation func(PhysicalMonitor) error) (err error) {
	if err = operationError(ctx, "开始Windows显示器操作", nil, readonly); err != nil {
		return err
	}
	if b.transport == nil {
		return model.NewError(model.CodeBackendUnavailable, "Windows显示器传输未配置，原生适配不可用", nil)
	}
	b.mu.RLock()
	binding, found := b.bindings[device.BackendID]
	generation := b.generation
	b.mu.RUnlock()
	if !found {
		return model.NewError(model.CodeNotFound, "设备不属于当前Windows后端枚举周期", nil)
	}
	monitors, err := b.scanMonitors(ctx, binding.key.logicalID, readonly)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := monitors.close()
		cancelErr := operationError(ctx, "结束Windows显示器操作", nil, readonly)
		if closeErr != nil || cancelErr != nil {
			err = withoutRetry(err)
		}
		err = errors.Join(err, closeErr, cancelErr)
	}()
	for _, monitor := range monitors.monitors {
		if monitor.key != binding.key {
			continue
		}
		if monitor.physical.Name != binding.name || monitor.physical.Identity != binding.identity {
			return model.NewError(model.CodeUnreachable, "Windows显示器身份已变化，需要重新枚举和确认", nil)
		}
		// LG依赖的EDID快照独立于标准身份，SetupAPI暂时不可用不能使已有0x60路径退化。
		// 只有私有写入才要求本周期EDID始终一致；新出现证据也必须先重新枚举确认。
		if requireLGIdentity && (monitor.physical.lgEDIDHash != binding.lgEDIDHash || monitor.physical.lgRoute != binding.lgRoute) {
			return model.NewError(model.CodeUnreachable, "LG显示实例EDID或源目标路由已变化，需要重新枚举和确认", nil)
		}
		b.mu.RLock()
		current := b.generation == generation
		b.mu.RUnlock()
		if !current {
			return model.NewError(model.CodeNotFound, "设备所属Windows显示器枚举周期已失效", nil)
		}
		if err = operationError(ctx, "访问Windows物理显示器前检查取消", nil, readonly); err != nil {
			return err
		}
		return operation(monitor.physical)
	}
	return model.NewError(model.CodeUnreachable, "原Windows显示器对象已不在当前通路，不能选择其他候选", nil)
}

func (b *Backend) scanMonitors(ctx context.Context, targetLogicalID string, readonly bool) (set *monitorSet, err error) {
	if err = operationError(ctx, "开始枚举Windows显示器", nil, readonly); err != nil {
		return nil, err
	}
	if b.transport == nil {
		return nil, model.NewError(model.CodeBackendUnavailable, "Windows显示器传输未配置，原生适配不可用", nil)
	}
	set = &monitorSet{transport: b.transport}
	defer func() {
		if err != nil {
			if closeErr := set.close(); closeErr != nil {
				err = errors.Join(withoutRetry(err), closeErr)
			}
			set = nil
		}
	}()
	logicalMonitors, callErr := b.transport.EnumDisplayMonitors(ctx)
	if err = operationError(ctx, "枚举Windows逻辑显示器", callErr, readonly); err != nil {
		return set, err
	}
	// 先完成全量逻辑显示器ID非空与唯一性核验，再按targetLogicalID跳过非目标屏物理打开，
	// 避免定向扫描漏检重复逻辑屏，同时防止无关屏瞬时故障连坐目标操作。
	logicalIDs := make(map[string]bool, len(logicalMonitors))
	for _, logical := range logicalMonitors {
		if logical.ID == "" || logicalIDs[logical.ID] {
			return set, model.NewError(model.CodeIdentityAmbiguous, "逻辑显示器缺少可核验的唯一对象标记", nil)
		}
		logicalIDs[logical.ID] = true
	}
	physicalIDs := make(map[monitorKey]bool)
	handles := make(map[uintptr]bool)
	for _, logical := range logicalMonitors {
		if targetLogicalID != "" && logical.ID != targetLogicalID {
			continue
		}
		if err = operationError(ctx, "打开Windows物理显示器前检查取消", nil, readonly); err != nil {
			return set, err
		}
		physicalMonitors, openErr := b.transport.GetPhysicalMonitors(ctx, logical)
		var ownershipErr error
		// 部分失败和取消可能同时带回已取得的句柄，必须先完整登记所有权，再处理错误。
		// 重复的非零句柄只登记一次，避免异常传输导致重复释放；零句柄不代表有效资源。
		for _, physical := range physicalMonitors {
			if physical.Handle == 0 || handles[physical.Handle] {
				ownershipErr = errors.Join(ownershipErr, model.NewError(model.CodeTransport, "物理显示器传输返回无效或重复句柄", nil))
				continue
			}
			handles[physical.Handle] = true
			key := monitorKey{logicalID: logical.ID, physicalID: physical.ID}
			set.monitors = append(set.monitors, openedMonitor{key: key, physical: physical})
			if physical.ID == "" || physicalIDs[key] {
				ownershipErr = errors.Join(ownershipErr, model.NewError(model.CodeIdentityAmbiguous, "物理显示器缺少可核验的唯一对象标记", nil))
			}
			physicalIDs[key] = true
		}
		// 若存在无效/重复句柄等所有权异常，强制readonly=false，防openErr瞬时可重试标志覆盖ownershipErr。
		if err = operationError(ctx, "取得Windows物理显示器", errors.Join(openErr, ownershipErr), readonly && ownershipErr == nil); err != nil {
			return set, err
		}
	}
	if err = operationError(ctx, "完成Windows物理显示器枚举", nil, readonly); err != nil {
		return set, err
	}
	return set, nil
}

func (set *monitorSet) close() error {
	if set.closed {
		return nil
	}
	set.closed = true
	var result error
	for _, monitor := range set.monitors {
		if err := set.transport.DestroyPhysicalMonitor(monitor.physical); err != nil {
			// 一次释放失败也继续清理其余物理句柄。保留每个失败的原始原因和阶段，
			// 不重试销毁未知状态的句柄，也绝不对逻辑HMONITOR调用物理句柄释放接口。
			slog.Warn("释放Windows物理显示器句柄失败", "logical_id", monitor.key.logicalID, "physical_id", monitor.key.physicalID, "error", err)
			result = errors.Join(result, transportError("释放Windows物理显示器", err, false))
		}
	}
	return result
}

func operationError(ctx context.Context, stage string, cause error, readonly bool) error {
	return transportError(stage, errors.Join(cause, ctx.Err()), readonly)
}

func transportError(stage string, cause error, readonly bool) error {
	if cause == nil {
		return nil
	}
	code := model.CodeOf(cause)
	var classified *model.Error
	hasClassified := errors.As(cause, &classified) && classified != nil
	if !hasClassified && code != model.CodeCanceled && code != model.CodeTimeout {
		switch {
		case errors.Is(cause, fs.ErrPermission):
			code = model.CodePermissionDenied
		case errors.Is(cause, fs.ErrNotExist):
			code = model.CodeUnreachable
		case errors.Is(cause, errors.ErrUnsupported) || nativeUnsupported(cause):
			code = model.CodeUnsupportedOperation
		default:
			code = model.CodeTransport
		}
	}
	// model.Error的可见文本不展开cause，需在消息中保留底层API阶段和原码，
	// 避免再次包装后丢失诊断依据；同一cause仍用于错误链和既有分类。
	// 若内层已为*model.Error则只取Message，消除重复"code:"前缀。
	err := model.NewError(code, stage+"失败："+causeDetail(cause), cause)
	if hasClassified && classified.Field != "" {
		err.Field = classified.Field
	}
	// 仅只读路径的瞬时CodeTransport允许重试（未分类原始传输错误或内层已标记Retryable）；
	// 写阶段（readonly=false）与monitors.close()恒置Retryable=false。
	if readonly && err.Code == model.CodeTransport {
		err.Retryable = classified == nil || classified.Retryable
	} else {
		err.Retryable = false
	}
	return err
}

// withoutRetry 克隆 *model.Error 并强制清除 Retryable，保留 Field 与原 cause 链，
// 防止双错 errors.Join 时首错的 Retryable=true 污染外层 errors.As 判定，且不修改原指针。
func withoutRetry(err error) error {
	if err == nil {
		return nil
	}
	var classified *model.Error
	if !errors.As(err, &classified) || classified == nil || !classified.Retryable {
		return err
	}
	cloned := model.NewError(classified.Code, classified.Message, classified.Unwrap())
	cloned.Field = classified.Field
	cloned.Retryable = false
	if err == classified {
		return cloned
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		subs := multi.Unwrap()
		next := make([]error, 0, len(subs))
		for _, sub := range subs {
			next = append(next, withoutRetry(sub))
		}
		return errors.Join(next...)
	}
	return errors.Join(cloned, err)
}
