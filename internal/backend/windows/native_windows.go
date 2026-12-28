//go:build windows

package windows

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/winsec"
)

const qdcOnlyActivePaths = 2

type winPathSourceInfo struct {
	Adapter     nativeLUID
	ID          uint32
	ModeInfoIdx uint32
	StatusFlags uint32
}

type winPathTargetInfo struct {
	Adapter          nativeLUID
	ID               uint32
	ModeInfoIdx      uint32
	OutputTechnology uint32
	Rotation         uint32
	Scaling          uint32
	RefreshRate      struct{ Numerator, Denominator uint32 }
	ScanlineOrdering uint32
	TargetAvailable  int32
	StatusFlags      uint32
}

type winPathInfo struct {
	Source winPathSourceInfo
	Target winPathTargetInfo
	Flags  uint32
}

// 模式union只作为QueryDisplayConfig的有界输出缓冲区，不解释模式或EDID身份。
// uint64数组保留64位Windows union的自然对齐，头16字节加48字节内容共64字节。
type winModeInfo struct {
	InfoType uint32
	ID       uint32
	Adapter  nativeLUID
	Data     [6]uint64
}

type winDeviceInfoHeader struct {
	Type    uint32
	Size    uint32
	Adapter nativeLUID
	ID      uint32
}

type winSourceDeviceName struct {
	Header  winDeviceInfoHeader
	GDIName [32]uint16
}

type winTargetDeviceName struct {
	Header           winDeviceInfoHeader
	Flags            uint32
	OutputTechnology uint32
	EDIDManufacturer uint16
	EDIDProduct      uint16
	Connector        uint32
	FriendlyName     [64]uint16
	DevicePath       [128]uint16
}

type winRect struct{ Left, Top, Right, Bottom int32 }

type winMonitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
	Device  [32]uint16
}

type winPhysicalMonitor struct {
	Handle      uintptr
	Description [128]uint16
}

type winProcedures struct {
	enumMonitors *syscall.LazyProc
	monitorInfo  *syscall.LazyProc
	bufferSizes  *syscall.LazyProc
	queryConfig  *syscall.LazyProc
	deviceInfo   *syscall.LazyProc
	physicalNum  *syscall.LazyProc
	physical     *syscall.LazyProc
	capLength    *syscall.LazyProc
	capReply     *syscall.LazyProc
	getVCP       *syscall.LazyProc
	setVCP       *syscall.LazyProc
	destroy      *syscall.LazyProc
}

// 仅系统绑定和无捕获回调按进程缓存；系统绑定仅缓存成功结果，瞬时加载失败可重试。
// winCallbackOnce 维持独立 sync.Once 以避免耗尽有限的 syscall.NewCallback 槽位。
// 每次枚举的句柄和上下文仅在同步调用期间暂存并随 defer 清理，不进入全局业务状态。
var (
	winProceduresMu   sync.Mutex
	winBindings       *winProcedures
	winLoadProcedures = loadWindowsProcedures
	winCallbackOnce   sync.Once
	winCallback       uintptr
	winEnumMu         sync.Mutex
	winEnumNext       uintptr
	winEnumStates     = make(map[uintptr]*winMonitorEnumeration)
)

type windowsNativeAPI struct{}

func newPlatformTransport() Transport { return newNativeTransport(windowsNativeAPI{}) }

func windowsProcedures() (*winProcedures, error) {
	winProceduresMu.Lock()
	defer winProceduresMu.Unlock()
	if winBindings != nil {
		return winBindings, nil
	}
	bindings, err := winLoadProcedures()
	if err != nil {
		return nil, err
	}
	winBindings = bindings
	return winBindings, nil
}

