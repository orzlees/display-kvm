//go:build darwin || linux

package settings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
)

func init() {
	verifyPrivateHistoryDirFn = verifyPrivateHistoryDirUnix
	canonicalHistoryPlatformPathFn = canonicalHistoryUnixPath
}

// canonicalHistoryUnixPath 对齐根模块零第三方依赖约束下的平台规范桶键边界：
// Darwin APFS 默认大小写不敏感，这里在软链祖先展开后执行 strings.ToLower 大小写折叠；
// 因 Go stdlib filepath.EvalSymlinks 仅对软链调用 os.Readlink 而不调用 macOS F_GETPATH，
// 非软链段的 NFC/NFD 异形在零依赖边界内属于显式限制，不引入 golang.org/x/text。
func canonicalHistoryUnixPath(canonical string) (string, error) {
	if runtime.GOOS == "darwin" {
		return strings.ToLower(canonical), nil
	}
	return canonical, nil
}

func checkHistoryUnixAncestorInfo(path string, info os.FileInfo, uid uint32, level int, requireBaseOwner bool) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	var statUID uint32
	if ok {
		statUID = stat.Uid
	}
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (statUID != uid && statUID != 0) || (info.Mode().Perm()&0o022 != 0 && !(statUID == 0 && info.Mode()&os.ModeSticky != 0)) {
		// 宿主路径与权限快照仅保留在进程内 cause，避免用户可见 Message 泄漏目录结构。
		cause := fmt.Errorf("level=%d dir=%q ok=%t isDir=%t mode=%#o uid=%d expectedUID=%d", level, path, ok, info.IsDir(), info.Mode(), statUID, uid)
		return model.NewError(model.CodePermissionDenied, "配置历史父路径的所有者、类型或写权限不安全", cause)
	}
	if requireBaseOwner && statUID != uid {
		cause := fmt.Errorf("level=%d dir=%q uid=%d expectedUID=%d", level, path, statUID, uid)
		return model.NewError(model.CodePermissionDenied, "配置历史根目录不属于当前用户", cause)
	}
	return nil
}

func checkHistoryUnixPrivateDir(path string, uid uint32, level int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return wrapManagedError("核验私有配置历史目录失败", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	var statUID uint32
	if ok {
		statUID = stat.Uid
	}
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || statUID != uid || info.Mode().Perm() != 0o700 {
		cause := fmt.Errorf("level=%d dir=%q ok=%t isDir=%t mode=%#o uid=%d expectedUID=%d", level, path, ok, info.IsDir(), info.Mode(), statUID, uid)
		return model.NewError(model.CodePermissionDenied, "配置历史目录必须属于当前用户、非符号链接且权限为0700", cause)
	}
	return nil
}

// verifyPrivateHistoryDirUnix 执行只读安全校验：缺失目录时返回 exists=false 且绝不创建目录；
// 已有祖先或私有目录若不安全直接返回 CodePermissionDenied 且绝不 chmod 修复。
func verifyPrivateHistoryDirUnix(configDir, bucketHash string) (string, bool, error) {
	base := filepath.Clean(configDir)
	uid := uint32(os.Getuid())
	hasMissing := false
	// 层级对齐 Windows：0..2 为 DisplayKVM/history/<hash> 私有目录，3 起为 ConfigDir 及其祖先。
	level := 3
	for path := base; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			hasMissing = true
		} else if err != nil {
			return "", false, wrapManagedError("检查配置历史父目录失败", err)
		} else if checkErr := checkHistoryUnixAncestorInfo(path, info, uid, level, path == base); checkErr != nil {
			return "", false, checkErr
		}
		if filepath.Dir(path) == path {
			break
		}
		level++
	}
	if hasMissing {
		return "", false, nil
	}
	dir := base
	for i, seg := range []string{"DisplayKVM", "history", bucketHash} {
		dir = filepath.Join(dir, seg)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, wrapManagedError("核验私有配置历史目录失败", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		var statUID uint32
		if ok {
			statUID = stat.Uid
		}
		if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || statUID != uid || info.Mode().Perm() != 0o700 {
			cause := fmt.Errorf("level=%d dir=%q ok=%t isDir=%t mode=%#o uid=%d expectedUID=%d", 2-i, dir, ok, info.IsDir(), info.Mode(), statUID, uid)
			return "", false, model.NewError(model.CodePermissionDenied, "配置历史目录必须属于当前用户、非符号链接且权限为0700", cause)
		}
	}
	return dir, true, nil
}

