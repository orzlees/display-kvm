//go:build windows

package update

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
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
	winFileRenameInfoEx        = 22
	winRenameFlagsPOSIXReplace = uint32(3) // FILE_RENAME_FLAG_REPLACE_IF_EXISTS | FILE_RENAME_FLAG_POSIX_SEMANTICS
	winLockViolation           = syscall.Errno(33)
	winStateShareAll           = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	winDirListAccess           = winsec.ReadControl | winsec.ReadAttributes | syscall.FILE_LIST_DIRECTORY
)

var winUpdateProcs struct {
	once        sync.Once
	kernel      *syscall.DLL
	setFileInfo *syscall.Proc
	err         error
}

func winErr(code model.ErrorCode, msg string, err error) error { return model.NewError(code, msg, err) }

func loadWinUpdateProcs() (*syscall.Proc, error) {
	winUpdateProcs.once.Do(func() {
		if kernel, err := winsec.LoadSystemDLL("kernel32.dll"); err != nil {
			winUpdateProcs.err = err
		} else if proc, err := kernel.FindProc("SetFileInformationByHandle"); err != nil {
			winUpdateProcs.err = errors.Join(err, kernel.Release())
		} else {
			winUpdateProcs.kernel, winUpdateProcs.setFileInfo = kernel, proc
		}
	})
	return winUpdateProcs.setFileInfo, winUpdateProcs.err
}
func winStatePolicy(sid string, private, dir bool) winsec.DACLPolicy {
	owner := winsec.OwnerTrustedSystem
	if private {
		owner = winsec.OwnerCurrentOnly
	}
	return winsec.DACLPolicy{CurrentSID: sid, Owner: owner, StrictPrivate: private, AllowAddSubdirectory: dir, RejectUnknownMaskBits: true}
}
func ensurePrivateStateDir(stateDir string) error {
	vol := filepath.VolumeName(stateDir)
	if !filepath.IsAbs(stateDir) || len(vol) != 2 || vol[1] != ':' || strings.HasPrefix(stateDir, `\\`) || strings.ContainsRune(stateDir, 0) {
		return winErr(model.CodePermissionDenied, "更新状态目录必须为本地盘绝对路径", nil)
	}
	if dt, err := winsec.DriveType(vol + `\`); err != nil || (dt != winsec.DriveFixed && dt != winsec.DriveRemovable) {
		return winErr(model.CodePermissionDenied, "更新状态目录必须位于本地磁盘卷", err)
	}
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return winErr(model.CodePermissionDenied, "读取当前用户SID失败", err)
	}
	var dirs []string
	for cur := filepath.Clean(stateDir); ; cur = filepath.Dir(cur) {
		dirs = append(dirs, cur)
		if filepath.Dir(cur) == cur {
			break
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := openAndVerifyWinDir(dirs[i], sid, i == 0, i == len(dirs)-1); err != nil {
			return err
		}
	}
	return nil
}
func openAndVerifyWinDir(dir, sid string, private, isRoot bool) error {
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return winErr(model.CodeIO, "编码目录路径失败", err)
	}
	flags := uint32(syscall.FILE_FLAG_OPEN_REPARSE_POINT | syscall.FILE_FLAG_BACKUP_SEMANTICS)
	h, err := syscall.CreateFile(name, winDirListAccess, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, flags, 0)
	created := false
	if !isRoot && (errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ERROR_PATH_NOT_FOUND)) {
		if created, err = winsec.CreatePrivateDirectory(dir, sid); err == nil {
			h, err = syscall.CreateFile(name, winDirListAccess, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, flags, 0)
		}
	}
	if err != nil {
		return winErr(model.CodePermissionDenied, "安全打开更新状态目录失败", err)
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	kind, kErr := syscall.GetFileType(h)
	if iErr := syscall.GetFileInformationByHandle(h, &info); iErr != nil || kErr != nil || kind != syscall.FILE_TYPE_DISK || info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return winErr(model.CodePermissionDenied, "更新状态目录链含非磁盘目录或重解析点", errors.Join(iErr, kErr))
	}
	if isRoot {
		if final, fErr := winsec.FinalVolumePathByHandle(h); fErr != nil || !strings.HasPrefix(final, `\\?\Volume{`) || strings.Index(final, `}\`) != len(final)-2 {
			return winErr(model.CodePermissionDenied, "更新状态卷根未指向可核验本地卷", fErr)
		}
	}
	if err := winsec.CheckHandleSecurity(h, winStatePolicy(sid, private || created, true)); err != nil {
		return winErr(model.CodePermissionDenied, "更新状态目录安全核验失败", err)
	}
	return nil
}
func openWinPrivateFile(path string, access, sharing, creation uint32, create bool) (*os.File, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return nil, winErr(model.CodePermissionDenied, "读取当前用户SID失败", err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, winErr(model.CodeIO, "编码私有文件路径失败", err)
	}
	var attrs *syscall.SecurityAttributes
	var release func() error
	if create {
		if attrs, release, err = winsec.PrivateSecurityAttributes(sid, false); err != nil {
			return nil, winErr(model.CodePermissionDenied, "创建私有安全描述符失败", err)
		}
	}
	h, openErr := syscall.CreateFile(name, access, sharing, attrs, creation, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	var freeErr error
	if release != nil {
		freeErr = release()
	}
	if openErr != nil {
		if errors.Is(openErr, syscall.ERROR_FILE_NOT_FOUND) || errors.Is(openErr, syscall.ERROR_PATH_NOT_FOUND) {
			return nil, errors.Join(os.ErrNotExist, freeErr)
		}
		return nil, errors.Join(winErr(model.CodeIO, "安全打开私有更新文件失败", openErr), freeErr)
	}
	if freeErr != nil {
		return nil, errors.Join(freeErr, syscall.CloseHandle(h))
	}
	var info syscall.ByHandleFileInformation
	kind, kErr := syscall.GetFileType(h)
	iErr := syscall.GetFileInformationByHandle(h, &info)
	if kErr != nil || iErr != nil || kind != syscall.FILE_TYPE_DISK || info.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || info.NumberOfLinks != 1 {
		_ = syscall.CloseHandle(h)
		return nil, winErr(model.CodePermissionDenied, "私有更新文件必须为非重解析单链接磁盘文件", errors.Join(kErr, iErr))
	}
	if err := winsec.CheckHandleSecurity(h, winStatePolicy(sid, true, false)); err != nil {
		_ = syscall.CloseHandle(h)
		return nil, winErr(model.CodePermissionDenied, "私有更新文件安全核验失败", err)
	}
	return os.NewFile(uintptr(h), path), nil
}

func readPrivateStateFile(path string, maxBytes int64) ([]byte, error) {
	// 强制经 CreateFile 显式带 FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE + FILE_FLAG_OPEN_REPARSE_POINT 读取，严禁裸调 os.Open/os.ReadFile。
	file, err := openWinPrivateFile(path, syscall.GENERIC_READ|winsec.ReadControl, winStateShareAll, syscall.OPEN_EXISTING, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, winErr(model.CodeIO, "读取更新状态文件失败", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, winErr(model.CodeMessageTooLarge, "更新状态文件超过大小上限", nil)
	}
	return data, nil
}
func verifyExistingWinTarget(dst string) error {
	f, err := openWinPrivateFile(dst, winsec.ReadControl|winsec.ReadAttributes, winStateShareAll, syscall.OPEN_EXISTING, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return f.Close()
}
func writePrivateFileAtomic(stateDir, fileName string, data []byte) error {
	if err := ensurePrivateStateDir(stateDir); err != nil {
		return err
	}
	dst := filepath.Join(stateDir, fileName)
	if err := verifyExistingWinTarget(dst); err != nil {
		return err
	}
	tmp, tmpPath, err := createWinPrivateTemp(stateDir)
	if err != nil {
		return err
	}
	if n, err := tmp.Write(data); err != nil || n != len(data) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		if err == nil {
			err = io.ErrShortWrite
		}
		return winErr(model.CodeIO, "写入更新状态临时文件失败", err)
	}
	syncErr := tmp.Sync()
	expectedInfo, statErr := tmp.Stat()
	if err := errors.Join(syncErr, statErr, tmp.Close()); err != nil {
		_ = os.Remove(tmpPath)
		return winErr(model.CodeIO, "同步或关闭更新状态临时文件失败", err)
	}
	if err := verifyExistingWinTarget(dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := replaceWinPrivateFile(tmpPath, dst, expectedInfo); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
func createWinPrivateTemp(stateDir string) (*os.File, string, error) {
	for range 64 {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, "", winErr(model.CodeInternal, "生成临时文件名失败", err)
		}
		p := filepath.Join(stateDir, ".update-tmp-"+hex.EncodeToString(rnd[:]))
		f, err := openWinPrivateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE|winsec.ReadControl, syscall.FILE_SHARE_READ, syscall.CREATE_NEW, true)
		if !errors.Is(err, syscall.ERROR_FILE_EXISTS) && !errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
			return f, p, err
		}
	}
	return nil, "", winErr(model.CodeIO, "临时文件名冲突次数过多", os.ErrExist)
}
func replaceWinPrivateFile(src, dst string, expected os.FileInfo) error {
	f, err := openWinPrivateFile(src, winsec.Delete|winsec.ReadControl|winsec.ReadAttributes, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING, false)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !os.SameFile(info, expected) {
		return winErr(model.CodePermissionDenied, "更新临时源文件身份已变化", err)
	}
	utf16Dst, err := syscall.UTF16FromString(dst)
	if err != nil || len(utf16Dst) < 2 || len(utf16Dst) > 32768 || utf16Dst[len(utf16Dst)-1] != 0 {
		return winErr(model.CodeInvalidRequest, "原子替换目标UTF-16路径无效", err)
	}
	lengthOff, nameOff := 16, 20
	if int(unsafe.Sizeof(uintptr(0))) == 4 {
		lengthOff, nameOff = 8, 12
	}
	buf := make([]byte, nameOff+2*len(utf16Dst))
	binary.LittleEndian.PutUint32(buf[0:4], winRenameFlagsPOSIXReplace)
	binary.LittleEndian.PutUint32(buf[lengthOff:lengthOff+4], uint32(2*(len(utf16Dst)-1)))
	for i, ch := range utf16Dst {
		binary.LittleEndian.PutUint16(buf[nameOff+2*i:nameOff+2*i+2], ch)
	}
	setInfo, err := loadWinUpdateProcs()
	if err != nil {
		return winErr(model.CodeIO, "加载SetFileInformationByHandle失败", err)
	}
	ok, _, callErr := setInfo.Call(f.Fd(), winFileRenameInfoEx, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	runtime.KeepAlive(buf)
	runtime.KeepAlive(f)
	if ok == 0 {
		return winErr(model.CodeIO, "FileRenameInfoEx原子替换更新状态失败", callErr)
	}
	return nil
}
func TryAcquireLock(stateDir string) (*LockHandle, error) {
	if err := ensurePrivateStateDir(stateDir); err != nil {
		return nil, err
	}
	f, err := openWinPrivateFile(LockFilePath(stateDir), syscall.GENERIC_READ|syscall.GENERIC_WRITE|winsec.ReadControl, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, syscall.OPEN_ALWAYS, true)
	if err != nil {
		return nil, err
	}
	lockErr := winsec.TryLockFileExclusive(syscall.Handle(f.Fd()))
	runtime.KeepAlive(f)
	if lockErr != nil {
		_ = f.Close()
		if errors.Is(lockErr, winLockViolation) {
			return nil, ErrLockBusy
		}
		return nil, winErr(model.CodeIO, "获取Windows更新排他锁失败", lockErr)
	}
	return &LockHandle{file: f}, nil
}
func (l *LockHandle) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return f.Close()
}

// createPrivateStageDir 通过 winsec.CreatePrivateDirectory 以当前用户独占受保护 DACL 创建暂存目录。
func createPrivateStageDir(stageDir string) error {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return winErr(model.CodePermissionDenied, "读取当前用户SID失败", err)
	}
	created, err := winsec.CreatePrivateDirectory(stageDir, sid)
	if err != nil {
		return winErr(model.CodeIO, "创建Windows私有暂存目录失败", err)
	}
	if !created {
		return winErr(model.CodeIO, "暂存目录名称冲突", os.ErrExist)
	}
	return nil
}

// syncDirBestEffort 在 Windows 上无需对目录句柄执行 Unix 语义的 fsync。
func syncDirBestEffort(string) error { return nil }
