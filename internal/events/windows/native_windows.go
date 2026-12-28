//go:build windows

package windows

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	wmDeviceChange    = 0x0219
	wmPowerBroadcast  = 0x0218
	wmSessionChange   = 0x02b1
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmClose           = 0x0010
	wmQuit            = 0x0012
	wmWake            = 0x8001
	dbtDeviceArrival  = 0x8000
	dbtDeviceRemoved  = 0x8004
)

// 系统 DLL 和唯一回调桩按进程复用；NewCallback 分配的桩没有释放接口，
// 因而不能每次 Run 重新创建。每轮窗口、通知和事件句柄则必须在原线程释放。
var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	wtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")
	setupapi = syscall.NewLazyDLL("setupapi.dll")

	pRegisterClass    = user32.NewProc("RegisterClassExW")
	pUnregisterClass  = user32.NewProc("UnregisterClassW")
	pCreateWindow     = user32.NewProc("CreateWindowExW")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pDefWindowProc    = user32.NewProc("DefWindowProcW")
	pPeekMessage      = user32.NewProc("PeekMessageW")
	pTranslate        = user32.NewProc("TranslateMessage")
	pDispatch         = user32.NewProc("DispatchMessageW")
	pWaitMessages     = user32.NewProc("MsgWaitForMultipleObjectsEx")
	pPostMessage      = user32.NewProc("PostMessageW")
	pRegisterDevice   = user32.NewProc("RegisterDeviceNotificationW")
	pUnregisterDevice = user32.NewProc("UnregisterDeviceNotification")
	pModuleHandle     = kernel32.NewProc("GetModuleHandleW")
	pCreateEvent      = kernel32.NewProc("CreateEventW")
	pSetEvent         = kernel32.NewProc("SetEvent")
	pCloseHandle      = kernel32.NewProc("CloseHandle")
	pRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")
	pWTSRegister      = wtsapi32.NewProc("WTSRegisterSessionNotification")
	pWTSUnregister    = wtsapi32.NewProc("WTSUnRegisterSessionNotification")
	pWTSQuery         = wtsapi32.NewProc("WTSQuerySessionInformationW")
	pWTSFree          = wtsapi32.NewProc("WTSFreeMemory")

	windowStates   sync.Map
	callbackOnce   sync.Once
	windowCallback uintptr
	classSequence  atomic.Uint64
)

type windowClass struct {
	Size       uint32
	Style      uint32
	Procedure  uintptr
	ClassExtra int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	SmallIcon  uintptr
}

type windowMessage struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   struct{ X, Y int32 }
	Private uint32
}

type deviceBroadcastHeader struct {
	Size       uint32
	DeviceType uint32
	Reserved   uint32
}

type deviceBroadcastInterface struct {
	Header deviceBroadcastHeader
	Class  winGUID
	Name   [1]uint16
}

type nativePlatform struct{}

func newPlatform() platform { return nativePlatform{} }

func (nativePlatform) probe(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return model.NewError(model.CodeCanceled, "Windows系统探测已取消", err)
	}
	for _, proc := range nativeProcedures() {
		// Find 返回缺失 DLL/入口错误，不能使用 MustLoadDLL 或 MustFindProc 导致导入崩溃。
		if err := proc.Find(); err != nil {
			return winError("Windows系统API探测: "+proc.Name, err)
		}
	}
	session, err := currentSessionID()
	if err != nil {
		return err
	}
	if session == 0 {
		return model.NewError(model.CodeBackendUnavailable, "Windows来源仅支持登录后的用户会话，不支持Session 0或登录前服务", nil)
	}
	present, err := sessionPresent(session)
	if err != nil {
		return err
	}
	if !present {
		return model.NewError(model.CodeBackendUnavailable, "当前Windows会话没有已登录用户", nil)
	}
	if err := ctx.Err(); err != nil {
		return model.NewError(model.CodeCanceled, "Windows系统探测已取消", err)
	}
	return nil
}

func nativeProcedures() []*syscall.LazyProc {
	return []*syscall.LazyProc{
		pRegisterClass, pUnregisterClass, pCreateWindow, pDestroyWindow, pDefWindowProc,
		pPeekMessage, pTranslate, pDispatch, pWaitMessages, pPostMessage,
		pRegisterDevice, pUnregisterDevice, pModuleHandle, pCreateEvent, pSetEvent, pCloseHandle, pRtlMoveMemory,
		pWTSRegister, pWTSUnregister, pWTSQuery, pWTSFree,
		pGetClassDevices, pEnumInterfaces, pInterfaceDetail, pDeviceProperty, pDestroyDeviceList,
	}
}

type scanRequest struct {
	ctx   context.Context
	reply chan scanResult
}

type scanResult struct {
	snapshot Snapshot
	err      error
}

type nativeSubscription struct {
	notices   chan notification
	requests  chan scanRequest
	done      chan struct{}
	ready     chan error
	mu        sync.Mutex
	window    uintptr
	stopEvent uintptr
	failure   error
	stopping  atomic.Bool
	closeOnce sync.Once
	session   uint32
}

