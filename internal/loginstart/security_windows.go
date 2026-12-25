//go:build windows

package loginstart

import (
	"errors"
	"os"
	"runtime"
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
	} else if errors.Is(err, os.ErrNotExist) {
		code = model.CodeNotFound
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
	defer runtime.KeepAlive(file)
	handle := syscall.Handle(file.Fd())
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &info); err != nil {
		return loginWindowsFailure("核实登录启动文件句柄失败", err)
	}
	typeOfFile, err := syscall.GetFileType(handle)
	if err != nil {
		return loginWindowsFailure("获取登录启动文件类型失败", err)
	}
	if typeOfFile != syscall.FILE_TYPE_DISK || info.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|0x40) != 0 || (info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || !directory && info.NumberOfLinks != 1 {
		return model.NewError(model.CodePermissionDenied, "登录启动路径必须是磁盘上的非重解析点、正确类型且单链接文件", nil)
	}
	policy := winsec.DACLPolicy{
		CurrentSID:            sid,
		Owner:                 winsec.OwnerTrustedSystem,
		AllowAddSubdirectory:  directory,
		RejectUnknownMaskBits: true,
	}
	if private {
		policy = winsec.DACLPolicy{
			CurrentSID:            sid,
			Owner:                 winsec.OwnerCurrentOnly,
			StrictPrivate:         true,
			AllowAddSubdirectory:  directory,
			RejectUnknownMaskBits: true,
		}
	}
	err = winsec.CheckHandleSecurity(handle, policy)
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
	paths, err := validateWindowsLocalDirPath(directory)
	if err != nil {
		return nil, err
	}
	drive, err := winsec.DriveType(paths[0])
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
	defer func() {
		if result != nil {
			result = errors.Join(result, closeLoginWindowsDirectories(files))
			files = nil
		}
	}()
	const dirAccess = winsec.ReadControl | winsec.ReadAttributes | syscall.FILE_LIST_DIRECTORY
	for index, path := range paths {
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return files, err
		}
		// 从卷根正序逐级固定不共享删除的目录句柄（带 FILE_LIST_DIRECTORY 真实数据访问位）；
		// 仅末级目标目录在 private=true 时应用 StrictPrivate，避免误拒卷根。
		handle, err := syscall.CreateFile(name, dirAccess, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if create && errors.Is(err, os.ErrNotExist) {
			if _, createErr := winsec.CreatePrivateDirectory(path, sid); createErr != nil {
				return files, loginWindowsFailure("创建登录启动私有目录失败", createErr)
			}
			handle, err = syscall.CreateFile(name, dirAccess, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		}
		if err != nil {
			return files, loginWindowsFailure("打开登录启动安全目录失败", err)
		}
		file := os.NewFile(uintptr(handle), path)
		files = append(files, file)
		if err := checkLoginWindowsHandle(file, sid, true, private && index == len(paths)-1); err != nil {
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
