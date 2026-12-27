package main

import (
	"debug/pe"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func windowsBuildFixture(tc string) (buildRecord, buildRecord) {
	gui := buildRecord{Schema: 1, Toolchain: tc, VersionLabel: "v1.0.0", SourceRevision: "0123456789abcdef", SourceContentSHA256: strings.Repeat("a", 64), Binaries: []binaryRecord{{File: "displaykvm.exe", Entry: projectModule + "/desktop", Main: moduleRecord{Path: projectModule + "/desktop"}, GOOS: "windows", GOARCH: "arm64", CGO: "0", Tags: "production"}}}
	core := buildRecord{Schema: 1, Toolchain: tc, VersionLabel: gui.VersionLabel, SourceRevision: gui.SourceRevision, SourceContentSHA256: gui.SourceContentSHA256, Binaries: []binaryRecord{
		{File: "bin/windows-arm64/displaykvm.exe", Entry: projectModule + "/cmd/displaykvm", Main: moduleRecord{Path: projectModule}, GOOS: "windows", GOARCH: "arm64", CGO: "0"},
		{File: "bin/windows-arm64/displaykvmd.exe", Entry: projectModule + "/cmd/displaykvmd", Main: moduleRecord{Path: projectModule}, GOOS: "windows", GOARCH: "arm64", CGO: "0"},
	}}
	return gui, core
}

func TestWindowsCompanionsKeepRolesAndArchitecture(t *testing.T) {
	gui, core := windowsBuildFixture(runtime.Version())
	records, err := windowsCompanions(gui, core)
	if err != nil || len(records) != 3 || records[0].Entry != projectModule+"/desktop" || records[1].Entry != projectModule+"/cmd/displaykvmd" || records[2].Entry != projectModule+"/cmd/displaykvm" {
		t.Fatalf("未保留GUI、后台和CLI真实角色：%+v %v", records, err)
	}
	for _, change := range []struct {
		name string
		edit func(*buildRecord, *buildRecord)
	}{
		{"renamed-cli", func(g, c *buildRecord) { g.Binaries[0].Entry = projectModule + "/cmd/displaykvm" }},
		{"mixed-architecture", func(g, c *buildRecord) { c.Binaries[1].GOARCH = "amd64" }},
		{"missing-daemon", func(g, c *buildRecord) { c.Binaries = c.Binaries[:1] }},
		{"different-version", func(g, c *buildRecord) { c.VersionLabel = "v0.9.0" }},
		{"different-source", func(g, c *buildRecord) { c.SourceRevision = "fedcba9876543210" }},
		{"different-working-tree", func(g, c *buildRecord) { c.SourceContentSHA256 = strings.Repeat("b", 64) }},
		{"wrong-module", func(g, c *buildRecord) { g.Binaries[0].Main.Path = projectModule }},
		{"missing-provenance", func(g, c *buildRecord) { g.SourceRevision = ""; c.SourceRevision = "" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			gui, core := windowsBuildFixture(runtime.Version())
			change.edit(&gui, &core)
			if _, err := windowsCompanions(gui, core); err == nil {
				t.Fatal("不完整或来源/角色不一致的候选被接受")
			}
		})
	}
}

func TestWindowsPERejectsWrongMachineDLLAndConsoleGUI(t *testing.T) {
	for _, sample := range []struct {
		name                                string
		machine, characteristics, subsystem uint16
		wantError                           bool
	}{
		{"arm64-gui", pe.IMAGE_FILE_MACHINE_ARM64, pe.IMAGE_FILE_EXECUTABLE_IMAGE, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI, false},
		{"wrong-machine", pe.IMAGE_FILE_MACHINE_AMD64, pe.IMAGE_FILE_EXECUTABLE_IMAGE, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI, true},
		{"dll", pe.IMAGE_FILE_MACHINE_ARM64, pe.IMAGE_FILE_EXECUTABLE_IMAGE | pe.IMAGE_FILE_DLL, pe.IMAGE_SUBSYSTEM_WINDOWS_GUI, true},
		{"console-gui", pe.IMAGE_FILE_MACHINE_ARM64, pe.IMAGE_FILE_EXECUTABLE_IMAGE, pe.IMAGE_SUBSYSTEM_WINDOWS_CUI, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			// 最小PE64头用于校验文件角色，不编译、不执行Windows程序。
			data := make([]byte, 64+4+20+240)
			copy(data, "MZ")
			binary.LittleEndian.PutUint32(data[0x3c:], 64)
			copy(data[64:], "PE\x00\x00")
			binary.LittleEndian.PutUint16(data[68:], sample.machine)
			binary.LittleEndian.PutUint16(data[84:], 240)
			binary.LittleEndian.PutUint16(data[86:], sample.characteristics)
			binary.LittleEndian.PutUint16(data[88:], 0x20b)
			binary.LittleEndian.PutUint16(data[88+68:], sample.subsystem)
			// 240字节PE32+可选头包含112字节固定字段和16个8字节数据目录；
			// 数量必须与预留目录空间一致，否则解析先失败，无法检验机器类型及GUI角色。
			binary.LittleEndian.PutUint32(data[88+108:], 16)
			path := filepath.Join(noticeTempDir(t), "displaykvm.exe")
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
			err := windowsPE(path, "arm64", true)
			if (err != nil) != sample.wantError {
				t.Fatalf("PE角色检查错误：%v", err)
			}
		})
	}
}

