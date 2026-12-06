//go:build windows

package loginstart

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/winsec"
)

var loginWindowsAPI struct {
	sync.Once
	procedures map[string]*syscall.Proc
	err        error
}

func loginWindowsProc(name string) (*syscall.Proc, error) {
	loginWindowsAPI.Do(func() {
		// 统一经 winsec 从真实系统目录加载 advapi32，仅缓存登录启动注册表写入所需的系统过程地址。
		advapi, err := winsec.LoadSystemDLL("advapi32.dll")
		if err != nil {
			loginWindowsAPI.err = err
			return
		}
		procedures := make(map[string]*syscall.Proc, 3)
		for _, procedure := range []string{"RegCreateKeyExW", "RegSetValueExW", "RegDeleteValueW"} {
			proc, findErr := advapi.FindProc(procedure)
			if findErr != nil {
				loginWindowsAPI.err = errors.Join(findErr, advapi.Release())
				return
			}
			procedures[procedure] = proc
		}
		// 仅缓存进程生命周期的系统过程地址；路径、SID 和 ACL 每次重新核验。
		loginWindowsAPI.procedures = procedures
	})
	if loginWindowsAPI.err != nil {
		return nil, loginWindowsAPI.err
	}
	proc := loginWindowsAPI.procedures[name]
	if proc == nil {
		return nil, model.NewError(model.CodeUnsupportedOperation, "缺少Windows登录启动系统过程："+name, nil)
	}
	return proc, nil
}

func loginWindowsFailure(message string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		err = syscall.EINVAL
	}
	code := model.CodeIO
	if errors.Is(err, winsec.ErrSecurityViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		code = model.CodePermissionDenied
	}
	return model.NewError(code, message, err)
}

func loginWindowsSID() (string, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return "", loginWindowsFailure("读取登录启动当前用户SID失败", err)
	}
	return sid, nil
}

func loginWindowsSecurity(sid string, directory bool) (*syscall.SecurityAttributes, func() error, error) {
	attributes, release, err := winsec.PrivateSecurityAttributes(sid, directory)
	if err != nil {
		return nil, nil, loginWindowsFailure("创建登录启动私有安全描述符失败", err)
	}
	return attributes, release, nil
}

func checkLoginWindowsHandle(file *os.File, sid string, directory, private bool) error {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &info); err != nil {
		return loginWindowsFailure("核实登录启动文件句柄失败", err)
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || !directory && info.NumberOfLinks != 1 {
		return model.NewError(model.CodePermissionDenied, "登录启动路径不能是重解析点、错误类型或多硬链接文件", nil)
	}
	policy := winsec.DACLPolicy{
		CurrentSID:           sid,
		Owner:                winsec.OwnerTrustedSystem,
		AllowAddSubdirectory: directory,
	}
	if private {
		policy = winsec.DACLPolicy{
			CurrentSID:           sid,
			Owner:                winsec.OwnerCurrentOnly,
			StrictPrivate:        true,
			AllowAddSubdirectory: directory,
		}
	}
	err := winsec.CheckHandleSecurity(syscall.Handle(file.Fd()), policy)
	runtime.KeepAlive(file)
	if err != nil {
		if errors.Is(err, winsec.ErrSecurityViolation) {
			return model.NewError(model.CodePermissionDenied, err.Error(), err)
		}
		return loginWindowsFailure("读取登录启动路径所有者和DACL失败", err)
	}
	return nil
}

func closeLoginWindowsDirectories(files []*os.File) error {
	var result error
	for index := len(files) - 1; index >= 0; index-- {
		result = errors.Join(result, files[index].Close())
	}
	return result
}

func pinLoginWindowsDirectory(directory string, create, private bool) (files []*os.File, result error) {
	volume := filepath.VolumeName(directory)
	if !absolutePath(directory) || len(volume) != 2 || volume[1] != ':' || strings.HasPrefix(directory, `\\`) || strings.ContainsAny(directory[len(volume):], ":\x00\r\n\"%") {
		return nil, model.NewError(model.CodePermissionDenied, "登录启动路径只支持明确的本地盘绝对目录，不接受UNC、设备或流路径", nil)
	}
	for _, component := range strings.Split(directory[len(volume):], `\`) {
		if component != "" && strings.TrimRight(component, " .") != component {
			return nil, model.NewError(model.CodePermissionDenied, "登录启动路径不接受末尾空格或点的目录别名", nil)
		}
	}
	drive, err := winsec.DriveType(volume + `\`)
	if err != nil {
		return nil, err
	}
	if drive != winsec.DriveFixed { // DRIVE_FIXED：映射网络盘不能提供这里依赖的本地ACL与替换边界。
		return nil, model.NewError(model.CodeUnsupportedOperation, "登录启动路径要求可核验ACL的本地固定磁盘", nil)
	}
	sid, err := loginWindowsSID()
	if err != nil {
		return nil, err
	}
	var paths []string
	for path := directory; ; path = filepath.Dir(path) {
		paths = append(paths, path)
		if filepath.Dir(path) == path {
			break
		}
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, closeLoginWindowsDirectories(files))
			files = nil
		}
	}()
	for index := len(paths) - 1; index >= 0; index-- {
		path := paths[index]
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return files, err
		}
		// 从卷根逐级固定不共享删除的目录句柄；重解析点自身被打开并拒绝，
		// 防止检查父目录后被替换成junction，再把子文件读写重定向到别处。
		handle, err := syscall.CreateFile(name, 0x00020000|0x80, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if create && errors.Is(err, os.ErrNotExist) {
			if _, createErr := winsec.CreatePrivateDirectory(path, sid); createErr != nil {
				return files, loginWindowsFailure("创建登录启动私有目录失败", createErr)
			}
			handle, err = syscall.CreateFile(name, winsec.ReadControl|winsec.ReadAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		}
		if err != nil {
			return files, loginWindowsFailure("打开登录启动安全目录失败", err)
		}
		file := os.NewFile(uintptr(handle), path)
		files = append(files, file)
		if err := checkLoginWindowsHandle(file, sid, true, private && index == 0); err != nil {
			return files, err
		}
		opened, statErr := file.Stat()
		current, pathErr := os.Lstat(path)
		if statErr != nil || pathErr != nil || !os.SameFile(opened, current) {
			return files, model.NewError(model.CodePermissionDenied, "登录启动目录在核验期间改变身份", errors.Join(statErr, pathErr))
		}
	}
	return files, nil
}

func secureDirectory(directory string, _ int, create, private bool) error {
	files, err := pinLoginWindowsDirectory(directory, create, private)
	return errors.Join(err, closeLoginWindowsDirectories(files))
}