func loadWindowsProcedures() (*winProcedures, error) {
	// 统一经 winsec 从真实系统目录绝对路径加载 user32/dxva2，避免按工作目录或 PATH 搜索同名 DLL。
	user32, err := winsec.NewSystemLazyDLL("user32.dll")
	if err != nil {
		return nil, nativeError("定位系统目录加载user32.dll", err)
	}
	dxva2, err := winsec.NewSystemLazyDLL("dxva2.dll")
	if err != nil {
		return nil, nativeError("定位系统目录加载dxva2.dll", err)
	}
	p := &winProcedures{
		enumMonitors: user32.NewProc("EnumDisplayMonitors"),
		monitorInfo:  user32.NewProc("GetMonitorInfoW"),
		bufferSizes:  user32.NewProc("GetDisplayConfigBufferSizes"),
		queryConfig:  user32.NewProc("QueryDisplayConfig"),
		deviceInfo:   user32.NewProc("DisplayConfigGetDeviceInfo"),
		physicalNum:  dxva2.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR"),
		physical:     dxva2.NewProc("GetPhysicalMonitorsFromHMONITOR"),
		capLength:    dxva2.NewProc("GetCapabilitiesStringLength"),
		capReply:     dxva2.NewProc("CapabilitiesRequestAndCapabilitiesReply"),
		getVCP:       dxva2.NewProc("GetVCPFeatureAndVCPFeatureReply"),
		setVCP:       dxva2.NewProc("SetVCPFeature"),
		destroy:      dxva2.NewProc("DestroyPhysicalMonitor"),
	}
	for _, proc := range []*syscall.LazyProc{p.enumMonitors, p.monitorInfo, p.bufferSizes, p.queryConfig, p.deviceInfo,
		p.physicalNum, p.physical, p.capLength, p.capReply, p.getVCP, p.setVCP, p.destroy} {
		// Find保留缺失DLL或入口的原始错误；不使用MustLoadDLL/MustFindProc或带隐式加载的裸Call。
		if err := proc.Find(); err != nil {
			return nil, nativeError("查找Windows显示器入口 "+proc.Name, err)
		}
	}
	return p, nil
}

func (windowsNativeAPI) probe() error {
	_, err := windowsProcedures()
	return err
}

func (windowsNativeAPI) displayConfigBufferSizes() (uint32, uint32, error) {
	p, err := windowsProcedures()
	if err != nil {
		return 0, 0, err
	}
	var paths, modes uint32
	status, _, _ := p.bufferSizes.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&modes)))
	runtime.KeepAlive(&paths)
	runtime.KeepAlive(&modes)
	// DisplayConfig系列返回LONG错误码本身，不能用BOOL语义解读遗留GetLastError。
	if uint32(status) != 0 {
		return 0, 0, syscall.Errno(uint32(status))
	}
	return paths, modes, nil
}

func (windowsNativeAPI) queryDisplayConfig(pathCount, modeCount uint32) ([]nativeDisplayPath, error) {
	p, err := windowsProcedures()
	if err != nil {
		return nil, err
	}
	if pathCount > maxNativeDisplayItems || modeCount > maxNativeDisplayItems {
		return nil, nativeInvalid("QueryDisplayConfig分配数量超过安全上限")
	}
	paths, modes := make([]winPathInfo, int(pathCount)), make([]winModeInfo, int(modeCount))
	actualPaths, actualModes := pathCount, modeCount
	var status uintptr
	switch {
	case len(paths) != 0 && len(modes) != 0:
		status, _, _ = p.queryConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&actualPaths)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&actualModes)), uintptr(unsafe.Pointer(&modes[0])), 0)
	case len(paths) != 0:
		status, _, _ = p.queryConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&actualPaths)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&actualModes)), 0, 0)
	case len(modes) != 0:
		status, _, _ = p.queryConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&actualPaths)), 0,
			uintptr(unsafe.Pointer(&actualModes)), uintptr(unsafe.Pointer(&modes[0])), 0)
	default:
		status, _, _ = p.queryConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&actualPaths)), 0,
			uintptr(unsafe.Pointer(&actualModes)), 0, 0)
	}
	runtime.KeepAlive(&actualPaths)
	runtime.KeepAlive(&actualModes)
	runtime.KeepAlive(paths)
	runtime.KeepAlive(modes)
	if uint32(status) != 0 {
		return nil, syscall.Errno(uint32(status))
	}
	if actualPaths > pathCount || actualModes > modeCount {
		return nil, nativeInvalid("QueryDisplayConfig返回数量超出缓冲区")
	}
	result := make([]nativeDisplayPath, 0, int(actualPaths))
	for _, path := range paths[:actualPaths] {
		if path.Flags&1 == 0 {
			return nil, nativeInvalid("QueryDisplayConfig活动路径缺少ACTIVE标记")
		}
		result = append(result, nativeDisplayPath{
			Source: nativeDisplayID{Adapter: path.Source.Adapter, ID: path.Source.ID},
			Target: nativeDisplayID{Adapter: path.Target.Adapter, ID: path.Target.ID},
		})
	}
	return result, nil
}

