//go:build linux

package loginstart

import (
	"context"
	"debug/buildinfo"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/orzlee/displayKvm/internal/controltools"
	"github.com/orzlee/displayKvm/internal/model"
)

const desktopMarker = "io.github.orzlee.displaykvm.loginstart.v1"

// autostartDir 使用 Manager 绑定的 ConfigDir（默认来自 os.UserConfigDir，
// 在 Linux 上遵循 $XDG_CONFIG_HOME，未设置时回退到 ~/.config）。
func (m *Manager) autostartDir() string {
	return filepath.Join(m.env.ConfigDir, "autostart")
}

func (m *Manager) desktopPath(target Target) string {
	return filepath.Join(m.autostartDir(), label(target)+".desktop")
}

func linuxAppPath(app string) (string, error) {
	if !absolutePath(app) || strings.ContainsAny(app, "\x00\r\n") {
		return "", model.NewError(model.CodeInvalidRequest, "Linux登录启动必须引用明确的绝对应用路径", nil)
	}
	if filepath.Base(app) == "displaykvm" {
		return app, nil
	}
	if info, err := os.Lstat(app); err == nil && info.IsDir() {
		return filepath.Join(app, "displaykvm"), nil
	}
	return "", model.NewError(model.CodeInvalidRequest, "Linux登录启动路径必须为displaykvm可执行文件或所在安装目录", nil)
}

func (m *Manager) arguments(target Target, app string) []string {
	dir := filepath.Dir(app)
	if target == Service {
		return []string{filepath.Join(dir, "displaykvmd"), "-startup-profile", m.profilePath()}
	}
	return []string{filepath.Join(dir, "displaykvm"), "--login-start"}
}

func desktopEntryName(target Target) string {
	if target == Service {
		return "DisplayKVM Service"
	}
	return "DisplayKVM"
}

func (m *Manager) encodeDesktopEntry(target Target, app string) ([]byte, error) {
	name, err := encodeXDGDesktopString(desktopEntryName(target))
	if err != nil {
		return nil, err
	}
	rawExec, err := encodeXDGDesktopExec(m.arguments(target, app))
	if err != nil {
		return nil, err
	}
	execLine, err := encodeXDGDesktopString(rawExec)
	if err != nil {
		return nil, err
	}
	lines := []string{
		"[Desktop Entry]",
		"Type=Application",
		"Version=1.0",
		"Name=" + name,
		"Exec=" + execLine,
		"Terminal=false",
		"X-DisplayKVM-LoginStart=" + desktopMarker,
		"X-DisplayKVM-Target=" + string(target),
	}
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}

func (m *Manager) readDesktopEntry(target Target) (string, os.FileInfo, error) {
	path := m.desktopPath(target)
	if err := secureDirectory(filepath.Dir(path), m.env.UID, false, false); err != nil {
		return "", nil, err
	}
	data, info, err := readPrivate(path, m.env.UID)
	if err != nil {
		return "", nil, err
	}
	values, err := parseXDGDesktopEntry(data)
	if err != nil || len(values) != 7 ||
		values["Type"] != "Application" ||
		values["Version"] != "1.0" ||
		values["Name"] != desktopEntryName(target) ||
		values["Terminal"] != "false" ||
		values["X-DisplayKVM-LoginStart"] != desktopMarker ||
		values["X-DisplayKVM-Target"] != string(target) {
		return "", nil, model.NewError(model.CodePermissionDenied, "同名登录任务不属于本功能，拒绝覆盖或删除", err)
	}
	args, err := decodeXDGDesktopExec(values["Exec"])
	if err != nil || len(args) == 0 || !absolutePath(args[0]) {
		return "", nil, model.NewError(model.CodePermissionDenied, "登录任务参数无效，不能确认所属功能", err)
	}
	var app string
	if target == Service {
		if filepath.Base(args[0]) != "displaykvmd" {
			return "", nil, model.NewError(model.CodePermissionDenied, "登录任务服务程序名与本功能不匹配", nil)
		}
		app = filepath.Join(filepath.Dir(args[0]), "displaykvm")
	} else {
		if filepath.Base(args[0]) != "displaykvm" {
			return "", nil, model.NewError(model.CodePermissionDenied, "登录任务桌面程序名与本功能不匹配", nil)
		}
		app = args[0]
	}
	want := m.arguments(target, app)
	if len(args) != len(want) {
		return "", nil, model.NewError(model.CodePermissionDenied, "登录任务包含额外或缺少的参数", nil)
	}
	for i := range want {
		if args[i] != want[i] {
			return "", nil, model.NewError(model.CodePermissionDenied, "登录任务参数与本功能不匹配", nil)
		}
	}
	return app, info, nil
}

