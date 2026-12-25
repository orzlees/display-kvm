package host

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/orzlee/displayKvm/desktop/i18n"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestStartupBridgeRejectsUnknownFieldAndUnboundHost(t *testing.T) {
	bridge := NewStartupBridge()
	for _, kind := range []string{"", "unknown", "config", "tool", "rules", "schedules"} {
		if _, canceled, err := bridge.PickFile(context.Background(), kind); err == nil || canceled {
			t.Fatalf("未知字段或未绑定宿主必须明确报错：kind=%q canceled=%v err=%v", kind, canceled, err)
		}
	}
	bridge.bind(context.Background(), func(context.Context, string) (string, error) {
		t.Error("未知字段不能进入原生选择器")
		return "", errors.New("未知字段进入了原生选择器")
	}, nil)
	if _, _, err := bridge.PickFile(context.Background(), "unknown"); err == nil {
		t.Fatal("已绑定宿主也必须拒绝未知字段")
	}
}

func TestStartupBridgeSelectionCancellationAndFailure(t *testing.T) {
	failure := errors.New("原生选择器失败")
	for _, tt := range []struct {
		name string
		path string
		err  error
	}{
		{name: "selected", path: "/Users/test/config with spaces.json"},
		{name: "canceled"},
		{name: "failed", err: failure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bridge := NewStartupBridge()
			bridge.bind(context.Background(), func(context.Context, string) (string, error) { return tt.path, tt.err }, nil)
			path, canceled, err := bridge.PickFile(context.Background(), "config")
			if path != tt.path || canceled != (tt.path == "" && tt.err == nil) || !errors.Is(err, tt.err) {
				t.Fatalf("选择结果错误：path=%q canceled=%v err=%v", path, canceled, err)
			}
		})
	}
}

func TestStartupBridgeCanceledRequestAndShutdownDoNotOpenDialog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bridge := NewStartupBridge()
	bridge.bind(context.Background(), func(context.Context, string) (string, error) {
		t.Error("已取消请求不能打开对话框")
		return "", nil
	}, nil)
	if _, _, err := bridge.PickFile(ctx, "config"); !errors.Is(err, context.Canceled) {
		t.Fatalf("必须保留请求取消原因：%v", err)
	}
	bridge.bind(ctx, func(context.Context, string) (string, error) {
		t.Error("退出后不能打开对话框")
		return "", nil
	}, nil)
	if _, canceled, err := bridge.PickFile(context.Background(), "tool"); err == nil || canceled {
		t.Fatalf("宿主退出必须是错误，不能伪装成用户取消：canceled=%v err=%v", canceled, err)
	}
}

func TestStartupBridgePendingDialogRejectsDuplicateAndHonorsRequestCancellation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	bridge := NewStartupBridge()
	bridge.bind(context.Background(), func(context.Context, string) (string, error) {
		close(entered)
		<-release
		return "/config.json", nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, _, err := bridge.PickFile(ctx, "config"); result <- err }()
	<-entered
	if _, _, err := bridge.PickFile(context.Background(), "config"); err == nil {
		t.Fatal("已有原生对话框时不能再打开一个")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("等待中的请求应能取消：%v", err)
	}
	if _, _, err := bridge.PickFile(context.Background(), "config"); err == nil {
		t.Fatal("请求取消后，原生对话框关闭前仍不能重复打开")
	}
}

func TestApplicationPathUsesBundleAndPreservesDevelopmentCandidate(t *testing.T) {
	root := t.TempDir()
	applicationBundle := filepath.Join(root, "Applications", "DisplayKvm.app")
	userBundle := filepath.Join(root, "Users", "test", "Applications", "Display Kvm.app")
	buildBundle := filepath.Join(root, "workspace", "build", "DisplayKvm.app")
	developmentExecutable := filepath.Join(root, "workspace", "desktop", "DisplayKVM")
	nonBundleExecutable := filepath.Join(root, "workspace", "not-an-app", "Contents", "MacOS", "DisplayKVM")
	for _, tt := range []struct{ executable, want string }{
		{filepath.Join(applicationBundle, "Contents", "MacOS", "DisplayKVM"), applicationBundle},
		{filepath.Join(userBundle, "Contents", "MacOS", "DisplayKVM"), userBundle},
		{filepath.Join(buildBundle, "Contents", "MacOS", "DisplayKVM"), buildBundle},
		{developmentExecutable, developmentExecutable},
		{nonBundleExecutable, nonBundleExecutable},
	} {
		if got := applicationPath(tt.executable); got != tt.want {
			t.Errorf("包路径错误：%q => %q，期望%q", tt.executable, got, tt.want)
		}
	}
}