func (windowsNativeAPI) sourceName(id nativeDisplayID) (string, error) {
	p, err := windowsProcedures()
	if err != nil {
		return "", err
	}
	var info winSourceDeviceName
	info.Header = winDeviceInfoHeader{Type: 1, Size: uint32(unsafe.Sizeof(info)), Adapter: id.Adapter, ID: id.ID}
	status, _, _ := p.deviceInfo.Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if uint32(status) != 0 {
		return "", syscall.Errno(uint32(status))
	}
	return winUTF16String(info.GDIName[:])
}

func (windowsNativeAPI) targetName(id nativeDisplayID) (nativeTargetName, error) {
	p, err := windowsProcedures()
	if err != nil {
		return nativeTargetName{}, err
	}
	var info winTargetDeviceName
	info.Header = winDeviceInfoHeader{Type: 2, Size: uint32(unsafe.Sizeof(info)), Adapter: id.Adapter, ID: id.ID}
	status, _, _ := p.deviceInfo.Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if uint32(status) != 0 {
		return nativeTargetName{}, syscall.Errno(uint32(status))
	}
	path, pathErr := winUTF16String(info.DevicePath[:])
	name, nameErr := winUTF16String(info.FriendlyName[:])
	return nativeTargetName{Path: path, FriendlyName: name}, errors.Join(pathErr, nameErr)
}

type winMonitorEnumeration struct {
	monitors []uintptr
	err      error
}

func registerWinMonitorEnumeration(state *winMonitorEnumeration) uintptr {
	winEnumMu.Lock()
	defer winEnumMu.Unlock()
	for {
		winEnumNext++
		if winEnumNext == 0 {
			winEnumNext = 1
		}
		if _, exists := winEnumStates[winEnumNext]; !exists {
			winEnumStates[winEnumNext] = state
			return winEnumNext
		}
	}
}

func winMonitorCallback(monitor, _, _, data uintptr) uintptr {
	// 通过纯整数令牌查找本次枚举的 Go 状态，避免将 Go 指针经 uintptr 往返强转为 unsafe.Pointer。
	winEnumMu.Lock()
	state := winEnumStates[data]
	winEnumMu.Unlock()
	if state == nil {
		return 0
	}
	if len(state.monitors) >= maxNativeDisplayItems {
		state.err = nativeInvalid("EnumDisplayMonitors超过安全数量上限")
		return 0
	}
	state.monitors = append(state.monitors, monitor)
	return 1
}

func (windowsNativeAPI) enumDisplayMonitors() ([]uintptr, error) {
	p, err := windowsProcedures()
	if err != nil {
		return nil, err
	}
	// NewCallback 的永久桩数量有限，只创建一次无捕获回调。LPARAM 传递纯整数令牌，
	// 仅在 EnumDisplayMonitors 同步调用期间有效并在返回后立即注销，不留跨调用状态。
	winCallbackOnce.Do(func() { winCallback = syscall.NewCallback(winMonitorCallback) })
	state := &winMonitorEnumeration{}
	token := registerWinMonitorEnumeration(state)
	defer func() {
		winEnumMu.Lock()
		delete(winEnumStates, token)
		winEnumMu.Unlock()
	}()
	ok, _, callErr := p.enumMonitors.Call(0, 0, winCallback, token)
	if state.err != nil {
		return state.monitors, state.err
	}
	return state.monitors, nativeBOOLResult("EnumDisplayMonitors", ok, callErr)
}