func (m *Manager) validateLinuxApp(app string, target Target, requireBuildInfo bool) error {
	executable, err := linuxAppPath(app)
	if err != nil {
		return err
	}
	dir := filepath.Dir(executable)
	// 允许系统（root）或当前用户安装目录，逐级拒绝符号链接及可被其他用户写入的父目录。
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return model.NewError(model.CodeIO, "应用安装目录不存在或无法读取", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		writable := info.Mode().Perm()&0022 != 0
		stickyRoot := stat != nil && stat.Uid == 0 && info.Mode()&os.ModeSticky != 0
		if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (stat.Uid != 0 && stat.Uid != uint32(m.env.UID)) || (writable && !stickyRoot) {
			return model.NewError(model.CodePermissionDenied, "应用安装目录存在链接、不可信所有者或写权限", nil)
		}
		if parent := filepath.Dir(current); parent == current {
			break
		}
	}
	name, expectedEntry := "displaykvm", "github.com/orzlee/displayKvm/desktop"
	if target == Service {
		name, expectedEntry = "displaykvmd", "github.com/orzlee/displayKvm/cmd/displaykvmd"
	}
	targetPath := filepath.Join(dir, name)
	file, err := openSource(targetPath, true)
	if err != nil {
		return err
	}
	info, statErr := file.Stat()
	if statErr != nil {
		return errors.Join(model.NewError(model.CodeIO, "读取应用程序状态失败："+name, statErr), file.Close())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || (stat.Uid != 0 && stat.Uid != uint32(m.env.UID)) || info.Mode().Perm()&0022 != 0 {
		return errors.Join(model.NewError(model.CodePermissionDenied, "应用程序所有者或权限不可信："+name, nil), file.Close())
	}
	if stat.Nlink != 1 {
		return errors.Join(model.NewError(model.CodePermissionDenied, "应用程序存在额外硬链接："+name, nil), file.Close())
	}
	if !requireBuildInfo {
		return file.Close()
	}
	// 通过已核验的文件句柄读取 Go 构建入口，防止将 CLI（cmd/displaykvm）误登记为桌面程序或服务。
	build, buildErr := buildinfo.Read(file)
	if err := errors.Join(buildErr, file.Close()); err != nil {
		return model.NewError(model.CodeInvalidConfig, "无法确认应用程序的真实Go入口："+name, err)
	}
	return validateBinaryBuildInfo(build, expectedEntry, "linux", runtime.GOARCH, name)
}

func (m *Manager) status(ctx context.Context) (Status, error) {
	status := emptyStatus()
	if err := ctx.Err(); err != nil {
		return status, err
	}
	profile, profileErr := m.Profile(ctx)
	if profileErr == nil {
		status.Profile = &profile
	} else {
		status.ProfileMessage = profileErr.Error()
	}
	var failures []error
	if profileErr != nil && !errors.Is(profileErr, os.ErrNotExist) {
		failures = append(failures, profileErr)
	}
	for _, item := range []*ItemStatus{&status.Service, &status.Desktop} {
		app, _, entryErr := m.readDesktopEntry(item.Target)
		switch {
		case errors.Is(entryErr, os.ErrNotExist):
			item.Present = boolean(false)
			item.Enabled = boolean(false)
			item.Ready = boolean(false)
			item.Message = "尚未配置此登录任务"
		case entryErr != nil:
			item.Message = entryErr.Error()
			failures = append(failures, entryErr)
		default:
			item.Present = boolean(true)
			item.Enabled = boolean(true)
			item.AppPath = app
			readyErr := m.validateLinuxApp(app, item.Target, false)
			if item.Target == Service {
				if profileErr != nil {
					readyErr = errors.Join(readyErr, profileErr)
				} else if readyErr == nil {
					readyErr = validateServiceReady(profile, controltools.Resolver{GOOS: "linux", Executable: m.arguments(Service, app)[0]})
				}
			}
			item.Ready = boolean(readyErr == nil)
			// XDG Autostart .desktop 仅声明下次桌面会话登录启动项，不维护当前进程运行态；
			// Loaded 保持 nil（未知），进程在线状态由后台 IPC 连接单独确认。
			if readyErr != nil {
				item.Message = "下次登录所需文件未就绪：" + readyErr.Error()
			} else {
				item.Message = "已登记以后登录安排；当前进程状态由后台连接单独确认"
			}
		}
	}
	return status, errors.Join(failures...)
}

func (m *Manager) change(ctx context.Context, target Target, app string, enable bool) (Result, error) {
	if err := validTarget(target); err != nil {
		return m.result(ctx, boolean(false), err)
	}
	if err := ctx.Err(); err != nil {
		return m.result(ctx, boolean(false), err)
	}
	if enable {
		normalizedApp, err := linuxAppPath(app)
		if err != nil {
			return m.result(ctx, boolean(false), err)
		}
		if err := m.validateLinuxApp(normalizedApp, target, true); err != nil {
			return m.result(ctx, boolean(false), err)
		}
		if target == Service {
			profile, err := m.Profile(ctx)
			if err == nil {
				err = validateServiceReady(profile, controltools.Resolver{GOOS: "linux", Executable: m.arguments(Service, normalizedApp)[0]})
			}
			if err != nil {
				return m.result(ctx, boolean(false), err)
			}
		}
		app = normalizedApp
	}
	lock, err := m.settingsLock(ctx)
	if err != nil {
		return m.result(ctx, boolean(false), err)
	}
	path := m.desktopPath(target)
	if err := secureDirectory(filepath.Dir(path), m.env.UID, enable, false); err != nil {
		if !enable && errors.Is(err, os.ErrNotExist) {
			return m.result(ctx, boolean(true), lock.Close())
		}
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	_, expected, err := m.readDesktopEntry(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	if err := ctx.Err(); err != nil {
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	if !enable {
		if expected == nil {
			return m.result(ctx, boolean(true), lock.Close())
		}
		saved, removeErr := removePrivateTarget(path, expected)
		return m.result(ctx, saved, errors.Join(removeErr, lock.Close()))
	}
	entryData, encodeErr := m.encodeDesktopEntry(target, app)
	if encodeErr != nil {
		return m.result(ctx, boolean(false), errors.Join(model.NewError(model.CodeInvalidRequest, "无法编码登录任务文件", encodeErr), lock.Close()))
	}
	saved, writeErr := atomicPrivate(ctx, path, entryData, m.env.UID, expected)
	return m.result(ctx, saved, errors.Join(writeErr, lock.Close()))
}
