//go:build windows

package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	windowsSettingsReadControl = winsec.ReadControl
	windowsSettingsAttributes  = winsec.ReadAttributes
	windowsSettingsList        = 0x00000001
	windowsSettingsReparse     = 0x00000400
	windowsSettingsLockError   = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

// 这里只缓存配置锁专用的系统 API 入口，不保存写者、文件锁或目录句柄；跨进程互斥由内核承担。
var windowsSettingsAPI struct {
	once  sync.Once
	procs map[string]*syscall.LazyProc
	err   error
}

func windowsSettingsProc(name string) (*syscall.LazyProc, error) {
	windowsSettingsAPI.once.Do(func() {
		// 统一经 winsec 从真实系统目录加载 kernel32，仅缓存路径规范化与大小写核验专用 API。
		kernel, err := winsec.NewSystemLazyDLL("kernel32.dll")
		if err != nil {
			windowsSettingsAPI.err = windowsSettingsFailure("定位系统目录加载kernel32.dll", err)
			return
		}
		windowsSettingsAPI.procs = make(map[string]*syscall.LazyProc, 3)
		for _, entry := range []string{"GetFileInformationByHandleEx", "GetLongPathNameW", "LCMapStringEx"} {
			proc := kernel.NewProc(entry)
			if err := proc.Find(); err != nil {
				windowsSettingsAPI.err = fmt.Errorf("载入Windows配置锁API %s: %w", entry, err)
				return
			}
			windowsSettingsAPI.procs[entry] = proc
		}
	})
	if windowsSettingsAPI.err != nil {
		return nil, windowsSettingsAPI.err
	}
	proc, ok := windowsSettingsAPI.procs[name]
	if !ok {
		return nil, fmt.Errorf("未知Windows配置锁API: %s", name)
	}
	return proc, nil
}

func windowsSettingsFailure(stage string, err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		err = syscall.EINVAL
	}
	return fmt.Errorf("Windows配置锁 %s: %w", stage, err)
}

// args可携带Go对象地址；与syscall.LazyProc.Call一样保留指针逃逸语义，避免
// 查询API或栈增长期间地址失效。该包装仅适用于返回BOOL的同步Windows API。
//
//go:uintptrescapes
func windowsSettingsBool(name string, args ...uintptr) error {
	proc, err := windowsSettingsProc(name)
	if err != nil {
		return err
	}
	value, _, callErr := proc.Call(args...)
	if value == 0 {
		return windowsSettingsFailure(name, callErr)
	}
	return nil
}

func windowsSettingsSID() (string, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return "", windowsSettingsFailure("CurrentUserSID", err)
	}
	return sid, nil
}

// Windows的FileInfo不含硬链接数；这里只做元数据预检，不能用Unix UID或权限位
// 冒充安全保证。openManaged在真实句柄上核对NumberOfLinks后才允许读取内容。
func singleLink(info os.FileInfo) bool {
	attributes, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && info.Mode().IsRegular() && attributes.FileAttributes&windowsSettingsReparse == 0
}

func windowsSettingsHandleInfo(file *os.File, directory bool) (syscall.ByHandleFileInformation, error) {
	defer runtime.KeepAlive(file)
	var information syscall.ByHandleFileInformation
	info, err := file.Stat()
	if err != nil {
		return information, err
	}
	handle := syscall.Handle(file.Fd())
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return information, windowsSettingsFailure("GetFileInformationByHandle", err)
	}
	typeOfFile, err := syscall.GetFileType(handle)
	if err != nil {
		return information, windowsSettingsFailure("GetFileType", err)
	}
	isDirectory := information.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
	if typeOfFile != syscall.FILE_TYPE_DISK || information.FileAttributes&(windowsSettingsReparse|0x40) != 0 || isDirectory != directory || !directory && (!info.Mode().IsRegular() || information.NumberOfLinks != 1) {
		return information, model.NewError(model.CodePermissionDenied, "配置锁路径必须是磁盘上的非重解析目录或单链接普通文件", nil)
	}
	return information, nil
}

