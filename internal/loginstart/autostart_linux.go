//go:build linux

package loginstart

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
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

func encodeDesktopString(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func decodeDesktopString(raw string) (string, error) {
	var builder strings.Builder
	builder.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			builder.WriteByte(raw[i])
			continue
		}
		if i+1 >= len(raw) {
			return "", fmt.Errorf("desktop 值存在未闭合转义")
		}
		i++
		switch raw[i] {
		case '\\':
			builder.WriteByte('\\')
		case 's':
			builder.WriteByte(' ')
		case 'n':
			builder.WriteByte('\n')
		case 't':
			builder.WriteByte('\t')
		case 'r':
			builder.WriteByte('\r')
		default:
			return "", fmt.Errorf("desktop 值包含未知转义 \\%c", raw[i])
		}
	}
	return builder.String(), nil
}

// XDG Desktop Entry 规范要求 Exec 中字面量 % 转义为 %%；含空格或保留字符的参数
// 需用双引号包裹，并在双引号内转义 "、`、$、\，最后整体再做 desktop 字符串层转义。
func encodeDesktopExecArg(arg string) string {
	escapedPercent := strings.ReplaceAll(arg, "%", "%%")
	needsQuote := escapedPercent == "" || strings.ContainsAny(escapedPercent, " \t\"'\\><~|&;$*?#()=")
	if !needsQuote {
		return escapedPercent
	}
	var builder strings.Builder
	builder.Grow(len(escapedPercent) + 2)
	builder.WriteByte('"')
	for i := 0; i < len(escapedPercent); i++ {
		switch escapedPercent[i] {
		case '"', '`', '$', '\\':
			builder.WriteByte('\\')
		}
		builder.WriteByte(escapedPercent[i])
	}
	builder.WriteByte('"')
	return builder.String()
}

func encodeDesktopExec(args []string) string {
	encoded := make([]string, len(args))
	for i, arg := range args {
		encoded[i] = encodeDesktopExecArg(arg)
	}
	return strings.Join(encoded, " ")
}

func decodeDesktopExec(value string) ([]string, error) {
	var args []string
	i := 0
	for i < len(value) {
		for i < len(value) && (value[i] == ' ' || value[i] == '\t') {
			i++
		}
		if i >= len(value) {
			break
		}
		var token strings.Builder
		if value[i] == '"' {
			i++
			closed := false
			for i < len(value) {
				ch := value[i]
				if ch == '"' {
					i++
					closed = true
					break
				}
				if ch == '\\' {
					if i+1 >= len(value) {
						return nil, fmt.Errorf("Exec 引号内存在未闭合转义")
					}
					i++
					switch value[i] {
					case '"', '`', '$', '\\':
						token.WriteByte(value[i])
					default:
						return nil, fmt.Errorf("Exec 引号内存在非法转义 \\%c", value[i])
					}
					i++
					continue
				}
				if ch == '%' {
					if i+1 >= len(value) || value[i+1] != '%' {
						return nil, fmt.Errorf("Exec 包含未转义字段码")
					}
					token.WriteByte('%')
					i += 2
					continue
				}
				token.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("Exec 存在未闭合双引号")
			}
			if i < len(value) && value[i] != ' ' && value[i] != '\t' {
				return nil, fmt.Errorf("Exec 引号后缺少分隔空格")
			}
		} else {
			for i < len(value) && value[i] != ' ' && value[i] != '\t' {
				ch := value[i]
				if strings.IndexByte("\"'\\><~|&;$*?#()=", ch) >= 0 {
					return nil, fmt.Errorf("Exec 未加引号参数包含保留字符 %q", ch)
				}
				if ch == '%' {
					if i+1 >= len(value) || value[i+1] != '%' {
						return nil, fmt.Errorf("Exec 包含未转义字段码")
					}
					token.WriteByte('%')
					i += 2
					continue
				}
				token.WriteByte(ch)
				i++
			}
		}
		args = append(args, token.String())
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("Exec 不能为空")
	}
	return args, nil
}

