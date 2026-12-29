//go:build darwin

package update

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	darwinSysRenameatxNP = 488
	darwinRenameSwap     = 0x00000002
)

// platformDarwinSwap 调用 Darwin 原生 renameatx_np(AT_FDCWD, a, AT_FDCWD, b, RENAME_SWAP) 原子交换两目录。
func platformDarwinSwap(stagedApp, liveApp string) error {
	p1, err := syscall.BytePtrFromString(stagedApp)
	if err != nil {
		return err
	}
	p2, err := syscall.BytePtrFromString(liveApp)
	if err != nil {
		return err
	}
	atFdcwd := -2
	_, _, errno := syscall.Syscall6(
		darwinSysRenameatxNP,
		uintptr(atFdcwd),
		uintptr(unsafe.Pointer(p1)),
		uintptr(atFdcwd),
		uintptr(unsafe.Pointer(p2)),
		darwinRenameSwap,
		0,
	)
	runtime.KeepAlive(p1)
	runtime.KeepAlive(p2)
	if errno != 0 {
		return errno
	}
	return nil
}

func platformLinuxExchange(string, string) error        { return syscall.ENOSYS }
func platformWinMoveFileEx(src, dst string, _ bool) error { return os.Rename(src, dst) }
func isPlatformTransientShareErr(error) bool            { return false }