func TestUnifiedSettingsSaveFileSelectionCancellationAndFailure(t *testing.T) {
	failure := errors.New("原生保存对话框失败")
	root := t.TempDir()
	// 保存桥先按宿主规则校验建议路径；使用本机绝对路径才能覆盖后续取消、错误和占用释放。
	suggested := filepath.Join(root, "Display KVM", "settings.json")
	for _, tt := range []struct {
		name string
		path string
		err  error
	}{
		{name: "selected", path: filepath.Join(root, "another config.json")},
		{name: "canceled"},
		{name: "failed", err: failure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bridge := NewStartupBridge()
			calls := 0
			bridge.bind(context.Background(), nil, func(_ context.Context, path string) (string, error) {
				if path != suggested {
					t.Errorf("建议绝对路径必须原样传入：%q", path)
				}
				calls++
				if calls == 1 {
					return tt.path, tt.err
				}
				return suggested, nil
			})
			path, canceled, err := bridge.SaveFile(context.Background(), suggested)
			if path != tt.path || canceled != (tt.path == "" && tt.err == nil) || !errors.Is(err, tt.err) {
				t.Fatalf("保存选择结果错误：path=%q canceled=%v err=%v", path, canceled, err)
			}
			if path, canceled, err = bridge.SaveFile(context.Background(), suggested); err != nil || canceled || path != suggested {
				t.Fatalf("选择、取消或错误返回后必须释放占用：path=%q canceled=%v err=%v", path, canceled, err)
			}
		})
	}
}

func TestUnifiedSettingsSaveFileRejectsInvalidSuggestionAndUnboundHost(t *testing.T) {
	bridge := NewStartupBridge()
	if _, canceled, err := bridge.SaveFile(context.Background(), filepath.Join(t.TempDir(), "settings.json")); err == nil || canceled {
		t.Fatalf("未绑定宿主必须报错：canceled=%v err=%v", canceled, err)
	}
	bridge.bind(context.Background(), nil, func(context.Context, string) (string, error) {
		t.Error("非绝对建议路径不能打开保存对话框")
		return "", nil
	})
	for _, path := range []string{"", "settings.json", "../settings.json"} {
		if _, canceled, err := bridge.SaveFile(context.Background(), path); err == nil || canceled {
			t.Fatalf("建议路径必须是绝对路径：path=%q canceled=%v err=%v", path, canceled, err)
		}
	}
}

func TestUnifiedSettingsSaveFileCanceledRequestAndShutdownDoNotOpenDialog(t *testing.T) {
	suggested := filepath.Join(t.TempDir(), "settings.json")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bridge := NewStartupBridge()
	save := func(context.Context, string) (string, error) {
		t.Error("已取消请求或已退出宿主不能打开保存对话框")
		return "", nil
	}
	bridge.bind(context.Background(), nil, save)
	if _, canceled, err := bridge.SaveFile(ctx, suggested); !errors.Is(err, context.Canceled) || canceled {
		t.Fatalf("请求取消必须保留错误原因：canceled=%v err=%v", canceled, err)
	}
	bridge.bind(ctx, nil, save)
	if _, canceled, err := bridge.SaveFile(context.Background(), suggested); !errors.Is(err, context.Canceled) || canceled {
		t.Fatalf("宿主退出不能伪装成用户取消：canceled=%v err=%v", canceled, err)
	}
}

func TestUnifiedSettingsOpenAndSaveShareDialogGate(t *testing.T) {
	for _, firstSave := range []bool{false, true} {
		name := "open_blocks_save"
		if firstSave {
			name = "save_blocks_open"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			suggested := filepath.Join(root, "settings.json")
			firstPath := filepath.Join(root, "first.json")
			secondPath := filepath.Join(root, "second.json")
			entered, release := make(chan struct{}), make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			bridge := NewStartupBridge()
			blocked := func(context.Context, string) (string, error) {
				close(entered)
				<-release
				return firstPath, nil
			}
			immediate := func(context.Context, string) (string, error) { return secondPath, nil }
			first := func() (string, bool, error) { return bridge.PickFile(context.Background(), "config") }
			second := func() (string, bool, error) { return bridge.SaveFile(context.Background(), suggested) }
			if firstSave {
				bridge.bind(context.Background(), immediate, blocked)
				first, second = second, first
			} else {
				bridge.bind(context.Background(), blocked, immediate)
			}
			result := make(chan error, 1)
			go func() {
				_, _, err := first()
				result <- err
			}()
			<-entered
			if _, canceled, err := second(); err == nil || canceled {
				t.Fatalf("另一类对话框也必须受同一占用门禁限制：canceled=%v err=%v", canceled, err)
			}
			close(release)
			if err := <-result; err != nil {
				t.Fatalf("首次原生选择失败：%v", err)
			}
			if path, canceled, err := second(); err != nil || canceled || path != secondPath {
				t.Fatalf("原生选择返回后另一类对话框必须可用：path=%q canceled=%v err=%v", path, canceled, err)
			}
		})
	}
}

