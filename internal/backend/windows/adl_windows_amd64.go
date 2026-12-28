//go:build windows && amd64

package windows

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/winsec"
)

type adlHeap struct {
	heap                    uintptr
	alloc, free, moveMemory *syscall.LazyProc
	callback                uintptr
}

var (
	// 仅缓存成功初始化的原生堆句柄，瞬时失败不固化以便后续重试；
	// 回调函数单独用 sync.Once 注册，避免耗尽 Go 有限的 Windows callback 槽位。
	adlHeapMu       sync.Mutex
	adlNativeHeap   *adlHeap
	adlCallbackOnce sync.Once
	adlCallback     uintptr
)

// 回调桩在进程内只创建一次，避免耗尽Go有限的Windows callback槽位。
// 返回的是同一进程堆的原生内存，不把Go堆地址交给驱动跨调用保留；析构结束前
// 堆和回调始终有效，输出数组也必须用该堆释放，不能使用Go GC或另一种free。
func adlAllocate(size uintptr) uintptr {
	count := int32(uint32(size))
	if count <= 0 || count > 64<<20 || adlNativeHeap == nil {
		return 0
	}
	pointer, _, _ := adlNativeHeap.alloc.Call(adlNativeHeap.heap, 0, uintptr(count))
	return pointer
}

func windowsADLHeap() (*adlHeap, error) {
	adlHeapMu.Lock()
	defer adlHeapMu.Unlock()
	if adlNativeHeap != nil {
		return adlNativeHeap, nil
	}
	kernel, err := winsec.NewSystemLazyDLL("kernel32.dll")
	if err != nil {
		return nil, redactNativeStageError("定位系统目录加载kernel32.dll", "定位系统目录加载kernel32.dll失败", err)
	}
	getHeap, alloc, free, moveMemory := kernel.NewProc("GetProcessHeap"), kernel.NewProc("HeapAlloc"), kernel.NewProc("HeapFree"), kernel.NewProc("RtlMoveMemory")
	for _, proc := range []*syscall.LazyProc{getHeap, alloc, free, moveMemory} {
		if err := proc.Find(); err != nil {
			// 保留系统基础 DLL 的 nativeError 错误码与 Retryable 分类，仅剥离公共 Message 中的系统绝对路径。
			return nil, redactNativeStageError("查找ADL原生堆入口", "查找ADL原生堆入口失败："+proc.Name+"不可用", err)
		}
	}
	heap, _, callErr := getHeap.Call()
	if heap == 0 {
		return nil, nativeBOOLResult("GetProcessHeap", heap, callErr)
	}
	adlCallbackOnce.Do(func() {
		adlCallback = syscall.NewCallback(adlAllocate)
	})
	adlNativeHeap = &adlHeap{heap: heap, alloc: alloc, free: free, moveMemory: moveMemory, callback: adlCallback}
	return adlNativeHeap, nil
}

type windowsADLSession struct {
	dll                                                             *syscall.DLL
	heap                                                            *adlHeap
	create, destroy, count, adapterInfo, displayInfo, edidData, ddc *syscall.Proc
	created                                                         bool
	closed                                                          bool
}

func openPlatformADL() (result adlSession, err error) {
	if err := requireADLArchitecture(runtime.GOARCH); err != nil {
		return nil, err
	}
	// 仅经 winsec 从真实系统目录绝对路径加载用户已安装的 AMD 驱动；不搜索当前目录/PATH，不下载或分发 SDK/DLL。
	dll, err := winsec.LoadSystemDLL("atiadlxx.dll")
	if err != nil {
		return nil, model.NewError(model.CodeUnsupportedOperation, "已安装的AMD atiadlxx.dll不可用", err)
	}
	session := &windowsADLSession{dll: dll}
	defer func() {
		if err != nil {
			err = errors.Join(err, session.close())
		}
	}()
	entries := []struct {
		name        string
		destination **syscall.Proc
	}{
		{"ADL_Main_Control_Create", &session.create}, {"ADL_Main_Control_Destroy", &session.destroy},
		{"ADL_Adapter_NumberOfAdapters_Get", &session.count}, {"ADL_Adapter_AdapterInfo_Get", &session.adapterInfo},
		{"ADL_Display_DisplayInfo_Get", &session.displayInfo}, {"ADL_Display_EdidData_Get", &session.edidData},
		{"ADL_Display_DDCBlockAccess_Get", &session.ddc},
	}
	for _, entry := range entries {
		proc, findErr := dll.FindProc(entry.name)
		if findErr != nil {
			return nil, model.NewError(model.CodeUnsupportedOperation, "AMD驱动缺少"+entry.name, findErr)
		}
		*entry.destination = proc
	}
	session.heap, err = windowsADLHeap()
	if err != nil {
		return nil, err
	}
	status, _, _ := session.create.Call(session.heap.callback, 1)
	if err = adlStatus("ADL_Main_Control_Create", status); err != nil {
		return nil, err
	}
	// 仅在 Create 成功后置 created=true，避免初始化失败时误调 Destroy 越界销毁未建上下文。
	session.created = true
	return session, nil
}