func (p nativePlatform) open(ctx context.Context) (subscription, error) {
	if err := p.probe(ctx); err != nil {
		return nil, err
	}
	s := &nativeSubscription{
		notices:  make(chan notification, notificationLimit),
		requests: make(chan scanRequest, 1),
		done:     make(chan struct{}),
		ready:    make(chan error, 1),
	}
	go s.loop(ctx)
	// 初始化失败也由原线程完成回收后才发送 ready。取消不能遗留仍在注册的后台线程；
	// 若取消发生在同步系统调用期间，等待该调用返回，再立即唤醒并等待本轮退出。
	initErr := <-s.ready
	if initErr != nil {
		return nil, errors.Join(ctx.Err(), initErr)
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(model.NewError(model.CodeCanceled, "Windows监听初始化已取消", err), s.Close())
	}
	return s, nil
}

func (s *nativeSubscription) Notifications() <-chan notification { return s.notices }
func (s *nativeSubscription) Done() <-chan struct{}              { return s.done }

func (s *nativeSubscription) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failure
}

func (s *nativeSubscription) record(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.failure = errors.Join(s.failure, err)
	s.mu.Unlock()
}

func (s *nativeSubscription) signalStop() error {
	s.stopping.Store(true)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopEvent == 0 {
		return nil
	}
	ok, _, err := pSetEvent.Call(s.stopEvent)
	if ok == 0 {
		return winError("SetEvent停止Windows监听", err)
	}
	return nil
}

func (s *nativeSubscription) fail(err error) {
	s.record(err)
	s.record(s.signalStop())
}

func (s *nativeSubscription) Close() error {
	s.closeOnce.Do(func() { s.record(s.signalStop()) })
	<-s.done
	return s.Err()
}

func (s *nativeSubscription) Snapshot(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, model.NewError(model.CodeCanceled, "Windows设备扫描已取消", err)
	}
	request := scanRequest{ctx: ctx, reply: make(chan scanResult, 1)}
	select {
	case s.requests <- request:
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	case <-s.done:
		return Snapshot{}, subscriptionError(s)
	}
	// 不把 Go 指针交给窗口消息；消息只负责唤醒，实际请求由有界 Go 通道持有。
	// 持锁投递避免窗口销毁/句柄复用与 PostMessage 并发交错。
	s.mu.Lock()
	hwnd := s.window
	var postErr error
	if hwnd == 0 {
		postErr = model.NewError(model.CodeBackendUnavailable, "Windows监听窗口已销毁", nil)
	} else if ok, _, err := pPostMessage.Call(hwnd, wmWake, 0, 0); ok == 0 {
		postErr = winError("PostMessage唤醒Windows扫描", err)
	}
	s.mu.Unlock()
	if postErr != nil {
		s.fail(postErr)
		return Snapshot{}, postErr
	}
	select {
	case result := <-request.reply:
		return result.snapshot, result.err
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	case <-s.done:
		return Snapshot{}, subscriptionError(s)
	}
}

