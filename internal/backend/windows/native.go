package windows

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	maxNativeDisplayItems = 4096
	maxNativeCapabilities = 1 << 16
	maxCapabilityDepth    = 32
	nativeTopologyTries   = 3
)

type nativeLUID struct {
	LowPart  uint32
	HighPart int32
}

type nativeDisplayID struct {
	Adapter nativeLUID
	ID      uint32
}

type nativeDisplayPath struct {
	Source nativeDisplayID
	Target nativeDisplayID
}

type nativeTargetName struct {
	Path         string
	FriendlyName string
	source       nativeDisplayID
	target       nativeDisplayID
	gdi          string
}

type nativePhysicalMonitor struct {
	Handle      uintptr
	Description string
}

// nativeAPI保持原生调用边界，宿主测试只替换系统入口，仍执行真实身份映射和能力解析。
// 返回物理句柄的调用即使失败也必须交回已填充的句柄，交由共享Backend统一释放。
type nativeAPI interface {
	probe() error
	displayConfigBufferSizes() (uint32, uint32, error)
	queryDisplayConfig(pathCount, modeCount uint32) ([]nativeDisplayPath, error)
	sourceName(nativeDisplayID) (string, error)
	targetName(nativeDisplayID) (nativeTargetName, error)
	enumDisplayMonitors() ([]uintptr, error)
	monitorName(uintptr) (string, error)
	physicalMonitorCount(uintptr) (uint32, error)
	physicalMonitors(uintptr, uint32) ([]nativePhysicalMonitor, error)
	capabilitiesLength(uintptr) (uint32, error)
	capabilities(uintptr, uint32) ([]byte, error)
	getVCP(uintptr, uint8) (value, maximum uint32, err error)
	setVCP(uintptr, uint8, uint32) error
	destroyPhysicalMonitor(uintptr) error
}

type nativeTransport struct{ api nativeAPI }

var (
	_ Transport       = (*nativeTransport)(nil)
	_ vcpMaxTransport = (*nativeTransport)(nil)
)

func newNativeTransport(api nativeAPI) *nativeTransport { return &nativeTransport{api: api} }

func (t *nativeTransport) EnumDisplayMonitors(ctx context.Context) ([]LogicalMonitor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := t.api.probe(); err != nil {
		return nil, nativeError("加载Windows显示器API", err)
	}
	mapping, err := t.displayMapping(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	handles, err := t.api.enumDisplayMonitors()
	if err != nil {
		return nil, nativeError("EnumDisplayMonitors", err)
	}
	if len(handles) > maxNativeDisplayItems {
		return nil, nativeInvalid("EnumDisplayMonitors返回的数量超出安全上限")
	}
	result := make([]LogicalMonitor, 0, len(handles))
	seenHandles, seenPaths := make(map[uintptr]bool), make(map[string]bool)
	for _, handle := range handles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if handle == 0 || seenHandles[handle] {
			return nil, nativeAmbiguous("逻辑显示器句柄为空或重复")
		}
		seenHandles[handle] = true
		gdi, err := t.api.monitorName(handle)
		if err != nil {
			return nil, nativeError("GetMonitorInfoW", err)
		}
		path, ok := mapping[normalizeNativeName(gdi)]
		if !ok || path.Path == "" || seenPaths[path.Path] {
			return nil, nativeAmbiguous("逻辑显示器无法唯一关联活动目标路径")
		}
		seenPaths[path.Path] = true
		result = append(result, LogicalMonitor{ID: path.Path, Handle: handle})
	}
	return result, ctx.Err()
}

