package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"

	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// StartupBridge在页面构造时即可提供文件选择接口，但只有原生宿主启动后才绑定。
// 不导入具体页面包，避免宿主和页面互相依赖，也不在选择路径时保存或注册登录项。
type StartupBridge struct {
	mu        sync.Mutex
	appCtx    context.Context
	pick      func(context.Context, string) (string, error)
	save      func(context.Context, string) (string, error)
	pickDir   func(context.Context, string) (string, error)
	openDir   func(context.Context, string) error
	language  *i18n.Manager
	selecting bool
}

func NewStartupBridge() *StartupBridge {
	return &StartupBridge{
		openDir: openDirectoryInFileManager,
	}
}

// SetLanguage注入与Service和宿主相同的实例，不改变已经打开的原生面板。
// 下一次面板构造时再取快照，避免把界面的语言变更当成关闭或重开面板的理由。
func (b *StartupBridge) SetLanguage(language *i18n.Manager) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.language = language
}

func (b *StartupBridge) dialogCatalog() i18n.Catalog {
	b.mu.Lock()
	language := b.language
	b.mu.Unlock()
	if language == nil {
		// 未绑定语言的旧构造入口仍可报告未就绪；不创建全局或另存一份用户偏好。
		return i18n.Catalog{}
	}
	return language.Snapshot()
}

// 保留底层原因，让调用者仍可用errors.Is识别取消/退出，而显示文案来自Catalog。
type dialogError struct {
	message string
	cause   error
}

func (err *dialogError) Error() string { return err.message }
func (err *dialogError) Unwrap() error { return err.cause }

func (b *StartupBridge) dialogError(key string, values map[string]string, cause error) error {
	return &dialogError{message: b.dialogCatalog().Text(key, values), cause: cause}
}

func jsonDialogFilters(goos string) []application.FileFilter {
	filters := []application.FileFilter{
		{DisplayName: "JSON (*.json)", Pattern: "*.json"},
	}
	// Windows cfd 和 Linux GTK 忽略 AllowOtherFileTypes，需显式附带“所有文件”筛选项；
	// macOS 的 OpenPanelDelegate 会把所有 Pattern 按扩展名拼接匹配，不能追加通配项。
	switch goos {
	case "windows":
		filters = append(filters, application.FileFilter{DisplayName: "All Files (*.*)", Pattern: "*.*"})
	case "linux":
		filters = append(filters, application.FileFilter{DisplayName: "All Files (*)", Pattern: "*"})
	}
	return filters
}

// 原生选项集中表达应用拥有的文案和文件边界，便于无GUI核对；所有文字必须
// 来自同一次快照，不能在Title、Message和ButtonText之间重新取不同代际。
func openDialogOptions(catalog i18n.Catalog, kind string) application.OpenFileDialogOptions {
	return openDialogOptionsForOS(catalog, kind, runtime.GOOS)
}

func defaultConfigDialogDir() string {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return ""
	}
	dir := filepath.Join(homeDir, ".config", "displaykvm")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

func openDialogOptionsForOS(catalog i18n.Catalog, kind, goos string) application.OpenFileDialogOptions {
	options := application.OpenFileDialogOptions{
		Title:          catalog.Text("host.dialog.open."+kind+".title", nil),
		Message:        catalog.Text("host.dialog.open."+kind+".message", nil),
		ButtonText:     catalog.Text("host.dialog.open.button", nil),
		CanChooseFiles: true, AllowsOtherFileTypes: true,
	}
	if kind == "config" {
		options.Filters = jsonDialogFilters(goos)
		if dir := defaultConfigDialogDir(); dir != "" {
			options.Directory = dir
		}
	}
	return options
}

func openDirectoryDialogOptions(catalog i18n.Catalog, initialDir string) application.OpenFileDialogOptions {
	return openDirectoryDialogOptionsForOS(catalog, initialDir, runtime.GOOS)
}

func catalogTextOr(catalog i18n.Catalog, key, fallback string) string {
	text := catalog.Text(key, nil)
	if text == "" || text == key {
		return fallback
	}
	return text
}