func (windowsNativeAPI) monitorName(handle uintptr) (string, error) {
	p, err := windowsProcedures()
	if err != nil {
		return "", err
	}
	var info winMonitorInfo
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, callErr := p.monitorInfo.Call(handle, uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if err := nativeBOOLResult("GetMonitorInfoW", ok, callErr); err != nil {
		return "", err
	}
	return winUTF16String(info.Device[:])
}

func (windowsNativeAPI) physicalMonitorCount(handle uintptr) (uint32, error) {
	p, err := windowsProcedures()
	if err != nil {
		return 0, err
	}
	var count uint32
	ok, _, callErr := p.physicalNum.Call(handle, uintptr(unsafe.Pointer(&count)))
	runtime.KeepAlive(&count)
	return count, nativeBOOLResult("GetNumberOfPhysicalMonitorsFromHMONITOR", ok, callErr)
}

func (windowsNativeAPI) physicalMonitors(handle uintptr, count uint32) ([]nativePhysicalMonitor, error) {
	p, err := windowsProcedures()
	if err != nil {
		return nil, err
	}
	// 先限制数量，确保264*count在32/64位均无溢出且分配有界；不信任驱动提供的数量。
	if count == 0 || count > maxNativeDisplayItems {
		return nil, nativeInvalid("物理显示器缓冲区数量无效")
	}
	buffer := make([]winPhysicalMonitor, int(count))
	ok, _, callErr := p.physical.Call(handle, uintptr(count), uintptr(unsafe.Pointer(&buffer[0])))
	runtime.KeepAlive(buffer)
	result := make([]nativePhysicalMonitor, 0, len(buffer))
	resultErr := nativeBOOLResult("GetPhysicalMonitorsFromHMONITOR", ok, callErr)
	for _, item := range buffer {
		// BOOL失败也检查已填充的非零HANDLE，不能把部分获得的资源丢弃。成功返回的零句柄
		// 则保留给共享扫描校验；描述损坏也先交回句柄，再合并格式错误供清理路径处理。
		if ok == 0 && item.Handle == 0 {
			continue
		}
		name, nameErr := winUTF16String(item.Description[:])
		result = append(result, nativePhysicalMonitor{Handle: item.Handle, Description: name})
		resultErr = errors.Join(resultErr, nameErr)
	}
	return result, resultErr
}

func (windowsNativeAPI) capabilitiesLength(handle uintptr) (uint32, error) {
	p, err := windowsProcedures()
	if err != nil {
		return 0, err
	}
	var length uint32
	ok, _, callErr := p.capLength.Call(handle, uintptr(unsafe.Pointer(&length)))
	runtime.KeepAlive(&length)
	return length, nativeBOOLResult("GetCapabilitiesStringLength", ok, callErr)
}

func (windowsNativeAPI) capabilities(handle uintptr, length uint32) ([]byte, error) {
	if length < 1 || length > maxNativeCapabilities {
		return nil, nativeInvalid("MCCS能力缓冲区长度无效")
	}
	p, err := windowsProcedures()
	if err != nil {
		return nil, err
	}
	buffer := make([]byte, int(length))
	ok, _, callErr := p.capReply.Call(handle, uintptr(unsafe.Pointer(&buffer[0])), uintptr(length))
	runtime.KeepAlive(buffer)
	return buffer, nativeBOOLResult("CapabilitiesRequestAndCapabilitiesReply", ok, callErr)
}

func (windowsNativeAPI) getVCP(handle uintptr, code uint8) (uint32, uint32, error) {
	p, err := windowsProcedures()
	if err != nil {
		return 0, 0, err
	}
	var value, maximum uint32
	// 传入&maximum以保留连续VCP特性（亮度/对比度/音量）的上限值；
	// 0x60等非连续输入源在调用侧不以maximum作为端口范围约束，vcpType输出参数仍保持可选。
	ok, _, callErr := p.getVCP.Call(handle, uintptr(code), 0, uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&maximum)))
	runtime.KeepAlive(&value)
	runtime.KeepAlive(&maximum)
	return value, maximum, nativeBOOLResult("GetVCPFeatureAndVCPFeatureReply", ok, callErr)
}

func (windowsNativeAPI) setVCP(handle uintptr, code uint8, value uint32) error {
	p, err := windowsProcedures()
	if err != nil {
		return err
	}
	ok, _, callErr := p.setVCP.Call(handle, uintptr(code), uintptr(value))
	return nativeBOOLResult("SetVCPFeature", ok, callErr)
}

func (windowsNativeAPI) destroyPhysicalMonitor(handle uintptr) error {
	p, err := windowsProcedures()
	if err != nil {
		return err
	}
	ok, _, callErr := p.destroy.Call(handle)
	return nativeBOOLResult("DestroyPhysicalMonitor", ok, callErr)
}

func winUTF16String(data []uint16) (string, error) {
	value, err := winsec.DecodeUTF16(data)
	if err != nil {
		return "", nativeInvalid(err.Error())
	}
	return value, nil
}
