package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
)

func requirePOSIXExecBits(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 0111 执行位校验仅在 Unix 宿主运行")
	}
}

func mustSymlinkOrSkipNonCIWindows(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		// 非 CI Windows 缺少创建软链权限（os.ErrPermission 或 ERROR_PRIVILEGE_NOT_HELD=1314）时跳过；CI 或其他错误直接失败。
		if runtime.GOOS == "windows" && os.Getenv("CI") == "" && os.Getenv("GITHUB_ACTIONS") != "true" &&
			(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
			t.Skipf("当前非 CI Windows 环境无创建符号链接权限: %v", err)
		}
		t.Fatalf("创建符号链接失败: %v", err)
	}
}

func noticeTempDir(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDesktopAppPathAcceptsBoundedCandidate(t *testing.T) {
	repo := noticeTempDir(t)
	for _, rel := range []string{"desktop/bin/DisplayKvm.app", "build/out/loginstart-20261106/DisplayKvm.app"} {
		app := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(app, 0755); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(rel, "build/out/") {
			if err := os.WriteFile(filepath.Join(filepath.Dir(app), ".displaykvm-run"), []byte("displaykvm-desktop-build-v1\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := desktopAppPath(repo, app)
		if err != nil || got != app {
			t.Fatalf("候选路径未被接受：got=%q err=%v", got, err)
		}
	}
}

func TestDesktopAppPathRequiresBuildOwner(t *testing.T) {
	for _, owner := range []string{"", "displaykvm-core-v1\n", "displaykvm-desktop-v1\n"} {
		repo := noticeTempDir(t)
		app := filepath.Join(repo, "build", "out", "candidate", "DisplayKvm.app")
		if err := os.MkdirAll(app, 0755); err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			if err := os.WriteFile(filepath.Join(filepath.Dir(app), ".displaykvm-run"), []byte(owner), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := desktopAppPath(repo, app); err == nil {
			t.Fatalf("缺失或错误的构建目录身份被接受：%q", owner)
		}
	}
}

func TestDesktopAppPathRejectsEscapeAndLinks(t *testing.T) {
	repo := noticeTempDir(t)
	for _, rel := range []string{"DisplayKvm.app", "build/out/.hidden/DisplayKvm.app", "build/out/run/nested/DisplayKvm.app", "build/out/run/Other.app"} {
		app := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(app, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := desktopAppPath(repo, app); err == nil {
			t.Fatalf("越界路径被接受：%s", app)
		}
	}
	outside := noticeTempDir(t)
	if err := os.Mkdir(filepath.Join(outside, "DisplayKvm.app"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, ".displaykvm-run"), []byte("displaykvm-desktop-build-v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, "build", "out", "linked")
	mustSymlinkOrSkipNonCIWindows(t, outside, link)
	if _, err := desktopAppPath(repo, filepath.Join(link, "DisplayKvm.app")); err == nil {
		t.Fatal("候选路径跟随了符号链接")
	}
}

func TestDesktopBinariesRequireCompanionPrograms(t *testing.T) {
	requirePOSIXExecBits(t)
	for _, missing := range []string{"displaykvmd", "displaykvm-cli"} {
		t.Run(missing, func(t *testing.T) {
			app := noticeTempDir(t)
			macOS := filepath.Join(app, "Contents", "MacOS")
			if err := os.MkdirAll(macOS, 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"displaykvm", "displaykvmd", "displaykvm-cli"} {
				if name != missing {
					if err := os.WriteFile(filepath.Join(macOS, name), []byte("fixture"), 0755); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := desktopBinaries(app, runtime.Version()); err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("缺少辅助程序应明确失败：%v", err)
			}
		})
	}
}

func TestDesktopBinariesRejectInvalidCompanion(t *testing.T) {
	requirePOSIXExecBits(t)
	for _, kind := range []string{"directory", "symlink", "not-executable"} {
		t.Run(kind, func(t *testing.T) {
			app := noticeTempDir(t)
			macOS := filepath.Join(app, "Contents", "MacOS")
			if err := os.MkdirAll(macOS, 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"displaykvm", "displaykvmd", "displaykvm-cli"} {
				path := filepath.Join(macOS, name)
				if name == "displaykvmd" {
					switch kind {
					case "directory":
						if err := os.Mkdir(path, 0755); err != nil {
							t.Fatal(err)
						}
						continue
					case "symlink":
						mustSymlinkOrSkipNonCIWindows(t, filepath.Join(macOS, "displaykvm"), path)
						continue
					case "not-executable":
						if err := os.WriteFile(path, []byte("fixture"), 0644); err != nil {
							t.Fatal(err)
						}
						continue
					}
				}
				if err := os.WriteFile(path, []byte("fixture"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			_, err := desktopBinaries(app, runtime.Version())
			if err == nil {
				t.Fatal("无效程序被接受")
			}
			if !strings.Contains(err.Error(), "displaykvmd") {
				t.Fatalf("未明确标识无效辅助程序：%v", err)
			}
		})
	}
}

func TestDesktopBinariesRejectNonMachOPrograms(t *testing.T) {
	requirePOSIXExecBits(t)
	app := noticeTempDir(t)
	macOS := filepath.Join(app, "Contents", "MacOS")
	if err := os.MkdirAll(macOS, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"displaykvm", "displaykvmd", "displaykvm-cli"} {
		if err := os.WriteFile(filepath.Join(macOS, name), []byte("fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := desktopBinaries(app, runtime.Version()); err == nil || !strings.Contains(err.Error(), "Mach-O") {
		t.Fatalf("普通占位文件应被Mach-O检查拒绝：%v", err)
	}
}

// replaceEnvVar 按大小写不敏感键名去重替换环境变量，避免 Windows 下 PATH/Path 双键共存导致劫持失效。
func replaceEnvVar(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		k, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(k, key) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

// buildFakeGoStub 编译跨平台假 go 可执行桩（Windows 为 go.exe，Unix 为 go），
// 避免 Windows PATHEXT 无法解析无后缀 POSIX shebang 脚本。
func buildFakeGoStub(t *testing.T, dir, body string) string {
	t.Helper()
	exe := filepath.Join(dir, "go")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	src := filepath.Join(noticeTempDir(t), "fakego.go")
	if err := os.WriteFile(src, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("编译假 go 桩失败：%v\n%s", err, out)
	}
	return exe
}

func TestLinkedModulesKeepsCGOCoreEntryInRoot(t *testing.T) {
	repo, run := noticeTempDir(t), noticeTempDir(t)
	trace := filepath.Join(run, "query.txt")
	// 假Go只记录查询参数并返回已知模块；不编译程序，也不访问本机模块缓存。
	stubBody := `package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	wd, err := os.Getwd()
	if err != nil {
		os.Exit(1)
	}
	var b strings.Builder
	b.WriteString(wd)
	b.WriteByte('\n')
	for _, arg := range os.Args[1:] {
		b.WriteString(arg)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "CGO_ENABLED=%s\n", os.Getenv("CGO_ENABLED"))
	if err := os.WriteFile(os.Getenv("DISPLAYKVM_NOTICE_TEST_TRACE"), []byte(b.String()), 0644); err != nil {
		os.Exit(1)
	}
	fmt.Println(os.Getenv("DISPLAYKVM_NOTICE_TEST_MODULES"))
}
`
	buildFakeGoStub(t, run, stubBody)
	pathEnv := replaceEnvVar(os.Environ(), "PATH", run+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PATH", strings.TrimPrefix(pathEnv[len(pathEnv)-1], "PATH="))
	t.Setenv("DISPLAYKVM_NOTICE_TEST_TRACE", trace)
	for _, entry := range []string{projectModule + "/cmd/displaykvmd", projectModule + "/cmd/displaykvm", projectModule + "/desktop"} {
		modulePath, queryDir, pkg, tags := projectModule, repo, "./cmd/"+filepath.Base(entry), ""
		if entry == projectModule+"/desktop" {
			modulePath, queryDir, pkg, tags = entry, filepath.Join(repo, "desktop"), ".", "production"
			if err := os.Mkdir(queryDir, 0755); err != nil {
				t.Fatal(err)
			}
		}
		data, err := json.Marshal(listPackage{ImportPath: entry, Module: &listModule{Path: modulePath, Dir: queryDir}})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("DISPLAYKVM_NOTICE_TEST_MODULES", string(data))
		record := binaryRecord{Entry: entry, GOOS: "darwin", GOARCH: "arm64", CGO: "1", Tags: tags}
		info := &debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "(devel)"}}
		gomodCache := filepath.Join(run, "cache", "gomod")
		if _, err := linkedModules(repo, run, gomodCache, record, info); err != nil {
			t.Fatalf("%s：%v", entry, err)
		}
		data, err = os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if lines[0] != queryDir || !strings.Contains(string(data), "\n"+pkg+"\n") || !strings.Contains(string(data), "CGO_ENABLED=1") {
			t.Fatalf("%s的来源或CGO查询参数不符：%s", entry, data)
		}
	}
}

func TestDarwinInfoPlistInRepoIsValid(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	plist, err := readPlist(filepath.Join(repoRoot, "desktop", "build", "darwin", "Info.plist"))
	if err != nil {
		t.Fatalf("仓库内 desktop/build/darwin/Info.plist 校验失败：%v", err)
	}
	if plist["CFBundleExecutable"] != "displaykvm" ||
		plist["CFBundleIdentifier"] != "io.github.orzlee.displaykvm" ||
		plist["LSMinimumSystemVersion"] != "13.0.0" ||
		plist["CFBundleShortVersionString"] != "0.0.1" ||
		plist["CFBundleVersion"] != "0.0.1" {
		t.Fatalf("Info.plist 关键字段不符（源码模板应保持 0.0.1 且仅由构建脚本对临时 .app 副本注入版本）：%+v", plist)
	}
	if _, leaked := plist["NSHighResolutionCapable"]; leaked {
		t.Fatalf("非 string 键值 NSHighResolutionCapable 不应进入 string map：%+v", plist)
	}
}

func TestReadPlistStateMachine(t *testing.T) {
	t.Parallel()
	writePlist := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(noticeTempDir(t), "Info.plist")
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("skips-nested-dict-array-and-non-string-values", func(t *testing.T) {
		t.Parallel()
		body := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
  <dict>
    <key>CFBundleExecutable</key>
    <string>displaykvm</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>DisabledFlag</key>
    <false/>
    <key>BuildNum</key>
    <integer>42</integer>
    <key>Nested</key>
    <dict>
      <key>CFBundleExecutable</key>
      <string>evil</string>
      <key>InnerOnly</key>
      <string>ignored</string>
    </dict>
    <key>EmptyDict</key>
    <dict/>
    <key>URLTypes</key>
    <array>
      <dict>
        <key>CFBundleExecutable</key>
        <string>array-evil</string>
      </dict>
      <string>array-string</string>
    </array>
    <key>CFBundleShortVersionString</key>
    <string>1.2.3</string>
  </dict>
</plist>`
		got, err := readPlist(writePlist(t, body))
		if err != nil {
			t.Fatalf("合法复杂 Info.plist 应通过：%v", err)
		}
		if len(got) != 2 || got["CFBundleExecutable"] != "displaykvm" || got["CFBundleShortVersionString"] != "1.2.3" {
			t.Fatalf("复杂 Info.plist 解析结果异常：%+v", got)
		}
	})

	rejectCases := []struct {
		name string
		body string
	}{
		{"consecutive-keys", `<plist><dict><key>A</key><key>B</key><string>v</string></dict></plist>`},
		{"dangling-key", `<plist><dict><key>A</key></dict></plist>`},
		{"duplicate-string-key", `<plist><dict><key>A</key><string>1</string><key>A</key><string>2</string></dict></plist>`},
		{"duplicate-nonstring-then-string-key", `<plist><dict><key>A</key><true/><key>A</key><string>2</string></dict></plist>`},
		{"orphan-string", `<plist><dict><string>lonely</string></dict></plist>`},
		{"orphan-true", `<plist><dict><true/></dict></plist>`},
		{"empty-key", `<plist><dict><key></key><string>v</string></dict></plist>`},
		{"multiple-top-dicts", `<plist><dict><key>A</key><string>1</string></dict><dict><key>B</key><string>2</string></dict></plist>`},
		{"nested-plist", `<plist><plist><dict/></plist></plist>`},
		{"missing-dict", `<plist><array/></plist>`},
		{"missing-plist-root", `<dict><key>CFBundleExecutable</key><string>displaykvm</string></dict>`},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, err := readPlist(writePlist(t, tc.body)); err == nil {
				t.Fatalf("畸形 Info.plist (%s) 被错误接受：%+v", tc.name, got)
			}
		})
	}
}

func TestDesktopBuildSnapshotPathMapping(t *testing.T) {
	t.Parallel()
	repo := noticeTempDir(t)
	outside := noticeTempDir(t)

	cases := []struct {
		name    string
		app     string
		want    string
		wantErr bool
	}{
		{
			name: "legacy-desktop-bin",
			app:  filepath.Join(repo, "desktop", "bin", "DisplayKvm.app"),
			want: filepath.Join(repo, "desktop", "bin", ".displaykvm-desktop-build.json"),
		},
		{
			name: "build-out-valid-label",
			app:  filepath.Join(repo, "build", "out", "macos-20261227", "DisplayKvm.app"),
			want: filepath.Join(repo, "build", "out", "macos-20261227", "build.json"),
		},
		{
			name: "outside-repo",
			app:  filepath.Join(outside, "DisplayKvm.app"),
			want: filepath.Join(outside, "build.json"),
		},
		{
			name:    "reject-unexcluded-in-repo-desktop-tmp",
			app:     filepath.Join(repo, "desktop", "tmp", "DisplayKvm.app"),
			wantErr: true,
		},
		{
			name:    "reject-repo-root-app",
			app:     filepath.Join(repo, "DisplayKvm.app"),
			wantErr: true,
		},
		{
			name:    "reject-hidden-build-out-label",
			app:     filepath.Join(repo, "build", "out", ".hidden", "DisplayKvm.app"),
			wantErr: true,
		},
		{
			name:    "reject-nested-build-out",
			app:     filepath.Join(repo, "build", "out", "run1", "sub", "DisplayKvm.app"),
			wantErr: true,
		},
		{
			name:    "reject-wrong-app-name",
			app:     filepath.Join(repo, "build", "out", "run1", "Other.app"),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := desktopBuildSnapshotPath(repo, tc.app)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("应拒绝路径 %s，但返回 %s", tc.app, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("合法路径 %s 失败：%v", tc.app, err)
			}
			if got != tc.want {
				t.Fatalf("快照路径不符：got=%q want=%q", got, tc.want)
			}
		})
	}
}

func writeValidFrontendLicensesFixture(t *testing.T, repo string) (string, string) {
	t.Helper()
	dir := filepath.Join(repo, "desktop", "uiassets", "dist-licenses")
	text1Rel := "texts/react@19.3.1/LICENSE"
	text2Rel := "texts/lucide-react@0.475.0/LICENSE"
	text1 := []byte("MIT License React\n")
	text2 := []byte("ISC License Lucide\n")
	sum1 := sha256.Sum256(text1)
	sum2 := sha256.Sum256(text2)
	h1, h2 := hex.EncodeToString(sum1[:]), hex.EncodeToString(sum2[:])

	for rel, content := range map[string][]byte{text1Rel: text1, text2Rel: text2} {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := map[string]any{
		"schema_version":           1,
		"source":                   "desktop/frontend/package-lock.json",
		"runtime_dependency_count": 2,
		"total_locked_packages":    10,
		"packages": []map[string]any{
			{
				"name":      "lucide-react",
				"version":   "0.475.0",
				"license":   "ISC",
				"integrity": "sha512-lucide",
				"dev":       false,
				"license_files": []map[string]string{
					{"path": text2Rel, "sha256": h2},
				},
			},
			{
				"name":      "react",
				"version":   "19.3.1",
				"license":   "MIT",
				"integrity": "sha512-react",
				"dev":       false,
				"license_files": []map[string]string{
					{"path": text1Rel, "sha256": h1},
				},
			},
		},
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "frontend-licenses.json")
	if err := os.WriteFile(manifestPath, append(data, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
	return dir, manifestPath
}

func TestCollectFrontendLicensesPositiveAndNegative(t *testing.T) {
	t.Parallel()
	t.Run("positive-sorted-and-verified", func(t *testing.T) {
		t.Parallel()
		repo, payload := noticeTempDir(t), noticeTempDir(t)
		_, manifestPath := writeValidFrontendLicensesFixture(t, repo)
		manifestHash, err := digest(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		files, err := collectFrontendLicenses(repo, payload, "licenses/displaykvm-desktop")
		if err != nil {
			t.Fatalf("合法 frontend licenses 收集失败：%v", err)
		}
		if len(files) != 3 {
			t.Fatalf("预期返回 3 项（清单 + 2 原文），实际 %d：%+v", len(files), files)
		}
		wantOrder := []string{
			"licenses/displaykvm-desktop/frontend/frontend-licenses.json",
			"licenses/displaykvm-desktop/frontend/texts/lucide-react@0.475.0/LICENSE",
			"licenses/displaykvm-desktop/frontend/texts/react@19.3.1/LICENSE",
		}
		for i, want := range wantOrder {
			if files[i].File != want {
				t.Fatalf("排序或路径不符[%d]：got=%q want=%q", i, files[i].File, want)
			}
			gotHash, err := digest(filepath.Join(payload, filepath.FromSlash(want)))
			if err != nil || gotHash != files[i].SHA256 {
				t.Fatalf("复制文件哈希不匹配[%s]：got=%q want=%q err=%v", want, gotHash, files[i].SHA256, err)
			}
		}
		if files[0].SHA256 != manifestHash {
			t.Fatalf("清单哈希不符：got=%q want=%q", files[0].SHA256, manifestHash)
		}
	})

	negatives := []struct {
		name   string
		mutate func(t *testing.T, repo, dir, manifestPath string)
	}{
		{"missing-dir", func(t *testing.T, repo, dir, _ string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing-manifest", func(t *testing.T, _, _, manifestPath string) {
			if err := os.Remove(manifestPath); err != nil {
				t.Fatal(err)
			}
		}},
		{"malformed-json", func(t *testing.T, _, _, manifestPath string) {
			if err := os.WriteFile(manifestPath, []byte("{bad json"), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown-top-field", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"schema_version": 1,`, `"schema_version": 1, "extra": true,`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown-pkg-field", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"dev": false,`, `"dev": false, "homepage": "x",`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"unknown-license-file-field", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"path": "texts/`, `"size": 10, "path": "texts/`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"trailing-bytes", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			if err := os.WriteFile(manifestPath, append(raw, []byte(`{"trailing":1}`)...), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"utf8-bom", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			if err := os.WriteFile(manifestPath, append([]byte{0xef, 0xbb, 0xbf}, raw...), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"wrong-schema-version", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"schema_version": 1`, `"schema_version": 2`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"runtime-count-mismatch", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"runtime_dependency_count": 2`, `"runtime_dependency_count": 1`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"total-less-than-runtime", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"total_locked_packages": 10`, `"total_locked_packages": 1`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"dev-true-rejected", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), `"dev": false`, `"dev": true`, 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty-license-files-rejected", func(t *testing.T, _, dir, manifestPath string) {
			var doc map[string]any
			raw, _ := os.ReadFile(manifestPath)
			_ = json.Unmarshal(raw, &doc)
			pkgs := doc["packages"].([]any)
			pkgs[0].(map[string]any)["license_files"] = []any{}
			out, _ := json.Marshal(doc)
			_ = os.WriteFile(manifestPath, out, 0644)
			_ = os.Remove(filepath.Join(dir, "texts", "lucide-react@0.475.0", "LICENSE"))
		}},
		{"duplicate-path-rejected", func(t *testing.T, _, dir, manifestPath string) {
			var doc map[string]any
			raw, _ := os.ReadFile(manifestPath)
			_ = json.Unmarshal(raw, &doc)
			pkgs := doc["packages"].([]any)
			lf0 := pkgs[0].(map[string]any)["license_files"].([]any)[0]
			pkgs[1].(map[string]any)["license_files"] = []any{lf0}
			out, _ := json.Marshal(doc)
			_ = os.WriteFile(manifestPath, out, 0644)
			_ = os.Remove(filepath.Join(dir, "texts", "react@19.3.1", "LICENSE"))
		}},
		{"path-escape-rejected", func(t *testing.T, _, _, manifestPath string) {
			raw, _ := os.ReadFile(manifestPath)
			s := strings.Replace(string(raw), "texts/react@19.3.1/LICENSE", "texts/../escape", 1)
			if err := os.WriteFile(manifestPath, []byte(s), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"orphan-text-file-rejected", func(t *testing.T, _, dir, _ string) {
			if err := os.WriteFile(filepath.Join(dir, "texts", "orphan.txt"), []byte("orphan"), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"extra-top-file-rejected", func(t *testing.T, _, dir, _ string) {
			if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("extra"), 0644); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink-text-file-rejected", func(t *testing.T, _, dir, _ string) {
			target := filepath.Join(noticeTempDir(t), "real-license")
			_ = os.WriteFile(target, []byte("MIT License React\n"), 0644)
			p := filepath.Join(dir, "texts", "react@19.3.1", "LICENSE")
			_ = os.Remove(p)
			mustSymlinkOrSkipNonCIWindows(t, target, p)
		}},
		{"empty-text-file-rejected", func(t *testing.T, _, dir, manifestPath string) {
			p := filepath.Join(dir, "texts", "react@19.3.1", "LICENSE")
			_ = os.WriteFile(p, nil, 0644)
			emptySum := sha256.Sum256(nil)
			raw, _ := os.ReadFile(manifestPath)
			oldSum := sha256.Sum256([]byte("MIT License React\n"))
			s := strings.Replace(string(raw), hex.EncodeToString(oldSum[:]), hex.EncodeToString(emptySum[:]), 1)
			_ = os.WriteFile(manifestPath, []byte(s), 0644)
		}},
		{"sha256-mismatch-rejected", func(t *testing.T, _, dir, _ string) {
			p := filepath.Join(dir, "texts", "react@19.3.1", "LICENSE")
			if err := os.WriteFile(p, []byte("TAMPERED\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, payload := noticeTempDir(t), noticeTempDir(t)
			dir, manifestPath := writeValidFrontendLicensesFixture(t, repo)
			tc.mutate(t, repo, dir, manifestPath)
			if _, err := collectFrontendLicenses(repo, payload, "licenses/displaykvm-desktop"); err == nil {
				t.Fatalf("负向用例 %s 应被拒绝但通过", tc.name)
			}
		})
	}
}

func TestCollectLicensesReadOnlyGomodCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("0555 只读目录权限语义仅在 Unix 校验")
	}
	repo, run, payload := noticeTempDir(t), noticeTempDir(t), noticeTempDir(t)
	if err := os.WriteFile(filepath.Join(repo, "LICENSE"), []byte("MIT DisplayKVM\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// 构建最小真实项目二进制以提供 genuine debug/buildinfo，避免伪造二进制格式。
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module "+projectModule+"\n\ngo 1.27.5\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cmdDir := filepath.Join(repo, "cmd", "displaykvm")
	if err := os.MkdirAll(cmdDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(run, "displaykvm")
	buildCmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", binPath, "./cmd/displaykvm")
	buildCmd.Dir = repo
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("构建测试二进制失败：%v\n%s", err, out)
	}
	fakeGoRoot := noticeTempDir(t)
	if err := os.WriteFile(filepath.Join(fakeGoRoot, "LICENSE"), []byte("BSD Go Fixture\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// 创建 0555 只读 gomodCache，验证 collectLicenses 零写入且离线完成依赖许可收集。
	gomodCache := filepath.Join(repo, "desktop", ".cache", "gomod")
	modDir := filepath.Join(gomodCache, "example.com", "dep@v1.0.0")
	if err := os.MkdirAll(modDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "LICENSE"), []byte("BSD Dep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(modDir, 0555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gomodCache, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(gomodCache, 0755)
		_ = os.Chmod(modDir, 0755)
	})

	// 单独校验 moduleLicenses 接受只读 gomodCache 内模块且拒绝逃逸模块。
	files, err := moduleLicenses(repo, gomodCache, payload, "licenses/displaykvm", &listModule{
		Path:    "example.com/dep",
		Version: "v1.0.0",
		Dir:     modDir,
	})
	if err != nil || len(files) != 1 {
		t.Fatalf("只读 gomodCache 内模块许可收集失败：files=%+v err=%v", files, err)
	}
	outsideMod := noticeTempDir(t)
	_ = os.WriteFile(filepath.Join(outsideMod, "LICENSE"), []byte("BAD\n"), 0644)
	if _, err := moduleLicenses(repo, gomodCache, payload, "licenses/displaykvm", &listModule{
		Path:    "example.com/evil",
		Version: "v1.0.0",
		Dir:     outsideMod,
	}); err == nil {
		t.Fatal("逃逸出 gomodCache 的模块必须被拒绝")
	}

	// 使用假 go（返回含 LICENSE 的隔离 fakeGoRoot）完整直测 collectLicenses（含只读 gomodCache 的 GOMODCACHE 传递）。
	fakeBin := noticeTempDir(t)
	trace := filepath.Join(run, "go-trace.txt")
	fakeGo := filepath.Join(fakeBin, "go")
	script := "#!/bin/sh\nif [ \"$1\" = env ] && [ \"$2\" = GOROOT ]; then printf '%s\\n' \"$DISPLAYKVM_TEST_GOROOT\"; exit 0; fi\nprintf 'GOMODCACHE=%s\\n' \"$GOMODCACHE\" > \"$DISPLAYKVM_TEST_TRACE\"\nprintf '%s\\n' \"$DISPLAYKVM_TEST_MODULES\"\n"
	if err := os.WriteFile(fakeGo, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	pkgJSON, err := json.Marshal(listPackage{
		ImportPath: projectModule + "/cmd/displaykvm",
		Module:     &listModule{Path: projectModule, Dir: repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DISPLAYKVM_TEST_GOROOT", fakeGoRoot)
	t.Setenv("DISPLAYKVM_TEST_TRACE", trace)
	t.Setenv("DISPLAYKVM_TEST_MODULES", string(pkgJSON))

	rec := binaryRecord{
		File:  "displaykvm",
		Entry: projectModule + "/cmd/displaykvm",
		GOOS:  runtime.GOOS,
		GOARCH: runtime.GOARCH,
		CGO:   "0",
	}
	if err := collectLicenses(repo, run, gomodCache, payload, "licenses/displaykvm", runtime.Version(), &rec, binPath); err != nil {
		t.Fatalf("collectLicenses 在 0555 只读 gomodCache 下失败：%v", err)
	}
	if len(rec.Main.Licenses) != 1 || len(rec.GoLicense) != 1 {
		t.Fatalf("collectLicenses 未完整收集主模块或 Go 工具链许可：main=%+v go=%+v", rec.Main.Licenses, rec.GoLicense)
	}
	traceBytes, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(traceBytes)) != "GOMODCACHE="+gomodCache {
		t.Fatalf("linkedModules 未使用显式只读 gomodCache：%s", traceBytes)
	}
}
