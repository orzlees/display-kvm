package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func makePNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.NRGBA{R: 56, G: 189, B: 248, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func validDesktopEntryBytes() []byte {
	return []byte(`[Desktop Entry]
Type=Application
Version=1.0
Name=DisplayKVM
GenericName=Display Input Switcher
Comment=Switch monitor inputs and DDC/CI controls between computers
Exec=displaykvm
Icon=displaykvm
Terminal=false
Categories=Utility;Settings;System;
StartupNotify=true
StartupWMClass=displaykvm
`)
}

func TestLinuxDesktopAssetsInRepoAreValid(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	desktopEntry := filepath.Join(repoRoot, "desktop", "build", "linux", "DisplayKvm.desktop")
	if err := validateLinuxDesktopEntry(desktopEntry); err != nil {
		t.Fatalf("仓库内 DisplayKvm.desktop 校验失败：%v", err)
	}
	desktopIcon := filepath.Join(repoRoot, "desktop", "build", "linux", "displaykvm.png")
	if err := validateLinuxDesktopIcon(desktopIcon); err != nil {
		t.Fatalf("仓库内 displaykvm.png 校验失败：%v", err)
	}
}

func TestBuildTagsMatchOrderIndependentAndStrict(t *testing.T) {
	cases := []struct {
		actual, expected string
		want             bool
	}{
		{"", "", true},
		{"production", "production", true},
		{"production,gtk3", "production,gtk3", true},
		{"gtk3,production", "production,gtk3", true},
		{"production", "production,gtk3", false},
		{"gtk3", "production,gtk3", false},
		{"production,gtk3,purego", "production,gtk3", false},
		{"production,gtk3,gtk3", "production,gtk3", false},
		{"production, gtk3", "production,gtk3", false},
		{"production,", "production", false},
	}
	for _, tc := range cases {
		if got := buildTagsMatch(tc.actual, tc.expected); got != tc.want {
			t.Fatalf("buildTagsMatch(%q, %q) = %v, want %v", tc.actual, tc.expected, got, tc.want)
		}
	}
}

func TestValidateBinaryBuildInfoAllowsLinuxDesktopCGOAndRejectsOthers(t *testing.T) {
	t.Parallel()
	const testToolchain = "go1.27.5"

	makeInfo := func(goVer, entry, mainPath, goos, goarch, cgo, tags string) *debug.BuildInfo {
		settings := []debug.BuildSetting{
			{Key: "GOOS", Value: goos},
			{Key: "GOARCH", Value: goarch},
			{Key: "CGO_ENABLED", Value: cgo},
			{Key: "-trimpath", Value: "true"},
			{Key: "CGO_CFLAGS", Value: "-O2 -g"},
			{Key: "CGO_LDFLAGS", Value: "-O2 -g"},
		}
		if tags != "" {
			settings = append(settings, debug.BuildSetting{Key: "-tags", Value: tags})
		}
		return &debug.BuildInfo{
			GoVersion: goVer,
			Path:      entry,
			Main:      debug.Module{Path: mainPath, Version: "(devel)"},
			Settings:  settings,
		}
	}

	for _, arch := range []string{"amd64", "arm64"} {
		for _, tags := range []string{"production,gtk3", "gtk3,production"} {
			t.Run("valid-"+arch+"-"+tags, func(t *testing.T) {
				t.Parallel()
				info := makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", arch, "1", tags)
				cgo, _, err := validateBinaryBuildInfo(info, testToolchain, projectModule+"/desktop", "linux", arch, []string{"1"}, linuxDesktopTags)
				if err != nil || cgo != "1" {
					t.Fatalf("合法 Linux 桌面构建信息应通过：cgo=%q err=%v", cgo, err)
				}
			})
		}
	}

	rejectCases := []struct {
		name string
		info *debug.BuildInfo
		arch string
	}{
		{"cgo-disabled", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", "amd64", "0", "production,gtk3"), "amd64"},
		{"missing-gtk3-tag", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", "amd64", "1", "production"), "amd64"},
		{"missing-production-tag", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", "amd64", "1", "gtk3"), "amd64"},
		{"extra-purego-tag", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", "amd64", "1", "production,gtk3,purego"), "amd64"},
		{"wrong-arch", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "linux", "arm64", "1", "production,gtk3"), "amd64"},
		{"wrong-os", makeInfo("go1.27.5", projectModule+"/desktop", projectModule+"/desktop", "darwin", "arm64", "1", "production,gtk3"), "arm64"},
		{"toolchain-below-min", makeInfo("go1.27.4", projectModule+"/desktop", projectModule+"/desktop", "linux", "amd64", "1", "production,gtk3"), "amd64"},
		{"linux-core-cgo-rejected", makeInfo("go1.27.5", projectModule+"/cmd/displaykvmd", projectModule, "linux", "amd64", "1", "production,gtk3"), "amd64"},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, _, err := validateBinaryBuildInfo(tc.info, testToolchain, projectModule+"/desktop", "linux", tc.arch, []string{"1"}, linuxDesktopTags); err == nil {
				t.Fatalf("不合规的 Linux 桌面构建信息被接受：%s", tc.name)
			}
		})
	}
}

func TestLinuxDesktopELFValidation(t *testing.T) {
	// NTFS 无法区分 0755 与 0644 POSIX 执行位，整组 ELF 执行位校验仅在 Unix 宿主运行。
	requirePOSIXExecBits(t)
	for _, tc := range []struct {
		name    string
		arch    string
		mode    os.FileMode
		data    []byte
		wantErr bool
	}{
		{
			name: "valid-amd64",
			arch: "amd64",
			mode: 0755,
			data: linuxTestELF(elf.EM_X86_64, []string{"libgtk-3.so.0", "libwebkit2gtk-4.1.so.0", "libX11.so.6", "libc.so.6", "GLIBC_2.36"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
		},
		{
			name: "valid-arm64",
			arch: "arm64",
			mode: 0755,
			data: linuxTestELF(elf.EM_AARCH64, []string{"libgtk-3.so.0", "libwebkit2gtk-4.1.so.0", "libX11.so.6", "libc.so.6", "GLIBC_2.36"}, "", []string{"/lib/ld-linux-aarch64.so.1"}),
		},
		{
			name:    "not-executable",
			arch:    "amd64",
			mode:    0644,
			data:    linuxTestELF(elf.EM_X86_64, []string{"libc.so.6"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "wrong-machine",
			arch:    "amd64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_AARCH64, []string{"libc.so.6"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "wrong-loader",
			arch:    "arm64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_AARCH64, []string{"libc.so.6"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "missing-loader",
			arch:    "amd64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_X86_64, []string{"libc.so.6"}, "", nil),
			wantErr: true,
		},
		{
			name:    "glibc-above-2.36",
			arch:    "amd64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_X86_64, []string{"libc.so.6", "GLIBC_2.38"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "glibc-private",
			arch:    "amd64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_X86_64, []string{"libc.so.6", "GLIBC_PRIVATE"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "absolute-needed",
			arch:    "amd64",
			mode:    0755,
			data:    linuxTestELF(elf.EM_X86_64, []string{"/usr/lib/libc.so.6"}, "", []string{"/lib64/ld-linux-x86-64.so.2"}),
			wantErr: true,
		},
		{
			name:    "non-elf",
			arch:    "amd64",
			mode:    0755,
			data:    []byte("not-an-elf"),
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(noticeTempDir(t), "displaykvm")
			if err := os.WriteFile(path, tc.data, tc.mode); err != nil {
				t.Fatal(err)
			}
			err := linuxDesktopELF(path, tc.arch)
			if (err != nil) != tc.wantErr {
				t.Fatalf("linuxDesktopELF(%s) err=%v, wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestLinuxDesktopEntryAndIconValidation(t *testing.T) {
	dir := noticeTempDir(t)
	validEntry := filepath.Join(dir, "DisplayKvm.desktop")
	if err := os.WriteFile(validEntry, validDesktopEntryBytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateLinuxDesktopEntry(validEntry); err != nil {
		t.Fatalf("合法 .desktop 应通过：%v", err)
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing-header", "Type=Application\nName=DisplayKVM\n"},
		{"extra-group", string(validDesktopEntryBytes()) + "\n[Desktop Action Extra]\nName=Extra\n"},
		{"duplicate-key", string(validDesktopEntryBytes()) + "Name=DisplayKVM\n"},
		{"wrong-exec", strings.Replace(string(validDesktopEntryBytes()), "Exec=displaykvm", "Exec=/tmp/evil", 1)},
		{"wrong-icon", strings.Replace(string(validDesktopEntryBytes()), "Icon=displaykvm", "Icon=other", 1)},
		{"wrong-wmclass", strings.Replace(string(validDesktopEntryBytes()), "StartupWMClass=displaykvm", "StartupWMClass=other", 1)},
		{"missing-trailing-semicolon", strings.Replace(string(validDesktopEntryBytes()), "Categories=Utility;Settings;System;", "Categories=Utility;Settings;System", 1)},
		{"crlf", strings.ReplaceAll(string(validDesktopEntryBytes()), "\n", "\r\n")},
	} {
		t.Run("entry-"+tc.name, func(t *testing.T) {
			p := filepath.Join(noticeTempDir(t), "DisplayKvm.desktop")
			if err := os.WriteFile(p, []byte(tc.body), 0644); err != nil {
				t.Fatal(err)
			}
			if err := validateLinuxDesktopEntry(p); err == nil {
				t.Fatalf("非法 .desktop 被接受：%s", tc.name)
			}
		})
	}

	validIcon := filepath.Join(dir, "displaykvm.png")
	if err := os.WriteFile(validIcon, makePNGBytes(t, 512, 512), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateLinuxDesktopIcon(validIcon); err != nil {
		t.Fatalf("合法 512x512 PNG 应通过：%v", err)
	}

	wrongSize := filepath.Join(dir, "wrong.png")
	if err := os.WriteFile(wrongSize, makePNGBytes(t, 256, 256), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateLinuxDesktopIcon(wrongSize); err == nil {
		t.Fatal("非 512x512 PNG 图标被接受")
	}

	notPNG := filepath.Join(dir, "notpng.png")
	if err := os.WriteFile(notPNG, []byte("not-a-png"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateLinuxDesktopIcon(notPNG); err == nil {
		t.Fatal("非 PNG 文件被接受")
	}
}

func TestLinuxDesktopStageAndPayloadWhitelists(t *testing.T) {
	makeStage := func(t *testing.T) string {
		t.Helper()
		stage := filepath.Join(noticeTempDir(t), "stage")
		if err := os.MkdirAll(stage, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, "displaykvm"), []byte("bin"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, "DisplayKvm.desktop"), validDesktopEntryBytes(), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, "displaykvm.png"), makePNGBytes(t, 512, 512), 0644); err != nil {
			t.Fatal(err)
		}
		return stage
	}

	t.Run("valid-stage", func(t *testing.T) {
		if err := verifyLinuxDesktopStageWhitelist(makeStage(t)); err != nil {
			t.Fatalf("合法暂存目录应通过：%v", err)
		}
	})
	t.Run("stage-extra-file", func(t *testing.T) {
		stage := makeStage(t)
		if err := os.WriteFile(filepath.Join(stage, "debug.log"), []byte("leak"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopStageWhitelist(stage); err == nil {
			t.Fatal("暂存目录多余文件必须被拒绝")
		}
	})
	t.Run("stage-missing-icon", func(t *testing.T) {
		stage := makeStage(t)
		if err := os.Remove(filepath.Join(stage, "displaykvm.png")); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopStageWhitelist(stage); err == nil {
			t.Fatal("缺少图标的暂存目录必须被拒绝")
		}
	})
	t.Run("stage-symlink", func(t *testing.T) {
		stage := makeStage(t)
		mustSymlinkOrSkipNonCIWindows(t, "displaykvm", filepath.Join(stage, "extra-link"))
		if err := verifyLinuxDesktopStageWhitelist(stage); err == nil {
			t.Fatal("含符号链接的暂存目录必须被拒绝")
		}
	})

	makePayload := func(t *testing.T) string {
		t.Helper()
		payload := filepath.Join(noticeTempDir(t), "displaykvm-desktop-v1.0.0-linux-amd64")
		files := map[string]struct {
			data []byte
			mode os.FileMode
		}{
			"displaykvm":                                      {[]byte("elf"), 0755},
			"DisplayKvm.desktop":                              {validDesktopEntryBytes(), 0644},
			"displaykvm.png":                                  {makePNGBytes(t, 512, 512), 0644},
			"LICENSE":                                         {[]byte("MIT"), 0644},
			"NOTICE":                                          {[]byte("NOTICE"), 0644},
			"README.txt":                                      {[]byte("README"), 0644},
			"manifest.json":                                   {[]byte("{}"), 0644},
			"SHA256SUMS":                                      {[]byte("sums"), 0644},
			"licenses/displaykvm-desktop/project/LICENSE":                 {[]byte("MIT"), 0644},
			"licenses/displaykvm-desktop/go/LICENSE":                      {[]byte("BSD"), 0644},
			"licenses/displaykvm-desktop/modules/abc/LICENSE":             {[]byte("MIT"), 0644},
			"licenses/displaykvm-desktop/frontend/frontend-licenses.json": {[]byte("{}"), 0644},
		}
		for rel, item := range files {
			full := filepath.Join(payload, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, item.data, item.mode); err != nil {
				t.Fatal(err)
			}
		}
		return payload
	}

	t.Run("valid-payload", func(t *testing.T) {
		if err := verifyLinuxDesktopPayloadWhitelist(makePayload(t)); err != nil {
			t.Fatalf("合法载荷目录应通过：%v", err)
		}
	})
	t.Run("payload-unexpected-file", func(t *testing.T) {
		p := makePayload(t)
		if err := os.WriteFile(filepath.Join(p, "unexpected.txt"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopPayloadWhitelist(p); err == nil {
			t.Fatal("载荷内未知文件必须被拒绝")
		}
	})
	t.Run("payload-unexpected-dir", func(t *testing.T) {
		p := makePayload(t)
		if err := os.MkdirAll(filepath.Join(p, "extra"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopPayloadWhitelist(p); err == nil {
			t.Fatal("载荷内未知目录必须被拒绝")
		}
	})
	t.Run("payload-missing-go-license", func(t *testing.T) {
		p := makePayload(t)
		if err := os.Remove(filepath.Join(p, "licenses", "displaykvm-desktop", "go", "LICENSE")); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopPayloadWhitelist(p); err == nil {
			t.Fatal("缺少 Go 许可的载荷必须被拒绝")
		}
	})
	t.Run("payload-missing-frontend-license", func(t *testing.T) {
		p := makePayload(t)
		if err := os.Remove(filepath.Join(p, "licenses", "displaykvm-desktop", "frontend", "frontend-licenses.json")); err != nil {
			t.Fatal(err)
		}
		if err := verifyLinuxDesktopPayloadWhitelist(p); err == nil {
			t.Fatal("缺少前端许可清单的载荷必须被拒绝")
		}
	})
}

func TestLinuxDesktopInputRequiresOwnedBoundedBuild(t *testing.T) {
	repo := noticeTempDir(t)
	stage := filepath.Join(repo, "build", "out", "linux-gui", "stage")
	if err := os.MkdirAll(stage, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(repo, "build", "out", "linux-gui", ".displaykvm-run")
	app := filepath.Join(stage, "displaykvm")
	if err := os.WriteFile(app, []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"displaykvm-core-v1\n", "displaykvm-windows-build-v1\n", "displaykvm-linux-desktop-v1\n"} {
		if err := os.WriteFile(marker, []byte(owner), 0644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := linuxDesktopInput(repo, app); err == nil {
			t.Fatalf("错误身份被接受：%q", owner)
		}
	}
	if err := os.WriteFile(marker, []byte("displaykvm-linux-desktop-build-v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gotApp, gotRun, err := linuxDesktopInput(repo, app)
	if err != nil || gotApp != app || gotRun != filepath.Join(repo, "build", "out", "linux-gui") {
		t.Fatalf("合法 Linux 桌面构建目录应通过：app=%q run=%q err=%v", gotApp, gotRun, err)
	}
	if _, _, err := linuxDesktopInput(repo, filepath.Join(repo, "build", "out", "linux-gui", "displaykvm")); err == nil {
		t.Fatal("不在 stage/ 目录下的路径被接受")
	}
}

func TestVerifyLinuxDesktopArchiveWhitelistAndChecksums(t *testing.T) {
	requirePOSIXExecBits(t)
	version, arch := "0.0.1-test", "amd64"
	rootName := "displaykvm-desktop-" + version + "-linux-" + arch
	buildFixtureArchive := func(t *testing.T, mutate func(payload string)) string {
		t.Helper()
		base := noticeTempDir(t)
		payload := filepath.Join(base, rootName)
		dist := filepath.Join(base, "dist")
		if err := os.MkdirAll(dist, 0755); err != nil {
			t.Fatal(err)
		}
		binData := linuxTestELF(elf.EM_X86_64, []string{"libgtk-3.so.0", "libc.so.6", "GLIBC_2.36"}, "", []string{"/lib64/ld-linux-x86-64.so.2"})
		binHashBytes := sha256.Sum256(binData)
		binHash := hex.EncodeToString(binHashBytes[:])

		files := map[string]struct {
			data []byte
			mode os.FileMode
		}{
			"displaykvm":                                  {binData, 0755},
			"DisplayKvm.desktop":                          {validDesktopEntryBytes(), 0644},
			"displaykvm.png":                              {makePNGBytes(t, 512, 512), 0644},
			"LICENSE":                                     {[]byte("MIT"), 0644},
			"NOTICE":                                      {[]byte("NOTICE"), 0644},
			"README.txt":                                  {[]byte("README"), 0644},
			"licenses/displaykvm-desktop/project/LICENSE":                 {[]byte("MIT"), 0644},
			"licenses/displaykvm-desktop/go/LICENSE":                      {[]byte("BSD"), 0644},
			"licenses/displaykvm-desktop/frontend/frontend-licenses.json": {[]byte("{}"), 0644},
		}
		for rel, item := range files {
			full := filepath.Join(payload, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, item.data, item.mode); err != nil {
				t.Fatal(err)
			}
		}
		manifest := packageRecord{
			Schema: 1,
			Label:  version,
			Status: "candidate; unsigned; Linux desktop runtime/tray/hotkeys/login/hardware not verified",
			App: map[string]string{
				"target":                "linux-" + arch,
				"baseline":              "debian-12-glibc-2.36",
				"desktop_entry":         "DisplayKvm.desktop",
				"icon":                  "displaykvm.png",
				"source_revision":       "0123456789abcdef",
				"source_modified":       "false",
				"source_content_sha256": strings.Repeat("a", 64),
			},
			Binaries: []binaryRecord{{
				File:      "displaykvm",
				SHA256:    binHash,
				GoVersion: runtime.Version(),
				Entry:     projectModule + "/desktop",
				GOOS:      "linux",
				GOARCH:    arch,
				CGO:       "1",
				Tags:      linuxDesktopTags,
				Main:      moduleRecord{Path: projectModule + "/desktop"},
			}},
		}
		if err := finishPayload(payload, manifest); err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(payload)
		}
		rec, err := makeArchive(payload, dist, false)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dist, rec.File)
	}

	t.Run("valid-archive", func(t *testing.T) {
		archivePath := buildFixtureArchive(t, nil)
		if err := verifyLinuxDesktopArchive(archivePath, version, arch); err != nil {
			t.Fatalf("合法 Linux 桌面归档应通过：%v", err)
		}
	})
	t.Run("unexpected-file-rejected", func(t *testing.T) {
		archivePath := buildFixtureArchive(t, func(payload string) {
			if err := os.WriteFile(filepath.Join(payload, "rogue.txt"), []byte("bad"), 0644); err != nil {
				t.Fatal(err)
			}
		})
		if err := verifyLinuxDesktopArchive(archivePath, version, arch); err == nil {
			t.Fatal("归档夹带未知文件必须被拒绝")
		}
	})
	t.Run("tampered-sha256sums-rejected", func(t *testing.T) {
		archivePath := buildFixtureArchive(t, func(payload string) {
			if err := os.WriteFile(filepath.Join(payload, "README.txt"), []byte("tampered"), 0644); err != nil {
				t.Fatal(err)
			}
		})
		if err := verifyLinuxDesktopArchive(archivePath, version, arch); err == nil {
			t.Fatal("SHA256SUMS 不匹配的归档必须被拒绝")
		}
	})
	t.Run("non-executable-binary-rejected", func(t *testing.T) {
		archivePath := buildFixtureArchive(t, func(payload string) {
			if err := os.Chmod(filepath.Join(payload, "displaykvm"), 0644); err != nil {
				t.Fatal(err)
			}
		})
		if err := verifyLinuxDesktopArchive(archivePath, version, arch); err == nil {
			t.Fatal("无执行权限的 displaykvm 必须被拒绝")
		}
	})
	t.Run("missing-frontend-license-rejected", func(t *testing.T) {
		archivePath := buildFixtureArchive(t, func(payload string) {
			if err := os.Remove(filepath.Join(payload, "licenses", "displaykvm-desktop", "frontend", "frontend-licenses.json")); err != nil {
				t.Fatal(err)
			}
		})
		if err := verifyLinuxDesktopArchive(archivePath, version, arch); err == nil || !strings.Contains(err.Error(), "前端许可清单") {
			t.Fatalf("缺少前端许可清单的归档必须因缺少前端许可清单被拒绝：%v", err)
		}
	})
}

func TestLinkedModulesLinuxDesktopCGODoesNotInjectDarwinFlags(t *testing.T) {
	repo, run := noticeTempDir(t), noticeTempDir(t)
	desktopDir := filepath.Join(repo, "desktop")
	if err := os.Mkdir(desktopDir, 0755); err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(run, "query.txt")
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
	fmt.Fprintf(&b, "GOOS=%s\nGOARCH=%s\nCGO_ENABLED=%s\nMACOSX_DEPLOYMENT_TARGET=%s\nCGO_CFLAGS=%s\nCGO_LDFLAGS=%s\n",
		os.Getenv("GOOS"), os.Getenv("GOARCH"), os.Getenv("CGO_ENABLED"),
		os.Getenv("MACOSX_DEPLOYMENT_TARGET"), os.Getenv("CGO_CFLAGS"), os.Getenv("CGO_LDFLAGS"))
	if err := os.WriteFile(os.Getenv("DISPLAYKVM_NOTICE_TEST_TRACE"), []byte(b.String()), 0644); err != nil {
		os.Exit(1)
	}
	fmt.Println(os.Getenv("DISPLAYKVM_NOTICE_TEST_MODULES"))
}
`
	buildFakeGoStub(t, run, stubBody)
	// 显式注入 macOS CI 环境变量，确保无外部环境变量时也能稳定回归验证剥离逻辑。
	t.Setenv("MACOSX_DEPLOYMENT_TARGET", "13.0")
	t.Setenv("CGO_CFLAGS", "-mmacosx-version-min=13.0")
	t.Setenv("CGO_LDFLAGS", "-mmacosx-version-min=13.0")
	pathEnv := replaceEnvVar(os.Environ(), "PATH", run+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PATH", strings.TrimPrefix(pathEnv[len(pathEnv)-1], "PATH="))
	t.Setenv("DISPLAYKVM_NOTICE_TEST_TRACE", trace)
	entry := projectModule + "/desktop"
	data, err := json.Marshal(listPackage{ImportPath: entry, Module: &listModule{Path: entry, Dir: desktopDir}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISPLAYKVM_NOTICE_TEST_MODULES", string(data))
	record := binaryRecord{Entry: entry, GOOS: "linux", GOARCH: "amd64", CGO: "1", Tags: linuxDesktopTags}
	info := &debug.BuildInfo{
		Main: debug.Module{Path: entry, Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "CGO_CFLAGS", Value: "-O2 -g"},
			{Key: "CGO_LDFLAGS", Value: "-O2 -g"},
		},
	}
	gomodCache := filepath.Join(run, "cache", "gomod")
	if _, err := linkedModules(repo, run, gomodCache, record, info); err != nil {
		t.Fatalf("Linux 桌面 CGO 依赖查询应通过：%v", err)
	}
	out, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "-tags=production,gtk3") || !strings.Contains(text, "GOOS=linux") || !strings.Contains(text, "CGO_ENABLED=1") {
		t.Fatalf("Linux 桌面 go list 参数缺失：%s", text)
	}
	if strings.Contains(text, "-mmacosx-version-min=13.0") || strings.Contains(text, "MACOSX_DEPLOYMENT_TARGET=13.0") ||
		!strings.Contains(text, "MACOSX_DEPLOYMENT_TARGET=\n") || !strings.Contains(text, "CGO_CFLAGS=\n") || !strings.Contains(text, "CGO_LDFLAGS=\n") {
		t.Fatalf("Linux 桌面 go list 不得注入或继承 macOS 部署标记：%s", text)
	}
}

func TestCIArtifactsCollectReleaseRequiresElevenPackages(t *testing.T) {
	var python string
	for _, candidate := range []string{"python3", "python"} {
		p, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		if out, err := exec.Command(p, "--version").CombinedOutput(); err == nil && strings.Contains(string(out), "Python 3.") {
			python = p
			break
		}
	}
	if python == "" {
		t.Skip("可用的 Python 3 不可用，跳过 ci-artifacts.py 11 包收集校验")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repoRoot, "build", "ci-artifacts.py")
	version := "0.0.1-test"

	writeArchiveWithSidecar := func(t *testing.T, dir, name string) {
		t.Helper()
		content := []byte("archive-fixture-" + name)
		sum := sha256.Sum256(content)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), content, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".sha256"), []byte(hex.EncodeToString(sum[:])+"  "+name+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	eleven := []string{
		"displaykvm-" + version + "-darwin-amd64.tar.gz",
		"displaykvm-" + version + "-darwin-arm64.tar.gz",
		"displaykvm-" + version + "-linux-amd64.tar.gz",
		"displaykvm-" + version + "-linux-arm64.tar.gz",
		"displaykvm-" + version + "-windows-amd64.zip",
		"displaykvm-" + version + "-windows-arm64.zip",
		"displaykvm-desktop-" + version + "-darwin-arm64.tar.gz",
		"displaykvm-desktop-" + version + "-windows-amd64.zip",
		"displaykvm-desktop-" + version + "-windows-arm64.zip",
		"displaykvm-desktop-" + version + "-linux-amd64.tar.gz",
		"displaykvm-desktop-" + version + "-linux-arm64.tar.gz",
	}

	t.Run("eleven-packages-accepted", func(t *testing.T) {
		work := noticeTempDir(t)
		inDir := filepath.Join(work, "in")
		outDir := filepath.Join(work, "out")
		for _, name := range eleven {
			writeArchiveWithSidecar(t, inDir, name)
		}
		cmd := exec.Command(python, script, "collect-release", "--version", version, "--artifacts", inDir, "--output", outDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("11 份完整候选归档应通过 collect-release：%v\n%s", err, out)
		}
		notes, err := os.ReadFile(filepath.Join(outDir, "RELEASE-NOTES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(notes), "DisplayKvm.desktop") {
			t.Fatalf("RELEASE-NOTES.txt 缺少 Linux 桌面说明：%s", notes)
		}
	})

	t.Run("nine-packages-missing-linux-desktop-rejected", func(t *testing.T) {
		work := noticeTempDir(t)
		inDir := filepath.Join(work, "in")
		outDir := filepath.Join(work, "out")
		for _, name := range eleven[:9] {
			writeArchiveWithSidecar(t, inDir, name)
		}
		cmd := exec.Command(python, script, "collect-release", "--version", version, "--artifacts", inDir, "--output", outDir)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("缺少 Linux 桌面的 9 份归档必须被拒绝：\n%s", out)
		}
	})

	t.Run("mismatched-macos-0.0.1-rejected", func(t *testing.T) {
		work := noticeTempDir(t)
		inDir := filepath.Join(work, "in")
		outDir := filepath.Join(work, "out")
		for _, name := range eleven {
			if name == "displaykvm-desktop-"+version+"-darwin-arm64.tar.gz" {
				name = "displaykvm-desktop-0.0.1-darwin-arm64.tar.gz"
			}
			writeArchiveWithSidecar(t, inDir, name)
		}
		cmd := exec.Command(python, script, "collect-release", "--version", version, "--artifacts", inDir, "--output", outDir)
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("macOS 桌面版本与发布版本不一致（0.0.1 vs %s）必须被拒绝：\n%s", version, out)
		}
	})
}
