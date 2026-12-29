//go:build darwin || linux

package update

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
)

func unixErrCode(err error) model.ErrorCode {
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.ELOOP) ||
		errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return model.CodePermissionDenied
	}
	return model.CodeIO
}

// ensurePrivateStateDir 逐级校验祖先链并确保目标状态目录为当前用户独占 0700 真目录（非软链）。
// 已有目录绝不 chmod 修复，防止掩盖不安全路径。
func ensurePrivateStateDir(stateDir string) error {
	if stateDir == "" || !filepath.IsAbs(stateDir) {
		return model.NewError(model.CodePermissionDenied, "更新状态目录必须是绝对路径", nil)
	}
	target, uid := filepath.Clean(stateDir), uint32(os.Getuid())
	var missing []string
	for cur := target; ; cur = filepath.Dir(cur) {
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, cur)
		} else if err != nil {
			return model.NewError(unixErrCode(err), "检查更新状态目录链失败", err)
		} else if err := verifyUnixDirInfo(cur, target, info, uid); err != nil {
			return err
		}
		if parent := filepath.Dir(cur); parent == cur {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		dir := missing[i]
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return model.NewError(model.CodeIO, "创建私有更新状态目录失败", err)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return model.NewError(model.CodeIO, "复核新建更新状态目录失败", err)
		}
		if err := verifyUnixStrictDirInfo(info, uid); err != nil {
			return err
		}
	}
	return nil
}

func verifyUnixDirInfo(cur, target string, info os.FileInfo, uid uint32) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return model.NewError(model.CodePermissionDenied, "更新状态目录链存在非目录或符号链接", nil)
	}
	if cur == target {
		return verifyUnixStrictDirInfo(info, uid)
	}
	if (stat.Uid != uid && stat.Uid != 0) || (info.Mode().Perm()&0o022 != 0 && !(stat.Uid == 0 && info.Mode()&os.ModeSticky != 0)) {
		return model.NewError(model.CodePermissionDenied, "更新状态祖先目录所有者或权限不安全", nil)
	}
	return nil
}

func verifyUnixStrictDirInfo(info os.FileInfo, uid uint32) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || stat.Uid != uid {
		return model.NewError(model.CodePermissionDenied, "更新状态目录必须属于当前用户、非符号链接且权限为0700", nil)
	}
	return nil
}

func verifyUnixPrivateFileInfo(info os.FileInfo, uid uint32) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || stat.Uid != uid || stat.Nlink != 1 {
		return model.NewError(model.CodePermissionDenied, "更新状态文件必须属于当前用户、单链接且权限为0600", nil)
	}
	return nil
}

func readPrivateStateFile(path string, maxBytes int64) ([]byte, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, model.NewError(unixErrCode(err), "无法安全打开更新状态文件", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, model.NewError(model.CodeIO, "读取更新状态文件属性失败", err)
	}
	if err := verifyUnixPrivateFileInfo(info, uint32(os.Getuid())); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, model.NewError(model.CodeIO, "读取更新状态文件失败", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, model.NewError(model.CodeMessageTooLarge, "更新状态文件超过大小上限", nil)
	}
	return data, nil
}

func writePrivateFileAtomic(stateDir, fileName string, data []byte) error {
	if err := ensurePrivateStateDir(stateDir); err != nil {
		return err
	}
	uid, dst := uint32(os.Getuid()), filepath.Join(stateDir, fileName)
	if err := verifyExistingUnixTarget(dst, uid); err != nil {
		return err
	}
	tmpFile, tmpPath, err := createUnixPrivateTemp(stateDir)
	if err != nil {
		return err
	}
	fail := func(msg string, cause error) error {
		if tmpFile != nil {
			_ = tmpFile.Close()
			tmpFile = nil
		}
		_ = os.Remove(tmpPath)
		return model.NewError(model.CodeIO, msg, cause)
	}
	if n, err := tmpFile.Write(data); err != nil || n != len(data) {
		if err == nil {
			err = io.ErrShortWrite
		}
		return fail("写入更新状态临时文件失败", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fail("同步更新状态临时文件失败", err)
	}
	closeErr := tmpFile.Close()
	tmpFile = nil
	if closeErr != nil {
		return fail("关闭更新状态临时文件失败", closeErr)
	}
	if err := verifyExistingUnixTarget(dst, uid); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fail("原子替换更新状态文件失败", err)
	}
	return syncUnixDir(stateDir)
}

func verifyExistingUnixTarget(dst string, uid uint32) error {
	info, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return model.NewError(model.CodeIO, "检查更新状态目标文件失败", err)
	}
	return verifyUnixPrivateFileInfo(info, uid)
}

func createUnixPrivateTemp(stateDir string) (*os.File, string, error) {
	for range 64 {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, "", model.NewError(model.CodeInternal, "生成更新状态临时文件名失败", err)
		}
		tmpPath := filepath.Join(stateDir, ".update-tmp-"+hex.EncodeToString(rnd[:]))
		fd, err := syscall.Open(tmpPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
		if errors.Is(err, syscall.EEXIST) {
			continue
		}
		if err != nil {
			return nil, "", model.NewError(model.CodeIO, "创建私有更新状态临时文件失败", err)
		}
		return os.NewFile(uintptr(fd), tmpPath), tmpPath, nil
	}
	return nil, "", model.NewError(model.CodeIO, "更新状态临时文件名冲突次数过多", os.ErrExist)
}

func syncUnixDir(dir string) error {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return model.NewError(model.CodeIO, "打开更新状态目录同步失败", err)
	}
	f := os.NewFile(uintptr(fd), dir)
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return model.NewError(model.CodeIO, "同步更新状态目录失败", err)
	}
	return nil
}

// TryAcquireLock 非阻塞尝试获取跨进程排他锁 update.lock；已被占用时返回 ErrLockBusy。
func TryAcquireLock(stateDir string) (*LockHandle, error) {
	if err := ensurePrivateStateDir(stateDir); err != nil {
		return nil, err
	}
	lockPath := LockFilePath(stateDir)
	fd, err := syscall.Open(lockPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, model.NewError(unixErrCode(err), "无法安全打开更新锁文件", err)
	}
	file := os.NewFile(uintptr(fd), lockPath)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, model.NewError(model.CodeIO, "检查更新锁文件状态失败", err)
	}
	if err := verifyUnixPrivateFileInfo(info, uint32(os.Getuid())); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLockBusy
		}
		return nil, model.NewError(model.CodeIO, "获取更新排他锁失败", err)
	}
	cur, err := os.Lstat(lockPath)
	if err != nil || !os.SameFile(info, cur) {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
		return nil, model.NewError(model.CodePermissionDenied, "更新锁文件在加锁期间被替换", err)
	}
	return &LockHandle{file: file}, nil
}

// Release 释放更新排他锁并关闭句柄（保留锁文件 inode 不删除）。
func (l *LockHandle) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return errors.Join(syscall.Flock(int(f.Fd()), syscall.LOCK_UN), f.Close())
}

// createPrivateStageDir 以当前用户独占 0700 权限原子创建隐藏暂存目录（绝不覆盖已存在路径）。
func createPrivateStageDir(stageDir string) error {
	if err := os.Mkdir(stageDir, 0o700); err != nil {
		return model.NewError(unixErrCode(err), "创建暂存目录失败", err)
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		return model.NewError(unixErrCode(err), "设置暂存目录权限失败", err)
	}
	return nil
}

// syncDirBestEffort 在 Unix 上对目录执行 fsync，保证 rename/创建元数据落盘。
func syncDirBestEffort(dir string) error {
	return syncUnixDir(dir)
}