func (s *windowsADLSession) adapters() ([]adlAdapterInfo, error) {
	var count int32
	status, _, _ := s.count.Call(uintptr(unsafe.Pointer(&count)))
	runtime.KeepAlive(&count)
	if err := adlStatus("ADL_Adapter_NumberOfAdapters_Get", status); err != nil {
		return nil, err
	}
	if count < 0 || count > maxNativeDisplayItems {
		return nil, nativeInvalid("ADL显卡数量无效")
	}
	if count == 0 {
		return nil, nil
	}
	buffer := make([]adlAdapterInfo, int(count))
	for index := range buffer {
		buffer[index].Size = int32(unsafe.Sizeof(adlAdapterInfo{}))
	}
	status, _, _ = s.adapterInfo.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer))*unsafe.Sizeof(adlAdapterInfo{}))
	runtime.KeepAlive(buffer)
	return buffer, adlStatus("ADL_Adapter_AdapterInfo_Get", status)
}

func (s *windowsADLSession) free(pointer uintptr) error {
	if pointer == 0 {
		return nil
	}
	ok, _, callErr := s.heap.free.Call(s.heap.heap, 0, pointer)
	return nativeBOOLResult("HeapFree(ADL输出数组)", ok, callErr)
}

func (s *windowsADLSession) displays(adapter int32) (result []adlDisplayInfo, err error) {
	var count int32
	// 传入的输出地址必须先清零，以 uintptr 承接驱动在进程原生堆分配的非托管地址，
	// 再经 RtlMoveMemory 拷贝到 Go 切片；绝不将非托管堆地址放入 unsafe.Pointer 或 unsafe.Slice。
	// 即使 ADL 返回错误，也先登记非零分配并确保所有路径按 数组free→Control_Destroy→FreeLibrary 顺序释放。
	var pointer uintptr
	status, _, _ := s.displayInfo.Call(uintptr(adapter), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&pointer)), 0)
	runtime.KeepAlive(&count)
	runtime.KeepAlive(&pointer)
	return copyADLDisplays(count, pointer, adlStatus("ADL_Display_DisplayInfo_Get", status), func(dst []adlDisplayInfo, src uintptr) error {
		if len(dst) == 0 {
			return nil
		}
		_, _, _ = s.heap.moveMemory.Call(uintptr(unsafe.Pointer(&dst[0])), src, uintptr(len(dst))*unsafe.Sizeof(adlDisplayInfo{}))
		runtime.KeepAlive(dst)
		return nil
	}, s.free)
}

func (s *windowsADLSession) edid(adapter, display int32) ([]byte, error) {
	return readADLEDIDBlocks(func(block int32) (adlEDIDData, error) {
		var data adlEDIDData
		data.Size = int32(unsafe.Sizeof(data))
		data.Block = block
		status, _, _ := s.edidData.Call(uintptr(adapter), uintptr(display), uintptr(unsafe.Pointer(&data)))
		runtime.KeepAlive(&data)
		if err := adlStatus("ADL_Display_EdidData_Get", status); err != nil {
			return adlEDIDData{}, err
		}
		return data, nil
	})
}

func (s *windowsADLSession) writeLG(adapter, display int32, packet [8]byte) error {
	// 再核对固定包格式，防止今后内部调用把该私有入口变成任意raw I²C发送器。
	expected, err := lgInputPacket(uint16(packet[5])<<8 | uint16(packet[6]))
	if err != nil || packet != expected {
		return lgUnsupported("AMD入口仅接受固定LG输入报文")
	}
	var receiveLength int32
	status, _, _ := s.ddc.Call(uintptr(adapter), uintptr(display), 0, 0, uintptr(len(packet)),
		uintptr(unsafe.Pointer(&packet[0])), uintptr(unsafe.Pointer(&receiveLength)), 0)
	runtime.KeepAlive(&packet)
	runtime.KeepAlive(&receiveLength)
	return adlStatus("ADL_Display_DDCBlockAccess_Get(LG输入提交)", status)
}

func (s *windowsADLSession) close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	var err error
	if s.created {
		status, _, _ := s.destroy.Call()
		err = adlStatus("ADL_Main_Control_Destroy", status)
	}
	// 销毁失败也继续卸载DLL，但保留两阶段错误；同步驱动已返回才会到达这里。
	return errors.Join(err, nativeError("FreeLibrary(atiadlxx.dll)", s.dll.Release()))
}
