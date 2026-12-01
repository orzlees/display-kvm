//go:build darwin || linux

package loginstart

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
)

func platformAvailable() error { return nil }

func platformIdentity() error { return nil }

// 文件检查后仍可能被替换成链接或FIFO；打开本身也必须拒绝链接并保持非阻塞，
// 随后的inode比较才能验证同一普通文件，而不会先卡在打开设备的副作用上。
func openSourceFile(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// 私有文件沿用IPC的0700目录、0600单链接文件和不跟随链接的检查边界；
// IPC助手绑定运行目录且未导出，此处不能借后台单实例锁代替短时设置锁。
func secureDirectory(directory string, uid int, create, private bool) error {
	if !absolutePath(directory) {
		return model.NewError(model.CodePermissionDenied, "登录启动目录必须为绝对路径", nil)
	}
	var missing []string
	for path := directory; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if create && errors.Is(err, os.ErrNotExist) {
			missing = append(missing, path)
			continue
		}
		if err != nil {
			return model.NewError(model.CodeIO, "检查登录启动目录失败", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (stat.Uid != uint32(uid) && stat.Uid != 0) {
			return model.NewError(model.CodePermissionDenied, "登录启动目录类型、链接或所有者不安全", nil)
		}
		// macOS 的 /Applications 是系统管理的稳定安装根，允许管理员组写入；其它祖先
		// 禁止组写入。root 拥有的 sticky 临时根允许隔离测试建立私有子目录。
		writable := info.Mode().Perm()&0022 != 0
		trustedRoot := stat.Uid == 0 && (info.Mode()&os.ModeSticky != 0 || (runtime.GOOS == "darwin" && path == "/Applications" && info.Mode().Perm()&0002 == 0))
		if writable && !trustedRoot {
			return model.NewError(model.CodePermissionDenied, "登录启动父目录允许不可信写入", nil)
		}
		if path == directory && (stat.Uid != uint32(uid) || (private && info.Mode().Perm() != 0700)) {
			return model.NewError(model.CodePermissionDenied, "登录启动私有目录所有者或权限无效", nil)
		}
		if parent := filepath.Dir(path); parent == path {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return model.NewError(model.CodeIO, "创建登录启动私有目录失败", err)
		}
		// 另一个进程可能在Mkdir前建立目录，必须重新核验，不能chmod掩盖问题。
		if err := secureDirectory(missing[i], uid, false, true); err != nil {
			return err
		}
	}
	return nil
}

func openPrivate(path string, uid int, create bool) (*os.File, error) {
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
	if create {
		flags = syscall.O_RDWR | syscall.O_CREAT | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
	}
	fd, err := syscall.Open(path, flags, 0600)
	if err != nil {
		return nil, model.NewError(model.CodePermissionDenied, "无法安全打开登录启动私有文件", err)
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, model.NewError(model.CodeIO, "检查登录启动私有文件失败", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || stat.Uid != uint32(uid) || stat.Nlink != 1 {
		file.Close()
		return nil, model.NewError(model.CodePermissionDenied, "登录启动文件必须属于当前用户、单链接且权限为0600", nil)
	}
	return file, nil
}

func readPrivate(path string, uid int) ([]byte, os.FileInfo, error) {
	file, err := openPrivate(path, uid, false)
	if err != nil {
		return nil, nil, err
	}
	data, readErr := readBounded(file)
	info, statErr := file.Stat()
	if err := errors.Join(readErr, statErr, file.Close()); err != nil {
		return nil, nil, model.NewError(model.CodeIO, "读取登录启动私有文件失败", err)
	}
	return data, info, nil
}

func (m *Manager) settingsLock() (io.Closer, error) {
	directory := filepath.Dir(m.profilePath())
	if err := secureDirectory(directory, m.env.UID, true, true); err != nil {
		return nil, err
	}
	file, err := openPrivate(filepath.Join(directory, "startup.lock"), m.env.UID, true)
	if err != nil {
		return nil, err
	}
	// 持久锁文件绝不删除，避免两个进程各锁住不同inode后并发改写同一设置。
	// 非阻塞锁让调用方显式处理占用；失败不得自动重发保存或注册。
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, model.NewError(model.CodeIO, "启动设置正被另一进程修改", err)
	}
	return file, nil
}

func sameDestination(path string, expected os.FileInfo) error {
	actual, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && expected == nil {
		return nil
	}
	if err != nil {
		return model.NewError(model.CodeIO, "重新核验登录启动目标失败", err)
	}
	if expected == nil || !os.SameFile(actual, expected) || actual.Mode() != expected.Mode() || actual.Size() != expected.Size() || !actual.ModTime().Equal(expected.ModTime()) {
		return model.NewError(model.CodePermissionDenied, "登录启动文件已被外部替换或修改，拒绝覆盖或删除", nil)
	}
	oldStat, oldOK := expected.Sys().(*syscall.Stat_t)
	newStat, newOK := actual.Sys().(*syscall.Stat_t)
	if !oldOK || !newOK || oldStat.Uid != newStat.Uid || newStat.Nlink != 1 {
		return model.NewError(model.CodePermissionDenied, "登录启动文件所有者或链接数已改变", nil)
	}
	return nil
}

// 临时文件与目标位于同一目录，先同步再原子替换并读回。替换后读回失败属于
// 保存结果未知，不能报告false诱使上层重发；锁仅覆盖此设置事务，不锁业务文件。
func atomicPrivate(path string, data []byte, uid int, expected os.FileInfo) (*bool, error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".startup-*")
	if err != nil {
		return boolean(false), model.NewError(model.CodeIO, "创建登录启动临时文件失败", err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return boolean(false), model.NewError(model.CodeIO, "写入登录启动文件失败", err)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return boolean(false), model.NewError(model.CodeIO, "同步登录启动文件失败", err)
	}
	check, _, err := readPrivate(temporary, uid)
	if err != nil || !bytes.Equal(check, data) {
		return boolean(false), model.NewError(model.CodeIO, "核验登录启动临时文件失败", err)
	}
	if err := sameDestination(path, expected); err != nil {
		return boolean(false), err
	}
	if err := os.Rename(temporary, path); err != nil {
		return boolean(false), model.NewError(model.CodeIO, "原子保存登录启动文件失败", err)
	}
	check, _, err = readPrivate(path, uid)
	if err != nil || !bytes.Equal(check, data) {
		return nil, model.NewError(model.CodeIO, "登录启动文件已替换，但读回无法确认", err)
	}
	return boolean(true), nil
}