// displayMapping仅接受一个活动source对应一个target且目标路径唯一的拓扑。
// 克隆输出和缺路径不能依靠数组顺序、友好名称或可复用的HMONITOR猜测身份。
func (t *nativeTransport) displayMapping(ctx context.Context) (map[string]nativeTargetName, error) {
	var paths []nativeDisplayPath
	for attempt := 0; attempt < nativeTopologyTries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pathCount, modeCount, err := t.api.displayConfigBufferSizes()
		if err != nil {
			if errors.Is(err, syscall.Errno(122)) && attempt+1 < nativeTopologyTries {
				continue
			}
			return nil, nativeError("GetDisplayConfigBufferSizes", err)
		}
		if pathCount > maxNativeDisplayItems || modeCount > maxNativeDisplayItems {
			return nil, nativeInvalid("活动显示拓扑数量超出安全上限")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		paths, err = t.api.queryDisplayConfig(pathCount, modeCount)
		if err != nil {
			// 只有API明确报告缓冲区因拓扑竞争不足时重查；未知失败不能变成回退或重试。
			if errors.Is(err, syscall.Errno(122)) && attempt+1 < nativeTopologyTries {
				continue
			}
			return nil, nativeError("QueryDisplayConfig", err)
		}
		if len(paths) > int(pathCount) {
			return nil, nativeInvalid("QueryDisplayConfig返回数量超过提供的缓冲区")
		}
		break
	}
	mapping := make(map[string]nativeTargetName, len(paths))
	seenSources, seenTargets, seenPaths := make(map[nativeDisplayID]bool), make(map[nativeDisplayID]bool), make(map[string]bool)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seenSources[path.Source] || seenTargets[path.Target] {
			return nil, nativeAmbiguous("活动source或target并非一对一关系，不能按顺序关联显示器")
		}
		seenSources[path.Source], seenTargets[path.Target] = true, true
		gdi, err := t.api.sourceName(path.Source)
		if err != nil {
			return nil, nativeError("DisplayConfigGetDeviceInfo(source)", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, err := t.api.targetName(path.Target)
		if err != nil {
			return nil, nativeError("DisplayConfigGetDeviceInfo(target)", err)
		}
		gdi, target.Path = normalizeNativeName(gdi), normalizeNativeName(target.Path)
		if gdi == "" || target.Path == "" || strings.ContainsRune(gdi, 0) || strings.ContainsRune(target.Path, 0) || seenPaths[target.Path] {
			return nil, nativeAmbiguous("活动显示目标缺少唯一的GDI名称或monitorDevicePath")
		}
		if _, exists := mapping[gdi]; exists {
			return nil, nativeAmbiguous("同一GDI名称对应多个活动显示目标")
		}
		seenPaths[target.Path] = true
		target.source, target.target = path.Source, path.Target
		target.gdi = gdi
		mapping[gdi] = target
	}
	return mapping, ctx.Err()
}

// targetForMonitor在打开前后复核拓扑；HMONITOR可能在同步打开期间因热插拔改变关联。
// 仅在打开前检查会把已经取得的替换设备句柄错误标为旧路径，导致后续身份核验失效。
func (t *nativeTransport) targetForMonitor(ctx context.Context, monitor LogicalMonitor) (nativeTargetName, error) {
	mapping, err := t.displayMapping(ctx)
	if err != nil {
		return nativeTargetName{}, err
	}
	gdi, err := t.api.monitorName(monitor.Handle)
	if err != nil {
		return nativeTargetName{}, nativeError("GetMonitorInfoW", err)
	}
	target, ok := mapping[normalizeNativeName(gdi)]
	if !ok || target.Path == "" || target.Path != monitor.ID {
		return nativeTargetName{}, model.NewError(model.CodeUnreachable, "Windows显示目标路径在打开期间已经变化", nil)
	}
	return target, ctx.Err()
}

func (t *nativeTransport) GetPhysicalMonitors(ctx context.Context, monitor LogicalMonitor) ([]PhysicalMonitor, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := t.targetForMonitor(ctx, monitor)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	count, err := t.api.physicalMonitorCount(monitor.Handle)
	if err != nil {
		// 尚未取得真实HANDLE时无法发布不可用设备；保留原错误让共享扫描失败并清理
		// 此前屏幕的句柄，不能无声跳过失败或构造假句柄来伪装成功枚举。
		return nil, nativeError("GetNumberOfPhysicalMonitorsFromHMONITOR", err)
	}
	if count == 0 {
		return nil, nil
	}
	if count > maxNativeDisplayItems {
		return nil, nativeInvalid("物理显示器数量超出安全上限")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	physical, openErr := t.api.physicalMonitors(monitor.Handle, count)
	result := make([]PhysicalMonitor, 0, len(physical))
	for _, item := range physical {
		name := item.Description
		if name == "" {
			name = target.FriendlyName
		}
		if name == "" {
			name = target.Path
		}
		result = append(result, PhysicalMonitor{
			ID: target.Path, Handle: item.Handle, Name: name,
			Identity: model.IdentityHints{Path: target.Path},
		})
	}
	// 从这里起，即使适配、取消或能力查询失败，也必须把所有已取得句柄交回Backend。
	if openErr != nil {
		return result, nativeError("GetPhysicalMonitorsFromHMONITOR", openErr)
	}
	if count != 1 || len(result) != 1 {
		return result, nativeAmbiguous("HMONITOR不能唯一对应一个物理显示器，禁止按描述或顺序猜测")
	}
	if result[0].Handle == 0 {
		return result, nativeInvalid("GetPhysicalMonitorsFromHMONITOR返回空句柄")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result[0].Capabilities, err = t.monitorCapabilities(ctx, result[0].Handle)
	if err != nil {
		return result, err
	}
	if api, ok := t.api.(nativeLGAPI); ok {
		result[0].lgRoute = lgRouteForTarget(target)
		// EDID是LG身份链的额外证据，标准DDC不依赖SetupAPI或ADL。读取失败不阻断
		// 标准屏枚举；LG检查会重新读取并明确拒绝缺证，不会把空摘要当成可写能力。
		if data, readErr := api.monitorEDID(target.Path); readErr == nil {
			if edid, validErr := validatedLGEDID(data); validErr == nil {
				result[0].lgEDIDHash = lgEDIDHash(edid)
			} else {
				result[0].lgIdentityErr = validErr
			}
		} else {
			result[0].lgIdentityErr = readErr
		}
	}
	// 在能力探测与可选EDID采集全部完成后统一复核拓扑一次，合并冗余QueryDisplayConfig，
	// 并同时校验target.Path与源/目标路由一致。
	afterTarget, err := t.targetForMonitor(ctx, monitor)
	if err != nil {
		return result, err
	}
	if afterTarget.Path != target.Path || lgRouteForTarget(afterTarget) != lgRouteForTarget(target) {
		return result, model.NewError(model.CodeUnreachable, "Windows显示目标路径或路由在打开期间已经变化", nil)
	}
	return result, nil
}

func (t *nativeTransport) monitorCapabilities(ctx context.Context, handle uintptr) (model.DeviceCapabilities, error) {
	length, err := t.api.capabilitiesLength(handle)
	if err != nil {
		return nativeCapabilityFailure("GetCapabilitiesStringLength", err)
	}
	if length < 1 || length > maxNativeCapabilities {
		return model.DeviceCapabilities{}, nativeInvalid("GetCapabilitiesStringLength返回不可信的能力串长度")
	}
	if err := ctx.Err(); err != nil {
		return model.DeviceCapabilities{}, err
	}
	data, err := t.api.capabilities(handle, length)
	if err != nil {
		return nativeCapabilityFailure("CapabilitiesRequestAndCapabilitiesReply", err)
	}
	if len(data) != int(length) {
		return model.DeviceCapabilities{}, nativeInvalid("能力串缓冲区长度与API声明不一致")
	}
	supported, err := parseNativeCapabilities(data)
	if err != nil {
		return model.DeviceCapabilities{}, err
	}
	if !supported {
		return model.DeviceCapabilities{UnavailableReason: "显示器MCCS能力未声明VCP 0x60，标准输入支持状态未知，禁止盲写"}, nil
	}
	return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP}, CanReadInput: true}, ctx.Err()
}

func nativeCapabilityFailure(stage string, cause error) (model.DeviceCapabilities, error) {
	err := nativeError(stage, cause)
	if nativeUnsupported(cause) || nativeCapabilityUnsupported(cause) {
		// 明确的不支持或仅限能力探测阶段的DDC异常（0xC0262581无0x6E从机、
		// 0xC0262587无效能力串、0xC0262589无效命令码）仅隔离当前屏；
		// 严禁将其放宽进全局nativeUnsupported，避免SetVCP/GetVCP误判为不支持。
		return model.DeviceCapabilities{UnavailableReason: "显示器不支持原生DDC输入能力：" + err.Error()}, nil
	}
	return model.DeviceCapabilities{}, err
}

func nativeCapabilityUnsupported(err error) bool {
	return errors.Is(err, syscall.Errno(0xc0262581)) || // ERROR_GRAPHICS_I2C_DEVICE_DOES_NOT_EXIST (no 0x6E slave)
		errors.Is(err, syscall.Errno(0xc0262587)) || // ERROR_GRAPHICS_INVALID_CAPABILITIES_STRING
		errors.Is(err, syscall.Errno(0xc0262589)) // ERROR_GRAPHICS_DDCCI_INVALID_MESSAGE_COMMAND
}

func (t *nativeTransport) DestroyPhysicalMonitor(monitor PhysicalMonitor) error {
	return nativeError("DestroyPhysicalMonitor", t.api.destroyPhysicalMonitor(monitor.Handle))
}

func (t *nativeTransport) GetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8) (uint32, error) {
	value, _, err := t.GetVCPFeatureWithMax(ctx, monitor, code)
	return value, err
}