func TestUnifiedSettingsCanceledSaveKeepsGateUntilNativeReturns(t *testing.T) {
	suggested := filepath.Join(t.TempDir(), "settings.json")
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	bridge := NewStartupBridge()
	bridge.bind(context.Background(), func(context.Context, string) (string, error) {
		t.Error("原生保存窗口未关闭时不能打开文件选择窗口")
		return "", nil
	}, func(context.Context, string) (string, error) {
		close(entered)
		<-release
		return suggested, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, _, err := bridge.SaveFile(ctx, suggested); result <- err }()
	<-entered
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("保存等待应能响应请求取消：%v", err)
	}
	if _, canceled, err := bridge.PickFile(context.Background(), "config"); err == nil || canceled {
		t.Fatalf("请求离开不能提前释放原生窗口占用：canceled=%v err=%v", canceled, err)
	}
}

func TestUnifiedSettingsMainConnectsStoreAndBothDialogs(t *testing.T) {
	// 宿主包测试不启动main中的原生应用；检查实际入口的语法树，确保页面
	// 获得同一个完整配置存储和两个对话能力，避免仅验证桥后遗漏产品接线。
	source, err := parser.ParseFile(token.NewFileSet(), "../../main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	isSelector := func(expr ast.Expr, object, name string) bool {
		selector, ok := expr.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != name {
			return false
		}
		identifier, ok := selector.X.(*ast.Ident)
		return ok && identifier.Name == object
	}
	storeName := ""
	ast.Inspect(source, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok || len(assignment.Rhs) != 1 || len(assignment.Lhs) == 0 {
			return true
		}
		call, ok := assignment.Rhs[0].(*ast.CallExpr)
		if ok && isSelector(call.Fun, "settings", "NewStore") {
			if identifier, ok := assignment.Lhs[0].(*ast.Ident); ok {
				storeName = identifier.Name
			}
		}
		return true
	})
	backendConnected, dialogsConnected := false, false
	ast.Inspect(source, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if isSelector(call.Fun, "startup", "NewBackend") && len(call.Args) == 3 {
			if identifier, ok := call.Args[1].(*ast.Ident); ok {
				backendConnected = storeName != "" && identifier.Name == storeName
			}
		}
		if isSelector(call.Fun, "api", "NewServer") && len(call.Args) == 1 {
			if options, ok := call.Args[0].(*ast.CompositeLit); ok && isSelector(options.Type, "api", "Options") {
				settingsSet, dialogsSet := false, false
				for _, element := range options.Elts {
					field, ok := element.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, ok := field.Key.(*ast.Ident)
					if !ok {
						continue
					}
					switch key.Name {
					case "Settings":
						if ident, ok := field.Value.(*ast.Ident); ok && ident.Name != "" {
							settingsSet = true
						}
					case "Dialogs":
						if ident, ok := field.Value.(*ast.Ident); ok && ident.Name == "bridge" {
							dialogsSet = true
						}
					}
				}
				dialogsConnected = settingsSet && dialogsSet
			}
		}
		return true
	})
	if !backendConnected || !dialogsConnected {
		t.Fatalf("主入口必须使用完整文档存储及打开/保存双对话接线：backend=%v dialogs=%v", backendConnected, dialogsConnected)
	}
}