func openManaged(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// 不跟随末级reparse；读取期间不共享写入/删除，防止内容和链接身份被替换。
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		// 保留底层系统错误码与原因链，同时归类为 *model.Error，避免边界层误降级为 CodeInternal/CodeInvalidConfig。
		cause := windowsSettingsFailure("CreateFileW(读取配置)", err)
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return nil, model.NewError(model.CodePermissionDenied, "无法安全打开配置文件", cause)
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return nil, model.NewError(model.CodeNotFound, "配置文件不存在", cause)
		}
		return nil, model.NewError(model.CodeIO, "无法安全打开配置文件", cause)
	}
	file := os.NewFile(uintptr(handle), path)
	if _, err := windowsSettingsHandleInfo(file, false); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func windowsSettingsSecurity(sddl string) (*syscall.SecurityAttributes, func() error, error) {
	attributes, release, err := winsec.SecurityAttributesFromSDDL(sddl)
	if err != nil {
		return nil, nil, windowsSettingsFailure("ConvertStringSecurityDescriptorToSecurityDescriptorW", err)
	}
	return attributes, release, nil
}

func windowsCreateDirectoryWithSecurity(path string, attributes *syscall.SecurityAttributes) error {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syscall.CreateDirectory(name, attributes)
}

func createWindowsSettingsDirectory(path, sid string) error {
	// 新对象从创建时即使用受保护DACL，仅当前SID可访问；不先创建再修权限，
	// 也不修改已有目录ACL。Environment.UID在Windows没有可用于授权的Unix语义。
	_, err := winsec.CreatePrivateDirectory(path, sid)
	return err
}

func openWindowsSettingsDirectory(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// FILE_LIST_DIRECTORY是真实数据访问位。仅READ_CONTROL/READ_ATTRIBUTES的
	// metadata句柄不参与完整的删除共享检查，不能靠省略SHARE_DELETE固定目录。
	handle, err := syscall.CreateFile(name, windowsSettingsReadControl|windowsSettingsAttributes|windowsSettingsList, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, windowsSettingsFailure("CreateFileW(固定目录)", err)
	}
	return os.NewFile(uintptr(handle), path), nil
}

func windowsSettingsOwnerPolicy(private, configDirectory bool) winsec.OwnerPolicy {
	// 私有锁对象必须属于当前用户；ConfigDir是可由提升令牌创建的既有基目录，
	// 默认owner可能为SYSTEM或Administrators，接受这两个固定主体仍须完整核验DACL和路径。
	// ConfigDir不复用更高祖先的完整集合，以免连带允许TrustedInstaller或任意令牌默认owner。
	if private {
		return winsec.OwnerCurrentOnly
	}
	if configDirectory {
		return winsec.OwnerCurrentOrAdmin
	}
	return winsec.OwnerTrustedSystem
}

func windowsSettingsOwnerAllowed(owner, current string, private, configDirectory bool) bool {
	return winsec.OwnerAllowed(owner, current, windowsSettingsOwnerPolicy(private, configDirectory))
}

// windowsSettingsACLPolicy 统一构造 Windows 句柄安全校验策略：始终拒绝未知访问掩码位，
// 仅目录场景允许非可信主体保留 FILE_ADD_SUBDIRECTORY(0x4)，文件场景必须为 false。
func windowsSettingsACLPolicy(sid string, private, configDirectory, directory bool) winsec.DACLPolicy {
	return winsec.DACLPolicy{
		CurrentSID:            sid,
		Owner:                 windowsSettingsOwnerPolicy(private, configDirectory),
		PrivateOnly:           private,
		AllowAddSubdirectory:  directory,
		RejectUnknownMaskBits: true,
	}
}

func checkWindowsSettingsACL(file *os.File, sid string, private, configDirectory, directory bool) error {
	policy := windowsSettingsACLPolicy(sid, private, configDirectory, directory)
	err := winsec.CheckHandleSecurity(syscall.Handle(file.Fd()), policy)
	runtime.KeepAlive(file)
	if err == nil {
		return nil
	}
	var violation *winsec.ViolationError
	if errors.As(err, &violation) {
		if violation.OwnerSID != "" {
			return fmt.Errorf("%w\nowner=%s\ncurrentSID=%s", model.NewError(model.CodePermissionDenied, "配置锁路径所有者不安全", err), violation.OwnerSID, violation.CurrentSID)
		}
		if violation.HasACE && violation.PrincipalSID != "" {
			return fmt.Errorf("%w\nACE type=%d flags=0x%02x mask=0x%08x\nprincipalSID=%s", model.NewError(model.CodePermissionDenied, "配置锁路径允许非可信主体访问或改写", err), violation.ACEType, violation.ACEFlags, violation.ACEMask, violation.PrincipalSID)
		}
		if violation.HasACE {
			return fmt.Errorf("%w\nACE type=%d flags=0x%02x mask=0x%08x", model.NewError(model.CodePermissionDenied, "配置锁DACL包含不支持的授权类型", err), violation.ACEType, violation.ACEFlags, violation.ACEMask)
		}
		return model.NewError(model.CodePermissionDenied, violation.Reason, err)
	}
	return windowsSettingsFailure("CheckHandleSecurity", err)
}