// GetVCPFeatureWithMax同时返回驱动报告的当前值与最大值，供通用VCP读取保留连续特性上限；
// 0x60输入读取仍通过GetVCPFeature忽略maximum，不把驱动上限当作端口号范围。
func (t *nativeTransport) GetVCPFeatureWithMax(ctx context.Context, monitor PhysicalMonitor, code uint8) (uint32, uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	value, maximum, err := t.api.getVCP(monitor.Handle, code)
	if err != nil {
		return 0, 0, nativeError("GetVCPFeatureAndVCPFeatureReply", err)
	}
	// 成功读回是已发生的观测。不能在这里用随后取消替换成功值；共享Backend先记录
	// 值和时间，再合并取消与清理错误，保持历史观测可追溯。
	return value, maximum, nil
}

func (t *nativeTransport) SetVCPFeature(ctx context.Context, monitor PhysicalMonitor, code uint8, value uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Win32 DDC调用同步且不可抢占。不启动后台协程或提前释放使用中的句柄；写后取消
	// 由共享Backend合并为失败及零回执，上层据此表达unknown而不是自动重发。
	return nativeError("SetVCPFeature", t.api.setVCP(monitor.Handle, code, value))
}

func normalizeNativeName(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func nativeAmbiguous(message string) error {
	return model.NewError(model.CodeIdentityAmbiguous, message, nil)
}

func nativeInvalid(message string) error { return model.NewError(model.CodeTransport, message, nil) }

func nativeUnsupported(err error) bool {
	// 只认可明确的不支持结果。ERROR_GEN_FAILURE等未知失败不能被伪装成内屏不支持。
	return errors.Is(err, syscall.Errno(50)) || // ERROR_NOT_SUPPORTED
		errors.Is(err, syscall.Errno(0xc0262580)) || // ERROR_GRAPHICS_I2C_NOT_SUPPORTED
		errors.Is(err, syscall.Errno(0xc0262584)) // ERROR_GRAPHICS_DDCCI_VCP_NOT_SUPPORTED
}

// windowsSystemPathPattern 匹配盘符绝对路径与常规 UNC 共享路径，刻意排除 \\.\ 与 \\?\ 设备命名空间路径。
var windowsSystemPathPattern = regexp.MustCompile(`(?i)(^|[^a-z0-9_\\])(?:[a-z]:[\\/][^\s"'` + "`" + `,;:()\[\]{}<>|，；：（）]+|\\\\[^.\s\\/?*"'<>|:][^\\\s/"'<>|:]*\\[^\s"'` + "`" + `,;:()\[\]{}<>|，；：（）]+)`)

func redactWindowsSystemPath(text string) string {
	return windowsSystemPathPattern.ReplaceAllString(text, "${1}[路径]")
}

func causeDetail(cause error) string {
	if cause == nil {
		return ""
	}
	if classified, ok := cause.(*model.Error); ok && classified != nil {
		return classified.Message
	}
	if multi, ok := cause.(interface{ Unwrap() []error }); ok {
		subs := multi.Unwrap()
		parts := make([]string, 0, len(subs))
		for _, sub := range subs {
			if sub != nil {
				parts = append(parts, causeDetail(sub))
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	var classified *model.Error
	if errors.As(cause, &classified) && classified != nil {
		return classified.Message
	}
	return cause.Error()
}

func nativeError(stage string, cause error) error {
	if cause == nil {
		return nil
	}
	code := model.CodeTransport
	var classified *model.Error
	hasClassified := errors.As(cause, &classified) && classified != nil
	var errno syscall.Errno
	hasErrno := errors.As(cause, &errno)
	detail := causeDetail(cause)
	if hasClassified {
		code = classified.Code
	} else if hasErrno {
		cause = fmt.Errorf("Win32 %d (0x%08X): %w", uint32(errno), uint32(errno), cause)
		detail = fmt.Sprintf("Win32 %d (0x%08X): %s", uint32(errno), uint32(errno), detail)
		switch errno {
		case 5:
			code = model.CodePermissionDenied
		case 126, 127, 1157:
			code = model.CodeBackendUnavailable
		case 6, 1167, 0xc0262581, 0xc026258c, 0xc026258d:
			code = model.CodeUnreachable
		default:
			if nativeUnsupported(cause) {
				code = model.CodeUnsupportedOperation
			}
		}
	}
	// model.Error的文本不自动包含cause；公共Message剥离Windows盘符/UNC绝对路径
	// 并保留原码，原始未脱敏cause仍留在错误链中以保证errors.Is(err, syscall.Errno(126))。
	err := model.NewError(code, stage+"失败："+redactWindowsSystemPath(detail), cause)
	if hasClassified && classified.Field != "" {
		err.Field = classified.Field
	}
	// 仅真实瞬时Win32 CodeTransport置Retryable=true；nativeInvalid、取消、超时、
	// 权限、失联、不可用及不支持均保持Retryable=false。
	if err.Code == model.CodeTransport && (!hasClassified || classified.Retryable) {
		err.Retryable = true
	}
	return err
}

// redactNativeStageError 复用 nativeError 的错误码与 Retryable 分类，
// 并以不含系统绝对路径的固定文案重建公共错误，保留原 cause 链。
func redactNativeStageError(stage, message string, cause error) error {
	classified := nativeError(stage, cause)
	retryable := false
	var mErr *model.Error
	if errors.As(classified, &mErr) && mErr != nil {
		retryable = mErr.Retryable
	}
	err := model.NewError(model.CodeOf(classified), message, cause)
	err.Retryable = retryable
	return err
}

func nativeBOOLResult(stage string, result uintptr, cause error) error {
	if result != 0 {
		return nil
	}
	if cause == nil || errors.Is(cause, syscall.Errno(0)) {
		cause = errors.New("系统调用返回FALSE但未提供扩展错误码")
	}
	return nativeError(stage, cause)
}

// parseNativeCapabilities只解释根能力串的vcp分区；model/name中的“60”不能证明支持。
// 长度、NUL、嵌套深度和十六进制token都来自不可信设备，必须在读取和转换前有界校验。
// 兼容空串"\x00"、无根括号以及逗号分隔，但不放松括号闭合与token语法校验。
func parseNativeCapabilities(data []byte) (bool, error) {
	if len(data) == 1 && data[0] == 0 {
		return false, nil
	}
	if len(data) < 1 || len(data) > maxNativeCapabilities || data[len(data)-1] != 0 || bytes.IndexByte(data[:len(data)-1], 0) >= 0 {
		return false, nativeInvalid("MCCS能力串缺少正确的NUL边界")
	}
	text := strings.TrimSpace(string(data[:len(data)-1]))
	if text == "" {
		return false, nativeInvalid("MCCS能力串内容为空")
	}
	offset, end := 0, len(text)
	if text[0] == '(' {
		closeAt, err := nativeCapabilityEnd(text, 0)
		if err != nil || closeAt != len(text)-1 {
			return false, nativeInvalid("MCCS能力串括号损坏或存在额外数据")
		}
		offset, end = 1, closeAt
	}
	found, supported := false, false
	for offset < end {
		for offset < end && nativeCapabilitySep(text[offset]) {
			offset++
		}
		if offset == end {
			break
		}
		start := offset
		for offset < end && !nativeCapabilitySep(text[offset]) && text[offset] != '(' && text[offset] != ')' {
			if text[offset] < 0x20 && !nativeSpace(text[offset]) {
				return false, nativeInvalid("MCCS能力串含非法控制字符")
			}
			offset++
		}
		name := text[start:offset]
		for offset < end && nativeCapabilitySep(text[offset]) {
			offset++
		}
		if name == "" || offset >= end || text[offset] != '(' {
			return false, nativeInvalid("MCCS能力分区缺少名称或括号")
		}
		closeAt, err := nativeCapabilityEnd(text, offset)
		if err != nil {
			return false, err
		}
		if strings.EqualFold(name, "vcp") {
			if found {
				return false, nativeInvalid("MCCS能力串含重复vcp分区")
			}
			found = true
			supported, err = nativeVCPSection(text[offset+1 : closeAt])
			if err != nil {
				return false, err
			}
		}
		offset = closeAt + 1
	}
	return supported, nil
}

func nativeCapabilityEnd(text string, start int) (int, error) {
	depth := 0
	for offset := start; offset < len(text); offset++ {
		switch text[offset] {
		case '(':
			depth++
			if depth > maxCapabilityDepth {
				return 0, nativeInvalid("MCCS能力串嵌套超过安全上限")
			}
		case ')':
			depth--
			if depth == 0 {
				return offset, nil
			}
		}
		if text[offset] < 0x20 && !nativeSpace(text[offset]) {
			return 0, nativeInvalid("MCCS能力串含非法控制字符")
		}
	}
	return 0, nativeInvalid("MCCS能力串括号未闭合")
}

func nativeVCPSection(text string) (bool, error) {
	supported := false
	for offset := 0; offset < len(text); {
		for offset < len(text) && nativeCapabilitySep(text[offset]) {
			offset++
		}
		if offset == len(text) {
			break
		}
		start := offset
		for offset < len(text) && !nativeCapabilitySep(text[offset]) && text[offset] != '(' && text[offset] != ')' {
			offset++
		}
		token := text[start:offset]
		if len(token) == 0 || len(token) > 2 {
			return false, nativeInvalid("MCCS VCP特性代码无效")
		}
		feature, err := strconv.ParseUint(token, 16, 8)
		if err != nil {
			return false, nativeInvalid("MCCS VCP特性代码不是完整十六进制token")
		}
		if feature == 0x60 {
			supported = true
		}
		for offset < len(text) && nativeCapabilitySep(text[offset]) {
			offset++
		}
		if offset < len(text) && text[offset] == '(' {
			end, err := nativeCapabilityEnd(text, offset)
			if err != nil {
				return false, err
			}
			// 输入值仅校验真实语法，不推导HDMI/DP含义；目标值继续使用现有配置uint16。
			values := strings.FieldsFunc(text[offset+1:end], func(c rune) bool {
				return c == '(' || c == ')' || c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ','
			})
			for _, value := range values {
				if len(value) > 4 {
					return false, nativeInvalid("MCCS VCP值超出uint16范围")
				}
				if _, err := strconv.ParseUint(value, 16, 16); err != nil {
					return false, nativeInvalid("MCCS VCP值不是完整十六进制token")
				}
			}
			offset = end + 1
		}
	}
	return supported, nil
}

func nativeSpace(c byte) bool         { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
func nativeCapabilitySep(c byte) bool { return nativeSpace(c) || c == ',' }