func TestCrossPlatformDialogFiltersAndWindowsDirectoryFallback(t *testing.T) {
	language, err := i18n.New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog := language.Snapshot()

	for _, goos := range []string{"darwin", "linux", "windows"} {
		openConfig := openDialogOptionsForOS(catalog, "config", goos)
		if len(openConfig.Filters) == 0 || openConfig.Filters[0].Pattern != "*.json" {
			t.Fatalf("%s 打开配置面板必须包含 *.json 过滤器：%+v", goos, openConfig.Filters)
		}
		openTool := openDialogOptionsForOS(catalog, "tool", goos)
		if len(openTool.Filters) != 0 {
			t.Fatalf("%s 打开控制程序面板不应限制 *.json：%+v", goos, openTool.Filters)
		}
	}

	root := t.TempDir()
	existingDir := filepath.Join(root, "existing")
	if err := os.Mkdir(existingDir, 0700); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(root, "does-not-exist")

	winExisting := saveDialogOptionsForOS(catalog, filepath.Join(existingDir, "settings.json"), "windows")
	if winExisting.Directory != existingDir || winExisting.Filename != "settings.json" {
		t.Fatalf("Windows 已存在目录必须保留：%+v", winExisting)
	}
	if len(winExisting.Filters) < 2 || winExisting.Filters[0].Pattern != "*.json" || winExisting.Filters[1].Pattern != "*.*" {
		t.Fatalf("Windows 保存面板过滤器不符合预期：%+v", winExisting.Filters)
	}

	winMissing := saveDialogOptionsForOS(catalog, filepath.Join(missingDir, "settings.json"), "windows")
	if winMissing.Directory != "" || winMissing.Filename != "settings.json" {
		t.Fatalf("Windows 不存在的建议目录必须回退为空目录：%+v", winMissing)
	}

	darwinMissing := saveDialogOptionsForOS(catalog, filepath.Join(missingDir, "settings.json"), "darwin")
	if darwinMissing.Directory != "" || len(darwinMissing.Filters) != 1 || darwinMissing.Filters[0].Pattern != "*.json" {
		t.Fatalf("macOS 保存面板选项不符合预期：%+v", darwinMissing)
	}
	darwinExisting := saveDialogOptionsForOS(catalog, filepath.Join(existingDir, "settings.json"), "darwin")
	if darwinExisting.Directory != existingDir {
		t.Fatalf("macOS 已存在目录必须保留：%+v", darwinExisting)
	}

	linuxMissing := saveDialogOptionsForOS(catalog, filepath.Join(missingDir, "settings.json"), "linux")
	if linuxMissing.Directory != "" || len(linuxMissing.Filters) < 1 || linuxMissing.Filters[0].Pattern != "*.json" {
		t.Fatalf("Linux 保存面板选项不符合预期：%+v", linuxMissing)
	}
	linuxExisting := saveDialogOptionsForOS(catalog, filepath.Join(existingDir, "settings.json"), "linux")
	if linuxExisting.Directory != existingDir {
		t.Fatalf("Linux 已存在目录必须保留：%+v", linuxExisting)
	}
}

func TestNormalizeNativeSelectionHandlesWindowsCancel(t *testing.T) {
	cancelErr := errors.New("cancelled by user")
	if path, err := normalizeNativeSelection("windows", "", cancelErr); path != "" || err != nil {
		t.Fatalf("Windows 用户取消必须归一化为空路径且无错误：path=%q err=%v", path, err)
	}
	otherErr := errors.New("COM initialization failed")
	if _, err := normalizeNativeSelection("windows", "", otherErr); !errors.Is(err, otherErr) {
		t.Fatalf("Windows 真实错误不能被误判为取消：%v", err)
	}
	if _, err := normalizeNativeSelection("darwin", "", cancelErr); !errors.Is(err, cancelErr) {
		t.Fatalf("非 Windows 平台不应吞掉原生错误：%v", err)
	}
}

func TestMainDegradesGracefullyOnUnsupportedLoginStart(t *testing.T) {
	source, err := parser.ParseFile(token.NewFileSet(), "../../main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	hasErrUnsupportedCheck := false
	hasManagerNilGuard := false
	ast.Inspect(source, func(node ast.Node) bool {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "errors" && sel.Sel.Name == "ErrUnsupported" {
				hasErrUnsupportedCheck = true
			}
		}
		if bin, ok := node.(*ast.BinaryExpr); ok && bin.Op == token.NEQ {
			left, lok := bin.X.(*ast.Ident)
			right, rok := bin.Y.(*ast.Ident)
			if lok && rok && left.Name == "manager" && right.Name == "nil" {
				hasManagerNilGuard = true
			}
		}
		return true
	})
	if !hasErrUnsupportedCheck || !hasManagerNilGuard {
		t.Fatalf("main.go 必须检查 errors.ErrUnsupported 并在调用 Profile 前保护 manager != nil：unsupported=%v guard=%v", hasErrUnsupportedCheck, hasManagerNilGuard)
	}
}