// ensurePrivateHistoryDir 对齐 settings-locks 安全基线：先核对全部已存在祖先，
// 再从父到子创建缺失目录并校验 DisplayKVM/history/<hash> 为 0700、非符号链接、归属当前用户；
// 对已有不安全目录绝不 chmod 修复。
func ensurePrivateHistoryDir(configDir, bucketHash string) (string, error) {
	base := filepath.Clean(configDir)
	uid := uint32(os.Getuid())
	var missing []string
	// 层级对齐 Windows：0..2 为 DisplayKVM/history/<hash> 私有目录，3 起为 ConfigDir 及其祖先。
	level := 3
	for path := base; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, path)
		} else if err != nil {
			return "", wrapManagedError("检查配置历史父目录失败", err)
		} else if checkErr := checkHistoryUnixAncestorInfo(path, info, uid, level, path == base); checkErr != nil {
			return "", checkErr
		}
		if filepath.Dir(path) == path {
			break
		}
		level++
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", wrapManagedError("创建配置历史基础目录失败", err)
		}
		if err := checkHistoryUnixPrivateDir(missing[i], uid, 3+i); err != nil {
			return "", err
		}
	}
	dir := base
	for i, seg := range []string{"DisplayKVM", "history", bucketHash} {
		dir = filepath.Join(dir, seg)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", wrapManagedError("创建私有配置历史目录失败", err)
		}
		if err := checkHistoryUnixPrivateDir(dir, uid, 2-i); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// atomicWritePrivateFile 薄封装复用共享 writeAtomicTempFile，在 Chmod 后、Write 前核验
// 临时文件为当前用户所有、单链接、非符号链接且权限为 0600，同时复核 ctx.Err()。
func atomicWritePrivateFile(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uid := uint32(os.Getuid())
	return writeAtomicTempFile(filepath.Dir(path), ".displaykvm-history-*", path, data, 0o600, func(tmp *os.File) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := tmp.Stat()
		if err != nil {
			return wrapManagedError("核验配置历史临时文件状态失败", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		var statUID uint32
		var nlink uint64
		if ok {
			statUID = stat.Uid
			nlink = uint64(stat.Nlink)
		}
		if !ok || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || statUID != uid || nlink != 1 {
			cause := fmt.Errorf("ok=%t regular=%t mode=%#o uid=%d expectedUID=%d nlink=%d", ok, info.Mode().IsRegular(), info.Mode(), statUID, uid, nlink)
			return model.NewError(model.CodePermissionDenied, "配置历史临时文件不符合私有安全基线", cause)
		}
		current, err := os.Lstat(tmp.Name())
		if err != nil {
			return wrapManagedError("复核配置历史临时文件身份失败", err)
		}
		if !os.SameFile(info, current) || !current.Mode().IsRegular() || current.Mode()&os.ModeSymlink != 0 || !singleLink(current) || current.Mode().Perm() != 0o600 {
			return model.NewError(model.CodePermissionDenied, "配置历史临时文件在写入前已被替换", nil)
		}
		return nil
	})
}

func checkHistoryLockFileUnix(file *os.File, uid uint32) error {
	info, err := file.Stat()
	if err != nil {
		return wrapManagedError("检查配置历史锁文件状态失败", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	var statUID uint32
	var nlink uint64
	if ok {
		statUID = stat.Uid
		nlink = uint64(stat.Nlink)
	}
	if !ok || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || statUID != uid || nlink != 1 {
		cause := fmt.Errorf("ok=%t regular=%t mode=%#o uid=%d expectedUID=%d nlink=%d", ok, info.Mode().IsRegular(), info.Mode(), statUID, uid, nlink)
		return model.NewError(model.CodePermissionDenied, "配置历史锁文件必须属于当前用户、单链接且权限为0600", cause)
	}
	current, err := os.Lstat(file.Name())
	if err != nil {
		return wrapManagedError("复核配置历史锁文件身份失败", err)
	}
	if !os.SameFile(info, current) || !current.Mode().IsRegular() || current.Mode()&os.ModeSymlink != 0 || !singleLink(current) || current.Mode().Perm() != 0o600 {
		return model.NewError(model.CodePermissionDenied, "配置历史锁文件在持有期间已被替换", nil)
	}
	return nil
}

// tryLockHistoryFile 对历史桶目录内的 .history.lock 执行非阻塞排他加锁。
// create=false 且锁文件或目录不存在时返回 (noop, false, nil)，确保只读路径零创建文件。
func tryLockHistoryFile(_, _, bucketDir string, create bool) (func(), bool, error) {
	lockPath := filepath.Join(bucketDir, historyLockName)
	uid := uint32(os.Getuid())
	flags := syscall.O_RDWR | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
	mode := uint32(0)
	if create {
		flags |= syscall.O_CREAT
		mode = 0o600
	}
	fd, err := syscall.Open(lockPath, flags, mode)
	if err != nil {
		if !create && errors.Is(err, syscall.ENOENT) {
			return func() {}, false, nil
		}
		return nil, false, model.NewError(model.CodePermissionDenied, "无法安全打开配置历史锁文件", err)
	}
	file := os.NewFile(uintptr(fd), lockPath)
	if err := checkHistoryLockFileUnix(file, uid); err != nil {
		return nil, false, errors.Join(err, file.Close())
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			if closeErr != nil {
				return nil, false, wrapManagedError("关闭配置历史锁文件失败", closeErr)
			}
			return nil, true, nil
		}
		return nil, false, errors.Join(model.NewError(model.CodeIO, "获取配置历史跨进程锁失败", err), closeErr)
	}
	if err := checkHistoryLockFileUnix(file, uid); err != nil {
		return nil, false, errors.Join(err, file.Close())
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, false, nil
}
