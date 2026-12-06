package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/i18n"
)

func TestStartupBridgePickDirectoryAndSharedBusyLock(t *testing.T) {
	bridge := NewStartupBridge()
	// 未绑定宿主时必须报错而非伪装成用户取消。
	if _, canceled, err := bridge.PickDirectory(context.Background(), ""); err == nil || canceled {
		t.Fatalf("未绑定宿主 PickDirectory 应报错: canceled=%v err=%v", canceled, err)
	}

	// 拒绝含控制字符的初始目录。
	if _, _, err := bridge.PickDirectory(context.Background(), "/tmp/bad\ndir"); err == nil {
		t.Fatal("含换行符的初始目录必须被拒绝")
	}

	// 成功选择、取消与错误处理。
	failure := errors.New("dir picker failed")
	for _, tc := range []struct {
		name string
		path string
		err  error
	}{
		{name: "selected", path: filepath.Join(t.TempDir(), "chosen")},
		{name: "canceled"},
		{name: "failed", err: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := NewStartupBridge()
			b.bindDirectory(context.Background(), func(context.Context, string) (string, error) {
				return tc.path, tc.err
			}, nil)
			got, canceled, err := b.PickDirectory(context.Background(), "")
			if got != tc.path || canceled != (tc.path == "" && tc.err == nil) || !errors.Is(err, tc.err) {
				t.Fatalf("PickDirectory 结果异常: path=%q canceled=%v err=%v", got, canceled, err)
			}
		})
	}

	// 验证 PickDirectory 与 PickFile 共用同一把 selecting 并发互斥锁。
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseDialog := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseDialog()
	shared := NewStartupBridge()
	shared.bind(context.Background(), func(context.Context, string) (string, error) {
		close(entered)
		<-release
		return "/tmp/settings.json", nil
	}, nil)
	shared.bindDirectory(context.Background(), func(context.Context, string) (string, error) {
		return "/tmp/logs", nil
	}, nil)
	done := make(chan error, 1)
	go func() {
		_, _, err := shared.PickFile(context.Background(), "config")
		done <- err
	}()
	<-entered
	if _, _, err := shared.PickDirectory(context.Background(), ""); err == nil {
		t.Fatal("已有文件对话框打开时，PickDirectory 必须被并发占用锁拒绝")
	}
	releaseDialog()
	if err := <-done; err != nil {
		t.Fatalf("原 PickFile 失败: %v", err)
	}
}