func (s *nativeSubscription) loop(ctx context.Context) {
	runtime.LockOSThread()
	var className *uint16
	var instance, hwnd, deviceNotify uintptr
	var classRegistered, sessionRegistered, ready bool
	defer func() {
		s.stopping.Store(true)
		// 注册、注销、销毁均在窗口所属线程进行；先注销通知，再销毁窗口，
		// 且回调映射在 DestroyWindow 返回之后才移除，避免销毁中的回调悬空。
		if sessionRegistered {
			if ok, _, err := pWTSUnregister.Call(hwnd); ok == 0 {
				s.record(winError("WTSUnRegisterSessionNotification", err))
			}
		}
		if deviceNotify != 0 {
			if ok, _, err := pUnregisterDevice.Call(deviceNotify); ok == 0 {
				s.record(winError("UnregisterDeviceNotification", err))
			}
		}
		s.mu.Lock()
		s.window = 0
		s.mu.Unlock()
		if hwnd != 0 {
			if ok, _, err := pDestroyWindow.Call(hwnd); ok == 0 {
				s.record(winError("DestroyWindow", err))
			}
			windowStates.Delete(hwnd)
		}
		if classRegistered {
			ok, _, err := pUnregisterClass.Call(uintptr(unsafe.Pointer(className)), instance)
			runtime.KeepAlive(className)
			if ok == 0 {
				s.record(winError("UnregisterClassW", err))
			}
		}
		// SetEvent 与 CloseHandle 共用锁，不能在其他协程仍使用句柄时将其关闭。
		s.mu.Lock()
		stopEvent := s.stopEvent
		s.stopEvent = 0
		if stopEvent != 0 {
			if ok, _, err := pCloseHandle.Call(stopEvent); ok == 0 {
				s.failure = errors.Join(s.failure, winError("CloseHandle停止事件", err))
			}
		}
		s.mu.Unlock()
		runtime.KeepAlive(className)
		runtime.UnlockOSThread()
		close(s.done)
		if !ready {
			s.ready <- s.Err()
		}
	}()
	if err := ctx.Err(); err != nil {
		s.record(err)
		return
	}
	var err error
	s.session, err = currentSessionID()
	if err != nil {
		s.record(err)
		return
	}
	stopEvent, _, callErr := pCreateEvent.Call(0, 1, 0, 0)
	if stopEvent == 0 {
		s.record(winError("CreateEventW停止事件", callErr))
		return
	}
	s.mu.Lock()
	s.stopEvent = stopEvent
	s.mu.Unlock()
	instance, _, callErr = pModuleHandle.Call(0)
	if instance == 0 {
		s.record(winError("GetModuleHandleW", callErr))
		return
	}
	className, err = syscall.UTF16PtrFromString(fmt.Sprintf("DisplayKvmEvents_%d", classSequence.Add(1)))
	if err != nil {
		s.record(model.NewError(model.CodeInternal, "Windows监听窗口类名无效", err))
		return
	}
	callbackOnce.Do(func() { windowCallback = syscall.NewCallback(windowProcedure) })
	class := windowClass{Procedure: windowCallback, Instance: instance, ClassName: className}
	class.Size = uint32(unsafe.Sizeof(class))
	atom, _, callErr := pRegisterClass.Call(uintptr(unsafe.Pointer(&class)))
	runtime.KeepAlive(&class)
	runtime.KeepAlive(className)
	if atom == 0 {
		s.record(winError("RegisterClassExW", callErr))
		return
	}
	classRegistered = true
	// 隐藏顶层窗口没有 WS_VISIBLE，不使用 HWND_MESSAGE；消息专用窗口收不到
	// 系统广播的 WM_POWERBROADCAST，替换窗口类型会丢失恢复事件。
	hwnd, _, callErr = pCreateWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	runtime.KeepAlive(className)
	if hwnd == 0 {
		s.record(winError("CreateWindowExW", callErr))
		return
	}
	s.mu.Lock()
	s.window = hwnd
	s.mu.Unlock()
	windowStates.Store(hwnd, s)
	filter := deviceBroadcastInterface{Header: deviceBroadcastHeader{DeviceType: dbtDeviceInterface}, Class: usbInterfaceGUID}
	filter.Header.Size = uint32(unsafe.Sizeof(filter))
	deviceNotify, _, callErr = pRegisterDevice.Call(hwnd, uintptr(unsafe.Pointer(&filter)), 0)
	runtime.KeepAlive(&filter)
	if deviceNotify == 0 {
		s.record(winError("RegisterDeviceNotificationW", callErr))
		return
	}
	if ok, _, err := pWTSRegister.Call(hwnd, 0); ok == 0 { // NOTIFY_FOR_THIS_SESSION
		s.record(winError("WTSRegisterSessionNotification", err))
		return
	}
	sessionRegistered = true
	if err := ctx.Err(); err != nil {
		s.record(err)
		return
	}
	ready = true
	s.ready <- nil
	for !s.stopping.Load() {
		var message windowMessage
		for !s.stopping.Load() {
			ok, _, _ := pPeekMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0, 1) // PM_REMOVE
			runtime.KeepAlive(&message)
			if ok == 0 { // PeekMessage 的 0 表示队列为空，不是 GetMessage 的错误语义。
				break
			}
			if message.Message == wmQuit {
				s.record(model.NewError(model.CodeBackendUnavailable, "Windows消息循环收到WM_QUIT", nil))
				return
			}
			pTranslate.Call(uintptr(unsafe.Pointer(&message)))
			runtime.KeepAlive(&message)
			pDispatch.Call(uintptr(unsafe.Pointer(&message)))
			runtime.KeepAlive(&message)
		}
		if s.stopping.Load() {
			return
		}
		select {
		case request := <-s.requests:
			snapshot, err := s.scan(request.ctx)
			request.reply <- scanResult{snapshot: snapshot, err: err}
		default:
		}
		// 独立内核事件可在消费者阻塞或 PostMessage 失败时唤醒线程；1000ms
		// 超时仅作 SetEvent 失败后的停止标记兜底，保留错误而非永久等待。
		result, _, err := pWaitMessages.Call(1, uintptr(unsafe.Pointer(&stopEvent)), 1000, 0x04ff, 0x0004) // QS_ALLINPUT, MWMO_INPUTAVAILABLE
		runtime.KeepAlive(&stopEvent)
		switch uint32(result) {
		case 0:
			return
		case 1, 258:
		case 0xffffffff:
			s.record(winError("MsgWaitForMultipleObjectsEx", err))
			return
		default:
			s.record(model.NewError(model.CodeIO, "Windows消息等待返回未知状态", nil))
			return
		}
	}
}

func (s *nativeSubscription) scan(ctx context.Context) (Snapshot, error) {
	devices, err := enumerateUSB(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	present, err := sessionPresent(s.session)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{ObservedAt: time.Now(), USBDevices: devices, USBKnown: true, SessionPresent: &present}, nil
}