func (m *Manager) encodeDesktopEntry(target Target, app string) []byte {
	lines := []string{
		"[Desktop Entry]",
		"Type=Application",
		"Version=1.0",
		"Name=" + encodeDesktopString(desktopEntryName(target)),
		"Exec=" + encodeDesktopString(encodeDesktopExec(m.arguments(target, app))),
		"Terminal=false",
		"X-DisplayKVM-LoginStart=" + desktopMarker,
		"X-DisplayKVM-Target=" + string(target),
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// 严格解析 .desktop 文件的 [Desktop Entry] 键值对：未知键、重复键、额外分组或
// 篡改的归属标记/参数均判为非本功能拥有，启用和禁用都必须保留原文件而非误覆盖或误删。
func parseDesktopEntry(data []byte) (map[string]string, error) {
	if strings.ContainsAny(string(data), "\x00\r") {
		return nil, fmt.Errorf("desktop 文件包含非法控制字符")
	}
	text := strings.TrimSuffix(string(data), "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || lines[0] != "[Desktop Entry]" {
		return nil, fmt.Errorf("desktop 文件缺少 [Desktop Entry] 节头")
	}
	values := make(map[string]string)
	for _, line := range lines[1:] {
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			return nil, fmt.Errorf("desktop 文件包含额外分组、注释或空行")
		}
		key, rawValue, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return nil, fmt.Errorf("desktop 键值对格式无效")
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("desktop 文件存在重复键 %s", key)
		}
		decoded, err := decodeDesktopString(rawValue)
		if err != nil {
			return nil, err
		}
		values[key] = decoded
	}
	return values, nil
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
	values, err := parseDesktopEntry(data)
	if err != nil || len(values) != 7 ||
		values["Type"] != "Application" ||
		values["Version"] != "1.0" ||
		values["Name"] != desktopEntryName(target) ||
		values["Terminal"] != "false" ||
		values["X-DisplayKVM-LoginStart"] != desktopMarker ||
		values["X-DisplayKVM-Target"] != string(target) {
		return "", nil, model.NewError(model.CodePermissionDenied, "同名登录任务不属于本功能，拒绝覆盖或删除", err)
	}
	args, err := decodeDesktopExec(values["Exec"])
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
	if !requireBuildInfo {
		return file.Close()
	}
	if stat.Nlink != 1 {
		return errors.Join(model.NewError(model.CodePermissionDenied, "应用程序存在额外硬链接："+name, nil), file.Close())
	}
	// 通过已核验的文件句柄读取 Go 构建入口，防止将 CLI（cmd/displaykvm）误登记为桌面程序或服务。
	build, buildErr := buildinfo.Read(file)
	if err := errors.Join(buildErr, file.Close()); err != nil {
		return model.NewError(model.CodeInvalidConfig, "无法确认应用程序的真实Go入口："+name, err)
	}
	if build.Path != expectedEntry {
		return model.NewError(model.CodeInvalidConfig, fmt.Sprintf("应用程序%s入口不匹配：实际%s，预期%s", name, build.Path, expectedEntry), nil)
	}
	var goos, goarch string
	for _, setting := range build.Settings {
		switch setting.Key {
		case "GOOS":
			goos = setting.Value
		case "GOARCH":
			goarch = setting.Value
		}
	}
	if (goos != "" && goos != "linux") || (goarch != "" && goarch != runtime.GOARCH) {
		return model.NewError(model.CodeInvalidConfig, fmt.Sprintf("应用程序%s构建平台不匹配：%s/%s", name, goos, goarch), nil)
	}
	return nil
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

func (m *Manager) saveProfile(ctx context.Context, profile ServiceProfile) (Result, error) {
	if err := ctx.Err(); err != nil {
		return m.result(ctx, boolean(false), err)
	}
	if _, err := loadProfileDocument(profile); err != nil {
		return m.result(ctx, boolean(false), err)
	}
	lock, err := m.settingsLock()
	if err != nil {
		return m.result(ctx, boolean(false), err)
	}
	var expected os.FileInfo
	data, info, err := readPrivate(m.profilePath(), m.env.UID)
	if err == nil {
		_, err = decodeProfile(data)
		expected = info
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	encoded, err := json.Marshal(profile)
	if err != nil {
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	if err := ctx.Err(); err != nil {
		return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
	}
	saved, writeErr := atomicPrivate(m.profilePath(), append(encoded, '\n'), m.env.UID, expected)
	return m.result(ctx, saved, errors.Join(writeErr, lock.Close()))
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
	lock, err := m.settingsLock()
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
		if err := sameDestination(path, expected); err != nil {
			return m.result(ctx, boolean(false), errors.Join(err, lock.Close()))
		}
		if err := os.Remove(path); err != nil {
			return m.result(ctx, boolean(false), errors.Join(model.NewError(model.CodeIO, "删除本功能登录任务失败", err), lock.Close()))
		}
		_, checkErr := os.Lstat(path)
		if !errors.Is(checkErr, os.ErrNotExist) {
			return m.result(ctx, nil, errors.Join(model.NewError(model.CodeIO, "任务已删除，但目标读回无法确认", checkErr), lock.Close()))
		}
		return m.result(ctx, boolean(true), lock.Close())
	}
	saved, writeErr := atomicPrivate(path, m.encodeDesktopEntry(target, app), m.env.UID, expected)
	return m.result(ctx, saved, errors.Join(writeErr, lock.Close()))
}