func TestStartupBridgeOpenDirectoryValidationAndOptions(t *testing.T) {
	dir := t.TempDir()
	var opened string
	bridge := NewStartupBridge()
	bridge.bindDirectory(context.Background(), nil, func(_ context.Context, target string) error {
		opened = target
		return nil
	})

	if err := bridge.OpenDirectory(context.Background(), dir); err != nil {
		t.Fatalf("合法目录 OpenDirectory 失败: %v", err)
	}
	if opened != filepath.Clean(dir) {
		t.Fatalf("打开目录路径不一致: got=%q want=%q", opened, filepath.Clean(dir))
	}

	// 拒绝相对路径、不存在目录、普通文件。
	if err := bridge.OpenDirectory(context.Background(), "relative/logs"); err == nil {
		t.Fatal("相对路径应被拒绝")
	}
	if err := bridge.OpenDirectory(context.Background(), filepath.Join(dir, "missing")); err == nil {
		t.Fatal("不存在目录应被拒绝")
	}
	plainFile := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(plainFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bridge.OpenDirectory(context.Background(), plainFile); err == nil {
		t.Fatal("普通文件应被拒绝")
	}

	// 验证三平台命令映射与未知平台拒绝。
	for goos, wantBin := range map[string]string{
		"darwin":  "open",
		"windows": "explorer.exe",
		"linux":   "xdg-open",
	} {
		bin, args, err := openDirectoryCommandForOS(goos, dir)
		if err != nil || bin != wantBin || len(args) != 1 || args[0] != dir {
			t.Fatalf("平台 %s 命令映射异常: bin=%q args=%v err=%v", goos, bin, args, err)
		}
	}
	if _, _, err := openDirectoryCommandForOS("plan9", dir); err == nil {
		t.Fatal("不支持平台应返回错误")
	}

	// 验证原生目录选择选项（中英文回退与缺失目录置空）。
	zhMgr, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	optsZH := openDirectoryDialogOptionsForOS(zhMgr.Snapshot(), dir, "windows")
	if !optsZH.CanChooseDirectories || optsZH.CanChooseFiles || !optsZH.CanCreateDirectories || optsZH.Directory != dir || optsZH.Title == "" {
		t.Fatalf("中文目录选择选项异常: %+v", optsZH)
	}
	optsMissing := openDirectoryDialogOptionsForOS(zhMgr.Snapshot(), filepath.Join(dir, "nonexistent"), "windows")
	if optsMissing.Directory != "" {
		t.Fatalf("不存在初始目录应回退为空以避免 Windows cfd 报错: got=%q", optsMissing.Directory)
	}
}

func TestOpenDirectoryInFileManagerSurvivesCanceledContext(t *testing.T) {
	targetDir := t.TempDir()

	// 入口已取消的 ctx 必须立即拒绝，不得拉起子进程。
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := openDirectoryInFileManager(canceledCtx, targetDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx 应立即返回 context.Canceled: got=%v", err)
	}

	if runtime.GOOS == "windows" {
		t.Skip("Windows 平台使用 explorer.exe，跳过基于 POSIX Shell 的假命令子进程存活测试")
	}

	binName, _, err := openDirectoryCommandForOS(runtime.GOOS, targetDir)
	if err != nil {
		t.Fatalf("获取当前平台文件管理器命令失败: %v", err)
	}
	fakeBinDir := t.TempDir()
	markerPath := filepath.Join(t.TempDir(), "opened-dir.txt")
	script := "#!/bin/sh\nsleep 0.25\nprintf '%s' \"$1\" > \"" + markerPath + "\"\n"
	fakeBinPath := filepath.Join(fakeBinDir, binName)
	if err := os.WriteFile(fakeBinPath, []byte(script), 0o755); err != nil {
		t.Fatalf("写入模拟文件管理器脚本失败: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 模拟 HTTP Handler 返回后立刻取消 r.Context()，验证子进程不会被强杀并能正常执行完毕。
	reqCtx, cancelReq := context.WithCancel(context.Background())
	if err := openDirectoryInFileManager(reqCtx, targetDir); err != nil {
		cancelReq()
		t.Fatalf("openDirectoryInFileManager 启动失败: %v", err)
	}
	cancelReq()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(markerPath)
		if readErr == nil && strings.TrimSpace(string(data)) == targetDir {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	data, readErr := os.ReadFile(markerPath)
	t.Fatalf("取消传入 ctx 后文件管理器子进程未能完成（疑似被误杀）: data=%q err=%v", string(data), readErr)
}

func TestSaveDialogOptionsUsesDiagnosticsCopyForDiagnosticsReport(t *testing.T) {
	zhMgr, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	enMgr, err := i18n.New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	diagPath := filepath.Join(dir, "displaykvm-diagnostics-20261206-120000.json")
	cfgPath := filepath.Join(dir, "settings.json")

	zhDiagOpts := saveDialogOptionsForOS(zhMgr.Snapshot(), diagPath, "darwin")
	zhCfgOpts := saveDialogOptionsForOS(zhMgr.Snapshot(), cfgPath, "darwin")
	if zhDiagOpts.Title == zhCfgOpts.Title {
		t.Fatalf("诊断报告保存对话框应使用独立标题，实际与配置标题相同: %q", zhDiagOpts.Title)
	}
	if zhDiagOpts.Filename != filepath.Base(diagPath) {
		t.Fatalf("诊断报告保存文件名不一致: got=%q", zhDiagOpts.Filename)
	}

	enDiagOpts := saveDialogOptionsForOS(enMgr.Snapshot(), diagPath, "linux")
	enCfgOpts := saveDialogOptionsForOS(enMgr.Snapshot(), cfgPath, "linux")
	if enDiagOpts.Title == enCfgOpts.Title || enDiagOpts.Title == "" {
		t.Fatalf("英文诊断报告保存对话框标题异常: diag=%q cfg=%q", enDiagOpts.Title, enCfgOpts.Title)
	}
}
