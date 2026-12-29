//go:build windows

package update

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/winsec"
)

var winDiskSpaceProcs struct {
	once             sync.Once
	kernel           *syscall.DLL
	getDiskFreeSpace *syscall.Proc
	err              error
}

func loadWinDiskSpaceProc() (*syscall.Proc, error) {
	winDiskSpaceProcs.once.Do(func() {
		if k, err := winsec.LoadSystemDLL("kernel32.dll"); err != nil {
			winDiskSpaceProcs.err = err
		} else if p, err := k.FindProc("GetDiskFreeSpaceExW"); err != nil {
			winDiskSpaceProcs.err = errors.Join(err, k.Release())
		} else {
			winDiskSpaceProcs.kernel, winDiskSpaceProcs.getDiskFreeSpace = k, p
		}
	})
	return winDiskSpaceProcs.getDiskFreeSpace, winDiskSpaceProcs.err
}

// AvailableDiskBytes 校验目标目录属于本地固定盘且非 UNC/重解析点，再经 GetDiskFreeSpaceExW 查询可用字节数。
func AvailableDiskBytes(path string) (uint64, bool, error) {
	vol := filepath.VolumeName(path)
	if !filepath.IsAbs(path) || len(vol) != 2 || vol[1] != ':' || strings.HasPrefix(path, `\\`) || strings.ContainsRune(path, 0) {
		return 0, false, fmt.Errorf("%s: 目标路径必须为本地盘绝对路径而非 UNC", DiagWindowsUnsupportedDrive)
	}
	if dt, err := winsec.DriveType(vol + `\`); err != nil || dt != winsec.DriveFixed {
		return 0, false, fmt.Errorf("%s: 仅允许本地固定磁盘卷 (drive_type=%d): %w", DiagWindowsUnsupportedDrive, dt, err)
	}
	if _, err := openNonReparseWinVolumeInfo(path); err != nil {
		return 0, false, err
	}
	proc, err := loadWinDiskSpaceProc()
	dirUTF16, uErr := syscall.UTF16PtrFromString(filepath.Clean(path))
	if err = errors.Join(err, uErr); err != nil {
		return 0, false, err
	}
	var avail, total, free uint64
	ok, _, callErr := proc.Call(uintptr(unsafe.Pointer(dirUTF16)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
	runtime.KeepAlive(dirUTF16)
	if ok == 0 {
		return 0, false, fmt.Errorf("调用 GetDiskFreeSpaceExW 失败: %w", callErr)
	}
	return avail, false, nil
}

func openNonReparseWinVolumeInfo(path string) (syscall.ByHandleFileInformation, error) {
	var info syscall.ByHandleFileInformation
	name, err := syscall.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return info, err
	}
	h, err := syscall.CreateFile(name, winsec.ReadAttributes, winStateShareAll, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return info, fmt.Errorf("打开目录句柄核验重解析点失败: %w", err)
	}
	defer syscall.CloseHandle(h)
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return info, err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return info, fmt.Errorf("%s: 拒绝在重解析点目录执行更新", DiagWindowsUnsupportedDrive)
	}
	return info, nil
}

func isSameVolume(a, b string) (bool, error) {
	ia, err1 := openNonReparseWinVolumeInfo(a)
	ib, err2 := openNonReparseWinVolumeInfo(b)
	return err1 == nil && err2 == nil && ia.VolumeSerialNumber == ib.VolumeSerialNumber, errors.Join(err1, err2)
}
