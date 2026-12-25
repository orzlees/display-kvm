//go:build linux

package loginstart

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type linuxFixture struct {
	env     Environment
	manager *Manager
	profile ServiceProfile
	appDir  string
	app     string
}

var linuxProgramFixtures struct {
	sync.Once
	programs map[string][]byte
	err      error
}

func realLinuxPrograms(t *testing.T) map[string][]byte {
	t.Helper()
	linuxProgramFixtures.Do(func() {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/orzlee/displayKvm\n\ngo 1.20\n"), 0600); err != nil {
			linuxProgramFixtures.err = err
			return
		}
		for _, directory := range []string{"desktop", "cmd/displaykvmd", "cmd/displaykvm", "bin"} {
			if err := os.MkdirAll(filepath.Join(root, directory), 0700); err != nil {
				linuxProgramFixtures.err = err
				return
			}
			if directory != "bin" {
				if err := os.WriteFile(filepath.Join(root, directory, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0600); err != nil {
					linuxProgramFixtures.err = err
					return
				}
			}
		}
		goBinary, err := exec.LookPath("go")
		if err != nil {
			linuxProgramFixtures.err = fmt.Errorf("未找到 go 可执行文件: %w", err)
			return
		}
		command := exec.Command(goBinary, "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", filepath.Join(root, "bin"), "./desktop", "./cmd/displaykvmd", "./cmd/displaykvm")
		command.Dir = root
		overrides := map[string]string{
			"GOWORK": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off",
			"GOSUMDB": "off", "GOVCS": "*:off", "GOFLAGS": "",
			"GOOS": "linux", "GOARCH": runtime.GOARCH, "CGO_ENABLED": "0",
		}
		for _, entry := range os.Environ() {
			name, _, _ := strings.Cut(entry, "=")
			if _, replaced := overrides[name]; !replaced {
				command.Env = append(command.Env, entry)
			}
		}
		for name, value := range overrides {
			command.Env = append(command.Env, name+"="+value)
		}
		if output, err := command.CombinedOutput(); err != nil {
			linuxProgramFixtures.err = fmt.Errorf("离线构建Linux Go入口样本失败: %w\n%s", err, output)
			return
		}
		linuxProgramFixtures.programs = make(map[string][]byte)
		for name, output := range map[string]string{"displaykvm": "desktop", "displaykvmd": "displaykvmd", "displaykvm-cli": "displaykvm"} {
			data, err := os.ReadFile(filepath.Join(root, "bin", output))
			if err != nil {
				linuxProgramFixtures.err = err
				return
			}
			linuxProgramFixtures.programs[name] = data
		}
	})
	if linuxProgramFixtures.err != nil {
		t.Fatal(linuxProgramFixtures.err)
	}
	return linuxProgramFixtures.programs
}

