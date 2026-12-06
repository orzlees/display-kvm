//go:build windows

package ipc

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/winsec"
)

const (
	windowsReadControl    = winsec.ReadControl
	windowsReadAttributes = winsec.ReadAttributes
	windowsDelete         = winsec.Delete
)

type windowsIPCAPI struct {
	kernel      *syscall.DLL
	setFileInfo *syscall.Proc
}

var windowsIPCProcedures struct {
	once sync.Once
	api  *windowsIPCAPI
	err  error
}

func windowsAPI() (*windowsIPCAPI, error) {
	windowsIPCProcedures.once.Do(func() {
		// 统一经 winsec 从可信系统目录加载 kernel32，仅缓存 IPC 专用的句柄原子替换/清理入口。
		kernel, err := winsec.LoadSystemDLL("kernel32.dll")
		if err != nil {
			windowsIPCProcedures.err = err
			return
		}
		setFileInfo, err := kernel.FindProc("SetFileInformationByHandle")
		if err != nil {
			windowsIPCProcedures.err = errors.Join(err, kernel.Release())
			return
		}
		windowsIPCProcedures.api = &windowsIPCAPI{kernel: kernel, setFileInfo: setFileInfo}
	})
	return windowsIPCProcedures.api, windowsIPCProcedures.err
}

func windowsError(stage string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		err = syscall.EINVAL
	}
	code := model.CodeIO
	if errors.Is(err, winsec.ErrSecurityViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.Errno(1314)) || errors.Is(err, syscall.Errno(1307)) || errors.Is(err, syscall.Errno(1336)) || errors.Is(err, syscall.Errno(1338)) {
		code = model.CodePermissionDenied
	}
	return model.NewError(code, stage, err)
}

func windowsCurrentSID() (string, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return "", windowsError("读取当前进程用户SID失败", err)
	}
	return sid, nil
}

func windowsIPCDACLPolicy(sid string, private bool) winsec.DACLPolicy {
	if private {
		return winsec.DACLPolicy{
			CurrentSID:            sid,
			Owner:                 winsec.OwnerCurrentOnly,
			StrictPrivate:         true,
			AllowAddSubdirectory:  true,
			RejectUnknownMaskBits: true,
		}
	}
	return winsec.DACLPolicy{
		CurrentSID:            sid,
		Owner:                 winsec.OwnerTrustedSystem,
		AllowAddSubdirectory:  true,
		RejectUnknownMaskBits: true,
	}
}

func windowsCheckSecurity(handle syscall.Handle, sid string, private bool) error {
	if err := winsec.CheckHandleSecurity(handle, windowsIPCDACLPolicy(sid, private)); err != nil {
		if errors.Is(err, winsec.ErrSecurityViolation) {
			return model.NewError(model.CodePermissionDenied, err.Error(), err)
		}
		return windowsError("查询句柄所有者及DACL失败", err)
	}
	return nil
}

func windowsCheckDescriptor(descriptor unsafe.Pointer, sid string, private bool) error {
	if err := winsec.CheckSecurityDescriptor(descriptor, windowsIPCDACLPolicy(sid, private)); err != nil {
		if errors.Is(err, winsec.ErrSecurityViolation) {
			return model.NewError(model.CodePermissionDenied, err.Error(), err)
		}
		return windowsError("核验安全描述符失败", err)
	}
	return nil
}

