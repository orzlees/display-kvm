package main

import (
	"debug/pe"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func windowsBuildFixture() (buildRecord, buildRecord) {
	gui := buildRecord{Schema: 1, Toolchain: toolchain, VersionLabel: "v1.0.0", SourceRevision: "0123456789abcdef", SourceContentSHA256: strings.Repeat("a", 64), Binaries: []binaryRecord{{File: "displaykvm.exe", Entry: projectModule + "/desktop", Main: moduleRecord{Path: projectModule + "/desktop"}, GOOS: "windows", GOARCH: "arm64", CGO: "0", Tags: "production"}}}
	core := buildRecord{Schema: 1, Toolchain: toolchain, VersionLabel: gui.VersionLabel, SourceRevision: gui.SourceRevision, SourceContentSHA256: gui.SourceContentSHA256, Binaries: []binaryRecord{
		{File: "bin/windows-arm64/displaykvm.exe", Entry: projectModule + "/cmd/displaykvm", Main: moduleRecord{Path: projectModule}, GOOS: "windows", GOARCH: "arm64", CGO: "0"},
		{File: "bin/windows-arm64/displaykvmd.exe", Entry: projectModule + "/cmd/displaykvmd", Main: moduleRecord{Path: projectModule}, GOOS: "windows", GOARCH: "arm64", CGO: "0"},
	}}
	return gui, core
}

func TestWindowsCompanionsKeepRolesAndArchitecture(t *testing.T) {
	gui, core := windowsBuildFixture()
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
			gui, core := windowsBuildFixture()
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

	// 2. 模拟前端依赖安装与构建完成后（含 node_modules 内部符号链接与前端 dist 产物）的 Windows GUI 构建阶段。
	generated := map[string]string{
		"desktop/frontend/node_modules/pkg/index.js":      "module.exports = 1;\n",
		"desktop/frontend/node_modules/pkg/bin.js":        "#!/usr/bin/env node\n",
		"desktop/uiassets/dist/index.html":                "<!doctype html><html></html>\n",
		"desktop/uiassets/dist/assets/index-abc123.js":    "console.log('bundle');\n",
		"desktop/frontend/dist/index.html":                "<!doctype html><html></html>\n",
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
	if err := os.Symlink("../pkg/bin.js", filepath.Join(binDir, "vite")); err != nil {
		t.Fatal(err)
	}

	winRev, winMod, winHash, err := buildSource(repo)
	if err != nil {
		t.Fatalf("含 node_modules 与前端 dist 时 buildSource 失败：%v", err)
	}
	if winRev != coreRev || winMod != coreMod || winHash != coreHash {
		t.Fatalf("core 与 windows 构建的 SourceContentSHA256 漂移：core=(%q,%v,%q) win=(%q,%v,%q)", coreRev, coreMod, coreHash, winRev, winMod, winHash)
	}

	// 验证 windowsCompanions 接受两阶段生成的相同来源摘要。
	gui, core := windowsBuildFixture()
	gui.SourceRevision, gui.SourceModified, gui.SourceContentSHA256 = winRev, winMod, winHash
	core.SourceRevision, core.SourceModified, core.SourceContentSHA256 = coreRev, coreMod, coreHash
	if _, err := windowsCompanions(gui, core); err != nil {
		t.Fatalf("相同源码树下 windowsCompanions 应通过：%v", err)
	}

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
}
