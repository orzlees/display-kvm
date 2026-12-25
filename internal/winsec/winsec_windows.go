//go:build windows

package winsec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

type winSecurityProcs struct {
	kernel, advapi    *syscall.DLL
	convertDescriptor *syscall.Proc
	getSecurityInfo   *syscall.Proc
	getOwner          *syscall.Proc
	getDACL           *syscall.Proc
	validDescriptor   *syscall.Proc
	validACL          *syscall.Proc
	validSID          *syscall.Proc
	getDriveType      *syscall.Proc
	getFinalPath      *syscall.Proc
	lockFile          *syscall.Proc
}

// 仅在进程生命周期内缓存从可信系统目录加载的系统 API 入口，不缓存任何 SID 或 ACL 核验结果。
var securityProcsState struct {
	once  sync.Once
	procs *winSecurityProcs
	err   error
}

// 仅缓存成功解析的系统目录；瞬时失败不固化，后续调用可重试（不使用 sync.Once）。
var (
	systemDirectoryMu     sync.Mutex
	systemDirectoryCached string
	resolveSystemDir      = loadSystemDirectory
)

func normalizeCallErr(err error) error {
	if err == nil || errors.Is(err, syscall.Errno(0)) {
		return syscall.EINVAL
	}
	return err
}

// SystemDirectory 通过进程启动时已载入的 KnownDLL kernel32.dll 解析真实 Windows 系统目录，
// 并严格校验返回长度、绝对路径与 UTF-16 合法性，防止 DLL 搜索劫持。仅缓存成功结果，瞬时失败可重试。
func SystemDirectory() (string, error) {
	systemDirectoryMu.Lock()
	defer systemDirectoryMu.Unlock()
	if systemDirectoryCached != "" {
		return systemDirectoryCached, nil
	}
	directory, err := resolveSystemDir()
	if err != nil {
		return "", err
	}
	systemDirectoryCached = directory
	return directory, nil
}

func loadSystemDirectory() (string, error) {
	kernel := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel.NewProc("GetSystemDirectoryW")
	if err := proc.Find(); err != nil {
		return "", fmt.Errorf("查找GetSystemDirectoryW失败: %w", err)
	}
	buffer := make([]uint16, 32768)
	length, _, callErr := proc.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	runtime.KeepAlive(buffer)
	if length == 0 {
		return "", fmt.Errorf("调用GetSystemDirectoryW失败: %w", normalizeCallErr(callErr))
	}
	if length >= uintptr(len(buffer)) || buffer[length] != 0 {
		return "", fmt.Errorf("%w: GetSystemDirectoryW返回不可信的目录长度", ErrInvalidInput)
	}
	directory, err := DecodeUTF16(buffer[:length+1])
	if err != nil || !filepath.IsAbs(directory) || strings.ContainsRune(directory, 0) || len(utf16.Encode([]rune(directory))) != int(length) {
		return "", errors.Join(fmt.Errorf("%w: Windows系统目录无效", ErrInvalidInput), err)
	}
	return directory, nil
}

// LoadSystemDLL 仅从真实系统目录的绝对路径加载指定系统 DLL，不搜索当前工作目录或 PATH。
func LoadSystemDLL(name string) (*syscall.DLL, error) {
	if err := ValidateDLLName(name); err != nil {
		return nil, err
	}
	directory, err := SystemDirectory()
	if err != nil {
		return nil, err
	}
	return syscall.LoadDLL(filepath.Join(directory, name))
}

// NewSystemLazyDLL 返回绑定到真实系统目录绝对路径的 LazyDLL；调用方应先调用 Proc.Find 检查入口存在性。
func NewSystemLazyDLL(name string) (*syscall.LazyDLL, error) {
	if err := ValidateDLLName(name); err != nil {
		return nil, err
	}
	directory, err := SystemDirectory()
	if err != nil {
		return nil, err
	}
	return syscall.NewLazyDLL(filepath.Join(directory, name)), nil
}

