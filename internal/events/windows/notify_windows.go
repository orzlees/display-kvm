//go:build windows

package windows

import (
	"encoding/binary"
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/model"
)

func windowProcedure(hwnd, message, wParam, lParam uintptr) uintptr {
	value, ok := windowStates.Load(hwnd)
	if !ok {
		result, _, _ := pDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	}
	s := value.(*nativeSubscription)
	if s.stopping.Load() {
		result, _, _ := pDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	}
	n := notification{observedAt: time.Now()}
	switch message {
	case wmDeviceChange:
		if wParam != dbtDeviceArrival && wParam != dbtDeviceRemoved {
			return 0
		}
		path, relevant, err := copyNotificationPath(lParam)
		if err != nil {
			s.fail(err)
			return 0
		}
		if !relevant {
			return 0
		}
		n.kind, n.path = noticeUSB, path
	case wmPowerBroadcast:
		if !isAutomaticResume(uint32(wParam)) {
			return 1
		}
		n.kind = noticeResume
	case wmSessionChange:
		kind, relevant := classifySession(uint32(wParam), uint32(lParam), s.session)
		if !relevant {
			return 0
		}
		if kind == noticeLogoff {
			s.fail(sessionEnded())
			return 0
		}
		n.kind = kind
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wParam != 0 {
			s.fail(sessionEnded())
		}
		return 0
	case wmClose:
		s.fail(model.NewError(model.CodeBackendUnavailable, "Windows监听窗口被关闭", nil))
		return 0
	case wmWake:
		return 0
	default:
		result, _, _ := pDefWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	}
	// 回调不得执行设备扫描、等待消费者或持有系统内存。路径已复制为 Go 字符串，
	// 有界队列满时停止整轮监听并报错，不能静默丢掉登录或设备变化通知。
	if err := enqueueNotification(s.notices, n); err != nil {
		s.fail(err)
	}
	if message == wmPowerBroadcast || message == wmDeviceChange {
		return 1
	}
	return 0
}

// copyNotificationPath 通过 kernel32.RtlMoveMemory 将窗口回调 LPARAM 中的原生广播结构体
// 安全复制到 Go 字节切片再解析，避免 uintptr 回转 unsafe.Pointer 触发 go vet unsafeptr 告警。
func copyNotificationPath(pointer uintptr) (string, bool, error) {
	if pointer == 0 {
		return "", false, model.NewError(model.CodeIO, "Windows设备通知缺少数据", nil)
	}
	var hdrBuf [broadcastHeaderSize]byte
	pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&hdrBuf[0])), pointer, broadcastHeaderSize)
	runtime.KeepAlive(&hdrBuf)
	size, deviceType, err := parseBroadcastHeader(hdrBuf[:])
	if err != nil {
		return "", false, err
	}
	if deviceType != dbtDeviceInterface {
		return "", false, nil
	}
	if size < broadcastNameOffset+2 || size > maxNativeBuffer || (size-broadcastNameOffset)%2 != 0 {
		return "", false, model.NewError(model.CodeIO, "Windows设备通知缓冲区大小无效", nil)
	}
	raw := make([]byte, int(size))
	pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&raw[0])), pointer, uintptr(size))
	runtime.KeepAlive(raw)
	return parseBroadcastInterfacePath(raw)
}

func queryWTS(session, field uint32) ([]byte, error) {
	// 以 uintptr 承接 WTSQuerySessionInformationW 分配的非托管堆地址，
	// 再通过 RtlMoveMemory 拷贝至 Go 切片，避免将原生堆地址放入 unsafe.Pointer 或 unsafe.Slice。
	var buffer uintptr
	var size uint32
	ok, _, err := pWTSQuery.Call(0, uintptr(session), uintptr(field), uintptr(unsafe.Pointer(&buffer)), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(&buffer)
	runtime.KeepAlive(&size)
	if buffer != 0 {
		defer func() {
			if buffer != 0 {
				_, _, _ = pWTSFree.Call(buffer)
				buffer = 0
			}
		}()
	}
	if ok == 0 {
		return nil, winError("WTSQuerySessionInformationW", err)
	}
	if buffer == 0 || size == 0 || size > maxNativeBuffer {
		return nil, model.NewError(model.CodeIO, "Windows会话查询返回无效缓冲区", nil)
	}
	out := make([]byte, int(size))
	_, _, _ = pRtlMoveMemory.Call(uintptr(unsafe.Pointer(&out[0])), buffer, uintptr(size))
	runtime.KeepAlive(out)
	return out, nil
}

func currentSessionID() (uint32, error) {
	data, err := queryWTS(0xffffffff, 4) // WTS_CURRENT_SESSION, WTSSessionId
	if err != nil {
		return 0, err
	}
	if len(data) != 4 {
		return 0, model.NewError(model.CodeIO, "Windows会话ID长度无效", nil)
	}
	return binary.LittleEndian.Uint32(data), nil
}

func sessionPresent(session uint32) (bool, error) {
	data, err := queryWTS(session, 5) // WTSUserName，仅用于确认是否登录，不输出用户名。
	if err != nil {
		return false, err
	}
	if len(data) < 2 || len(data)%2 != 0 || binary.LittleEndian.Uint16(data[len(data)-2:]) != 0 {
		return false, model.NewError(model.CodeIO, "Windows会话用户名缓冲区格式无效", nil)
	}
	return binary.LittleEndian.Uint16(data) != 0, nil
}

func winError(operation string, cause error) error {
	if cause == nil || errors.Is(cause, syscall.Errno(0)) {
		cause = errors.New("系统调用失败但未提供扩展错误码")
	}
	code := model.CodeIO
	if errors.Is(cause, syscall.Errno(5)) {
		code = model.CodePermissionDenied
	} else if errors.Is(cause, syscall.Errno(126)) || errors.Is(cause, syscall.Errno(127)) || errors.Is(cause, syscall.Errno(1702)) {
		code = model.CodeBackendUnavailable
	}
	return model.NewError(code, operation+"失败", cause)
}
