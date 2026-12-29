//go:build windows

package update

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/winsec"
)

const (
	winProcessQueryLimitedInfo = 0x1000
	winStillActive             = 259
)

var winLeaseProcs struct {
	once            sync.Once
	kernel          *syscall.DLL
	openProcess     *syscall.Proc
	getProcessTimes *syscall.Proc
	getExitCode     *syscall.Proc
	err             error
}

func loadWinLeaseProcs() error {
	winLeaseProcs.once.Do(func() {
		kernel, err := winsec.LoadSystemDLL("kernel32.dll")
		if err != nil {
			winLeaseProcs.err = err
			return
		}
		openProc, err1 := kernel.FindProc("OpenProcess")
		timesProc, err2 := kernel.FindProc("GetProcessTimes")
		exitProc, err3 := kernel.FindProc("GetExitCodeProcess")
		if err := errors.Join(err1, err2, err3); err != nil {
			winLeaseProcs.err = errors.Join(err, kernel.Release())
			return
		}
		winLeaseProcs.kernel = kernel
		winLeaseProcs.openProcess = openProc
		winLeaseProcs.getProcessTimes = timesProc
		winLeaseProcs.getExitCode = exitProc
	})
	return winLeaseProcs.err
}

func platformProcessStartTime(pid int) (int64, bool) {
	if pid <= 0 || loadWinLeaseProcs() != nil {
		return 0, false
	}
	var handle syscall.Handle
	closeHandle := false
	if pid == os.Getpid() {
		h, err := syscall.GetCurrentProcess()
		if err != nil {
			return 0, false
		}
		handle = h
	} else {
		h, _, _ := winLeaseProcs.openProcess.Call(winProcessQueryLimitedInfo, 0, uintptr(uint32(pid)))
		if h == 0 {
			return 0, false
		}
		handle = syscall.Handle(h)
		closeHandle = true
	}
	if closeHandle {
		defer syscall.CloseHandle(handle)
	}
	var exitCode uint32
	ok, _, _ := winLeaseProcs.getExitCode.Call(uintptr(handle), uintptr(unsafe.Pointer(&exitCode)))
	runtime.KeepAlive(&exitCode)
	if ok == 0 || exitCode != winStillActive {
		return 0, false
	}
	var creation, exit, kernel, user syscall.Filetime
	ok, _, _ = winLeaseProcs.getProcessTimes.Call(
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
		return 0, false
	}
	return creation.Nanoseconds(), true
}