func closeWindowsSettingsDirectories(files []*os.File) error {
	var result error
	for index := len(files) - 1; index >= 0; index-- {
		result = errors.Join(result, files[index].Close())
	}
	return result
}

func pinWindowsSettingsDirectories(path, sid string, create bool) (files []*os.File, result error) {
	lockDirectory := filepath.Dir(path)
	if !strings.EqualFold(filepath.Base(lockDirectory), "settings-locks") || !strings.EqualFold(filepath.Base(filepath.Dir(lockDirectory)), "DisplayKVM") {
		return nil, model.NewError(model.CodePermissionDenied, "内部配置锁不在受保护目录中", nil)
	}
	if err := checkWindowsSettingsLocalPath(lockDirectory); err != nil {
		return nil, err
	}
	var directories []string
	for directory := lockDirectory; ; directory = filepath.Dir(directory) {
		directories = append(directories, directory)
		if filepath.Dir(directory) == directory {
			break
		}
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, closeWindowsSettingsDirectories(files))
			files = nil
		}
	}()
	// 从卷根到锁目录依次持有不共享删除的句柄，防止校验后再打开下一级时换身。
	// 这些句柄只覆盖当前校验过程；Writer生命周期由同一锁文件句柄和每次复核保护。
	for index := len(directories) - 1; index >= 0; index-- {
		directory := directories[index]
		file, err := openWindowsSettingsDirectory(directory)
		if create && errors.Is(err, os.ErrNotExist) {
			if err := createWindowsSettingsDirectory(directory, sid); err != nil {
				return files, model.NewError(model.CodePermissionDenied, "创建私有配置锁目录失败", err)
			}
			file, err = openWindowsSettingsDirectory(directory)
		}
		if err != nil {
			return files, err
		}
		files = append(files, file)
		if _, err := windowsSettingsHandleInfo(file, true); err != nil {
			return files, err
		}
		if err := checkWindowsSettingsACL(file, sid, index < 2, index == 2, true); err != nil {
			// 仅在拒绝时追加目录和模式，区分ConfigDir与更高祖先；层级从settings-locks=0向上递增。
			// 按实际分层模式记录检查条件，错误链保留原分类；原因在前、字段分行，便于截断采集诊断。
			return files, fmt.Errorf("%w\n目录层级=%d private=%t currentOwner=%t configDirectory=%t\n目录=%q", err, index, index < 2, index < 2, index == 2, directory)
		}
		opened, err := file.Stat()
		if err != nil {
			return files, err
		}
		current, err := os.Lstat(directory)
		if err != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
			return files, model.NewError(model.CodePermissionDenied, "配置锁目录路径身份不一致", err)
		}
	}
	return files, nil
}