func newLinuxFixture(t *testing.T, dirSuffix string) *linuxFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &linuxFixture{
		env: Environment{
			ConfigDir: filepath.Join(root, "xdg-config"+dirSuffix),
			HomeDir:   filepath.Join(root, "home"+dirSuffix),
			UID:       os.Getuid(),
		},
	}
	for _, dir := range []string{f.env.ConfigDir, f.env.HomeDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.appDir = filepath.Join(f.env.HomeDir, "opt"+dirSuffix)
	if err := os.Mkdir(f.appDir, 0700); err != nil {
		t.Fatal(err)
	}
	f.app = filepath.Join(f.appDir, "displaykvm")
	for name, binary := range realLinuxPrograms(t) {
		if err := os.WriteFile(filepath.Join(f.appDir, name), binary, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"ddcutil", "busctl", "udevadm"} {
		if err := os.WriteFile(filepath.Join(f.appDir, tool), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.profile = ServiceProfile{Version: 2, ConfigPath: filepath.Join(root, "settings"+dirSuffix+".json")}
	document := settings.NewDocument()
	var encoded bytes.Buffer
	if err := settings.Encode(&encoded, document); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.profile.ConfigPath, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f.manager, err = New(Options{
		Environment: func() (Environment, error) { return f.env, nil },
		Run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("Linux XDG Autostart 不应调用外部命令")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func requireLinuxBool(t *testing.T, value *bool, want bool) {
	t.Helper()
	if value == nil || *value != want {
		t.Fatalf("状态=%v，期望=%t", value, want)
	}
}

func TestLinuxAutostartFourIndependentCombinations(t *testing.T) {
	for _, combination := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprint(combination), func(t *testing.T) {
			f := newLinuxFixture(t, "")
			result, err := f.manager.SaveProfile(context.Background(), f.profile)
			if err != nil {
				t.Fatal(err)
			}
			requireLinuxBool(t, result.Saved, true)
			for i, target := range []Target{Service, Desktop} {
				if combination[i] {
					res, err := f.manager.Enable(context.Background(), target, f.app)
					if err != nil {
						t.Fatalf("启用 %s 失败: %v", target, err)
					}
					requireLinuxBool(t, res.Saved, true)
				}
			}
			status, err := f.manager.Status(context.Background())
			if err != nil {
				t.Fatalf("查询状态失败: %v", err)
			}
			requireLinuxBool(t, status.Service.Present, combination[0])
			requireLinuxBool(t, status.Service.Enabled, combination[0])
			requireLinuxBool(t, status.Service.Ready, combination[0])
			requireLinuxBool(t, status.Desktop.Present, combination[1])
			requireLinuxBool(t, status.Desktop.Enabled, combination[1])
			requireLinuxBool(t, status.Desktop.Ready, combination[1])
			if status.Service.Loaded != nil || status.Desktop.Loaded != nil {
				t.Fatalf("XDG autostart 不应伪造进程运行态 Loaded: service=%v desktop=%v", status.Service.Loaded, status.Desktop.Loaded)
			}
			for i, target := range []Target{Service, Desktop} {
				if combination[i] {
					res, err := f.manager.Disable(context.Background(), target)
					if err != nil {
						t.Fatalf("禁用 %s 失败: %v", target, err)
					}
					requireLinuxBool(t, res.Saved, true)
				}
			}
			// 再次禁用必须幂等成功。
			for _, target := range []Target{Service, Desktop} {
				res, err := f.manager.Disable(context.Background(), target)
				if err != nil {
					t.Fatalf("幂等禁用 %s 失败: %v", target, err)
				}
				requireLinuxBool(t, res.Saved, true)
			}
		})
	}
}

func TestLinuxAutostartXDGConfigHomeAndFallback(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	customXDG := filepath.Join(root, "custom-xdg")
	for _, dir := range []string{home, customXDG} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("explicit XDG_CONFIG_HOME", func(t *testing.T) {
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", customXDG)
		manager, err := New(Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := manager.profilePath(), filepath.Join(customXDG, "DisplayKVM", "startup.json"); got != want {
			t.Fatalf("profilePath=%q，期望=%q", got, want)
		}
		if got, want := manager.desktopPath(Desktop), filepath.Join(customXDG, "autostart", label(Desktop)+".desktop"); got != want {
			t.Fatalf("desktopPath=%q，期望=%q", got, want)
		}
	})

	t.Run("fallback to ~/.config", func(t *testing.T) {
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		manager, err := New(Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := manager.profilePath(), filepath.Join(home, ".config", "DisplayKVM", "startup.json"); got != want {
			t.Fatalf("profilePath=%q，期望=%q", got, want)
		}
		if got, want := manager.desktopPath(Service), filepath.Join(home, ".config", "autostart", label(Service)+".desktop"); got != want {
			t.Fatalf("desktopPath=%q，期望=%q", got, want)
		}
	})
}

func TestLinuxAutostartOwnershipProtectsForeignDesktopFile(t *testing.T) {
	f := newLinuxFixture(t, "")
	if _, err := f.manager.SaveProfile(context.Background(), f.profile); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.manager.autostartDir(), 0700); err != nil {
		t.Fatal(err)
	}
	foreignPath := f.manager.desktopPath(Desktop)
	foreignContent := []byte("[Desktop Entry]\nType=Application\nName=Other App\nExec=/usr/bin/other\n")
	if err := os.WriteFile(foreignPath, foreignContent, 0600); err != nil {
		t.Fatal(err)
	}
	if res, err := f.manager.Enable(context.Background(), Desktop, f.app); err == nil || model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("不能覆盖非本功能的 .desktop 文件: res=%+v err=%v", res, err)
	}
	if res, err := f.manager.Disable(context.Background(), Desktop); err == nil || model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("不能删除非本功能的 .desktop 文件: res=%+v err=%v", res, err)
	}
	got, err := os.ReadFile(foreignPath)
	if err != nil || !bytes.Equal(got, foreignContent) {
		t.Fatalf("外部 .desktop 文件内容被改动: err=%v content=%q", err, got)
	}
}

func TestLinuxAutostartExecEscapingRoundTripAndPathsWithSpaces(t *testing.T) {
	cases := [][]string{
		{"/opt/displaykvm/displaykvm", "--login-start"},
		{"/home/alice/My Apps/displaykvmd", "-startup-profile", "/home/alice/My Config/DisplayKVM/startup.json"},
		{`/home/alice/a$b\c"d%e/displaykvmd`, "-startup-profile", `/home/alice/100% dir/startup.json`},
	}
	for _, args := range cases {
		rawExec, err := encodeXDGDesktopExec(args)
		if err != nil {
			t.Fatalf("Exec 编码失败 (%v): %v", args, err)
		}
		encodedLine, err := encodeXDGDesktopString(rawExec)
		if err != nil {
			t.Fatalf("desktop 字符串编码失败 (%v): %v", args, err)
		}
		decodedLine, err := decodeXDGDesktopString(encodedLine)
		if err != nil {
			t.Fatalf("desktop 字符串解码失败 (%v): %v", args, err)
		}
		got, err := decodeXDGDesktopExec(decodedLine)
		if err != nil || !reflect.DeepEqual(got, args) {
			t.Fatalf("Exec 编解码不一致: want=%q got=%q err=%v", args, got, err)
		}
	}

	f := newLinuxFixture(t, " with spaces")
	if _, err := f.manager.SaveProfile(context.Background(), f.profile); err != nil {
		t.Fatal(err)
	}
	if res, err := f.manager.Enable(context.Background(), Service, f.appDir); err != nil {
		t.Fatalf("含空格安装目录启用服务失败: %v", err)
	} else {
		requireLinuxBool(t, res.Saved, true)
	}
	status, err := f.manager.Status(context.Background())
	if err != nil {
		t.Fatalf("含空格路径查询状态失败: %v", err)
	}
	requireLinuxBool(t, status.Service.Present, true)
	requireLinuxBool(t, status.Service.Enabled, true)
	requireLinuxBool(t, status.Service.Ready, true)
	if status.Service.AppPath != f.app {
		t.Fatalf("AppPath=%q，期望=%q", status.Service.AppPath, f.app)
	}
}

func TestLinuxAutostartRejectsMismatchedBinaryRoleAndDetectsMissingTools(t *testing.T) {
	f := newLinuxFixture(t, "")
	if _, err := f.manager.SaveProfile(context.Background(), f.profile); err != nil {
		t.Fatal(err)
	}
	// 用 CLI 冒充桌面程序必须被 buildinfo 入口核验拒绝。
	cliBytes := realLinuxPrograms(t)["displaykvm-cli"]
	if err := os.WriteFile(f.app, cliBytes, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Enable(context.Background(), Desktop, f.app); err == nil || model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("必须拒绝入口不匹配的 CLI 二进制冒充桌面程序: %v", err)
	}
	// 恢复正确桌面程序并验证服务在缺少随包工具时报错。
	if err := os.WriteFile(f.app, realLinuxPrograms(t)["displaykvm"], 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.appDir, "ddcutil")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Enable(context.Background(), Service, f.app); err == nil {
		t.Fatal("缺少随包 ddcutil 时不应允许启用服务自启")
	}
	// 仅桌面自启不依赖服务档案或 ddcutil。
	res, err := f.manager.Enable(context.Background(), Desktop, f.app)
	if err != nil {
		t.Fatalf("桌面自启不应受 ddcutil 缺失阻断: %v", err)
	}
	requireLinuxBool(t, res.Saved, true)
}

func TestLinuxAutostartSaveProfileDoesNotCreateAutostartDir(t *testing.T) {
	f := newLinuxFixture(t, "")
	res, err := f.manager.SaveProfile(context.Background(), f.profile)
	if err != nil {
		t.Fatal(err)
	}
	requireLinuxBool(t, res.Saved, true)
	if _, err := os.Lstat(f.manager.autostartDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SaveProfile 不应创建 autostart 目录: %v", err)
	}
	info, err := os.Stat(f.manager.profilePath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("startup.json 权限必须为 0600: info=%v err=%v", info, err)
	}
}

func TestLinuxAutostartRejectsHardlinkWithoutBuildInfoAndEmptyGOOS(t *testing.T) {
	f := newLinuxFixture(t, "")
	if err := os.Link(f.app, filepath.Join(f.appDir, "displaykvm-alias")); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.validateLinuxApp(f.app, Desktop, false); model.CodeOf(err) != model.CodePermissionDenied {
		t.Fatalf("Nlink != 1 必须在 !requireBuildInfo 时即被拒绝: code=%s err=%v", model.CodeOf(err), err)
	}
	emptyGOOS := &buildinfo.BuildInfo{
		Path: "github.com/orzlee/displayKvm/desktop",
		Settings: []debug.BuildSetting{
			{Key: "GOARCH", Value: runtime.GOARCH},
		},
	}
	if err := validateBinaryBuildInfo(emptyGOOS, "github.com/orzlee/displayKvm/desktop", "linux", runtime.GOARCH, "displaykvm"); model.CodeOf(err) != model.CodeInvalidConfig {
		t.Fatalf("空 GOOS 必须被拒绝: code=%s err=%v", model.CodeOf(err), err)
	}
}
