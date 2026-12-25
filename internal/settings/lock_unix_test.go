//go:build darwin || linux

package settings

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func unixRealTempDir(t *testing.T) string {
	t.Helper()
	// macOS 下 t.TempDir() 通常位于 /var/folders/...（/var 为软链），需先解析为真实目录，
	// 以免测试用例在正式边界前因系统软链祖先触发拒绝。
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("解析临时目录真实路径失败: %v", err)
	}
	return dir
}

func unixExpectPermissionDeniedWithoutPath(t *testing.T, err error, forbidden ...string) error {
	t.Helper()
	var problem *model.Error
	if !errors.As(err, &problem) {
		t.Fatalf("错误类型应为 *model.Error: %v", err)
	}
	if problem.Code != model.CodePermissionDenied {
		t.Fatalf("错误码应为 %s: got=%s err=%v", model.CodePermissionDenied, problem.Code, err)
	}
	for _, path := range forbidden {
		if path != "" && strings.Contains(problem.Message, path) {
			t.Fatalf("model.Error.Message 不得暴露宿主路径 %q: %q", path, problem.Message)
		}
	}
	cause := errors.Unwrap(problem)
	if cause == nil {
		t.Fatalf("拒绝分支应保留进程内 cause 诊断信息: %v", err)
	}
	return cause
}

func TestPrivateSettingsDirectoryCreatesAndReusesNestedDirs(t *testing.T) {
	root := unixRealTempDir(t)
	configDir := filepath.Join(root, "nested", "config")
	env := Environment{ConfigDir: configDir, UID: os.Getuid()}

	got, err := privateSettingsDirectory(env)
	if err != nil {
		t.Fatalf("合法路径应成功创建私有锁目录: %v", err)
	}
	want := filepath.Join(configDir, "DisplayKVM", "settings-locks")
	if got != want {
		t.Fatalf("返回路径不符: got=%q want=%q", got, want)
	}
	for _, dir := range []string{
		filepath.Join(root, "nested"),
		configDir,
		filepath.Join(configDir, "DisplayKVM"),
		want,
	} {
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatalf("目录应存在 %q: %v", dir, err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
			t.Fatalf("目录权限或类型不符 %q: mode=%v", dir, info.Mode())
		}
	}

	reused, err := privateSettingsDirectory(env)
	if err != nil || reused != want {
		t.Fatalf("重复调用应幂等返回同一私有锁目录: got=%q want=%q err=%v", reused, want, err)
	}
}

