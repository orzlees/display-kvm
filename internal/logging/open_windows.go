//go:build windows

package logging

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/orzlee/displayKvm/internal/winsec"
)

const (
	// windowsLogAppendAccess 严格限定仅追加写入与属性/同步权限，严禁包含 GENERIC_WRITE 或 FILE_WRITE_DATA (0x2)，
	// 防止 Win32 CreateFile 打开既有非空 .log 时从偏移 0 静默覆写历史日志。
	windowsFileAppendData      uint32 = 0x00000004
	windowsFileWriteAttributes uint32 = 0x00000100
	windowsSynchronize         uint32 = 0x00100000
	windowsLogAppendAccess     uint32 = windowsFileAppendData | windowsFileWriteAttributes | windowsSynchronize | winsec.ReadControl | winsec.ReadAttributes

	// 显式保持读写共享（对齐 os.OpenFile），避免同用户并发 CLI 进程共用 FileBase="displaykvm" 报 ERROR_SHARING_VIOLATION。
	// 跨用户隔离已由受保护 DACL（PrivateOnly: true）保障。
	windowsLogShareMode uint32 = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE
)

// windowsLogFileACLPolicy 构造 Windows 活跃日志文件安全策略。
// 兼容 GitHub Actions 等提升令牌默认所有者为 Administrators 的场景（OwnerCurrentOrAdmin）；
// 同时严格启用 PrivateOnly 保护，拒绝未知掩码位与子目录追加位。
// 注意：升级前在 %TEMP% 等目录生成且继承 SYSTEM/Administrators ACE 的既有旧 .log 将被拒绝，需清理或迁入私有目录。
func windowsLogFileACLPolicy(sid string) winsec.DACLPolicy {
	return winsec.DACLPolicy{
		CurrentSID:            sid,
		Owner:                 winsec.OwnerCurrentOrAdmin,
		PrivateOnly:           true,
		AllowAddSubdirectory:  false,
		RejectUnknownMaskBits: true,
	}
}

// verifyLogDir 在 Windows 下仅检查目标是否为普通目录且不含重解析点（拒绝符号链接与 junction），
// 不对日志目录强加 StrictPrivate/OwnerCurrentOnly 以兼容默认 Temp 目录等合法场景。
func verifyLogDir(dir string, info os.FileInfo, _ bool) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %w: log directory %q must be a non-symlink directory", ErrUnsafePath, os.ErrPermission, dir)
	}
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("%w: encode log directory %q: %w", ErrUnsafePath, dir, err)
	}
	attrs, err := syscall.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return fmt.Errorf("%w: %w: log directory %q must not be a reparse point or non-directory (attrs=%#x)", ErrUnsafePath, os.ErrPermission, dir, attrs)
	}
	return nil
}

// openAppendPrivateFile 在 Windows 下通过 Win32 CreateFile 原子应用私有 DACL、拒绝重解析点并以仅追加访问掩码打开活跃日志。
func openAppendPrivateFile(path string) (*os.File, int64, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w: resolve current user SID: %w", ErrUnsafePath, os.ErrPermission, err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: encode active log path %q: %w", ErrUnsafePath, path, err)
	}
	attrs, release, err := winsec.PrivateSecurityAttributes(sid, false)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w: build private security attributes: %w", ErrUnsafePath, os.ErrPermission, err)
	}

	handle, openErr := syscall.CreateFile(
		name,
		windowsLogAppendAccess,
		windowsLogShareMode,
		attrs,
		syscall.OPEN_ALWAYS,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	freeErr := release()
	if openErr != nil {
		if errors.Is(openErr, syscall.ERROR_ACCESS_DENIED) ||
			errors.Is(openErr, syscall.Errno(1314)) ||
			errors.Is(openErr, syscall.Errno(1307)) ||
			errors.Is(openErr, syscall.Errno(1336)) ||
			errors.Is(openErr, syscall.Errno(1338)) {
			return nil, 0, errors.Join(fmt.Errorf("%w: %w: open active log %q: %w", ErrUnsafePath, os.ErrPermission, path, openErr), freeErr)
		}
		return nil, 0, errors.Join(openErr, freeErr)
	}
	if freeErr != nil {
		return nil, 0, errors.Join(freeErr, syscall.CloseHandle(handle))
	}

	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		return nil, 0, errors.Join(err, syscall.CloseHandle(handle))
	}
	kind, err := syscall.GetFileType(handle)
	if err != nil {
		return nil, 0, errors.Join(err, syscall.CloseHandle(handle))
	}
	if kind != syscall.FILE_TYPE_DISK ||
		info.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		info.NumberOfLinks != 1 {
		return nil, 0, errors.Join(
			fmt.Errorf("%w: %w: active log %q must be a single-link disk file without reparse point (kind=%d attrs=%#x nlink=%d)", ErrUnsafePath, os.ErrPermission, path, kind, info.FileAttributes, info.NumberOfLinks),
			syscall.CloseHandle(handle),
		)
	}
	if err := winsec.CheckHandleSecurity(handle, windowsLogFileACLPolicy(sid)); err != nil {
		return nil, 0, errors.Join(
			fmt.Errorf("%w: %w: active log %q failed ACL check: %w", ErrUnsafePath, os.ErrPermission, path, err),
			syscall.CloseHandle(handle),
		)
	}

	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return os.NewFile(uintptr(handle), path), size, nil
}
