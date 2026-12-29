//go:build linux

package update

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	linuxAtFDCWD        = -100
	linuxRenameExchange = 2
)

func linuxRenameat2SyscallNum() (uintptr, bool) {
	switch runtime.GOARCH {
	case "amd64":
		return 316, true
	case "arm64":
		return 276, true
	default:
		return 0, false
	}
}

// platformLinuxExchange 调用 Linux 原生 SYS_RENAMEAT2(AT_FDCWD, a, AT_FDCWD, b, RENAME_EXCHANGE) 原子交换 lib/ 目录。
func platformLinuxExchange(stagedLib, liveLib string) error {
	sysNum, ok := linuxRenameat2SyscallNum()
	if !ok {
		return syscall.ENOSYS
	}
	p1, err := syscall.BytePtrFromString(stagedLib)
	if err != nil {
		return err
	}
	p2, err := syscall.BytePtrFromString(liveLib)
	if err != nil {
		return err
	}
	atFdcwd := linuxAtFDCWD
	_, _, errno := syscall.Syscall6(
		sysNum,
		uintptr(atFdcwd),
		uintptr(unsafe.Pointer(p1)),
		uintptr(atFdcwd),
		uintptr(unsafe.Pointer(p2)),
		linuxRenameExchange,
		0,
	)
	runtime.KeepAlive(p1)
	runtime.KeepAlive(p2)
	if errno != 0 {
		return errno
	}
	return nil
}

func platformDarwinSwap(string, string) error             { return syscall.ENOTSUP }
func platformWinMoveFileEx(src, dst string, _ bool) error { return os.Rename(src, dst) }
func isPlatformTransientShareErr(error) bool              { return false }
