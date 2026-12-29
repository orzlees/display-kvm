//go:build windows

package update

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/winsec"
)

const (
	winMoveFileReplaceExisting = 0x1
	winMoveFileWriteThrough    = 0x8
	winErrSharingViolation     = syscall.Errno(32)
	winErrAccessDenied         = syscall.Errno(5)
)

var winMoveProcs struct {
	once       sync.Once
	kernel     *syscall.DLL
	moveFileEx *syscall.Proc
	err        error
}

func loadWinMoveFileExProc() (*syscall.Proc, error) {
	winMoveProcs.once.Do(func() {
		if k, err := winsec.LoadSystemDLL("kernel32.dll"); err != nil {
			winMoveProcs.err = err
		} else if p, err := k.FindProc("MoveFileExW"); err != nil {
			winMoveProcs.err = errors.Join(err, k.Release())
		} else {
			winMoveProcs.kernel, winMoveProcs.moveFileEx = k, p
		}
	})
	return winMoveProcs.moveFileEx, winMoveProcs.err
}

// platformWinMoveFileEx 通过系统 kernel32.dll 的 MoveFileExW 执行同卷原子移动/替换。
func platformWinMoveFileEx(src, dst string, replace bool) error {
	proc, err := loadWinMoveFileExProc()
	if err != nil {
		return err
	}
	srcPtr, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	if replace {
		if info, statErr := os.Lstat(src); statErr == nil && info.IsDir() {
			replace = false
		}
	}
	flags := uintptr(winMoveFileWriteThrough)
	if replace {
		flags |= winMoveFileReplaceExisting
	}
	ok, _, callErr := proc.Call(uintptr(unsafe.Pointer(srcPtr)), uintptr(unsafe.Pointer(dstPtr)), flags)
	runtime.KeepAlive(srcPtr)
	runtime.KeepAlive(dstPtr)
	if ok == 0 {
		if callErr == nil || errors.Is(callErr, syscall.Errno(0)) {
			callErr = syscall.EINVAL
		}
		return fmt.Errorf("MoveFileExW 失败: %w", callErr)
	}
	return nil
}

func isPlatformTransientShareErr(err error) bool {
	return errors.Is(err, winErrSharingViolation) || errors.Is(err, winLockViolation) || errors.Is(err, winErrAccessDenied)
}

func platformDarwinSwap(string, string) error    { return errors.ErrUnsupported }
func platformLinuxExchange(string, string) error { return errors.ErrUnsupported }
