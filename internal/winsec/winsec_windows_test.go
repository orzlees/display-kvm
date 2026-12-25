//go:build windows

package winsec

import (
	"errors"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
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
	if err := CheckSecurityDescriptor(desc, policy); err != nil {
		t.Fatalf("合法私有安全描述符未通过: %v", err)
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