func TestPrivateSettingsDirectoryRejectsUnsafeBoundaries(t *testing.T) {
	t.Run("symlink-ancestor", func(t *testing.T) {
		root := unixRealTempDir(t)
		realDir := filepath.Join(root, "real")
		linkDir := filepath.Join(root, "link")
		if err := os.Mkdir(realDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		configDir := filepath.Join(linkDir, "config")
		_, err := privateSettingsDirectory(Environment{ConfigDir: configDir, UID: os.Getuid()})
		cause := unixExpectPermissionDeniedWithoutPath(t, err, root, linkDir, configDir)
		for _, token := range []string{"level=", "mode=", "uid=", "dir="} {
			if !strings.Contains(cause.Error(), token) {
				t.Fatalf("cause 应包含 %q: %v", token, cause)
			}
		}
	})

	t.Run("symlink-config-dir", func(t *testing.T) {
		root := unixRealTempDir(t)
		realDir := filepath.Join(root, "real")
		linkDir := filepath.Join(root, "config-link")
		if err := os.Mkdir(realDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		_, err := privateSettingsDirectory(Environment{ConfigDir: linkDir, UID: os.Getuid()})
		unixExpectPermissionDeniedWithoutPath(t, err, root, linkDir)
	})

	t.Run("world-writable-ancestor-not-chmodded", func(t *testing.T) {
		root := unixRealTempDir(t)
		unsafe := filepath.Join(root, "open")
		if err := os.Mkdir(unsafe, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(unsafe, 0777); err != nil {
			t.Fatal(err)
		}
		configDir := filepath.Join(unsafe, "config")
		_, err := privateSettingsDirectory(Environment{ConfigDir: configDir, UID: os.Getuid()})
		cause := unixExpectPermissionDeniedWithoutPath(t, err, root, unsafe, configDir)
		if !strings.Contains(cause.Error(), "mode=") || !strings.Contains(cause.Error(), "level=") {
			t.Fatalf("cause 应包含层级与权限信息: %v", cause)
		}
		info, statErr := os.Lstat(unsafe)
		if statErr != nil || info.Mode().Perm() != 0777 {
			t.Fatalf("不得 chmod 修复既有不安全目录: mode=%v err=%v", info.Mode(), statErr)
		}
	})

	t.Run("non-owner-uid", func(t *testing.T) {
		root := unixRealTempDir(t)
		configDir := filepath.Join(root, "config")
		if err := os.Mkdir(configDir, 0700); err != nil {
			t.Fatal(err)
		}
		_, err := privateSettingsDirectory(Environment{ConfigDir: configDir, UID: os.Getuid() + 1})
		cause := unixExpectPermissionDeniedWithoutPath(t, err, root, configDir)
		if !strings.Contains(cause.Error(), "uid=") || !strings.Contains(cause.Error(), "expectedUID=") {
			t.Fatalf("cause 应包含 uid 与 expectedUID: %v", cause)
		}
	})

	t.Run("existing-lock-parent-weak-perm-not-chmodded", func(t *testing.T) {
		root := unixRealTempDir(t)
		configDir := filepath.Join(root, "config")
		displayDir := filepath.Join(configDir, "DisplayKVM")
		if err := os.MkdirAll(displayDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(displayDir, 0755); err != nil {
			t.Fatal(err)
		}
		_, err := privateSettingsDirectory(Environment{ConfigDir: configDir, UID: os.Getuid()})
		cause := unixExpectPermissionDeniedWithoutPath(t, err, root, configDir, displayDir)
		if !strings.Contains(cause.Error(), "0755") {
			t.Fatalf("cause 应包含实际权限 0755: %v", cause)
		}
		info, statErr := os.Lstat(displayDir)
		if statErr != nil || info.Mode().Perm() != 0755 {
			t.Fatalf("不得 chmod 修复既有锁父目录: mode=%v err=%v", info.Mode(), statErr)
		}
	})

	t.Run("existing-settings-locks-symlink", func(t *testing.T) {
		root := unixRealTempDir(t)
		configDir := filepath.Join(root, "config")
		displayDir := filepath.Join(configDir, "DisplayKVM")
		targetDir := filepath.Join(root, "elsewhere")
		if err := os.MkdirAll(displayDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(targetDir, 0700); err != nil {
			t.Fatal(err)
		}
		lockDir := filepath.Join(displayDir, "settings-locks")
		if err := os.Symlink(targetDir, lockDir); err != nil {
			t.Fatal(err)
		}
		_, err := privateSettingsDirectory(Environment{ConfigDir: configDir, UID: os.Getuid()})
		unixExpectPermissionDeniedWithoutPath(t, err, root, configDir, lockDir, targetDir)
	})

	t.Run("regular-file-as-config-dir", func(t *testing.T) {
		root := unixRealTempDir(t)
		configFile := filepath.Join(root, "config-file")
		if err := os.WriteFile(configFile, []byte("not a dir"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := privateSettingsDirectory(Environment{ConfigDir: configFile, UID: os.Getuid()})
		unixExpectPermissionDeniedWithoutPath(t, err, root, configFile)
	})
}

func TestCheckSettingsLockDirectoriesAndExplicitUID(t *testing.T) {
	root := unixRealTempDir(t)
	parent := filepath.Join(root, "DisplayKVM")
	lockDir := filepath.Join(parent, "settings-locks")
	if err := os.MkdirAll(lockDir, 0700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(lockDir, "settings.json.lock")

	if err := checkSettingsLockDirectories(lockPath, os.Getuid()); err != nil {
		t.Fatalf("合法私有锁目录应通过检查: %v", err)
	}

	// 验证显式 uid 参数生效而非硬编码 os.Getuid()：传入不同 UID 必须在锁目录层拒绝。
	mismatchUID := os.Getuid() + 1
	err := checkSettingsLockDirectories(lockPath, mismatchUID)
	cause := unixExpectPermissionDeniedWithoutPath(t, err, root, parent, lockDir, lockPath)
	if !strings.Contains(cause.Error(), "level=0") || !strings.Contains(cause.Error(), "expectedUID=") {
		t.Fatalf("显式 UID 不匹配时 cause 应记录层级与 expectedUID: %v", cause)
	}

	// 锁目录权限过宽（0755）应被拒绝且不暴露路径。
	if err := os.Chmod(lockDir, 0755); err != nil {
		t.Fatal(err)
	}
	err = checkSettingsLockDirectories(lockPath, os.Getuid())
	cause = unixExpectPermissionDeniedWithoutPath(t, err, root, lockDir, lockPath)
	if !strings.Contains(cause.Error(), "0755") || !strings.Contains(cause.Error(), "level=0") {
		t.Fatalf("锁目录弱权限 cause 应含 level=0 与 0755: %v", cause)
	}
	if err := os.Chmod(lockDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 祖先目录开放组/其他写权限（0777）应被拒绝。
	if err := os.Chmod(parent, 0777); err != nil {
		t.Fatal(err)
	}
	err = checkSettingsLockDirectories(lockPath, os.Getuid())
	cause = unixExpectPermissionDeniedWithoutPath(t, err, root, parent, lockDir, lockPath)
	if !strings.Contains(cause.Error(), "level=1") || !strings.Contains(cause.Error(), "mode=") {
		t.Fatalf("祖先弱权限 cause 应含 level=1 与 mode=: %v", cause)
	}
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}

	// 锁目录本身为软链应被拒绝。
	realTarget := filepath.Join(root, "real-lock-dir")
	symlinkParent := filepath.Join(root, "sym-parent")
	symlinkDir := filepath.Join(symlinkParent, "settings-locks")
	if err := os.MkdirAll(symlinkParent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(realTarget, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, symlinkDir); err != nil {
		t.Fatal(err)
	}
	symlinkLockPath := filepath.Join(symlinkDir, "settings.json.lock")
	err = checkSettingsLockDirectories(symlinkLockPath, os.Getuid())
	unixExpectPermissionDeniedWithoutPath(t, err, root, symlinkParent, symlinkDir, realTarget, symlinkLockPath)

	// Linux 下额外要求 DisplayKVM 父目录权限也严格为 0700；Darwin 仅要求最内层隐藏目录私有。
	if runtime.GOOS != "darwin" {
		if err := os.Chmod(parent, 0755); err != nil {
			t.Fatal(err)
		}
		err = checkSettingsLockDirectories(lockPath, os.Getuid())
		unixExpectPermissionDeniedWithoutPath(t, err, root, parent, lockDir, lockPath)
	}
}

func TestAcquireSettingsLockRejectsMismatchedUID(t *testing.T) {
	root := unixRealTempDir(t)
	target := filepath.Join(root, "settings.json")
	file, err := acquireSettingsLock(t.Context(), Environment{ConfigDir: root, UID: os.Getuid() + 1}, target)
	if file != nil {
		_ = file.Close()
		t.Fatal("UID 不匹配时不得返回锁句柄")
	}
	cause := unixExpectPermissionDeniedWithoutPath(t, err, root, target)
	if !strings.Contains(cause.Error(), "envUID=") || !strings.Contains(cause.Error(), "currentUID=") {
		t.Fatalf("cause 应包含 envUID 与 currentUID: %v", cause)
	}
}

func TestCheckSettingsLockRejectsWeakPermHardLinkAndReplacement(t *testing.T) {
	root := unixRealTempDir(t)
	parent := filepath.Join(root, "DisplayKVM")
	lockDir := filepath.Join(parent, "settings-locks")
	if err := os.MkdirAll(lockDir, 0700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(lockDir, "settings.json.lock")
	file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	if err := checkSettingsLock(file); err != nil {
		t.Fatalf("合法锁文件应通过检查: %v", err)
	}

	if err := file.Chmod(0644); err != nil {
		t.Fatal(err)
	}
	cause := unixExpectPermissionDeniedWithoutPath(t, checkSettingsLock(file), root, lockPath)
	if !strings.Contains(cause.Error(), "0644") {
		t.Fatalf("弱权限锁文件 cause 应包含 0644: %v", cause)
	}

	if err := file.Chmod(0600); err != nil {
		t.Fatal(err)
	}
	hardLink := filepath.Join(lockDir, "settings.json.lock.hard")
	if err := os.Link(lockPath, hardLink); err != nil {
		t.Fatal(err)
	}
	cause = unixExpectPermissionDeniedWithoutPath(t, checkSettingsLock(file), root, lockPath, hardLink)
	if !strings.Contains(cause.Error(), "nlink=2") {
		t.Fatalf("硬链接锁文件 cause 应包含 nlink=2: %v", cause)
	}
	if err := os.Remove(hardLink); err != nil {
		t.Fatal(err)
	}

	// 场景 1：原 inode 仍被硬链保留在其他路径（nlink=1）而 lockPath 被替换，命中 os.Lstat 的 sameFile=false。
	movedOld := filepath.Join(lockDir, "moved-old.lock")
	if err := os.Link(lockPath, movedOld); err != nil {
		t.Fatal(err)
	}
	replaced := filepath.Join(lockDir, "replacement.lock")
	if err := os.WriteFile(replaced, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replaced, lockPath); err != nil {
		t.Fatal(err)
	}
	cause = unixExpectPermissionDeniedWithoutPath(t, checkSettingsLock(file), root, lockPath, movedOld)
	if !strings.Contains(cause.Error(), "sameFile=false") {
		t.Fatalf("替换锁文件 cause 应包含 sameFile=false: %v", cause)
	}

	// 场景 2：移除最后链接后原句柄 inode 变为 nlink=0，前置 Stat 校验即拒绝。
	if err := os.Remove(movedOld); err != nil {
		t.Fatal(err)
	}
	cause = unixExpectPermissionDeniedWithoutPath(t, checkSettingsLock(file), root, lockPath, movedOld)
	if !strings.Contains(cause.Error(), "nlink=0") {
		t.Fatalf("孤立锁句柄 cause 应包含 nlink=0: %v", cause)
	}
}

func TestCheckSettingsLockAndDirectoriesWrapOSErrors(t *testing.T) {
	t.Run("closed-lock-file-wrapped", func(t *testing.T) {
		root := unixRealTempDir(t)
		lockPath := filepath.Join(root, "settings.json.lock")
		file, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		err = checkSettingsLock(file)
		var problem *model.Error
		if !errors.As(err, &problem) {
			t.Fatalf("错误类型应为 *model.Error: %v", err)
		}
		if problem.Code != model.CodeIO {
			t.Fatalf("关闭句柄错误码应为 %s: got=%s err=%v", model.CodeIO, problem.Code, err)
		}
		if strings.Contains(problem.Message, root) || strings.Contains(problem.Message, lockPath) {
			t.Fatalf("model.Error.Message 不得暴露宿主路径: %q", problem.Message)
		}
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("包装后应保留 os.ErrClosed cause 链: %v", err)
		}
	})

	if os.Geteuid() != 0 {
		t.Run("unsearchable-lock-parent-wrapped", func(t *testing.T) {
			root := unixRealTempDir(t)
			parent := filepath.Join(root, "blocked-parent")
			lockDir := filepath.Join(parent, "settings-locks")
			if err := os.MkdirAll(lockDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, 0000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(parent, 0700) })

			lockPath := filepath.Join(lockDir, "settings.json.lock")
			err := checkSettingsLockDirectories(lockPath, os.Getuid())
			var problem *model.Error
			if !errors.As(err, &problem) {
				t.Fatalf("错误类型应为 *model.Error: %v", err)
			}
			if problem.Code != model.CodePermissionDenied {
				t.Fatalf("无权限父目录错误码应为 %s: got=%s err=%v", model.CodePermissionDenied, problem.Code, err)
			}
			if strings.Contains(problem.Message, root) || strings.Contains(problem.Message, parent) || strings.Contains(problem.Message, lockDir) {
				t.Fatalf("model.Error.Message 不得暴露宿主路径: %q", problem.Message)
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("包装后应保留 os.ErrPermission cause 链: %v", err)
			}
		})
	}
}
