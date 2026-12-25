//go:build windows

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
	"github.com/orzlee/displayKvm/internal/winsec"
)

func init() {
	verifyPrivateHistoryDirFn = verifyPrivateHistoryDirWindows
	canonicalHistoryPlatformPathFn = canonicalHistoryWindowsPath
}

// canonicalHistoryWindowsPath 对最深已存在父目录获取 VOLUME_NAME_GUID 规范卷路径，
// 再拼回未创建中间段与末级 leaf（绝不打开或跟随末级符号链接），最后执行区域无关大小写折叠。
func canonicalHistoryWindowsPath(canonical string) (string, error) {
	cleaned := filepath.Clean(canonical)
	parent := filepath.Dir(cleaned)
	leaf := filepath.Base(cleaned)
	isRootOnly := parent == cleaned

	cur := parent
	var missing []string
	var dirFile *os.File
	for {
		opened, err := openWindowsSettingsDirectory(cur)
		if err == nil {
			dirFile = opened
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", wrapManagedError("打开配置历史目标父目录失败", err)
		}
		next := filepath.Dir(cur)
		if next == cur {
			return "", wrapManagedError("配置历史目标卷根不存在", err)
		}
		missing = append(missing, filepath.Base(cur))
		cur = next
	}
	defer func() { _ = dirFile.Close() }()

	if _, err := windowsSettingsHandleInfo(dirFile, true); err != nil {
		return "", err
	}
	if err := checkWindowsSettingsLocalPath(cur); err != nil {
		return "", err
	}
	finalParent, err := winsec.FinalVolumePathByHandle(syscall.Handle(dirFile.Fd()))
	runtime.KeepAlive(dirFile)
	if err != nil {
		return "", wrapManagedError("获取配置历史目标规范卷路径失败", err)
	}
	if !strings.HasPrefix(finalParent, `\\?\Volume{`) || !strings.Contains(finalParent, `}\`) {
		return "", model.NewError(model.CodeUnsupportedOperation, "无法取得配置历史目标父目录的本地规范路径", nil)
	}

	resolved := finalParent
	for i := len(missing) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, missing[i])
	}
	if !isRootOnly {
		resolved = filepath.Join(resolved, leaf)
	}
	folded, err := windowsSettingsFold(resolved)
	if err != nil {
		return "", wrapManagedError("规范化配置历史目标大小写键失败", err)
	}
	return folded, nil
}

// pinWindowsHistoryDirectories 对齐 settings-locks 句柄固定与私有 DACL 基线：
// 从卷根至 DisplayKVM\history\<hash> 依次持有不共享删除的目录句柄并核验 5 参数 checkWindowsSettingsACL；
// create=false 时遇到缺失目录直接返回 exists=false 且绝不创建；对已有不安全目录绝不修改 ACL。
func pinWindowsHistoryDirectories(configDir, bucketHash string, create bool) (bucketDir string, files []*os.File, exists bool, result error) {
	base := filepath.Clean(configDir)
	bucketDir = filepath.Join(base, "DisplayKVM", "history", bucketHash)
	if err := checkWindowsSettingsLocalPath(bucketDir); err != nil {
		return "", nil, false, err
	}
	sid, err := windowsSettingsSID()
	if err != nil {
		return "", nil, false, model.NewError(model.CodePermissionDenied, "获取当前用户SID失败", err)
	}
	var directories []string
	for directory := bucketDir; ; directory = filepath.Dir(directory) {
		directories = append(directories, directory)
		if filepath.Dir(directory) == directory {
			break
		}
	}
	defer func() {
		if result != nil || !exists {
			result = errors.Join(result, closeWindowsSettingsDirectories(files))
			files = nil
		}
	}()
	// 层级从桶目录 index=0 向上递增：0..2 为 DisplayKVM\history\<hash> 私有目录，3 为 ConfigDir。
	for index := len(directories) - 1; index >= 0; index-- {
		directory := directories[index]
		file, openErr := openWindowsSettingsDirectory(directory)
		if errors.Is(openErr, os.ErrNotExist) {
			if !create {
				return "", files, false, nil
			}
			if createErr := createWindowsSettingsDirectory(directory, sid); createErr != nil {
				return "", files, false, model.NewError(model.CodePermissionDenied, "创建私有配置历史目录失败", createErr)
			}
			file, openErr = openWindowsSettingsDirectory(directory)
		}
		if openErr != nil {
			return "", files, false, wrapManagedError("打开配置历史目录失败", openErr)
		}
		files = append(files, file)
		if _, handleErr := windowsSettingsHandleInfo(file, true); handleErr != nil {
			return "", files, false, handleErr
		}
		private := index < 3
		configDirectory := index == 3
		if aclErr := checkWindowsSettingsACL(file, sid, private, configDirectory, true); aclErr != nil {
			// 目录路径仅写入进程内 cause，用户可见 Message 保持脱敏。
			cause := fmt.Errorf("level=%d private=%t configDirectory=%t dir=%q: %w", index, private, configDirectory, directory, aclErr)
			return "", files, false, preserveModelError(model.CodePermissionDenied, "配置历史目录安全校验未通过", cause)
		}
		opened, statErr := file.Stat()
		if statErr != nil {
			return "", files, false, wrapManagedError("读取配置历史目录句柄信息失败", statErr)
		}
		current, lstatErr := os.Lstat(directory)
		if lstatErr != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(opened, current) {
			return "", files, false, model.NewError(model.CodePermissionDenied, "配置历史目录路径身份不一致", lstatErr)
		}
	}
	return bucketDir, files, true, nil
}

func verifyPrivateHistoryDirWindows(configDir, bucketHash string) (string, bool, error) {
	bucketDir, files, exists, err := pinWindowsHistoryDirectories(configDir, bucketHash, false)
	if err != nil {
		return "", false, err
	}
	if !exists {
		return "", false, nil
	}
	if closeErr := closeWindowsSettingsDirectories(files); closeErr != nil {
		return "", false, wrapManagedError("关闭配置历史目录句柄失败", closeErr)
	}
	return bucketDir, true, nil
}

// ensurePrivateHistoryDir 在 Windows 上使用 winsec 私有 DACL 逐级创建并核验 DisplayKVM\history\<hash> 目录。
func ensurePrivateHistoryDir(configDir, bucketHash string) (string, error) {
	bucketDir, files, _, err := pinWindowsHistoryDirectories(configDir, bucketHash, true)
	if err != nil {
		return "", err
	}
	if closeErr := closeWindowsSettingsDirectories(files); closeErr != nil {
		return "", wrapManagedError("关闭配置历史目录句柄失败", closeErr)
	}
	return bucketDir, nil
}

// historyWindowsTempFileACLPolicy 构造 Windows 历史临时文件打开态句柄安全策略：
// Windows 提升令牌（如 GitHub Actions CI 管理员会话）下 os.CreateTemp 虽继承父目录私有 DACL，
// 但默认所有者可能为 Administrators，因此允许 OwnerCurrentOrAdmin；同时严格限定
// PrivateOnly=true、禁止 AllowAddSubdirectory 并拒绝未知访问掩码位。
func historyWindowsTempFileACLPolicy(sid string) winsec.DACLPolicy {
	return winsec.DACLPolicy{
		CurrentSID:            sid,
		Owner:                 winsec.OwnerCurrentOrAdmin,
		PrivateOnly:           true,
		AllowAddSubdirectory:  false,
		RejectUnknownMaskBits: true,
	}
}

// atomicWritePrivateFile 薄封装复用共享 writeAtomicTempFile，在 Write 前基于打开态临时文件句柄
// 核验单链接磁盘文件、非重解析点与私有 DACL（directory=false，兼容提升令牌默认所有者 Administrators）。
func atomicWritePrivateFile(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeAtomicTempFile(filepath.Dir(path), ".displaykvm-history-*", path, data, 0o600, func(tmp *os.File) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := windowsSettingsHandleInfo(tmp, false); err != nil {
			return err
		}
		sid, err := windowsSettingsSID()
		if err != nil {
			return model.NewError(model.CodePermissionDenied, "获取当前用户SID失败", err)
		}
		aclErr := winsec.CheckHandleSecurity(syscall.Handle(tmp.Fd()), historyWindowsTempFileACLPolicy(sid))
		runtime.KeepAlive(tmp)
		if aclErr != nil {
			var violation *winsec.ViolationError
			if errors.As(aclErr, &violation) {
				return model.NewError(model.CodePermissionDenied, "配置历史临时文件不符合私有安全基线", aclErr)
			}
			return model.NewError(model.CodePermissionDenied, "核验配置历史临时文件安全属性失败", aclErr)
		}
		opened, err := tmp.Stat()
		if err != nil {
			return wrapManagedError("核验配置历史临时文件状态失败", err)
		}
		current, err := os.Lstat(tmp.Name())
		if err != nil {
			return wrapManagedError("复核配置历史临时文件身份失败", err)
		}
		if !singleLink(current) || !os.SameFile(opened, current) {
			return model.NewError(model.CodePermissionDenied, "配置历史临时文件在写入前已被替换", nil)
		}
		return nil
	})
}

func checkHistoryWindowsLockHandle(file *os.File, sid string) error {
	info, err := file.Stat()
	if err != nil {
		return wrapManagedError("检查Windows配置历史锁文件状态失败", err)
	}
	if !info.Mode().IsRegular() {
		return model.NewError(model.CodePermissionDenied, "配置历史锁文件必须是普通文件", nil)
	}
	if _, err := windowsSettingsHandleInfo(file, false); err != nil {
		return err
	}
	aclErr := winsec.CheckHandleSecurity(syscall.Handle(file.Fd()), historyWindowsTempFileACLPolicy(sid))
	runtime.KeepAlive(file)
	if aclErr != nil {
		return model.NewError(model.CodePermissionDenied, "配置历史锁文件不符合私有安全基线", aclErr)
	}
	current, err := os.Lstat(file.Name())
	if err != nil || !singleLink(current) || !os.SameFile(info, current) {
		return model.NewError(model.CodePermissionDenied, "配置历史锁文件在持有期间已被替换", err)
	}
	return nil
}

// tryLockHistoryFile 在 Windows 上复用 pinWindowsHistoryDirectories + historyWindowsTempFileACLPolicy
// + winsec.TryLockFileExclusive 锁定历史桶内 .history.lock；绝不调用 checkSettingsLock。
func tryLockHistoryFile(configDir, bucketHash, _ string, create bool) (unlock func(), busy bool, result error) {
	pinnedDir, files, exists, err := pinWindowsHistoryDirectories(configDir, bucketHash, create)
	if err != nil {
		return nil, false, err
	}
	if !exists {
		return func() {}, false, nil
	}
	var (
		opened     *os.File
		lockedFile *os.File
	)
	defer func() {
		result = errors.Join(result, closeWindowsSettingsDirectories(files))
		if (result != nil || busy) && opened != nil {
			result = errors.Join(result, opened.Close())
			opened = nil
		}
		if result != nil && lockedFile != nil {
			result = errors.Join(result, lockedFile.Close())
			lockedFile = nil
			unlock = nil
		}
	}()

	sid, err := windowsSettingsSID()
	if err != nil {
		return nil, false, model.NewError(model.CodePermissionDenied, "获取当前用户SID失败", err)
	}
	var (
		attributes  *syscall.SecurityAttributes
		disposition uint32 = syscall.OPEN_EXISTING
	)
	if create {
		var release func() error
		attributes, release, err = winsec.PrivateSecurityAttributes(sid, false)
		if err != nil {
			return nil, false, windowsSettingsFailure("PrivateSecurityAttributes", err)
		}
		defer func() { result = errors.Join(result, release()) }()
		disposition = syscall.OPEN_ALWAYS
	}
	lockPath := filepath.Join(pinnedDir, historyLockName)
	name, err := syscall.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, false, err
	}
	handle, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE|windowsSettingsReadControl,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		attributes,
		disposition,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		if !create && (errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND)) {
			return func() {}, false, nil
		}
		return nil, false, model.NewError(model.CodePermissionDenied, "无法安全打开Windows配置历史锁文件", windowsSettingsFailure("CreateFileW(历史锁)", err))
	}
	opened = os.NewFile(uintptr(handle), lockPath)
	if err := checkHistoryWindowsLockHandle(opened, sid); err != nil {
		return nil, false, err
	}
	lockErr := winsec.TryLockFileExclusive(syscall.Handle(opened.Fd()))
	runtime.KeepAlive(opened)
	if errors.Is(lockErr, windowsSettingsLockError) {
		return nil, true, nil
	}
	if lockErr != nil {
		return nil, false, model.NewError(model.CodeIO, "获取Windows配置历史跨进程锁失败", windowsSettingsFailure("LockFileEx", lockErr))
	}
	if err := checkHistoryWindowsLockHandle(opened, sid); err != nil {
		return nil, false, err
	}
	lockedFile = opened
	opened = nil
	return func() { _ = lockedFile.Close() }, false, nil
}