func securityProcs() (*winSecurityProcs, error) {
	securityProcsState.once.Do(func() {
		kernel, err := LoadSystemDLL("kernel32.dll")
		if err != nil {
			securityProcsState.err = err
			return
		}
		advapi, err := LoadSystemDLL("advapi32.dll")
		if err != nil {
			securityProcsState.err = errors.Join(err, kernel.Release())
			return
		}
		procs := &winSecurityProcs{kernel: kernel, advapi: advapi}
		for _, item := range []struct {
			dll    *syscall.DLL
			name   string
			target **syscall.Proc
		}{
			{advapi, "ConvertStringSecurityDescriptorToSecurityDescriptorW", &procs.convertDescriptor},
			{advapi, "GetSecurityInfo", &procs.getSecurityInfo},
			{advapi, "GetSecurityDescriptorOwner", &procs.getOwner},
			{advapi, "GetSecurityDescriptorDacl", &procs.getDACL},
			{advapi, "IsValidSecurityDescriptor", &procs.validDescriptor},
			{advapi, "IsValidAcl", &procs.validACL},
			{advapi, "IsValidSid", &procs.validSID},
			{kernel, "GetDriveTypeW", &procs.getDriveType},
			{kernel, "GetFinalPathNameByHandleW", &procs.getFinalPath},
			{kernel, "LockFileEx", &procs.lockFile},
		} {
			proc, findErr := item.dll.FindProc(item.name)
			if findErr != nil {
				securityProcsState.err = errors.Join(findErr, advapi.Release(), kernel.Release())
				return
			}
			*item.target = proc
		}
		securityProcsState.procs = procs
	})
	return securityProcsState.procs, securityProcsState.err
}

// CurrentUserSID 读取当前进程访问令牌中的真实用户 SID 并经 IsValidSid 校验，
// 不依赖用户名、环境变量或 Windows 下无授权意义的 Unix UID。
func CurrentUserSID() (sid string, result error) {
	procs, err := securityProcs()
	if err != nil {
		return "", err
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", fmt.Errorf("打开当前进程访问令牌失败: %w", err)
	}
	defer func() { result = errors.Join(result, token.Close()) }()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("读取当前进程用户SID失败: %w", err)
	}
	valid, _, _ := procs.validSID.Call(uintptr(unsafe.Pointer(user.User.Sid)))
	if valid == 0 {
		runtime.KeepAlive(user)
		return "", &ViolationError{Reason: "当前进程用户SID无效"}
	}
	// 先独立复制 SID 再释放 TokenUser 与令牌，避免引用已失效缓冲区。
	copySID, err := user.User.Sid.Copy()
	runtime.KeepAlive(user)
	if err != nil {
		return "", fmt.Errorf("复制当前用户SID失败: %w", err)
	}
	sid, err = copySID.String()
	if err != nil {
		return "", fmt.Errorf("编码当前用户SID失败: %w", err)
	}
	return sid, nil
}

// SecurityDescriptorFromSDDL 将 SDDL 字符串转换为系统堆分配的安全描述符指针。
// 调用方必须调用返回的 release 函数（LocalFree）释放系统内存。
func SecurityDescriptorFromSDDL(sddl string) (unsafe.Pointer, func() error, error) {
	procs, err := securityProcs()
	if err != nil {
		return nil, nil, err
	}
	text, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return nil, nil, fmt.Errorf("编码安全描述符失败: %w", err)
	}
	// descriptor 使用 unsafe.Pointer 接收 LocalAlloc 原生指针，满足 Go unsafe.Pointer 规则且避免 uintptr 回转。
	var descriptor unsafe.Pointer
	ok, _, callErr := procs.convertDescriptor.Call(uintptr(unsafe.Pointer(text)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	runtime.KeepAlive(text)
	if ok == 0 {
		var freeErr error
		if descriptor != nil {
			_, freeErr = syscall.LocalFree(syscall.Handle(uintptr(descriptor)))
		}
		return nil, nil, errors.Join(fmt.Errorf("转换安全描述符失败: %w", normalizeCallErr(callErr)), freeErr)
	}
	if descriptor == nil {
		return nil, nil, &ViolationError{Reason: "系统未返回有效安全描述符"}
	}
	var releaseOnce sync.Once
	var releaseErr error
	release := func() error {
		releaseOnce.Do(func() {
			_, releaseErr = syscall.LocalFree(syscall.Handle(uintptr(descriptor)))
		})
		return releaseErr
	}
	return descriptor, release, nil
}

// SecurityAttributesFromSDDL 按给定 SDDL 构造 syscall.SecurityAttributes，供 CreateDirectory/CreateFile 创建时原子生效。
func SecurityAttributesFromSDDL(sddl string) (*syscall.SecurityAttributes, func() error, error) {
	descriptor, release, err := SecurityDescriptorFromSDDL(sddl)
	if err != nil {
		return nil, nil, err
	}
	attributes := &syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: uintptr(descriptor),
	}
	return attributes, release, nil
}

