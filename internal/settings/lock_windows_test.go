//go:build windows

package settings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/winsec"
)

func windowsLockFixture(t *testing.T) (*Store, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "controlled")
	sid, err := windowsSettingsSID()
	if err != nil {
		t.Fatal(err)
	}
	if err := createWindowsSettingsDirectory(root, sid); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(Options{Environment: func() (Environment, error) {
		// Windows身份取自真实令牌；故意不用UID模拟当前用户。
		return Environment{ConfigDir: filepath.Join(root, "private"), UID: 123456}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return store, root
}

func windowsExpectCode(t *testing.T, err error, code model.ErrorCode) {
	t.Helper()
	var problem *model.Error
	if !errors.As(err, &problem) || problem.Code != code {
		t.Fatalf("错误分类应为%s: %v", code, err)
	}
}

func TestWindowsSettingsOwnerPoliciesSeparateConfigDirectoryAndPrivateLocks(t *testing.T) {
	// SID仅作为所有者策略的输入，不切换令牌或给临时对象伪造系统所有者。
	// TrustedInstaller只在更高祖先的既有集合中受信，不能借ConfigDir放宽而进入私有层。
	const current = "S-1-5-21-111-222-333-1001"
	for _, test := range []struct {
		name      string
		owner     string
		private   bool
		configDir bool
		ancestor  bool
	}{
		{name: "current-user", owner: current, private: true, configDir: true, ancestor: true},
		{name: "system", owner: "S-1-5-18", configDir: true, ancestor: true},
		{name: "administrators", owner: "S-1-5-32-544", configDir: true, ancestor: true},
		{name: "trusted-installer", owner: "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464", ancestor: true},
		{name: "another-user", owner: "S-1-5-21-111-222-333-1002"},
		{name: "arbitrary-default-owner", owner: "S-1-5-21-111-222-333-513"},
		{name: "everyone", owner: "S-1-1-0"},
		{name: "authenticated-users", owner: "S-1-5-11"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, policy := range []struct {
				name      string
				private   bool
				configDir bool
				allowed   bool
			}{
				{name: "private-lock", private: true, allowed: test.private},
				{name: "config-directory", configDir: true, allowed: test.configDir},
				{name: "higher-ancestor", allowed: test.ancestor},
			} {
				t.Run(policy.name, func(t *testing.T) {
					if allowed := windowsSettingsOwnerAllowed(test.owner, current, policy.private, policy.configDir); allowed != policy.allowed {
						t.Fatalf("所有者%s在%s的准入错误: got=%t want=%t", test.owner, policy.name, allowed, policy.allowed)
					}
				})
			}
		})
	}
}

func TestWindowsSettingsExistingConfigDirectoryDefaultOwnerKeepsLockLifecycle(t *testing.T) {
	store, root := windowsLockFixture(t)
	sid, err := windowsSettingsSID()
	if err != nil {
		t.Fatal(err)
	}
	// 只继承受控父目录的DACL，不指定或修改owner。提升令牌创建的子目录可能
	// 属于Administrators而非TokenUser；必须观察真实owner，不能靠修改父owner伪造覆盖。
	if err := os.Mkdir(store.environment.ConfigDir, 0700); err != nil {
		t.Fatal(err)
	}
	readOwner := func(file *os.File) string {
		t.Helper()
		actual, err := winsec.HandleOwnerSID(syscall.Handle(file.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		return actual
	}
	directory, err := openWindowsSettingsDirectory(store.environment.ConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	owner := readOwner(directory)
	t.Logf("ConfigDir实际默认所有者=%s 当前用户=%s", owner, sid)
	if owner != sid && owner != "S-1-5-18" && owner != "S-1-5-32-544" {
		t.Fatalf("默认所有者不在ConfigDir允许的固定主体内: %s", owner)
	}
	if err := checkWindowsSettingsACL(directory, sid, false, true, true); err != nil {
		t.Fatalf("安全的现有ConfigDir应通过访问控制核验: %v", err)
	}
	if owner != sid {
		// 原生提升令牌分支还需证明同一真实对象不能冒充当前用户的私有目录。
		windowsExpectCode(t, checkWindowsSettingsACL(directory, sid, true, false, true), model.CodePermissionDenied)
	}
	path := filepath.Join(root, "settings.json")
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatalf("默认所有者ConfigDir下应能取得真实写锁: %v", err)
	}
	defer writer.Close()
	privateObjects := []struct {
		file      *os.File
		directory bool
	}{{file: writer.lock, directory: false}}
	for _, path := range []string{filepath.Dir(writer.lock.Name()), filepath.Dir(filepath.Dir(writer.lock.Name()))} {
		file, err := openWindowsSettingsDirectory(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		privateObjects = append(privateObjects, struct {
			file      *os.File
			directory bool
		}{file: file, directory: true})
	}
	for _, item := range privateObjects {
		if owner := readOwner(item.file); owner != sid {
			t.Fatalf("私有锁对象必须仍由当前用户所有: %s owner=%s", item.file.Name(), owner)
		}
		if err := checkWindowsSettingsACL(item.file, sid, true, false, item.directory); err != nil {
			t.Fatal(err)
		}
		// 仅替换检查输入的current SID，证明真实锁文件和两级私有目录仍拒绝异主；
		// 这不代表切换了运行令牌，也不修改对象的实际owner或DACL。
		windowsExpectCode(t, checkWindowsSettingsACL(item.file, "S-1-1-0", true, false, item.directory), model.CodePermissionDenied)
	}
	other, conflict := store.OpenWriter(context.Background(), path)
	if other != nil {
		other.Close()
		t.Fatal("默认所有者ConfigDir下不得同时取得第二写锁")
	}
	windowsExpectCode(t, conflict, model.CodeInvalidRequest)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatalf("关闭后应能重新取得同一路径写锁: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsSettingsWritersExcludeAliasesReleaseAndKeepOtherTargetsIndependent(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	otherStore, err := NewStore(Options{Environment: func() (Environment, error) { return store.environment, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{path, filepath.Join(root, ".", "settings.json"), filepath.Join(root, "SETTINGS.JSON"), filepath.Join(filepath.Dir(root), "CONTROLLED", "settings.json")} {
		other, err := otherStore.OpenWriter(context.Background(), alias)
		if other != nil {
			other.Close()
			t.Fatal("同一路径及大小写别名不得获得第二写者")
		}
		windowsExpectCode(t, err, model.CodeInvalidRequest)
	}
	independent, err := store.OpenWriter(context.Background(), filepath.Join(root, "other.json"))
	if err != nil {
		t.Fatalf("不同配置应能同时持锁: %v", err)
	}
	defer independent.Close()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := otherStore.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatalf("关闭后未释放系统锁: %v", err)
	}
	defer reopened.Close()
	_, err = writer.Read()
	windowsExpectCode(t, err, model.CodeInvalidRequest)
	result, err := writer.Save(context.Background(), NewDocument(), "")
	windowsExpectCode(t, err, model.CodeInvalidRequest)
	if result.Saved == nil || *result.Saved {
		t.Fatalf("关闭的写者不能保存: %+v", result)
	}
	if err := checkSettingsLock(writer.lock); err == nil {
		t.Fatal("已关闭的句柄不得通过锁身份检查")
	}
}

func TestWindowsSettingsPathLockSurvivesAtomicReplacement(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	var original bytes.Buffer
	if err := Encode(&original, NewDocument()); err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	result, saveErr := writer.Save(context.Background(), NewDocument(), "")
	first := unifiedSaved(t, result, saveErr)
	originalDigest := sha256.Sum256(original.Bytes())
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original.Bytes()) || first.Revision != Revision(hex.EncodeToString(originalDigest[:])) {
		t.Fatalf("首次创建必须读回完整新内容和准确版本: %q %v", data, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err = store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatalf("保存并关闭后必须能够重新取得写锁: %v", err)
	}
	defer writer.Close()
	beforeFile, err := openManaged(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows路径Stat会延迟加载fileID；必须在替换前从真实句柄取得身份，
	// 否则事后SameFile可能把两份路径元数据都解析成替换后的新文件。
	before, statErr := beforeFile.Stat()
	if err := errors.Join(statErr, beforeFile.Close()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := writer.Read()
	if err != nil || snapshot.Revision != first.Revision {
		t.Fatalf("重开后必须读取同一保存版本: %+v %v", snapshot, err)
	}
	doc := snapshot.Document
	doc.Desktop.Language = "zh-CN"
	var replacement bytes.Buffer
	if err := Encode(&replacement, doc); err != nil {
		t.Fatal(err)
	}
	replacementDigest := sha256.Sum256(replacement.Bytes())
	result, saveErr = writer.Save(context.Background(), doc, snapshot.Revision)
	// 正常保存必须完成本平台支持的提交步骤；读回新字节不能掩盖真实写入错误。
	if saveErr != nil || result.Saved == nil || !*result.Saved || result.Snapshot == nil || result.Snapshot.Revision != Revision(hex.EncodeToString(replacementDigest[:])) {
		t.Fatalf("替换后应无错误并证明新字节和版本已保存: %+v %v", result, saveErr)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, replacement.Bytes()) {
		t.Fatalf("替换后必须读回实际新内容: %q %v", data, err)
	}
	after, err := os.Stat(path)
	if err != nil || os.SameFile(before, after) {
		t.Fatalf("测试必须实际替换配置文件身份: %v", err)
	}
	other, err := store.OpenWriter(context.Background(), filepath.Join(root, "SETTINGS.JSON"))
	if other != nil {
		other.Close()
		t.Fatal("替换后的配置身份不得生成另一个路径锁")
	}
	windowsExpectCode(t, err, model.CodeInvalidRequest)
}

func TestWindowsSettingsReplacementFailurePreservesPreviousBytes(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	var original bytes.Buffer
	if err := Encode(&original, NewDocument()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	snapshot, err := writer.Read()
	if err != nil {
		t.Fatal(err)
	}
	// 既有安全读取句柄不共享删除：仅持有本次临时目标就能使真实Rename失败，
	// 不修改ACL或模拟系统错误；其它只读句柄仍可核对旧内容及版本。
	held, err := openManaged(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	doc := snapshot.Document
	doc.Desktop.Language = "zh-CN"
	result, err := writer.Save(context.Background(), doc, snapshot.Revision)
	var renameErr *os.LinkError
	if !errors.As(err, &renameErr) || renameErr.Op != "rename" || result.Saved == nil || *result.Saved || result.Snapshot != nil {
		t.Fatalf("真实替换失败必须保留底层错误且明确未保存: %+v %v", result, err)
	}
	windowsExpectCode(t, err, model.CodeIO)
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, original.Bytes()) {
		t.Fatalf("替换失败不得改变旧内容: %q %v", data, err)
	}
	if current, err := writer.Read(); err != nil || current.Revision != snapshot.Revision {
		t.Fatalf("替换失败后旧版本和写锁必须仍有效: %+v %v", current, err)
	}
}

func TestWindowsSettingsWriterReportsPostCommitErrorAndUnknown(t *testing.T) {
	for _, outcome := range []string{"saved", "corrupt", "missing"} {
		t.Run(outcome, func(t *testing.T) {
			store, root := windowsLockFixture(t)
			path := filepath.Join(root, "settings.json")
			var original bytes.Buffer
			if err := Encode(&original, NewDocument()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			writer, err := store.OpenWriter(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			snapshot, err := writer.Read()
			if err != nil {
				t.Fatal(err)
			}
			cause := errors.New("injected post-commit failure")
			failure := &os.PathError{Op: "injected post-commit", Path: path, Err: cause}
			// 复用写入注入边界，先真实提交，再模拟后续错误或外部改写/删除。
			// 核验仍读取磁盘；否则错误返回值本身无法区分已保存与结果未知。
			writer.write = func(ctx context.Context, path string, data []byte) error {
				if err := AtomicManagedWrite(ctx, path, data); err != nil {
					return err
				}
				switch outcome {
				case "corrupt":
					if err := os.WriteFile(path, []byte("damaged settings"), 0600); err != nil {
						t.Fatal(err)
					}
				case "missing":
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				return model.NewError(model.CodeIO, "注入提交后错误", failure)
			}
			doc := snapshot.Document
			doc.Desktop.Language = "zh-CN"
			var expected bytes.Buffer
			if err := Encode(&expected, doc); err != nil {
				t.Fatal(err)
			}
			expectedDigest := sha256.Sum256(expected.Bytes())
			result, err := writer.Save(context.Background(), doc, snapshot.Revision)
			var pathErr *os.PathError
			if !errors.Is(err, cause) || !errors.As(err, &pathErr) || pathErr != failure {
				t.Fatalf("提交后必须保留底层错误及错误链: %+v %v", result, err)
			}
			windowsExpectCode(t, err, model.CodeIO)
			if outcome == "saved" {
				if result.Saved == nil || !*result.Saved || result.Snapshot == nil || result.Snapshot.Revision != Revision(hex.EncodeToString(expectedDigest[:])) {
					t.Fatalf("新内容已核实时应保留true及准确快照，同时报告错误: %+v %v", result, err)
				}
				if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, expected.Bytes()) {
					t.Fatalf("已保存结果必须对应真实新内容: %q %v", data, err)
				}
				return
			}
			if result.Saved != nil || result.Snapshot != nil {
				t.Fatalf("提交后内容损坏或目标消失时不能证明结果或返回成功快照: %+v %v", result, err)
			}
			if outcome == "missing" {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("缺失场景必须实际删除原目标: %v", err)
				}
			} else if data, err := os.ReadFile(path); err != nil || string(data) != "damaged settings" {
				t.Fatalf("损坏场景必须实际写入第三种内容: %q %v", data, err)
			}
		})
	}
}

func TestWindowsSettingsRejectsCaseSensitiveAncestorWithInsensitiveParents(t *testing.T) {
	store, root := windowsLockFixture(t)
	// kernel32是运行时已加载的KnownDLL；仅临时fixture使用设置标志的API，
	// 不借助命令行，也不向产品API缓存或真实用户目录增加可变状态。
	kernel := syscall.NewLazyDLL("kernel32.dll")
	volumeInfo := kernel.NewProc("GetVolumeInformationW")
	setInfo := kernel.NewProc("SetFileInformationByHandle")
	for _, proc := range []*syscall.LazyProc{volumeInfo, setInfo} {
		if err := proc.Find(); err != nil {
			if errors.Is(err, syscall.ERROR_PROC_NOT_FOUND) {
				t.Skipf("系统缺少构造逐目录大小写fixture的API: %v", err)
			}
			t.Fatal(err)
		}
	}
	volume, err := syscall.UTF16PtrFromString(filepath.VolumeName(root) + `\`)
	if err != nil {
		t.Fatal(err)
	}
	var filesystem [32]uint16
	value, _, callErr := volumeInfo.Call(uintptr(unsafe.Pointer(volume)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&filesystem[0])), uintptr(len(filesystem)))
	if value == 0 {
		t.Fatal(windowsSettingsFailure("GetVolumeInformationW(测试卷)", callErr))
	}
	if name := syscall.UTF16ToString(filesystem[:]); name != "NTFS" {
		t.Skipf("逐目录大小写回归fixture要求临时目录位于NTFS，当前为%s", name)
	}
	setCase := func(path string, flags uint32, allowUnavailable bool) {
		t.Helper()
		name, err := syscall.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		// 修改目录标志要求写属性、创建文件/子目录及删除子项权限；所有对象
		// 均在本次私有临时目录中。成功启用祖先后，子目录设置失败必须报错。
		access := uint32(windowsSettingsReadControl | windowsSettingsAttributes | windowsSettingsList | 0x100 | 0x2 | 0x4 | 0x40)
		handle, err := syscall.CreateFile(name, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			if allowUnavailable && (errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD)) {
				t.Skipf("当前权限无法打开临时目录以设置大小写标志: %v", err)
			}
			t.Fatal(windowsSettingsFailure("CreateFileW(大小写测试目录)", err))
		}
		file := os.NewFile(uintptr(handle), path)
		defer func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		}()
		if _, err := windowsSettingsHandleInfo(file, true); err != nil {
			t.Fatal(err)
		}
		var actual uint32
		if err := windowsSettingsBool("GetFileInformationByHandleEx", file.Fd(), 23, uintptr(unsafe.Pointer(&actual)), unsafe.Sizeof(actual)); err != nil {
			// 有效目录句柄及固定四字节布局下，这些码表示当前系统不支持类23；
			// 其他查询错误不能当作环境不支持而跳过。
			if allowUnavailable && (errors.Is(err, syscall.Errno(1)) || errors.Is(err, syscall.Errno(50)) || errors.Is(err, syscall.Errno(87))) {
				t.Skipf("当前系统不支持逐目录大小写查询: %v", err)
			}
			t.Fatal(err)
		}
		value, _, callErr := setInfo.Call(file.Fd(), 23, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
		if value == 0 {
			if allowUnavailable && (errors.Is(callErr, syscall.ERROR_ACCESS_DENIED) || errors.Is(callErr, syscall.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(callErr, syscall.Errno(1)) || errors.Is(callErr, syscall.Errno(50))) {
				t.Skipf("当前系统或权限禁止为临时目录启用大小写敏感: %v", windowsSettingsFailure("SetFileInformationByHandle(FileCaseSensitiveInfo)", callErr))
			}
			t.Fatal(windowsSettingsFailure("SetFileInformationByHandle(FileCaseSensitiveInfo)", callErr))
		}
		if err := windowsSettingsBool("GetFileInformationByHandleEx", file.Fd(), 23, uintptr(unsafe.Pointer(&actual)), unsafe.Sizeof(actual)); err != nil {
			t.Fatal(err)
		}
		if actual&1 != flags {
			t.Fatalf("目录%s未实际取得所需大小写标志: got=%#x want=%#x", path, actual, flags)
		}
	}
	ancestor := filepath.Join(root, "s")
	if err := os.Mkdir(ancestor, 0700); err != nil {
		t.Fatal(err)
	}
	setCase(ancestor, 1, true)
	var contents bytes.Buffer
	if err := Encode(&contents, NewDocument()); err != nil {
		t.Fatal(err)
	}
	var paths []string
	var identities []os.FileInfo
	for _, child := range []string{"A", "a"} {
		directory := filepath.Join(ancestor, child)
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
		// 子目录可能继承敏感标志；在创建配置前明确清除并从真实句柄复查。
		setCase(directory, 0, false)
		path := filepath.Join(directory, "settings.json")
		if err := os.WriteFile(path, contents.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		file, err := openManaged(path)
		if err != nil {
			t.Fatal(err)
		}
		info, statErr := file.Stat()
		if err := errors.Join(statErr, file.Close()); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		identities = append(identities, info)
	}
	if os.SameFile(identities[0], identities[1]) {
		t.Fatal("回归fixture必须含两个真实存在且句柄身份不同的配置")
	}
	// ConfigDir仍在root/private，祖先s只属于配置目标链；仅检查内部锁目录
	// 或直接父目录时，两条路径均会通过预检，完整路径折叠随后却生成同一锁键。
	for _, path := range paths {
		t.Run(filepath.Base(filepath.Dir(path)), func(t *testing.T) {
			writer, err := store.OpenWriter(context.Background(), path)
			if writer != nil {
				if err := writer.Close(); err != nil {
					t.Error(err)
				}
				t.Fatal("祖先大小写敏感时不得创建配置写者")
			}
			windowsExpectCode(t, err, model.CodeUnsupportedOperation)
			var problem *model.Error
			if !errors.As(err, &problem) || strings.Contains(problem.Message, ancestor) || strings.Contains(problem.Message, path) {
				t.Fatalf("错误信息Message不得暴露宿主路径: %v", err)
			}
			if cause := errors.Unwrap(problem); cause == nil || !strings.Contains(cause.Error(), "dir=") {
				t.Fatalf("错误cause应保留诊断目录上下文: %v", cause)
			}
		})
	}
	if err := os.Rename(ancestor, ancestor+"-released"); err != nil {
		t.Fatalf("拒绝敏感祖先后必须释放目标链的全部短期句柄: %v", err)
	}
}

func TestWindowsSettingsLockReplacementIsBlockedOrStopsSaving(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	for _, original := range []string{writer.lock.Name(), filepath.Dir(writer.lock.Name())} {
		before, err := os.Lstat(original)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(original, original+"-old"); err != nil {
			current, statErr := os.Lstat(original)
			if statErr != nil || !os.SameFile(before, current) {
				t.Fatalf("系统拒绝替换后原对象必须仍受保护: %v", statErr)
			}
			if err := checkSettingsLock(writer.lock); err != nil {
				t.Fatalf("被阻止的替换不应破坏原锁: %v", err)
			}
			continue
		}
		result, err := writer.Save(context.Background(), NewDocument(), "")
		if err == nil || result.Saved == nil || *result.Saved {
			t.Fatalf("锁对象换身后不得继续写: %+v %v", result, err)
		}
		return
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("检查身份不能创建配置: %v", err)
	}
}

type windowsCancelAfterLock struct {
	context.Context
	calls int
}

func (ctx *windowsCancelAfterLock) Err() error {
	ctx.calls++
	if ctx.calls >= 2 {
		return context.Canceled
	}
	return nil
}

func TestWindowsSettingsCanceledAndFailedAcquireReleaseHandlesAndPreserveBytes(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	original := []byte("existing bytes")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	target, _, err := settingsPath(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSettingsLock(&windowsCancelAfterLock{Context: context.Background()}, store.environment, target)
	if lock != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("取得锁后取消必须关闭并失败: %v", err)
	}
	if err := os.Rename(store.environment.ConfigDir, store.environment.ConfigDir+"-released"); err != nil {
		t.Fatalf("取消后短期目录和锁文件句柄必须全部释放: %v", err)
	}
	if err := os.Rename(store.environment.ConfigDir+"-released", store.environment.ConfigDir); err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatalf("取消后不得残留锁: %v", err)
	}
	defer writer.Close()
	_, conflict := store.OpenWriter(context.Background(), path)
	windowsExpectCode(t, conflict, model.CodeInvalidRequest)
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, original) {
		t.Fatalf("锁失败不能改变配置内容: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	err = lockWindowsSettingsFile(writer.lock)
	var problem *model.Error
	if err == nil || errors.As(err, &problem) && problem.Code == model.CodeInvalidRequest {
		t.Fatalf("坏句柄不得冒充锁冲突: %v", err)
	}
}

func TestWindowsSettingsRejectsNonPrivateACLAndHardLinks(t *testing.T) {
	store, root := windowsLockFixture(t)
	sid, err := windowsSettingsSID()
	if err != nil {
		t.Fatal(err)
	}
	// 只为临时fixture新建开放DACL，不修改真实用户目录或已有对象权限。
	attributes, release, err := windowsSettingsSecurity("O:" + sid + "D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := windowsCreateDirectoryWithSecurity(store.environment.ConfigDir, attributes); err != nil {
		t.Fatal(err)
	}
	if writer, err := store.OpenWriter(context.Background(), filepath.Join(root, "settings.json")); err == nil {
		writer.Close()
		t.Fatal("所有者正确但Everyone可写的目录必须被拒绝")
	} else {
		windowsExpectCode(t, err, model.CodePermissionDenied)
		var problem *model.Error
		if !errors.As(err, &problem) || strings.Contains(problem.Message, store.environment.ConfigDir) {
			t.Fatalf("ACL拒绝的Message不得暴露宿主路径: %v", err)
		}
	}
	if err := os.Rename(store.environment.ConfigDir, store.environment.ConfigDir+"-rejected"); err != nil {
		t.Fatalf("ACL拒绝后短期目录句柄必须全部释放: %v", err)
	}
	path := filepath.Join(root, "original.json")
	if err := os.WriteFile(path, []byte("bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "hard.json")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadManagedFile(alias); err == nil {
		t.Fatal("真实句柄的NumberOfLinks必须拒绝硬链接")
	}
}

func TestWindowsSettingsDirectoryPinsBlockRenameAndDeleteUntilReleased(t *testing.T) {
	store, _ := windowsLockFixture(t)
	sid, err := windowsSettingsSID()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.environment.ConfigDir, "DisplayKVM", "settings-locks", strings.Repeat("0", 64)+".lock")
	directories, err := pinWindowsSettingsDirectories(path, sid, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if directories != nil {
			if err := closeWindowsSettingsDirectories(directories); err != nil {
				t.Error(err)
			}
		}
	}()
	for _, file := range directories[len(directories)-3:] {
		if err := os.Rename(file.Name(), file.Name()+"-moved"); err == nil {
			t.Fatal("持有真实数据访问且不共享删除的目录句柄时，rename必须被阻止")
		}
	}
	lockDirectory := filepath.Dir(path)
	// 此时锁目录为空，删除失败必须来自句柄保护，而非目录非空。
	if err := os.Remove(lockDirectory); err == nil {
		t.Fatal("校验期的空锁目录不得被删除")
	}
	if err := closeWindowsSettingsDirectories(directories); err != nil {
		t.Fatal(err)
	}
	directories = nil
	if err := os.Remove(lockDirectory); err != nil {
		t.Fatalf("校验期结束后目录pin必须释放: %v", err)
	}
}

func TestWindowsSettingsLockExcludesAnotherProcess(t *testing.T) {
	store, root := windowsLockFixture(t)
	path := filepath.Join(root, "settings.json")
	writer, err := store.OpenWriter(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestWindowsSettingsLockProcessHelper$", "--", store.environment.ConfigDir, path)
	command.Env = append(os.Environ(), "DISPLAYKVM_SETTINGS_LOCK_HELPER=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("跨进程互斥失败: %v\n%s", err, output)
	}
}

func TestWindowsSettingsLockProcessHelper(t *testing.T) {
	if os.Getenv("DISPLAYKVM_SETTINGS_LOCK_HELPER") != "1" {
		return
	}
	arguments := os.Args
	if len(arguments) < 3 || !strings.HasSuffix(arguments[len(arguments)-1], "settings.json") {
		t.Fatal("辅助进程参数缺失")
	}
	store, err := NewStore(Options{Environment: func() (Environment, error) {
		return Environment{ConfigDir: arguments[len(arguments)-2]}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	writer, err := store.OpenWriter(context.Background(), arguments[len(arguments)-1])
	if writer != nil {
		writer.Close()
		t.Fatal("另一进程不得取得已持有的路径锁")
	}
	windowsExpectCode(t, err, model.CodeInvalidRequest)
}

func TestWindowsSettingsACLPolicyStrictFlags(t *testing.T) {
	const sid = "S-1-5-21-111-222-333-1001"
	for _, tc := range []struct {
		name               string
		private            bool
		configDirectory    bool
		directory          bool
		wantOwner          winsec.OwnerPolicy
		wantAddSubdirAllow bool
	}{
		{
			name:               "lock-file",
			private:            true,
			directory:          false,
			wantOwner:          winsec.OwnerCurrentOnly,
			wantAddSubdirAllow: false,
		},
		{
			name:               "private-directory",
			private:            true,
			directory:          true,
			wantOwner:          winsec.OwnerCurrentOnly,
			wantAddSubdirAllow: true,
		},
		{
			name:               "config-directory",
			configDirectory:    true,
			directory:          true,
			wantOwner:          winsec.OwnerCurrentOrAdmin,
			wantAddSubdirAllow: true,
		},
		{
			name:               "higher-ancestor",
			directory:          true,
			wantOwner:          winsec.OwnerTrustedSystem,
			wantAddSubdirAllow: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := windowsSettingsACLPolicy(sid, tc.private, tc.configDirectory, tc.directory)
			if !policy.RejectUnknownMaskBits {
				t.Fatalf("必须始终开启 RejectUnknownMaskBits")
			}
			if policy.AllowAddSubdirectory != tc.wantAddSubdirAllow {
				t.Fatalf("AllowAddSubdirectory 不符: got=%t want=%t", policy.AllowAddSubdirectory, tc.wantAddSubdirAllow)
			}
			if policy.PrivateOnly != tc.private {
				t.Fatalf("PrivateOnly 不符: got=%t want=%t", policy.PrivateOnly, tc.private)
			}
			if policy.Owner != tc.wantOwner {
				t.Fatalf("Owner 策略不符: got=%v want=%v", policy.Owner, tc.wantOwner)
			}
			if policy.CurrentSID != sid {
				t.Fatalf("CurrentSID 不符: got=%q want=%q", policy.CurrentSID, sid)
			}
		})
	}
}