func TestOpenDialogOptionsUsesUnifiedConfigDirWhenPresent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	language, err := i18n.New("en", nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog := language.Snapshot()

	// 目录尚不存在时，openDialogOptionsForOS 不应创建目录且保持 Directory 为空。
	expectedDir := filepath.Join(home, ".config", "displaykvm")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		openMissing := openDialogOptionsForOS(catalog, "config", goos)
		if openMissing.Directory != "" {
			t.Fatalf("%s 配置目录不存在时 Directory 应为空，实际=%q", goos, openMissing.Directory)
		}
	}
	if _, err := os.Stat(expectedDir); !os.IsNotExist(err) {
		t.Fatalf("openDialogOptionsForOS 必须保持只读无副作用，不得自动创建目录：%v", err)
	}

	// 同名路径若为普通文件而非目录，同样不得作为 Directory。
	if err := os.MkdirAll(filepath.Dir(expectedDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(expectedDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if opt := openDialogOptionsForOS(catalog, "config", "darwin"); opt.Directory != "" {
		t.Fatalf("非目录路径不得设为 Directory：%q", opt.Directory)
	}
	if err := os.Remove(expectedDir); err != nil {
		t.Fatal(err)
	}

	// 目录存在后，三端 kind=="config" 均指向 ~/.config/displaykvm，kind=="tool" 保持为空。
	if err := os.MkdirAll(expectedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		openCfg := openDialogOptionsForOS(catalog, "config", goos)
		if openCfg.Directory != expectedDir {
			t.Fatalf("%s 打开配置面板应默认定位至 %q，实际=%q", goos, expectedDir, openCfg.Directory)
		}
		openTool := openDialogOptionsForOS(catalog, "tool", goos)
		if openTool.Directory != "" {
			t.Fatalf("%s 打开工具面板不应使用配置目录：%q", goos, openTool.Directory)
		}
	}
}

type fakeDialogWindow struct {
	application.Window
	visible   bool
	minimised bool
}

func (w *fakeDialogWindow) IsVisible() bool   { return w.visible }
func (w *fakeDialogWindow) IsMinimised() bool { return w.minimised }

func TestDialogParentForState(t *testing.T) {
	if got := dialogParentForState(nil); got != nil {
		t.Fatalf("nil 窗口必须返回 nil，实际=%v", got)
	}
	var typedNil *fakeDialogWindow
	if got := dialogParentForState(typedNil); got != nil {
		t.Fatalf("typed-nil 窗口必须返回 nil，实际=%v", got)
	}

	cases := []struct {
		name      string
		visible   bool
		minimised bool
		wantSelf  bool
	}{
		{name: "hidden", visible: false, minimised: false, wantSelf: false},
		{name: "minimised", visible: true, minimised: true, wantSelf: false},
		{name: "hidden_and_minimised", visible: false, minimised: true, wantSelf: false},
		{name: "visible_and_restored", visible: true, minimised: false, wantSelf: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			win := &fakeDialogWindow{visible: tc.visible, minimised: tc.minimised}
			got := dialogParentForState(win)
			if tc.wantSelf && got != win {
				t.Fatalf("可见且未最小化窗口应返回原窗口，实际=%v", got)
			}
			if !tc.wantSelf && got != nil {
				t.Fatalf("%s 窗口应返回 nil，实际=%v", tc.name, got)
			}
		})
	}
}

func TestCatalogTextOr(t *testing.T) {
	language, err := i18n.New("zh-CN", nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog := language.Snapshot()
	if got := catalogTextOr(catalog, "non.existent.dialog.key", "默认文案"); got != "默认文案" {
		t.Fatalf("缺失词条应返回回退文案，实际=%q", got)
	}
	if got := catalogTextOr(i18n.Catalog{}, "host.dialog.open.button", "回退按钮"); got != "回退按钮" {
		t.Fatalf("空词典应返回回退文案，实际=%q", got)
	}
	want := catalog.Text("host.dialog.open.button", nil)
	if got := catalogTextOr(catalog, "host.dialog.open.button", "回退按钮"); got != want {
		t.Fatalf("已存在词条应返回词典文案 %q，实际=%q", want, got)
	}
}