func privateRuntime(configDirectory string, create bool) (directory string, release func() error, result error) {
	// 不接受UNC、设备命名空间、驱动器相对路径或备用数据流；不能在无法核验
	// 本地卷根的路径上降级使用POSIX权限位或只检查末级目录。
	volume := filepath.VolumeName(configDirectory)
	if !filepath.IsAbs(configDirectory) || len(volume) != 2 || volume[1] != ':' || strings.ContainsRune(configDirectory, 0) || strings.HasPrefix(configDirectory, `\\`) {
		return "", nil, model.NewError(model.CodePermissionDenied, "后台仅支持可核验的本地磁盘绝对路径", nil)
	}
	base := filepath.Clean(configDirectory)
	root := volume + `\`
	components := []string{root}
	for _, component := range strings.Split(base[len(root):], `\`) {
		if component == "" {
			continue
		}
		name := strings.ToUpper(strings.SplitN(component, ".", 2)[0])
		reserved := name == "CON" || name == "PRN" || name == "AUX" || name == "NUL" || name == "CONIN$" || name == "CONOUT$" || (len(name) == 4 && (strings.HasPrefix(name, "COM") || strings.HasPrefix(name, "LPT")) && name[3] >= '1' && name[3] <= '9')
		if strings.ContainsAny(component, ":/") || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") || reserved {
			return "", nil, model.NewError(model.CodePermissionDenied, "后台路径包含不明确的Windows名称", nil)
		}
		components = append(components, component)
	}
	components = append(components, "DisplayKVM", "runtime")
	sid, err := windowsCurrentSID()
	if err != nil {
		return "", nil, err
	}
	driveType, err := winsec.DriveType(root)
	if err != nil {
		return "", nil, windowsError("查询本地卷类型失败", err)
	}
	if driveType != winsec.DriveRemovable && driveType != winsec.DriveFixed {
		return "", nil, model.NewError(model.CodePermissionDenied, "后台运行目录必须位于本地磁盘卷", nil)
	}
	var handles []syscall.Handle
	var releaseOnce sync.Once
	var releaseError error
	releaseHandles := func() error {
		releaseOnce.Do(func() {
			for index := len(handles) - 1; index >= 0; index-- {
				releaseError = errors.Join(releaseError, syscall.CloseHandle(handles[index]))
			}
		})
		return releaseError
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, releaseHandles())
			directory, release = "", nil
		}
	}()
	path := root
	for index, component := range components {
		if index > 0 {
			path = filepath.Join(path, component)
		}
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			return "", nil, windowsError("编码目录路径失败", err)
		}
		// 所有祖先和最终目录均不共享DELETE；额外申请FILE_LIST_DIRECTORY，
		// 因为Windows仅metadata访问的句柄不参与删除共享冲突检查，不能只用
		// READ_CONTROL|FILE_READ_ATTRIBUTES声称固定目录。缺少列举权限时明确失败。
		// 同一句柄取属性、owner和DACL，并保留到租约释放，避免检查后替换窗口。
		access := windowsReadControl | windowsReadAttributes | syscall.FILE_LIST_DIRECTORY
		handle, err := syscall.CreateFile(name, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		created := false
		if create && index > 0 && (errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND)) {
			created, err = windowsCreateDirectory(path, sid)
			if err == nil {
				handle, err = syscall.CreateFile(name, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
			}
		}
		if err != nil {
			return "", nil, windowsError("安全打开运行目录链失败", err)
		}
		handles = append(handles, handle)
		var information syscall.ByHandleFileInformation
		if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
			return "", nil, windowsError("读取目录句柄属性失败", err)
		}
		kind, err := syscall.GetFileType(handle)
		if err != nil {
			return "", nil, windowsError("读取目录句柄类型失败", err)
		}
		if kind != syscall.FILE_TYPE_DISK || information.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 || information.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return "", nil, model.NewError(model.CodePermissionDenied, "运行目录链含非磁盘目录或重解析点", nil)
		}
		if index == 0 {
			// SUBST等DOS别名可能隐藏尚未固定的祖先；根句柄的最终路径必须
			// 真正落在卷根，而非某个卷内子目录，否则明确拒绝该路径。
			final, finalErr := winsec.FinalVolumePathByHandle(handle)
			if finalErr != nil {
				return "", nil, windowsError("核验本地卷根句柄失败", finalErr)
			}
			if !strings.HasPrefix(final, `\\?\Volume{`) || strings.Index(final, `}\`) != len(final)-2 {
				return "", nil, model.NewError(model.CodePermissionDenied, "驱动器路径未直接指向可核验卷根", nil)
			}
		}
		if err := windowsCheckSecurity(handle, sid, created || index >= len(components)-2); err != nil {
			return "", nil, err
		}
	}
	return path, releaseHandles, nil
}

func windowsCreateDirectory(path, sid string) (bool, error) {
	created, err := winsec.CreatePrivateDirectory(path, sid)
	if err != nil {
		return false, windowsError("创建私有运行目录失败", err)
	}
	return created, nil
}

func windowsOpenPrivate(path string, access, sharing, creation uint32, create bool) (*os.File, error) {
	sid, err := windowsCurrentSID()
	if err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, windowsError("编码私有文件路径失败", err)
	}
	var attributes *syscall.SecurityAttributes
	var release func() error
	if create {
		attributes, release, err = winsec.PrivateSecurityAttributes(sid, false)
		if err != nil {
			return nil, windowsError("创建私有安全描述符失败", err)
		}
	}
	handle, openErr := syscall.CreateFile(name, access, sharing, attributes, creation, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	var freeErr error
	if release != nil {
		freeErr = release()
	}
	if openErr != nil {
		return nil, errors.Join(windowsError("安全打开私有文件失败", openErr), freeErr)
	}
	if freeErr != nil {
		return nil, errors.Join(freeErr, syscall.CloseHandle(handle))
	}
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return nil, errors.Join(windowsError("读取私有文件句柄属性失败", err), syscall.CloseHandle(handle))
	}
	kind, err := syscall.GetFileType(handle)
	if err != nil {
		return nil, errors.Join(windowsError("读取私有文件句柄类型失败", err), syscall.CloseHandle(handle))
	}
	if kind != syscall.FILE_TYPE_DISK || information.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || information.NumberOfLinks != 1 {
		return nil, errors.Join(model.NewError(model.CodePermissionDenied, "私有文件必须为无重解析点的单链接磁盘普通文件", nil), syscall.CloseHandle(handle))
	}
	if err := windowsCheckSecurity(handle, sid, true); err != nil {
		return nil, errors.Join(err, syscall.CloseHandle(handle))
	}
	return os.NewFile(uintptr(handle), path), nil
}

func openPrivate(path string, create bool) (*os.File, error) {
	if create {
		// 仅永久锁文件使用OPEN_ALWAYS；不截断，读写共享但禁止替换，
		// 否则两个实例可能分别锁住不同的文件对象。
		return windowsOpenPrivate(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE|windowsReadControl, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, syscall.OPEN_ALWAYS, true)
	}
	// 发布端点/config需要原子换轮；读者保留旧对象但必须允许DELETE共享，
	// 同时不共享WRITE，避免认证内容在读取过程中被原地改写。
	return windowsOpenPrivate(path, syscall.GENERIC_READ|windowsReadControl, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_DELETE, syscall.OPEN_EXISTING, false)
}

func lockExclusive(file *os.File) error {
	err := winsec.TryLockFileExclusive(syscall.Handle(file.Fd()))
	runtime.KeepAlive(file)
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.Errno(1314)) {
			return windowsError("权限不足，无法取得后台单实例锁", err)
		}
		return model.NewError(model.CodeDaemonUnavailable, "DisplayKVM后台已运行或单实例锁不可用", err)
	}
	return nil
}

func createPrivateTemp(directory, pattern string) (*os.File, error) {
	if filepath.Base(pattern) != pattern || strings.ContainsAny(pattern, `\/:`) {
		return nil, model.NewError(model.CodeInvalidRequest, "私有临时文件模板不能包含路径", nil)
	}
	index := strings.LastIndex(pattern, "*")
	prefix, suffix := pattern, ""
	if index >= 0 {
		prefix, suffix = pattern[:index], pattern[index+1:]
	}
	for attempt := 0; attempt < 128; attempt++ {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, model.NewError(model.CodeInternal, "生成私有临时文件名失败", err)
		}
		path := filepath.Join(directory, prefix+hex.EncodeToString(random[:])+suffix)
		// CREATE_NEW与显式受保护DACL一起生效；写入任何令牌之前就已私密，
		// 不能先CreateTemp继承宽松ACL、再Chmod或补写安全描述符。
		file, err := windowsOpenPrivate(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE|windowsReadControl, syscall.FILE_SHARE_READ, syscall.CREATE_NEW, true)
		if errors.Is(err, syscall.ERROR_FILE_EXISTS) || errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
			continue
		}
		return file, err
	}
	return nil, model.NewError(model.CodeIO, "私有临时文件名冲突次数过多", os.ErrExist)
}

func replacePrivate(source, target string, expected os.FileInfo) (result error) {
	if expected == nil || !strings.EqualFold(filepath.Dir(source), filepath.Dir(target)) {
		return model.NewError(model.CodePermissionDenied, "只能在同一私有目录内发布已核验文件", nil)
	}
	file, err := windowsOpenPrivate(source, windowsDelete|windowsReadControl|windowsReadAttributes, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING, false)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return windowsError("核验发布源文件身份失败", err)
	}
	// os.File.Stat在Windows从该句柄保存卷号与文件ID；SameFile不需再按路径打开。
	if !os.SameFile(info, expected) {
		return model.NewError(model.CodePermissionDenied, "发布源文件已被替换", nil)
	}
	name, err := syscall.UTF16FromString(target)
	if err != nil {
		return windowsError("编码原子发布目标失败", err)
	}
	// FILE_RENAME_INFO的开头是DWORD union、按指针宽度对齐的HANDLE、
	// DWORD字节长度与变长WCHAR数组；用Offsetof兼容Win64及32位布局。
	type renameInfo struct {
		Flags  uint32
		Root   syscall.Handle
		Length uint32
		Name   [1]uint16
	}
	nameOffset := int(unsafe.Offsetof(renameInfo{}.Name))
	buffer := make([]byte, nameOffset+2*len(name))
	information := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	information.Flags = 3 // REPLACE_IF_EXISTS(1) | POSIX_SEMANTICS(2)
	information.Length = uint32(2 * (len(name) - 1))
	for index, value := range name {
		binary.LittleEndian.PutUint16(buffer[nameOffset+2*index:], value)
	}
	api, err := windowsAPI()
	if err != nil {
		return windowsError("载入原子发布接口失败", err)
	}
	// 用户态FileRenameInfoEx=22配合上述Flags，才能在旧读者仍持有共享删除句柄时
	// 替换目标路径，同时让旧句柄继续读取原对象；普通FileRenameInfo会拒绝此场景。
	// 仍在校验过且禁止他人删除共享的源句柄上原子替换，不先删除目标，不复制或原地写入。
	// 依赖Windows 10 1709及以后和卷的FILE_SUPPORTS_POSIX_UNLINK_RENAME能力；
	// 不支持时保留原生错误及原端点，禁止回退普通rename而伪装成支持读者换轮。
	ok, _, callErr := api.setFileInfo.Call(file.Fd(), 22, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if ok == 0 {
		return windowsError("句柄原子替换私有文件失败", callErr)
	}
	return nil
}

func removeOwned(path string, published os.FileInfo) (result error) {
	if published == nil {
		return nil
	}
	file, err := windowsOpenPrivate(path, windowsDelete|windowsReadControl|windowsReadAttributes, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING, false)
	if err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		// 共享冲突和权限错误不能伪装成不存在；保留异物并报告失败。
		return err
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return windowsError("核验待清理私有文件身份失败", err)
	}
	if !os.SameFile(info, published) {
		return nil
	}
	api, err := windowsAPI()
	if err != nil {
		return windowsError("载入私有文件清理接口失败", err)
	}
	// FileDispositionInfo=4的DeleteFile为单字节BOOLEAN；绑定到同一校验句柄，
	// 不做Lstat后按文件名删除，避免旧实例误删后来替换的端点或快照。
	deleteFile := byte(1)
	ok, _, callErr := api.setFileInfo.Call(file.Fd(), 4, uintptr(unsafe.Pointer(&deleteFile)), 1)
	if ok == 0 {
		return windowsError("句柄清理私有文件失败", callErr)
	}
	return nil
}
