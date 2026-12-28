//go:build windows

package winsec

import (
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"unsafe"
)

func TestWindowsSystemDirectoryAndCurrentSID(t *testing.T) {
	dir, err := SystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(dir) {
		t.Fatalf("系统目录不是绝对路径: %q", dir)
	}
	dll, err := LoadSystemDLL("kernel32.dll")
	if err != nil {
		t.Fatal(err)
	}
	if err := dll.Release(); err != nil {
		t.Fatal(err)
	}
	sid, err := CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	if sid == "" {
		t.Fatal("当前用户SID为空")
	}
}

func TestWindowsCheckSecurityDescriptorAndPrivateDirectory(t *testing.T) {
	sid, err := CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	desc, release, err := SecurityDescriptorFromSDDL(PrivateSDDL(sid, false))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	policy := DACLPolicy{
		CurrentSID:            sid,
		Owner:                 OwnerCurrentOnly,
		StrictPrivate:         true,
		AllowAddSubdirectory:  true,
		RejectUnknownMaskBits: true,
	}
	if err := CheckSecurityDescriptor(0, policy); !errors.Is(err, ErrSecurityViolation) {
		t.Fatalf("零安全描述符地址未被拒绝: %v", err)
	}
	if err := CheckSecurityDescriptor(desc, policy); err != nil {
		t.Fatalf("合法私有安全描述符未通过: %v", err)
	}
	// 验证 release 幂等且双重释放不报错。
	if err := release(); err != nil {
		t.Fatalf("首次释放安全描述符失败: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("重复释放安全描述符应幂等无错: %v", err)
	}

	openDesc, releaseOpen, err := SecurityDescriptorFromSDDL("O:" + sid + "D:NO_ACCESS_CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := releaseOpen(); err != nil {
			t.Error(err)
		}
	}()
	if err := CheckSecurityDescriptor(openDesc, policy); !errors.Is(err, ErrSecurityViolation) {
		t.Fatalf("null DACL 未被拒绝: %v", err)
	}

	target := filepath.Join(t.TempDir(), "private-dir")
	created, err := CreatePrivateDirectory(target, sid)
	if err != nil || !created {
		t.Fatalf("创建私有目录失败: created=%v err=%v", created, err)
	}
	createdAgain, err := CreatePrivateDirectory(target, sid)
	if err != nil || createdAgain {
		t.Fatalf("已存在目录应返回 created=false: created=%v err=%v", createdAgain, err)
	}
	name, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(name, ReadControl|ReadAttributes|syscall.FILE_LIST_DIRECTORY, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(handle)
	if owner, err := HandleOwnerSID(handle); err != nil || owner != sid {
		t.Fatalf("目录所有者不匹配: owner=%q want=%q err=%v", owner, sid, err)
	}
	if err := CheckHandleSecurity(handle, policy); err != nil {
		t.Fatalf("新建私有目录安全核验失败: %v", err)
	}
}

func TestWindowsSystemDirectoryCachesSuccessAndRetriesAfterFailure(t *testing.T) {
	systemDirectoryMu.Lock()
	origCached := systemDirectoryCached
	origResolve := resolveSystemDir
	systemDirectoryCached = ""
	systemDirectoryMu.Unlock()
	t.Cleanup(func() {
		systemDirectoryMu.Lock()
		systemDirectoryCached = origCached
		resolveSystemDir = origResolve
		systemDirectoryMu.Unlock()
	})

	sentinel := errors.New("transient GetSystemDirectoryW failure")
	calls := 0
	const want = `C:\Windows\System32`
	systemDirectoryMu.Lock()
	resolveSystemDir = func() (string, error) {
		calls++
		if calls == 1 {
			return "", sentinel
		}
		return want, nil
	}
	systemDirectoryMu.Unlock()

	if dir, err := SystemDirectory(); !errors.Is(err, sentinel) || dir != "" {
		t.Fatalf("首次失败应透传且不返回目录: dir=%q err=%v", dir, err)
	}
	if calls != 1 {
		t.Fatalf("首次调用次数异常: got=%d want=1", calls)
	}

	dir, err := SystemDirectory()
	if err != nil || dir != want {
		t.Fatalf("瞬时失败后应可重试成功: dir=%q err=%v", dir, err)
	}
	if calls != 2 {
		t.Fatalf("重试调用次数异常: got=%d want=2", calls)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, callErr := SystemDirectory()
			if callErr != nil || got != want {
				errs <- errors.Join(callErr, errors.New("cached value mismatch"))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发读取缓存系统目录失败: %v", err)
	}
	if calls != 2 {
		t.Fatalf("成功后必须复用缓存，不得重复解析: got=%d want=2", calls)
	}
}

// windowsConvertSIDToStringForTest 使用 Win32 ConvertSidToStringSidW + lstrlenW + RtlMoveMemory 作为差分参考实现，
// 全程仅用 uintptr 接收非托管内存并拷贝至 Go 切片，零 *syscall.SID / .String() / *uint16 / unsafe.Slice。
func windowsConvertSIDToStringForTest(t *testing.T, raw []byte) string {
	t.Helper()
	if len(raw) < 8 {
		t.Fatalf("测试 SID 字节过短: %d", len(raw))
	}
	advapi, err := LoadSystemDLL("advapi32.dll")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if relErr := advapi.Release(); relErr != nil {
			t.Errorf("释放 advapi32.dll 失败: %v", relErr)
		}
	}()
	kernel, err := LoadSystemDLL("kernel32.dll")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if relErr := kernel.Release(); relErr != nil {
			t.Errorf("释放 kernel32.dll 失败: %v", relErr)
		}
	}()
	convertProc, err := advapi.FindProc("ConvertSidToStringSidW")
	if err != nil {
		t.Fatal(err)
	}
	lstrlenProc, err := kernel.FindProc("lstrlenW")
	if err != nil {
		t.Fatal(err)
	}
	moveProc, err := kernel.FindProc("RtlMoveMemory")
	if err != nil {
		t.Fatal(err)
	}
	var rawPtr uintptr
	ok, _, callErr := convertProc.Call(uintptr(unsafe.Pointer(&raw[0])), uintptr(unsafe.Pointer(&rawPtr)))
	runtime.KeepAlive(raw)
	runtime.KeepAlive(&rawPtr)
	if rawPtr != 0 {
		defer func() {
			if rawPtr != 0 {
				if _, freeErr := syscall.LocalFree(syscall.Handle(rawPtr)); freeErr != nil {
					t.Errorf("LocalFree ConvertSidToStringSidW 缓冲失败: %v", freeErr)
				}
				rawPtr = 0
			}
		}()
	}
	if ok == 0 || rawPtr == 0 {
		t.Fatalf("ConvertSidToStringSidW 失败: %v", normalizeCallErr(callErr))
	}
	n, _, _ := lstrlenProc.Call(rawPtr)
	if n == 0 || n > 1024 {
		t.Fatalf("ConvertSidToStringSidW 返回长度越界: %d", n)
	}
	buf := make([]uint16, int(n)+1)
	_, _, _ = moveProc.Call(uintptr(unsafe.Pointer(&buf[0])), rawPtr, uintptr(len(buf)*2))
	runtime.KeepAlive(buf)
	text, err := DecodeUTF16(buf)
	if err != nil {
		t.Fatalf("解码 ConvertSidToStringSidW 输出失败: %v", err)
	}
	return text
}