// PrivateSecurityAttributes 构造仅当前用户 SID 拥有完全控制的受保护安全属性。
func PrivateSecurityAttributes(sid string, directory bool) (*syscall.SecurityAttributes, func() error, error) {
	return SecurityAttributesFromSDDL(PrivateSDDL(sid, directory))
}

// CreatePrivateDirectory 以当前用户受保护 DACL 原子创建目录；
// 若目录已存在（ERROR_ALREADY_EXISTS）则返回 created=false, err=nil，绝不修复或覆盖既有对象的 ACL。
func CreatePrivateDirectory(path, sid string) (created bool, result error) {
	attributes, release, err := PrivateSecurityAttributes(sid, true)
	if err != nil {
		return false, err
	}
	defer func() { result = errors.Join(result, release()) }()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, fmt.Errorf("编码新目录路径失败: %w", err)
	}
	if err := syscall.CreateDirectory(name, attributes); err != nil {
		if errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// CheckHandleSecurity 从已打开的文件或目录句柄查询安全描述符并按 policy 核验所有者与 DACL。
func CheckHandleSecurity(handle syscall.Handle, policy DACLPolicy) (result error) {
	procs, err := securityProcs()
	if err != nil {
		return err
	}
	var descriptor unsafe.Pointer
	// GetSecurityInfo 返回 DWORD 错误码而非 BOOL，不得依赖线程 LastError；
	// 返回的系统描述符必须在所有派生 SID/ACL 指针使用结束后才通过 LocalFree 释放。
	status, _, _ := procs.getSecurityInfo.Call(uintptr(handle), 1, 0x5, 0, 0, 0, 0, uintptr(unsafe.Pointer(&descriptor)))
	if descriptor != nil {
		defer func() {
			_, freeErr := syscall.LocalFree(syscall.Handle(uintptr(descriptor)))
			result = errors.Join(result, freeErr)
		}()
	}
	if status != 0 {
		return fmt.Errorf("查询句柄所有者及DACL失败: %w", syscall.Errno(status))
	}
	return CheckSecurityDescriptor(descriptor, policy)
}

// HandleOwnerSID 读取已打开文件或目录句柄经过 IsValidSid 核验的所有者 SID 字符串。
func HandleOwnerSID(handle syscall.Handle) (ownerSID string, result error) {
	procs, err := securityProcs()
	if err != nil {
		return "", err
	}
	var owner *syscall.SID
	var descriptor unsafe.Pointer
	status, _, _ := procs.getSecurityInfo.Call(uintptr(handle), 1, 0x1, uintptr(unsafe.Pointer(&owner)), 0, 0, 0, uintptr(unsafe.Pointer(&descriptor)))
	if descriptor != nil {
		defer func() {
			_, freeErr := syscall.LocalFree(syscall.Handle(uintptr(descriptor)))
			result = errors.Join(result, freeErr)
		}()
	}
	if status != 0 {
		return "", fmt.Errorf("读取句柄所有者失败: %w", syscall.Errno(status))
	}
	if owner == nil || descriptor == nil {
		return "", &ViolationError{Reason: "句柄缺少可核验的所有者SID"}
	}
	valid, _, _ := procs.validSID.Call(uintptr(unsafe.Pointer(owner)))
	if valid == 0 {
		return "", &ViolationError{Reason: "句柄所有者SID无效"}
	}
	ownerSID, err = owner.String()
	if err != nil {
		return "", fmt.Errorf("编码句柄所有者SID失败: %w", err)
	}
	return ownerSID, nil
}

// CheckSecurityDescriptor 核验由系统分配的安全描述符指针是否满足 policy。
func CheckSecurityDescriptor(descriptor unsafe.Pointer, policy DACLPolicy) error {
	procs, err := securityProcs()
	if err != nil {
		return err
	}
	if descriptor == nil {
		return &ViolationError{Reason: "对象安全描述符不可核验"}
	}
	valid, _, _ := procs.validDescriptor.Call(uintptr(descriptor))
	if valid == 0 {
		return &ViolationError{Reason: "对象安全描述符不可核验"}
	}
	var owner *syscall.SID
	var defaulted, present uint32
	ok, _, callErr := procs.getOwner.Call(uintptr(descriptor), uintptr(unsafe.Pointer(&owner)), uintptr(unsafe.Pointer(&defaulted)))
	if ok == 0 {
		return fmt.Errorf("读取对象所有者失败: %w", normalizeCallErr(callErr))
	}
	if owner == nil {
		return &ViolationError{Reason: "对象所有者SID无效"}
	}
	valid, _, _ = procs.validSID.Call(uintptr(unsafe.Pointer(owner)))
	if valid == 0 {
		return &ViolationError{Reason: "对象所有者SID无效"}
	}
	ownerSID, err := owner.String()
	if err != nil {
		return fmt.Errorf("编码对象所有者SID失败: %w", err)
	}
	var dacl unsafe.Pointer
	ok, _, callErr = procs.getDACL.Call(uintptr(descriptor), uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&dacl)), uintptr(unsafe.Pointer(&defaulted)))
	if ok == 0 {
		return fmt.Errorf("读取对象DACL失败: %w", normalizeCallErr(callErr))
	}
	// 缺失 DACL 与 null DACL 均代表允许任意主体访问，绝不能误判为“无其他授权”。
	if present == 0 || dacl == nil {
		return &ViolationError{Reason: "对象缺少受限DACL"}
	}
	valid, _, _ = procs.validACL.Call(uintptr(dacl))
	if valid == 0 {
		return &ViolationError{Reason: "对象DACL结构无效"}
	}
	// IsValidAcl 已验证原生分配有效，dacl 为 unsafe.Pointer，按 ACL 头中 AclSize 构造受边界约束的视图。
	header := unsafe.Slice((*byte)(dacl), 8)
	size := int(binary.LittleEndian.Uint16(header[2:4]))
	if size < 8 {
		return &ViolationError{Reason: "对象DACL结构长度无效"}
	}
	aclBytes := unsafe.Slice((*byte)(dacl), size)
	return validateSecurityBytes(ownerSID, aclBytes, func(raw []byte) (string, error) {
		entrySID := (*syscall.SID)(unsafe.Pointer(&raw[0]))
		valid, _, _ := procs.validSID.Call(uintptr(unsafe.Pointer(entrySID)))
		if valid == 0 {
			return "", &ViolationError{Reason: "DACL条目SID无效"}
		}
		if entrySID.Len() > len(raw) {
			return "", &ViolationError{Reason: "DACL条目SID长度越界"}
		}
		text, err := entrySID.String()
		if err != nil {
			return "", fmt.Errorf("读取DACL条目SID失败: %w", err)
		}
		return text, nil
	}, policy)
}

