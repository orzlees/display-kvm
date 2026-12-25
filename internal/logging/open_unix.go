//go:build !windows

package logging

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// verifyLogDir 仅对末端日志目录执行归属与权限核验，不检查祖先目录以避免误拒 macOS /var -> /private/var 等合法系统软链。
// 新建目录要求无组/他人位（0700）；既有目录对齐 internal/settings/lock_unix.go 要求当前用户所有且禁组/他人写（Perm()&0o022 == 0），
// 兼容 umask 022 下桌面端新建的 0755 自定义目录，活跃文件本身仍由 0600 强制保护。
func verifyLogDir(dir string, info os.FileInfo, created bool) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %w: log directory %q must not be a symlink", ErrUnsafePath, os.ErrPermission, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %w: log directory %q is not a directory", ErrUnsafePath, os.ErrPermission, dir)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%w: %w: failed to inspect log directory %q metadata", ErrUnsafePath, os.ErrPermission, dir)
	}
	uid := uint32(os.Getuid())
	if stat.Uid != uid {
		return fmt.Errorf("%w: %w: log directory %q owner uid %d does not match current uid %d", ErrUnsafePath, os.ErrPermission, dir, stat.Uid, uid)
	}
	perm := info.Mode().Perm()
	if created {
		if perm&0o077 != 0 {
			return fmt.Errorf("%w: %w: newly created log directory %q has unsafe perm %#o (want no group/other bits)", ErrUnsafePath, os.ErrPermission, dir, perm)
		}
		return nil
	}
	if perm&0o022 != 0 {
		return fmt.Errorf("%w: %w: log directory %q must not be group/world writable (perm=%#o)", ErrUnsafePath, os.ErrPermission, dir, perm)
	}
	return nil
}

// openAppendPrivateFile 使用 O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC 打开活跃日志文件并通过 Fstat 单次完成全部安全校验，
// 防止无读端 FIFO 在 open 阶段挂起进程，以及符号链接、硬链接、异主或过宽权限绕过。
func openAppendPrivateFile(path string) (*os.File, int64, error) {
	flags := syscall.O_CREAT | syscall.O_APPEND | syscall.O_WRONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	fd, err := syscall.Open(path, flags, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EISDIR) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
			return nil, 0, fmt.Errorf("%w: %w: open active log %q: %w", ErrUnsafePath, os.ErrPermission, path, err)
		}
		return nil, 0, err
	}

	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return nil, 0, err
	}
	uid := uint32(os.Getuid())
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != uid || st.Nlink != 1 || st.Mode&0o177 != 0 {
		_ = syscall.Close(fd)
		return nil, 0, fmt.Errorf("%w: %w: active log %q must be a single-link regular file owned by uid %d with mode 0600 (mode=%#o uid=%d nlink=%d)", ErrUnsafePath, os.ErrPermission, path, uid, st.Mode, st.Uid, st.Nlink)
	}

	// O_NONBLOCK 仅用于阻断打开无读端 FIFO 挂起；确认是普通文件后恢复阻塞模式，保持常规写入语义。
	if err := syscall.SetNonblock(fd, false); err != nil {
		_ = syscall.Close(fd)
		return nil, 0, err
	}
	return os.NewFile(uintptr(fd), path), st.Size, nil
}