func TestWindowsFormatSIDBytesMatchesWin32API(t *testing.T) {
	maxSubs := make([]uint32, 15)
	for i := range maxSubs {
		maxSubs[i] = uint32(1000 + i)
	}
	cases := []struct {
		name string
		raw  []byte
	}{
		{"local-system", buildTestSIDBytes(1, 5, 18)},
		{"administrators", buildTestSIDBytes(1, 5, 32, 544)},
		{"domain-user", buildTestSIDBytes(1, 5, 21, 3623811015, 3361044348, 30300820, 1013)},
		{"hex-authority-0x000102030405", buildTestSIDBytes(1, 0x000102030405, 42)},
		{"max-decimal-0xffffffff", buildTestSIDBytes(1, 0xffffffff, 7)},
		{"min-hex-0x100000000", buildTestSIDBytes(1, 0x100000000)},
		{"subcount-0", buildTestSIDBytes(1, 0)},
		{"subcount-15", buildTestSIDBytes(1, 5, maxSubs...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := formatSIDBytes(tc.raw)
			if err != nil {
				t.Fatalf("formatSIDBytes 失败: %v", err)
			}
			want := windowsConvertSIDToStringForTest(t, tc.raw)
			if got != want {
				t.Fatalf("formatSIDBytes 与 Win32 ConvertSidToStringSidW 不一致: got=%q want=%q", got, want)
			}
		})
	}
}
