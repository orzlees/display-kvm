//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/winsec"
)

const (
	winCreateNewProcessGroup = 0x00000200
	winDetachedProcess       = 0x00000008
	winCreateNoWindow        = 0x08000000
	winSynchronize           = 0x00100000
	winWaitObject0           = 0x00000000
	winErrInvalidParameter   = syscall.Errno(87)
)

var winRelayWaitProcs struct {
	once            sync.Once
	kernel          *syscall.DLL
	openProcess     *syscall.Proc
	getProcessTimes *syscall.Proc
	waitForSingle   *syscall.Proc
	err             error
}

func loadWinRelayWaitProcs() error {
	winRelayWaitProcs.once.Do(func() {
		k, err := winsec.LoadSystemDLL("kernel32.dll")
		if err != nil {
			winRelayWaitProcs.err = err
			return
		}
		pOpen, e1 := k.FindProc("OpenProcess")
		pTimes, e2 := k.FindProc("GetProcessTimes")
		pWait, e3 := k.FindProc("WaitForSingleObject")
		if err := errors.Join(e1, e2, e3); err != nil {
			winRelayWaitProcs.err = errors.Join(err, k.Release())
			return
		}
		winRelayWaitProcs.kernel = k
		winRelayWaitProcs.openProcess = pOpen
		winRelayWaitProcs.getProcessTimes = pTimes
		winRelayWaitProcs.waitForSingle = pWait
	})
	return winRelayWaitProcs.err
}

func startDetachedRelay(relayExe string, args []string) error {
	cmd := exec.Command(relayExe, args...)
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNewProcessGroup | winDetachedProcess | winCreateNoWindow,
	}
	return cmd.Start()
}

func waitForParentExit(parentPID int, parentStartUnixNano int64, timeout time.Duration) error {
	if err := loadWinRelayWaitProcs(); err != nil {
		return err
	}
	access := uintptr(winSynchronize | winProcessQueryLimitedInfo)
	h, _, callErr := winRelayWaitProcs.openProcess.Call(access, 0, uintptr(uint32(parentPID)))
	if h == 0 {
		if errors.Is(callErr, winErrInvalidParameter) {
			return nil
		}
		return fmt.Errorf("打开父进程 %d 句柄失败: %w", parentPID, callErr)
	}
	handle := syscall.Handle(h)
	defer syscall.CloseHandle(handle)

	var creation, exit, kernel, user syscall.Filetime
	ok, _, callErr := winRelayWaitProcs.getProcessTimes.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	runtime.KeepAlive(&creation)
	runtime.KeepAlive(&exit)
	runtime.KeepAlive(&kernel)
	runtime.KeepAlive(&user)
	if ok == 0 {
		return fmt.Errorf("查询父进程 %d 启动时间失败: %w", parentPID, callErr)
	}
	diff := creation.Nanoseconds() - parentStartUnixNano
	if diff < 0 {
		diff = -diff
	}
	// 启动时间误差 >2s 说明原父进程已退出且 PID 已被其他进程复用，立即安全放行。
	if diff > int64(2*time.Second) {
		return nil
	}
	waitMs := uint32(timeout / time.Millisecond)
	res, _, waitErr := winRelayWaitProcs.waitForSingle.Call(uintptr(handle), uintptr(waitMs))
	if res != winWaitObject0 {
		return fmt.Errorf("等待父进程 %d 退出失败 (status=0x%x): %w", parentPID, res, waitErr)
	}
	return nil
}

func launchDetachedTarget(exe string, args []string, env []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNewProcessGroup | winDetachedProcess | winCreateNoWindow,
	}
	return cmd.Start()
}