func TestWindowsInputRequiresOwnedBoundedBuild(t *testing.T) {
	repo := noticeTempDir(t)
	run := filepath.Join(repo, "build", "out", "gui")
	if err := os.MkdirAll(run, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(run, ".displaykvm-run")
	app := filepath.Join(run, "displaykvm.exe")
	if err := os.WriteFile(app, []byte("input-boundary-fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"displaykvm-core-v1\n", "displaykvm-windows-v1\n"} {
		if err := os.WriteFile(marker, []byte(owner), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := windowsInput(repo, app); err == nil {
			t.Fatal("错误目录身份被接受")
		}
	}
	if err := os.WriteFile(marker, []byte("displaykvm-windows-build-v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if actual, err := windowsInput(repo, app); err != nil || actual != app {
		t.Fatalf("自有单层编号输入应可用：%q %v", actual, err)
	}
	nested := filepath.Join(run, "nested")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".displaykvm-run", "displaykvm.exe"} {
		if err := os.WriteFile(filepath.Join(nested, name), []byte("displaykvm-windows-build-v1\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := windowsInput(repo, filepath.Join(nested, "displaykvm.exe")); err == nil {
		t.Fatal("嵌套输入被接受")
	}
}

func runGitFixture(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v 失败：%v\n%s", args, err, out)
	}
}

func TestBuildSourceExcludesNodeModulesAndFrontendDist(t *testing.T) {
	repo := noticeTempDir(t)
	runGitFixture(t, repo, "init")
	runGitFixture(t, repo, "config", "user.name", "DisplayKVM Test")
	runGitFixture(t, repo, "config", "user.email", "test@displaykvm.local")

	files := map[string]string{
		"go.mod":                         "module " + projectModule + "\n\ngo 1.26.10\n",
		"cmd/displaykvm/main.go":         "package main\nfunc main() {}\n",
		"internal/core/core.go":          "package core\n",
		"desktop/main.go":                "package main\nfunc main() {}\n",
		"desktop/uiassets/embed_prod.go": "package uiassets\n",
		"desktop/frontend/src/App.tsx":   "export function App() { return null; }\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "fixture")

	// 1. 模拟 core 构建阶段（尚无 desktop/frontend/node_modules 与 desktop/uiassets/dist）。
	coreRev, coreMod, coreHash, err := buildSource(repo)
	if err != nil {
		t.Fatalf("core buildSource 失败：%v", err)
	}
	if coreRev == "" || coreMod || len(coreHash) != 64 {
		t.Fatalf("core buildSource 结果异常：rev=%q mod=%v hash=%q", coreRev, coreMod, coreHash)
	}

	// 2. 模拟前端依赖安装与构建完成后（含 node_modules 内部符号链接、dist、dist-licenses、锁目录与桌面外部隐藏快照）的构建阶段。
	generated := map[string]string{
		"desktop/frontend/node_modules/pkg/index.js":               "module.exports = 1;\n",
		"desktop/frontend/node_modules/pkg/bin.js":                 "#!/usr/bin/env node\n",
		"desktop/uiassets/dist/index.html":                         "<!doctype html><html></html>\n",
		"desktop/uiassets/dist/assets/index-abc123.js":             "console.log('bundle');\n",
		"desktop/uiassets/dist-licenses/frontend-licenses.json":    "{}\n",
		"desktop/uiassets/dist-licenses/texts/react@19/LICENSE":    "MIT\n",
		"desktop/frontend/dist/index.html":                         "<!doctype html><html></html>\n",
		"desktop/.displaykvm-settings-locks/settings.json.lock":    "lock\n",
		"desktop/bin/.displaykvm-desktop-build.json":               "{\"schema_version\":1}\n",
	}
	for rel, content := range generated {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	binDir := filepath.Join(repo, "desktop", "frontend", "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}

	winRev, winMod, winHash, err := buildSource(repo)
	if err != nil {
		t.Fatalf("含 node_modules 与前端 dist/dist-licenses/锁目录/隐藏快照 时 buildSource 失败：%v", err)
	}
	if winRev != coreRev || winMod != coreMod || winHash != coreHash {
		t.Fatalf("core 与 windows 构建的 SourceContentSHA256 漂移：core=(%q,%v,%q) win=(%q,%v,%q)", coreRev, coreMod, coreHash, winRev, winMod, winHash)
	}
	if winMod {
		t.Fatal("仅写入未跟踪的 dist-licenses/锁目录/隐藏快照 时 modified 应保持 false")
	}

	// 验证 windowsCompanions 接受两阶段生成的相同来源摘要。
	gui, core := windowsBuildFixture(runtime.Version())
	gui.SourceRevision, gui.SourceModified, gui.SourceContentSHA256 = winRev, winMod, winHash
	core.SourceRevision, core.SourceModified, core.SourceContentSHA256 = coreRev, coreMod, coreHash
	if _, err := windowsCompanions(gui, core); err != nil {
		t.Fatalf("相同源码树下 windowsCompanions 应通过：%v", err)
	}

	// 软链检查独立成子测试，避免非 CI 无权限 Windows 跳过后续非软链校验。
	t.Run("node_modules_symlink_excluded", func(t *testing.T) {
		viteLink := filepath.Join(binDir, "vite")
		mustSymlinkOrSkipNonCIWindows(t, "../pkg/bin.js", viteLink)
		t.Cleanup(func() { _ = os.Remove(viteLink) })
		symRev, symMod, symHash, err := buildSource(repo)
		if err != nil {
			t.Fatalf("含 node_modules 内部符号链接时 buildSource 失败：%v", err)
		}
		if symRev != coreRev || symMod != coreMod || symHash != coreHash || symMod {
			t.Fatalf("node_modules 符号链接不应影响来源摘要：core=(%q,%v,%q) got=(%q,%v,%q)", coreRev, coreMod, coreHash, symRev, symMod, symHash)
		}
	})

	// 3. 修改真实前端源码必须改变 SourceContentSHA256，防止不同源码树被误配。
	if err := os.WriteFile(filepath.Join(repo, "desktop", "frontend", "src", "App.tsx"), []byte("export function App() { return 'v2'; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, changedMod, changedHash, err := buildSource(repo)
	if err != nil {
		t.Fatalf("源码修改后 buildSource 失败：%v", err)
	}
	if !changedMod || changedHash == coreHash {
		t.Fatalf("修改前端源码未触发 SourceContentSHA256 变更：mod=%v hash=%q", changedMod, changedHash)
	}

	// 4. LICENSE、packaging/NOTICE、third_party 存在时必须纳入哈希，且拒绝符号链接。
	prevHash := changedHash
	for _, item := range []struct{ rel, body1, body2 string }{
		{"LICENSE", "MIT v1\n", "MIT v2\n"},
		{"packaging/NOTICE", "NOTICE v1\n", "NOTICE v2\n"},
		{"third_party/m1ddc/README.md", "README v1\n", "README v2\n"},
	} {
		full := filepath.Join(repo, filepath.FromSlash(item.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(item.body1), 0644); err != nil {
			t.Fatal(err)
		}
		_, _, h1, err := buildSource(repo)
		if err != nil || h1 == prevHash {
			t.Fatalf("新增 %s 应改变 SourceContentSHA256：prev=%q got=%q err=%v", item.rel, prevHash, h1, err)
		}
		if err := os.WriteFile(full, []byte(item.body2), 0644); err != nil {
			t.Fatal(err)
		}
		_, _, h2, err := buildSource(repo)
		if err != nil || h2 == h1 {
			t.Fatalf("修改 %s 应改变 SourceContentSHA256：h1=%q h2=%q err=%v", item.rel, h1, h2, err)
		}
		prevHash = h2
	}
	t.Run("third_party_symlink_rejected", func(t *testing.T) {
		mustSymlinkOrSkipNonCIWindows(t, "m1ddc/README.md", filepath.Join(repo, "third_party", "link"))
		if _, _, _, err := buildSource(repo); err == nil {
			t.Fatal("third_party 存在符号链接时 buildSource 必须拒绝")
		}
	})
}

func TestGitReadOnlyArgsIncludesSafeDirectory(t *testing.T) {
	target := noticeTempDir(t)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		t.Fatal(err)
	}
	absTarget = filepath.Clean(absTarget)
	realTarget := absTarget
	if resolved, err := filepath.EvalSymlinks(absTarget); err == nil {
		realTarget = filepath.Clean(resolved)
	}

	args, err := gitReadOnlyArgs(target, "rev-parse", "--verify", "HEAD")
	if err != nil {
		t.Fatalf("gitReadOnlyArgs 失败：%v", err)
	}
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, "-c\x00safe.directory="+absTarget) {
		t.Fatalf("缺少绝对路径 safe.directory 参数：%v", args)
	}
	if realTarget != absTarget && !strings.Contains(joined, "-c\x00safe.directory="+realTarget) {
		t.Fatalf("缺少真实路径 safe.directory 参数：%v", args)
	}
	if !strings.Contains(joined, "-C\x00"+absTarget+"\x00rev-parse\x00--verify\x00HEAD") {
		t.Fatalf("缺少目标仓库与子命令参数：%v", args)
	}

	if runtime.GOOS != "windows" {
		linkParent := noticeTempDir(t)
		link := filepath.Join(linkParent, "repo-link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		absLink, err := filepath.Abs(link)
		if err != nil {
			t.Fatal(err)
		}
		absLink = filepath.Clean(absLink)
		linkArgs, err := gitReadOnlyArgs(link, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			t.Fatalf("符号链接目录 gitReadOnlyArgs 失败：%v", err)
		}
		linkJoined := strings.Join(linkArgs, "\x00")
		if !strings.Contains(linkJoined, "-c\x00safe.directory="+absLink) || !strings.Contains(linkJoined, "-c\x00safe.directory="+realTarget) {
			t.Fatalf("符号链接目录应同时包含原路径与真实路径 safe.directory：%v", linkArgs)
		}
	}
}

func TestBuildSourcePassesSafeDirectoryAndSurfacesStderr(t *testing.T) {
	repo := noticeTempDir(t)
	runGitFixture(t, repo, "init")
	runGitFixture(t, repo, "config", "user.name", "DisplayKVM Test")
	runGitFixture(t, repo, "config", "user.email", "test@displaykvm.local")

	files := map[string]string{
		"go.mod":                 "module " + projectModule + "\n\ngo 1.26.10\n",
		"cmd/displaykvm/main.go": "package main\nfunc main() {}\n",
		"internal/core/core.go":  "package core\n",
		"desktop/main.go":        "package main\nfunc main() {}\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "fixture")

	wantHeadBytes, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		t.Fatalf("读取预期 HEAD 失败：%v", err)
	}
	wantHead := strings.TrimSpace(string(wantHeadBytes))

	if runtime.GOOS != "windows" {
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatalf("未找到 git 可执行文件：%v", err)
		}
		wrapDir := noticeTempDir(t)
		tracePath := filepath.Join(wrapDir, "git-args.log")
		wrapScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$DISPLAYKVM_TEST_GIT_TRACE\"\nexec \"$DISPLAYKVM_TEST_REAL_GIT\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(wrapDir, "git"), []byte(wrapScript), 0755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DISPLAYKVM_TEST_GIT_TRACE", tracePath)
		t.Setenv("DISPLAYKVM_TEST_REAL_GIT", realGit)
		t.Setenv("PATH", wrapDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		rev, dirty, hash, err := buildSource(repo)
		if err != nil {
			t.Fatalf("干净仓库 buildSource 失败：%v", err)
		}
		if rev != wantHead || dirty || len(hash) != 64 {
			t.Fatalf("干净仓库 buildSource 结果不符：rev=%q(want %q) dirty=%v hash=%q", rev, wantHead, dirty, hash)
		}

		// 修改已跟踪文件后应检出 dirty=true。
		if err := os.WriteFile(filepath.Join(repo, "internal", "core", "core.go"), []byte("package core\n// dirty\n"), 0644); err != nil {
			t.Fatal(err)
		}
		revDirty, dirtyAfter, _, err := buildSource(repo)
		if err != nil {
			t.Fatalf("脏仓库 buildSource 失败：%v", err)
		}
		if revDirty != wantHead || !dirtyAfter {
			t.Fatalf("脏仓库 buildSource 结果不符：rev=%q dirty=%v", revDirty, dirtyAfter)
		}

		traceBytes, err := os.ReadFile(tracePath)
		if err != nil {
			t.Fatalf("读取 git 调用记录失败：%v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(traceBytes)), "\n")
		if len(lines) != 4 {
			t.Fatalf("预期 4 次 git 只读调用（两次 buildSource），实际 %d 次：\n%s", len(lines), string(traceBytes))
		}
		absRepo, err := filepath.Abs(repo)
		if err != nil {
			t.Fatal(err)
		}
		absRepo = filepath.Clean(absRepo)
		for _, line := range lines {
			if !strings.Contains(line, "-c safe.directory="+absRepo) {
				t.Fatalf("git 调用缺少 safe.directory 参数：%q", line)
			}
		}
	} else {
		rev, dirty, hash, err := buildSource(repo)
		if err != nil {
			t.Fatalf("干净仓库 buildSource 失败：%v", err)
		}
		if rev != wantHead || dirty || len(hash) != 64 {
			t.Fatalf("干净仓库 buildSource 结果不符：rev=%q(want %q) dirty=%v hash=%q", rev, wantHead, dirty, hash)
		}
	}

	// 非 git 仓库应保留 git stderr 详情，而不是仅返回裸 exit status 128。
	// 写入指向不存在目录的 .git 指针文件，阻止 git 在 TMPDIR 位于仓库内时向上遍历命中父仓库。
	nonGitDir := noticeTempDir(t)
	if err := os.WriteFile(filepath.Join(nonGitDir, ".git"), []byte("gitdir: ./missing-git-dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = buildSource(nonGitDir)
	if err == nil {
		t.Fatal("非 git 目录 buildSource 应失败")
	}
	errMsg := err.Error()
	if !strings.Contains(errMsg, "无法记录实际构建提交") || !strings.Contains(errMsg, "stderr:") {
		t.Fatalf("git 失败错误应包含 stderr 排障详情：%q", errMsg)
	}
}

func TestNoticeAndReadmeContentConsistency(t *testing.T) {
	t.Parallel()
	noticeBytes, err := os.ReadFile(filepath.Join("..", "NOTICE"))
	if err != nil {
		t.Fatal(err)
	}
	notice := string(noticeBytes)
	for _, want := range []string{"m1ddc", "ddcutil", "busctl", "udevadm", "Windows"} {
		if !strings.Contains(notice, want) {
			t.Fatalf("packaging/NOTICE 缺少分形态说明关键字 %q：%s", want, notice)
		}
	}
	if strings.Contains(notice, "m1ddc和ddcutil由使用者自备") {
		t.Fatalf("packaging/NOTICE 仍含过时声明：%s", notice)
	}
	for _, src := range []string{"windows.go", "linux_desktop.go"} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{"-settings", "自动拉起", "~/.config/displaykvm/settings.json", "os.UserConfigDir()/DisplayKVM"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s README 文案缺少 %q", src, want)
			}
		}
		if strings.Contains(text, "-config") {
			t.Fatalf("%s README 文案仍残留旧 -config 参数", src)
		}
	}
}

func setupEndToEndTempRepo(t *testing.T) string {
	t.Helper()
	repo := noticeTempDir(t)
	runGitFixture(t, repo, "init")
	runGitFixture(t, repo, "config", "user.name", "DisplayKVM E2E")
	runGitFixture(t, repo, "config", "user.email", "e2e@displaykvm.local")

	files := map[string]string{
		"go.mod":                  "module " + projectModule + "\n\ngo 1.26.10\n",
		"LICENSE":                 "MIT License DisplayKVM\n",
		"packaging/NOTICE":        "DisplayKVM NOTICE\n",
		"internal/core/core.go":   "package core\n",
		"cmd/displaykvm/main.go":  "package main\nfunc main() {}\n",
		"cmd/displaykvmd/main.go": "package main\nfunc main() {}\n",
		"desktop/go.mod":          "module " + projectModule + "/desktop\n\ngo 1.26.10\n",
		"desktop/main.go":         "package main\nfunc main() {}\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// 复制仓库内真实 m1ddc 固定来源，供 darwin/arm64 端到端测试校验 bundledTools。
	m1ddcSrc := filepath.Join("..", "..", "third_party", "m1ddc")
	if err := copyTree(m1ddcSrc, filepath.Join(repo, "third_party", "m1ddc")); err != nil {
		t.Fatal(err)
	}
	runGitFixture(t, repo, "add", ".")
	runGitFixture(t, repo, "commit", "-m", "e2e init")
	writeValidFrontendLicensesFixture(t, repo)
	if err := os.MkdirAll(filepath.Join(repo, "desktop", ".cache", "gomod"), 0755); err != nil {
		t.Fatal(err)
	}
	return repo
}

func makeRunDir(t *testing.T, repo, id, owner string) string {
	t.Helper()
	runDir := filepath.Join(repo, "build", "out", id)
	for _, sub := range []string{"cache/gomod", "cache/build", "cache/tmp", "dist"} {
		if err := os.MkdirAll(filepath.Join(runDir, filepath.FromSlash(sub)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(runDir, ".displaykvm-run"), []byte(owner+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return runDir
}

func TestPackageCoreAndWindowsEndToEnd(t *testing.T) {
	repo := setupEndToEndTempRepo(t)
	tc := runtime.Version()
	rev, mod, sourceHash, err := buildSource(repo)
	if err != nil {
		t.Fatal(err)
	}

	// 构建最小 windows/arm64 核心双程序与桌面 GUI（纯 Go 无须交叉 C 工具链）。
	coreRun := makeRunDir(t, repo, "core-win-e2e", "displaykvm-core-v1")
	coreBinDir := filepath.Join(coreRun, "bin", "windows-arm64")
	if err := os.MkdirAll(coreBinDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, prog := range []string{"displaykvm", "displaykvmd"} {
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", filepath.Join(coreBinDir, prog+".exe"), "./cmd/"+prog)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=arm64", "CGO_ENABLED=0", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("编译 windows/arm64 %s 失败：%v\n%s", prog, err, out)
		}
	}
	binaries, err := coreBinaries(coreRun, tc)
	if err != nil {
		t.Fatalf("coreBinaries 失败：%v", err)
	}
	coreBuild := buildRecord{
		Schema:              1,
		Toolchain:           tc,
		VersionLabel:        "v1.0.0-e2e",
		SourceRevision:      rev,
		SourceModified:      mod,
		SourceContentSHA256: sourceHash,
		Binaries:            binaries,
	}
	if err := writeJSON(filepath.Join(coreRun, "build.json"), coreBuild); err != nil {
		t.Fatal(err)
	}

	// 1. packageCore 正向端到端 + 负向（未知字段、尾随字节、来源漂移）。
	if err := packageCore(repo, coreRun, tc); err != nil {
		t.Fatalf("packageCore 端到端失败：%v", err)
	}
	corePayload := filepath.Join(coreRun, "dist", "payload", "displaykvm-v1.0.0-e2e-windows-arm64")
	coreManifestRaw, err := os.ReadFile(filepath.Join(corePayload, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var coreManifest packageRecord
	if err := json.Unmarshal(coreManifestRaw, &coreManifest); err != nil {
		t.Fatal(err)
	}
	if len(coreManifest.FrontendLicenses) != 0 {
		t.Fatalf("core 归档不应包含 frontend_licenses：%+v", coreManifest.FrontendLicenses)
	}

	for _, tcNeg := range []struct {
		name   string
		mutate func(t *testing.T, runDir string)
	}{
		{"unknown-field", func(t *testing.T, runDir string) {
			p := filepath.Join(runDir, "build.json")
			raw, _ := os.ReadFile(p)
			_ = os.WriteFile(p, []byte(strings.Replace(string(raw), `"schema_version": 1,`, `"schema_version": 1, "evil": 1,`, 1)), 0644)
		}},
		{"trailing-data", func(t *testing.T, runDir string) {
			p := filepath.Join(runDir, "build.json")
			raw, _ := os.ReadFile(p)
			_ = os.WriteFile(p, append(raw, []byte("{}")...), 0644)
		}},
		{"source-drift", func(t *testing.T, runDir string) {
			bad := coreBuild
			bad.SourceContentSHA256 = strings.Repeat("f", 64)
			_ = os.Remove(filepath.Join(runDir, "build.json"))
			if err := writeJSON(filepath.Join(runDir, "build.json"), bad); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run("packageCore-"+tcNeg.name, func(t *testing.T) {
			badRun := makeRunDir(t, repo, "core-neg-"+tcNeg.name, "displaykvm-core-v1")
			_ = writeJSON(filepath.Join(badRun, "build.json"), coreBuild)
			tcNeg.mutate(t, badRun)
			if err := packageCore(repo, badRun, tc); err == nil {
				t.Fatalf("packageCore 负向 %s 应失败", tcNeg.name)
			}
		})
	}

	// 2. recordWindows + packageWindows 端到端。
	winBuildRun := makeRunDir(t, repo, "win-gui-e2e", "displaykvm-windows-build-v1")
	guiCmd := exec.Command("go", "build", "-tags", "production", "-trimpath", "-buildvcs=false", "-ldflags", "-H=windowsgui", "-o", filepath.Join(winBuildRun, "displaykvm.exe"), ".")
	guiCmd.Dir = filepath.Join(repo, "desktop")
	guiCmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=arm64", "CGO_ENABLED=0", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	if out, err := guiCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 windows/arm64 GUI 失败：%v\n%s", err, out)
	}
	if err := recordWindows(repo, winBuildRun, "v1.0.0-e2e", "windows-arm64", tc); err != nil {
		t.Fatalf("recordWindows 失败：%v", err)
	}
	winPkgRun := makeRunDir(t, repo, "win-pkg-e2e", "displaykvm-windows-v1")
	if err := packageWindows(repo, winPkgRun, filepath.Join(winBuildRun, "displaykvm.exe"), coreRun, tc); err != nil {
		t.Fatalf("packageWindows 端到端失败：%v", err)
	}
	winPayload := filepath.Join(winPkgRun, "dist", "payload", "displaykvm-desktop-v1.0.0-e2e-windows-arm64")
	winManifestRaw, err := os.ReadFile(filepath.Join(winPayload, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var winManifest packageRecord
	if err := json.Unmarshal(winManifestRaw, &winManifest); err != nil {
		t.Fatal(err)
	}
	if len(winManifest.FrontendLicenses) != 3 {
		t.Fatalf("Windows manifest 应含 3 条 frontend_licenses：%+v", winManifest.FrontendLicenses)
	}
	readmeRaw, err := os.ReadFile(filepath.Join(winPayload, "README.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-settings", "自动拉起", "~/.config/displaykvm/settings.json", "os.UserConfigDir()/DisplayKVM"} {
		if !strings.Contains(string(readmeRaw), want) {
			t.Fatalf("Windows 载荷 README.txt 缺少 %q：%s", want, readmeRaw)
		}
	}
}

func TestRecordDesktopAndPackageDesktopEndToEnd(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("macOS arm64 端到端测试仅在 darwin/arm64 运行")
	}
	repo := setupEndToEndTempRepo(t)
	tc := runtime.Version()

	app := filepath.Join(repo, "desktop", "bin", "DisplayKvm.app")
	macOS := filepath.Join(app, "Contents", "MacOS")
	res := filepath.Join(app, "Contents", "Resources")
	if err := os.MkdirAll(macOS, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(res, 0755); err != nil {
		t.Fatal(err)
	}
	// 构建三个真实 darwin/arm64 CGO=1 Go 程序。
	cgoEnv := append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=1", "CGO_CFLAGS=-mmacosx-version-min=13.0", "CGO_LDFLAGS=-mmacosx-version-min=13.0", "MACOSX_DEPLOYMENT_TARGET=13.0", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
	for _, target := range []struct {
		dir, pkg, tags, out string
	}{
		{filepath.Join(repo, "desktop"), ".", "production", "displaykvm"},
		{repo, "./cmd/displaykvmd", "", "displaykvmd"},
		{repo, "./cmd/displaykvm", "", "displaykvm-cli"},
	} {
		args := []string{"build", "-trimpath", "-buildvcs=false"}
		if target.tags != "" {
			args = append(args, "-tags", target.tags)
		}
		args = append(args, "-o", filepath.Join(macOS, target.out), target.pkg)
		cmd := exec.Command("go", args...)
		cmd.Dir = target.dir
		cmd.Env = cgoEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("编译 %s 失败：%v\n%s", target.out, err, out)
		}
	}
	// 写入固定 m1ddc 占位 Mach-O + 真实来源与许可 + AppIcon + Info.plist 并执行 ad-hoc codesign。
	m1ddcDest := filepath.Join(res, "licenses", "m1ddc")
	if err := os.MkdirAll(m1ddcDest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(repo, "third_party", "m1ddc", "SOURCE.json"), filepath.Join(m1ddcDest, "SOURCE.json")); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(filepath.Join(repo, "third_party", "m1ddc", "upstream"), filepath.Join(m1ddcDest, "upstream")); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(repo, "third_party", "m1ddc", "upstream", "LICENSE"), filepath.Join(m1ddcDest, "LICENSE")); err != nil {
		t.Fatal(err)
	}
	// 编译最小真实 C arm64 Mach-O 作为 m1ddc 占位（非 Go 二进制），便于通过 codesign 与 bundledTools 校验。
	m1ddcSrcC := filepath.Join(noticeTempDir(t), "m1ddc_stub.c")
	if err := os.WriteFile(m1ddcSrcC, []byte("int main(void){return 0;}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m1ddcBin := filepath.Join(macOS, "m1ddc")
	clangCmd := exec.Command("/usr/bin/clang", "-arch", "arm64", "-mmacosx-version-min=13.0", "-o", m1ddcBin, m1ddcSrcC)
	if out, err := clangCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 m1ddc 占位 Mach-O 失败：%v\n%s", err, out)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", m1ddcBin).CombinedOutput(); err != nil {
		t.Fatalf("codesign m1ddc 失败：%v\n%s", err, out)
	}
	m1ddcHash, err := digest(m1ddcBin)
	if err != nil {
		t.Fatal(err)
	}
	var sources []licenseFile
	for _, s := range m1ddcUpstreamFiles {
		sources = append(sources, licenseFile{File: "Contents/Resources/licenses/m1ddc/upstream/" + s.File, SHA256: s.SHA256})
	}
	writeBundledManifest(t, app, nativeToolManifest{Schema: 1, Tools: []nativeToolRecord{{
		Name: "m1ddc", File: "Contents/MacOS/m1ddc", SHA256: m1ddcHash,
		GOOS: "darwin", GOARCH: "arm64", Version: "1.3.1",
		Repository: "https://github.com/waydabber/m1ddc", Tag: "v1.3.1",
		Commit: "7339ceebb03f691b1eaeb8471dca301d215d19c8", License: "MIT",
		SourceManifest: licenseFile{File: "Contents/Resources/licenses/m1ddc/SOURCE.json", SHA256: m1ddcSourceSHA256},
		Licenses:       []licenseFile{{File: "Contents/Resources/licenses/m1ddc/LICENSE", SHA256: m1ddcLicenseSHA256}},
		Sources:        sources,
	}}})
	if err := os.WriteFile(filepath.Join(res, "AppIcon.icns"), []byte("icns"), 0644); err != nil {
		t.Fatal(err)
	}
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>displaykvm</string>
  <key>CFBundleIdentifier</key><string>io.github.orzlee.displaykvm</string>
  <key>CFBundleShortVersionString</key><string>0.0.1</string>
  <key>CFBundleVersion</key><string>0.0.1</string>
  <key>LSMinimumSystemVersion</key><string>13.0.0</string>
  <key>DisplayKVMStartupVersion</key><string>1</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plistBody), 0644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"displaykvmd", "displaykvm-cli"} {
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", filepath.Join(macOS, p)).CombinedOutput(); err != nil {
			t.Fatalf("codesign %s 失败：%v\n%s", p, err, out)
		}
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign app 失败：%v\n%s", err, out)
	}

	// 1. 无外部快照时 packageDesktop 必须拒绝旧 .app。
	pkgRunNoSnap := makeRunDir(t, repo, "mac-pkg-nosnap", "displaykvm-desktop-v1")
	if err := packageDesktop(repo, pkgRunNoSnap, app, tc); err == nil {
		t.Fatal("缺少外部快照的旧 .app 必须被 packageDesktop 拒绝")
	}

	// 2. 通过 recordDesktop 写入默认隐藏快照 desktop/bin/.displaykvm-desktop-build.json。
	_, modBefore, hashBefore, err := buildSource(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordDesktop(repo, app, tc); err != nil {
		t.Fatalf("recordDesktop 失败：%v", err)
	}
	snapPath := filepath.Join(repo, "desktop", "bin", ".displaykvm-desktop-build.json")
	_, modAfter, hashAfter, err := buildSource(repo)
	if err != nil {
		t.Fatal(err)
	}
	if modBefore != modAfter || hashBefore != hashAfter {
		t.Fatalf("写入隐藏快照不应改变 buildSource：before=(%v,%s) after=(%v,%s)", modBefore, hashBefore, modAfter, hashAfter)
	}
	snap, err := readBuild(snapPath, tc)
	if err != nil {
		t.Fatalf("readBuild 快照失败：%v", err)
	}
	if len(snap.Binaries) != 3 ||
		snap.Binaries[0].File != "DisplayKvm.app/Contents/MacOS/displaykvm" ||
		snap.Binaries[1].File != "DisplayKvm.app/Contents/MacOS/displaykvmd" ||
		snap.Binaries[2].File != "DisplayKvm.app/Contents/MacOS/displaykvm-cli" {
		t.Fatalf("外部快照 binaries[].file 不符合 K03：%+v", snap.Binaries)
	}
	// 重复调用 recordDesktop 必须拒绝覆盖已有快照。
	if err := recordDesktop(repo, app, tc); err == nil {
		t.Fatal("recordDesktop 必须拒绝覆盖已有外部快照")
	}

	// 3. 正向 packageDesktop 端到端。
	pkgRun := makeRunDir(t, repo, "mac-pkg-e2e", "displaykvm-desktop-v1")
	if err := packageDesktop(repo, pkgRun, app, tc); err != nil {
		t.Fatalf("packageDesktop 端到端失败：%v", err)
	}
	payload := filepath.Join(pkgRun, "dist", "payload", "displaykvm-desktop-0.0.1-darwin-arm64")
	manifestRaw, err := os.ReadFile(filepath.Join(payload, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest packageRecord
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.FrontendLicenses) != 3 {
		t.Fatalf("macOS manifest 应含 3 条 frontend_licenses：%+v", manifest.FrontendLicenses)
	}
	sumsRaw, err := os.ReadFile(filepath.Join(payload, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fl := range manifest.FrontendLicenses {
		if !strings.Contains(string(sumsRaw), fl.SHA256+"  "+fl.File+"\n") {
			t.Fatalf("SHA256SUMS 缺少前端许可条目：%s", fl.File)
		}
	}

	// 4. 源码漂移后 packageDesktop 必须拒绝旧快照。
	if err := os.WriteFile(filepath.Join(repo, "cmd", "displaykvm", "main.go"), []byte("package main\n// changed\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	pkgRunDrift := makeRunDir(t, repo, "mac-pkg-drift", "displaykvm-desktop-v1")
	if err := packageDesktop(repo, pkgRunDrift, app, tc); err == nil {
		t.Fatal("源码变化后 packageDesktop 必须拒绝旧快照")
	}
}