func checkWindowsSettingsLocalPath(path string) error {
	volume := filepath.VolumeName(path)
	if !filepath.IsAbs(path) || len(volume) != 2 || volume[1] != ':' || strings.HasPrefix(path, `\\`) {
		return model.NewError(model.CodeUnsupportedOperation, "配置写锁仅支持本地盘绝对路径，不支持UNC或设备路径", nil)
	}
	typeOfDrive, err := winsec.DriveType(volume + `\`)
	if err != nil {
		return err
	}
	if typeOfDrive != winsec.DriveFixed { // DRIVE_FIXED；排除映射网络盘及不可核验的卷。
		return model.NewError(model.CodeUnsupportedOperation, "配置写锁要求可核验ACL的本地固定磁盘", nil)
	}
	return nil
}

func windowsSettingsFold(path string) (string, error) {
	proc, err := windowsSettingsProc("LCMapStringEx")
	if err != nil {
		return "", err
	}
	source, err := syscall.UTF16FromString(path)
	if err != nil {
		return "", err
	}
	locale := []uint16{0} // LOCALE_NAME_INVARIANT，不随登录用户语言变动。
	buffer := make([]uint16, 32768)
	n, _, callErr := proc.Call(uintptr(unsafe.Pointer(&locale[0])), 0x200, uintptr(unsafe.Pointer(&source[0])), uintptr(len(source)-1), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0, 0, 0)
	runtime.KeepAlive(locale)
	runtime.KeepAlive(source)
	runtime.KeepAlive(buffer)
	if n == 0 || n > uintptr(len(buffer)) {
		return "", windowsSettingsFailure("LCMapStringEx", callErr)
	}
	return syscall.UTF16ToString(buffer[:n]), nil
}

func windowsSettingsTargetKey(target string) (key string, result error) {
	if err := checkWindowsSettingsLocalPath(target); err != nil {
		return "", err
	}
	base := filepath.Base(target)
	if base == "" || strings.TrimRight(base, " .") != base || strings.ContainsAny(base, "<>:\"/\\|?*~") || strings.IndexFunc(base, func(r rune) bool { return r < 32 }) >= 0 {
		return "", model.NewError(model.CodeUnsupportedOperation, "配置锁不支持设备名、短文件名或带尾随点空格的路径", nil)
	}
	stem := strings.ToUpper(strings.SplitN(base, ".", 2)[0])
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
		return "", model.NewError(model.CodeUnsupportedOperation, "配置锁不支持Windows设备名", nil)
	}
	parent, err := openWindowsSettingsDirectory(filepath.Dir(target))
	if err != nil {
		return "", err
	}
	defer func() { result = errors.Join(result, parent.Close()) }()
	if _, err := windowsSettingsHandleInfo(parent, true); err != nil {
		return "", err
	}
	// VOLUME_NAME_GUID固定卷名，避免同一卷的盘符别名生成不同的路径锁。
	canonicalParent, err := winsec.FinalVolumePathByHandle(syscall.Handle(parent.Fd()))
	runtime.KeepAlive(parent)
	if err != nil {
		return "", windowsSettingsFailure("GetFinalPathNameByHandleW", err)
	}
	if !strings.HasPrefix(canonicalParent, `\\?\Volume{`) || !strings.Contains(canonicalParent, `}\`) {
		return "", model.NewError(model.CodeUnsupportedOperation, "无法取得配置父目录的本地规范路径", nil)
	}
	var directories []string
	for directory := canonicalParent; ; directory = filepath.Dir(directory) {
		directories = append(directories, directory)
		if filepath.Dir(directory) == directory {
			break
		}
	}
	var pinned []*os.File
	defer func() { result = errors.Join(result, closeWindowsSettingsDirectories(pinned)) }()
	// 大小写规则逐目录生效：敏感祖先s可以同时含A、a两个不敏感子目录。
	// 仅检查直接父目录会将这两个独立目标的完整路径折叠成同一锁键。必须沿
	// 实际参与GUID锁键的目标目录链从卷根逐级固定并核验，不能用锁目录链代替。
	for index := len(directories) - 1; index >= 0; index-- {
		directory := directories[index]
		file, err := openWindowsSettingsDirectory(directory)
		if err != nil {
			return "", err
		}
		pinned = append(pinned, file)
		if _, err := windowsSettingsHandleInfo(file, true); err != nil {
			return "", err
		}
		opened, err := file.Stat()
		if err != nil {
			return "", err
		}
		current, err := os.Lstat(directory)
		if err != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
			return "", model.NewError(model.CodePermissionDenied, "配置目标祖先目录路径身份不一致", err)
		}
		var caseFlags uint32
		// FileCaseSensitiveInfo=23，结构为四字节ULONG Flags。查询不支持或失败
		// 时保留阶段及系统码并拒绝，不能把未知目录规则假定为大小写不敏感。
		caseErr := windowsSettingsBool("GetFileInformationByHandleEx", file.Fd(), 23, uintptr(unsafe.Pointer(&caseFlags)), unsafe.Sizeof(caseFlags))
		runtime.KeepAlive(&caseFlags)
		runtime.KeepAlive(file)
		if caseErr != nil {
			// 本地目录路径仅保留在进程内 cause，避免用户可见 Message 泄漏宿主机目录结构。
			return "", model.NewError(model.CodeUnsupportedOperation, "无法核验配置目标祖先目录的Windows大小写规则", fmt.Errorf("dir=%q: %w", directory, caseErr))
		}
		if caseFlags&1 != 0 {
			return "", model.NewError(model.CodeUnsupportedOperation, "配置写锁不支持启用大小写敏感的目标祖先目录", fmt.Errorf("dir=%q caseFlags=0x%x", directory, caseFlags))
		}
	}
	openedParent, err := parent.Stat()
	if err != nil {
		return "", err
	}
	pinnedParent, err := pinned[len(pinned)-1].Stat()
	if err != nil || !os.SameFile(openedParent, pinnedParent) {
		return "", model.NewError(model.CodePermissionDenied, "配置目标的规范父目录身份不一致", err)
	}
	canonical := filepath.Join(canonicalParent, base)
	name, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return "", err
	}
	proc, err := windowsSettingsProc("GetLongPathNameW")
	if err != nil {
		return "", err
	}
	buffer := make([]uint16, 32768)
	n, _, callErr := proc.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	runtime.KeepAlive(name)
	runtime.KeepAlive(buffer)
	if n == 0 {
		if !errors.Is(callErr, syscall.ERROR_FILE_NOT_FOUND) {
			return "", windowsSettingsFailure("GetLongPathNameW", callErr)
		}
	} else {
		if n >= uintptr(len(buffer)) {
			return "", model.NewError(model.CodeUnsupportedOperation, "配置规范路径过长", nil)
		}
		longBase := filepath.Base(syscall.UTF16ToString(buffer[:n]))
		foldedBase, err := windowsSettingsFold(base)
		if err != nil {
			return "", err
		}
		foldedLong, err := windowsSettingsFold(longBase)
		if err != nil {
			return "", err
		}
		if foldedBase != foldedLong {
			return "", model.NewError(model.CodeUnsupportedOperation, "配置锁不支持8.3短文件名别名", nil)
		}
	}
	// 锁键必须在配置尚不存在及原子Rename换身后保持一致。使用系统规范父路径和
	// invariant大小写映射，拒绝特殊别名；绝不能用目标fileID作为生命周期锁键，
	// 否则保存替换目标后第二个Writer将锁住新身份，与旧Writer并发写入。
	return windowsSettingsFold(canonical)
}

func lockWindowsSettingsFile(file *os.File) error {
	err := winsec.TryLockFileExclusive(syscall.Handle(file.Fd()))
	runtime.KeepAlive(file)
	if errors.Is(err, windowsSettingsLockError) {
		return model.NewError(model.CodeInvalidRequest, "配置正被另一写者占用，不能保存", err)
	}
	if err != nil {
		return model.NewError(model.CodeIO, "取得Windows配置文件锁失败", windowsSettingsFailure("LockFileEx", err))
	}
	return nil
}

func acquireSettingsLock(ctx context.Context, env Environment, target string) (file *os.File, result error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sid, err := windowsSettingsSID()
	if err != nil {
		return nil, err
	}
	key, err := windowsSettingsTargetKey(target)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(key))
	path := filepath.Join(env.ConfigDir, "DisplayKVM", "settings-locks", hex.EncodeToString(digest[:])+".lock")
	directories, err := pinWindowsSettingsDirectories(path, sid, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		result = errors.Join(result, closeWindowsSettingsDirectories(directories))
		if result != nil && file != nil {
			result = errors.Join(result, file.Close())
			file = nil
		}
	}()
	attributes, release, err := winsec.PrivateSecurityAttributes(sid, false)
	if err != nil {
		return nil, windowsSettingsFailure("PrivateSecurityAttributes", err)
	}
	defer func() { result = errors.Join(result, release()) }()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// 不共享删除让持有的锁文件不能换身；共享读写使第二个句柄确实走到LockFileEx，
	// 而不是把一般共享错误误报为锁冲突。既有文件只核验，不修复其ACL或内容。
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE|windowsSettingsReadControl, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, attributes, syscall.OPEN_ALWAYS, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, model.NewError(model.CodePermissionDenied, "无法安全打开Windows内部配置锁", windowsSettingsFailure("CreateFileW(配置锁)", err))
	}
	opened := os.NewFile(uintptr(handle), path)
	if err := checkSettingsLock(opened); err != nil {
		return nil, errors.Join(err, opened.Close())
	}
	if err := lockWindowsSettingsFile(opened); err != nil {
		return nil, errors.Join(err, opened.Close())
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, opened.Close())
	}
	if err := checkSettingsLock(opened); err != nil {
		return nil, errors.Join(err, opened.Close())
	}
	return opened, nil
}

func checkSettingsLock(file *os.File) (result error) {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return model.NewError(model.CodePermissionDenied, "内部配置锁必须是普通文件", nil)
	}
	if _, err := windowsSettingsHandleInfo(file, false); err != nil {
		return err
	}
	sid, err := windowsSettingsSID()
	if err != nil {
		return err
	}
	directories, err := pinWindowsSettingsDirectories(file.Name(), sid, false)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, closeWindowsSettingsDirectories(directories)) }()
	if err := checkWindowsSettingsACL(file, sid, true, false, false); err != nil {
		return err
	}
	current, err := os.Lstat(file.Name())
	if err != nil || !singleLink(current) || !os.SameFile(info, current) {
		return model.NewError(model.CodePermissionDenied, "内部配置锁路径在持有期间已被替换", err)
	}
	return nil
}