// DriveType 查询本地卷根路径（如 `C:\`）对应的 Windows 驱动器类型。
func DriveType(root string) (uint32, error) {
	procs, err := securityProcs()
	if err != nil {
		return 0, err
	}
	rootName, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0, fmt.Errorf("编码本地卷根失败: %w", err)
	}
	driveType, _, _ := procs.getDriveType.Call(uintptr(unsafe.Pointer(rootName)))
	runtime.KeepAlive(rootName)
	return uint32(driveType), nil
}

// FinalVolumePathByHandle 使用 VOLUME_NAME_GUID 查询已打开句柄对应的规范卷路径（`\\?\Volume{...}\...`），
// 用于识破 SUBST 别名或盘符映射。
func FinalVolumePathByHandle(handle syscall.Handle) (string, error) {
	procs, err := securityProcs()
	if err != nil {
		return "", err
	}
	buffer := make([]uint16, 32768)
	length, _, callErr := procs.getFinalPath.Call(uintptr(handle), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 1)
	runtime.KeepAlive(buffer)
	if length == 0 || length >= uintptr(len(buffer)) {
		return "", fmt.Errorf("调用GetFinalPathNameByHandleW失败: %w", normalizeCallErr(callErr))
	}
	return syscall.UTF16ToString(buffer[:length]), nil
}

// TryLockFileExclusive 对句柄首字节尝试加非阻塞排他锁（LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY）。
func TryLockFileExclusive(handle syscall.Handle) error {
	procs, err := securityProcs()
	if err != nil {
		return err
	}
	var overlapped syscall.Overlapped
	ok, _, callErr := procs.lockFile.Call(uintptr(handle), 0x2|0x1, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	runtime.KeepAlive(&overlapped)
	if ok == 0 {
		return normalizeCallErr(callErr)
	}
	return nil
}