func isNilWindow(w application.Window) bool {
	if w == nil {
		return true
	}
	v := reflect.ValueOf(w)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// dialogParentForState 仅在父窗口非空（含 typed-nil 防护）、可见且未最小化时附着原生 Sheet，
// 防止向隐藏或最小化窗口挂 Sheet 导致宿主挂死并锁死 selecting 互斥门禁。
func dialogParentForState(w application.Window) application.Window {
	if isNilWindow(w) || !w.IsVisible() || w.IsMinimised() {
		return nil
	}
	return w
}

func openDirectoryDialogOptionsForOS(catalog i18n.Catalog, initialDir, goos string) application.OpenFileDialogOptions {
	titleFallback := "Choose log directory"
	messageFallback := "Choose a directory for DisplayKVM log files."
	buttonFallback := "Choose"
	if catalog.Locale == "zh-CN" {
		titleFallback = "选择日志目录"
		messageFallback = "选择用于保存 DisplayKVM 日志文件的目录。"
		buttonFallback = "选择"
	}
	title := catalogTextOr(catalog, "host.dialog.open.log_dir.title", titleFallback)
	message := catalogTextOr(catalog, "host.dialog.open.log_dir.message", messageFallback)
	buttonText := catalogTextOr(catalog, "host.dialog.open.button", buttonFallback)
	directory := strings.TrimSpace(initialDir)
	// Windows Common File Dialog (cfd) 与部分桌面门户会在打开前校验初始目录存在性，
	// 仅在目录实际存在时预填，不存在则留空交由系统默认目录处理。
	if directory != "" {
		if info, err := os.Stat(directory); err != nil || !info.IsDir() {
			directory = ""
		}
	}
	_ = goos
	return application.OpenFileDialogOptions{
		Title:                title,
		Message:              message,
		ButtonText:           buttonText,
		Directory:            directory,
		CanChooseFiles:       false,
		CanChooseDirectories: true,
		CanCreateDirectories: true,
	}
}

func saveDialogOptions(catalog i18n.Catalog, suggestedPath string) application.SaveFileDialogOptions {
	return saveDialogOptionsForOS(catalog, suggestedPath, runtime.GOOS)
}

func saveDialogOptionsForOS(catalog i18n.Catalog, suggestedPath, goos string) application.SaveFileDialogOptions {
	directory := filepath.Dir(suggestedPath)
	filename := filepath.Base(suggestedPath)
	// 三端统一在打开前校验建议目录存在性（Windows cfd 及部分桌面门户会在打开前 os.Stat），
	// 目录不存在或非目录时回退为空，由系统采用默认目录。
	if directory != "" {
		if info, err := os.Stat(directory); err != nil || !info.IsDir() {
			directory = ""
		}
	}
	title := catalog.Text("host.dialog.save.title", nil)
	message := catalog.Text("host.dialog.save.message", nil)
	if strings.HasPrefix(strings.ToLower(filename), "displaykvm-diagnostics") {
		title = catalogTextOr(catalog, "host.dialog.save_diagnostics.title", title)
		message = catalogTextOr(catalog, "host.dialog.save_diagnostics.message", message)
	}
	return application.SaveFileDialogOptions{
		Title:      title,
		Message:    message,
		ButtonText: catalog.Text("host.dialog.save.button", nil),
		Directory:  directory, Filename: filename,
		Filters:              jsonDialogFilters(goos),
		CanCreateDirectories: true, AllowOtherFileTypes: true,
	}
}

// Windows 下 Wails v3.1.0 封装的 cfd 在用户点取消时返回内部哨兵错误 "cancelled by user"，
// 而 macOS/Linux 返回 ("", nil)。统一转换为 ("", nil)，使上层保持一致的 canceled=true 语义。
func normalizeNativeSelection(goos, path string, err error) (string, error) {
	if goos == "windows" && err != nil && err.Error() == "cancelled by user" {
		return "", nil //nolint:nilerr // Windows 下 Wails 取消哨兵错误按契约归一化为 nil，与 macOS/Linux 保持一致
	}
	return path, err
}

func (b *StartupBridge) bind(ctx context.Context, pick, save func(context.Context, string) (string, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.appCtx, b.pick, b.save = ctx, pick, save
}

func (b *StartupBridge) bindDirectory(ctx context.Context, pickDir func(context.Context, string) (string, error), openDir func(context.Context, string) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx != nil {
		b.appCtx = ctx
	}
	b.pickDir = pickDir
	if openDir != nil {
		b.openDir = openDir
	}
}

func (b *StartupBridge) bindNative(ctx context.Context, native *application.App, window application.Window) {
	b.bind(ctx, func(pickCtx context.Context, kind string) (string, error) {
		var dialog *application.OpenFileDialogStruct
		var prepareErr error
		application.InvokeSync(func() {
			if prepareErr = ctx.Err(); prepareErr != nil {
				return
			}
			if prepareErr = pickCtx.Err(); prepareErr != nil {
				return
			}
			options := openDialogOptions(b.dialogCatalog(), kind)
			options.Window = dialogParentForState(window)
			dialog = native.Dialog.OpenFileWithOptions(&options)
		})
		if prepareErr != nil {
			return "", prepareErr
		}
		// v3.1.0在三端均于Prompt内部把原生show派发至UI主线程，再等待选择结果。
		// 此处必须留在请求协程，不能在主线程阻塞结果回调。
		path, err := dialog.PromptForSingleSelection()
		return normalizeNativeSelection(runtime.GOOS, path, err)
	}, func(saveCtx context.Context, suggestedPath string) (string, error) {
		var dialog *application.SaveFileDialogStruct
		var prepareErr error
		application.InvokeSync(func() {
			if prepareErr = ctx.Err(); prepareErr != nil {
				return
			}
			if prepareErr = saveCtx.Err(); prepareErr != nil {
				return
			}
			// 建议路径只用于初始化目录和文件名；选择目标本身不创建或覆盖配置，
			// 实际写入及冲突校验仍由页面调用完整配置存储完成。
			options := saveDialogOptions(b.dialogCatalog(), suggestedPath)
			options.Window = dialogParentForState(window)
			dialog = native.Dialog.SaveFileWithOptions(&options)
		})
		if prepareErr != nil {
			return "", prepareErr
		}
		// 与打开对话框相同，v3.1.0在Prompt内部派发show并等待异步结果；
		// 只能在请求协程等待，避免阻塞主线程上的原生关闭回调。
		path, err := dialog.PromptForSingleSelection()
		return normalizeNativeSelection(runtime.GOOS, path, err)
	})
	b.bindDirectory(ctx, func(pickCtx context.Context, initialDir string) (string, error) {
		var dialog *application.OpenFileDialogStruct
		var prepareErr error
		application.InvokeSync(func() {
			if prepareErr = ctx.Err(); prepareErr != nil {
				return
			}
			if prepareErr = pickCtx.Err(); prepareErr != nil {
				return
			}
			options := openDirectoryDialogOptions(b.dialogCatalog(), initialDir)
			options.Window = dialogParentForState(window)
			dialog = native.Dialog.OpenFileWithOptions(&options)
		})
		if prepareErr != nil {
			return "", prepareErr
		}
		path, err := dialog.PromptForSingleSelection()
		return normalizeNativeSelection(runtime.GOOS, path, err)
	}, openDirectoryInFileManager)
}

// PickFile返回canceled=true仅表示用户关闭选择器；宿主未就绪、退出、请求取消和
// 原生选择失败均返回错误，防止页面把真实错误当成保留草稿的普通取消。
func (b *StartupBridge) PickFile(ctx context.Context, kind string) (string, bool, error) {
	switch kind {
	case "config", "tool":
	default:
		return "", false, b.dialogError("host.dialog.error.kind", map[string]string{"kind": kind}, nil)
	}
	return b.selectFile(ctx, kind, dialogKindPickFile)
}

// SaveFile仅选择完整配置的保存目标；第二参必须是建议的绝对文件路径。
// canceled=true只表示用户关闭原生窗口，真实写入由完整配置存储另行处理。
func (b *StartupBridge) SaveFile(ctx context.Context, suggestedPath string) (path string, canceled bool, err error) {
	if !filepath.IsAbs(suggestedPath) {
		return "", false, b.dialogError("host.dialog.error.absolute_path", map[string]string{"path": suggestedPath}, nil)
	}
	return b.selectFile(ctx, suggestedPath, dialogKindSaveFile)
}

// PickDirectory 打开跨平台原生目录选择器；仅返回用户所选目录，不修改配置或创建目录。
func (b *StartupBridge) PickDirectory(ctx context.Context, initialDir string) (string, bool, error) {
	if strings.ContainsAny(initialDir, "\x00\r\n") {
		return "", false, b.dialogError("host.dialog.error.absolute_path", map[string]string{"path": initialDir}, nil)
	}
	return b.selectFile(ctx, initialDir, dialogKindPickDirectory)
}

// OpenDirectory 使用当前操作系统的系统文件管理器打开指定已存在目录。
// 拒绝相对路径、控制字符、非目录与符号链接目标，避免重定向到非预期位置。
func (b *StartupBridge) OpenDirectory(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return b.dialogError("host.dialog.error.canceled", nil, err)
	}
	cleaned := strings.TrimSpace(dir)
	if cleaned == "" || !filepath.IsAbs(cleaned) || strings.ContainsAny(cleaned, "\x00\r\n") {
		return b.dialogError("host.dialog.error.absolute_path", map[string]string{"path": dir}, nil)
	}
	cleaned = filepath.Clean(cleaned)
	info, err := os.Lstat(cleaned)
	if err != nil {
		slog.Warn("打开系统目录前读取目标状态失败", "dir", cleaned, "error", err)
		return fmt.Errorf("无法访问目录 %q：%w", cleaned, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		slog.Warn("拒绝打开非普通目录目标", "dir", cleaned)
		return fmt.Errorf("目标路径 %q 不是普通目录", cleaned)
	}
	b.mu.Lock()
	opener := b.openDir
	b.mu.Unlock()
	if opener == nil {
		opener = openDirectoryInFileManager
	}
	if err := opener(ctx, cleaned); err != nil {
		slog.Warn("调用系统文件管理器打开目录失败", "dir", cleaned, "error", err)
		return err
	}
	slog.Debug("已请求系统文件管理器打开目录", "dir", cleaned)
	return nil
}

func openDirectoryCommandForOS(goos, dir string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "open", []string{dir}, nil
	case "windows":
		return "explorer.exe", []string{dir}, nil
	case "linux":
		return "xdg-open", []string{dir}, nil
	default:
		return "", nil, fmt.Errorf("当前平台 %s 暂不支持打开系统文件管理器", goos)
	}
}

func openDirectoryInFileManager(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	bin, args, err := openDirectoryCommandForOS(runtime.GOOS, dir)
	if err != nil {
		return err
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("未找到系统文件管理器命令 %s：%w", bin, err)
	}
	// 入口已校验 ctx.Err()，实际拉起时脱离请求上下文，避免 HTTP Handler 结束后取消
	// r.Context() 将刚启动的系统文件管理器子进程强杀；同时保留异步 Wait 回收子进程，
	// 防止 Windows explorer.exe 非零退出码或 Linux xdg-open 阻塞请求。
	cmd := exec.Command(resolved, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动系统文件管理器失败：%w", err)
	}
	go func() {
		if waitErr := cmd.Wait(); waitErr != nil {
			slog.Debug("系统文件管理器进程退出返回非零状态", "command", bin, "dir", dir, "error", waitErr)
		}
	}()
	return nil
}

type dialogKind int

const (
	dialogKindPickFile dialogKind = iota
	dialogKindSaveFile
	dialogKindPickDirectory
)

func (k dialogKind) String() string {
	switch k {
	case dialogKindSaveFile:
		return "save_file"
	case dialogKindPickDirectory:
		return "pick_directory"
	default:
		return "pick_file"
	}
}

// 打开、保存与目录选择共用宿主上下文与占用状态。请求取消不会关闭原生窗口，因此
// 必须由同一个等待流程管理占用，避免跨类型重试时叠加对话框。
func (b *StartupBridge) selectFile(ctx context.Context, argument string, kind dialogKind) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, b.dialogError("host.dialog.error.canceled", nil, err)
	}
	b.mu.Lock()
	var choose func(context.Context, string) (string, error)
	switch kind {
	case dialogKindSaveFile:
		choose = b.save
	case dialogKindPickDirectory:
		choose = b.pickDir
	default:
		choose = b.pick
	}
	if choose == nil || b.appCtx == nil {
		b.mu.Unlock()
		return "", false, b.dialogError("host.dialog.error.not_ready", nil, nil)
	}
	appCtx := b.appCtx
	if err := appCtx.Err(); err != nil {
		b.mu.Unlock()
		return "", false, b.dialogError("host.dialog.error.exited", map[string]string{"reason": err.Error()}, err)
	}
	if b.selecting {
		b.mu.Unlock()
		return "", false, b.dialogError("host.dialog.error.busy", nil, nil)
	}
	b.selecting = true
	b.mu.Unlock()

	slog.Debug("打开原生文件或目录选择对话框", "kind", kind.String())
	type selection struct {
		path string
		err  error
	}
	result := make(chan selection, 1)
	go func() {
		var path string
		err := ctx.Err()
		if err == nil {
			err = appCtx.Err()
		}
		if err == nil {
			path, err = choose(ctx, argument)
		}
		// 请求取消并不代表原生窗口已经关闭。占用必须保留到原生调用返回，
		// 否则重试会叠加多个对话框；缓冲结果允许已取消的请求安全离开。
		b.mu.Lock()
		b.selecting = false
		b.mu.Unlock()
		result <- selection{path, err}
	}()
	select {
	case <-ctx.Done():
		slog.Debug("原生对话框等待随请求上下文取消", "kind", kind.String(), "error", ctx.Err())
		return "", false, b.dialogError("host.dialog.error.canceled", nil, ctx.Err())
	case <-appCtx.Done():
		slog.Debug("原生对话框等待随宿主退出中止", "kind", kind.String(), "error", appCtx.Err())
		return "", false, b.dialogError("host.dialog.error.exited", map[string]string{"reason": appCtx.Err().Error()}, appCtx.Err())
	case selected := <-result:
		if err := ctx.Err(); err != nil {
			slog.Debug("原生对话框返回时请求上下文已取消", "kind", kind.String(), "error", err)
			return "", false, b.dialogError("host.dialog.error.canceled", nil, err)
		}
		if err := appCtx.Err(); err != nil {
			slog.Debug("原生对话框返回时宿主已退出", "kind", kind.String(), "error", err)
			return "", false, b.dialogError("host.dialog.error.exited", map[string]string{"reason": err.Error()}, err)
		}
		var localized *dialogError
		if selected.err != nil {
			slog.Warn("原生选择对话框执行失败", "kind", kind.String(), "error", selected.err)
			if !errors.As(selected.err, &localized) {
				return selected.path, false, b.dialogError("host.dialog.error.native", map[string]string{"reason": selected.err.Error()}, selected.err)
			}
			return selected.path, false, selected.err
		}
		canceled := selected.path == ""
		slog.Debug("原生选择对话框已关闭", "kind", kind.String(), "canceled", canceled)
		return selected.path, canceled, nil
	}
}

// ApplicationPath仅定位当前可执行文件所属的应用包，不安装或复制任何文件。
// 开发态没有.app结构时保留实际可执行路径，允许离线编辑；是否可用于持久
// 登录启动仍由核心在启用时校验，不能因构建目录不稳定而阻止整个GUI打开。
func ApplicationPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("读取当前桌面程序路径失败：%w", err)
	}
	return applicationPath(executable), nil
}

func applicationPath(executable string) string {
	macOS := filepath.Dir(executable)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) == "MacOS" && filepath.Base(contents) == "Contents" && filepath.Ext(bundle) == ".app" {
		return bundle
	}
	return executable
}
