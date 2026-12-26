package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const linuxDesktopTags = "production,gtk3"

// linuxDesktopELF 静态核验 Linux 桌面可执行文件的 ELF64 架构、加载器与 glibc 2.36 基线，
// 不执行目标二进制，从而支持在 macOS 或其他架构上离线审计。
func linuxDesktopELF(name, arch string) error {
	info, err := regular(name)
	if err != nil {
		return err
	}
	if info.Mode()&0111 == 0 {
		return errors.New("Linux桌面程序缺少执行权限")
	}
	image, err := elf.Open(name)
	if err != nil {
		return fmt.Errorf("Linux桌面程序不是有效ELF：%w", err)
	}
	defer image.Close()
	machine, loader := elf.EM_X86_64, "/lib64/ld-linux-x86-64.so.2"
	if arch == "arm64" {
		machine, loader = elf.EM_AARCH64, "/lib/ld-linux-aarch64.so.1"
	} else if arch != "amd64" {
		return errors.New("未知Linux架构")
	}
	if image.Class != elf.ELFCLASS64 || image.Data != elf.ELFDATA2LSB || image.Machine != machine ||
		(image.Type != elf.ET_EXEC && image.Type != elf.ET_DYN) {
		return errors.New("Linux桌面程序架构、ELF64或可执行类型不匹配")
	}
	interp, interpCount := "", 0
	for _, segment := range image.Progs {
		if segment.Type == elf.PT_INTERP {
			interpCount++
			data, err := io.ReadAll(io.LimitReader(segment.Open(), 4096))
			if err != nil || interpCount > 1 {
				return errors.New("Linux桌面ELF加载器字段无效")
			}
			interp = strings.TrimSuffix(string(data), "\x00")
		}
	}
	if interpCount != 1 || interp != loader {
		return errors.New("Linux桌面ELF加载器不符合目标架构基线")
	}
	dependencies, err := image.ImportedLibraries()
	if err != nil || len(dependencies) == 0 {
		return errors.New("Linux桌面CGO程序必须具有可检查的动态依赖")
	}
	for _, dependency := range dependencies {
		if !linuxPath(dependency) || strings.Contains(dependency, "/") {
			return errors.New("Linux桌面ELF依赖含绝对路径或目录")
		}
		if strings.HasPrefix(dependency, "ld-linux-") && dependency != path.Base(loader) {
			return errors.New("Linux桌面ELF依赖含错误架构的系统加载器")
		}
	}
	// 只扫描动态表/动态符号表指向的 .dynstr 字符串表，避免误扫 Go 符号表，同时严格拦截超出 Debian 12 glibc 2.36 基线的符号版本。
	dynStrSections := map[int]bool{}
	for _, section := range image.Sections {
		if (section.Type == elf.SHT_DYNAMIC || section.Type == elf.SHT_DYNSYM) && int(section.Link) < len(image.Sections) {
			dynStrSections[int(section.Link)] = true
		}
	}
	for idx, section := range image.Sections {
		if section.Type != elf.SHT_STRTAB {
			continue
		}
		if len(dynStrSections) > 0 && !dynStrSections[idx] {
			continue
		}
		if section.Size > 32<<20 {
			return errors.New("Linux桌面ELF字符串表过大")
		}
		data, err := section.Data()
		if err != nil {
			return err
		}
		for _, match := range linuxGLIBCVersion.FindAllStringSubmatch(string(data), -1) {
			parts := strings.Split(match[1], ".")
			if len(parts) < 2 {
				return errors.New("Linux桌面不接受GLIBC_PRIVATE依赖")
			}
			major, _ := strconv.Atoi(parts[0])
			minor, _ := strconv.Atoi(parts[1])
			if major > 2 || major == 2 && (minor > 36 || minor == 36 && len(parts) > 2 && strings.Trim(strings.Join(parts[2:], ""), "0") != "") {
				return errors.New("Linux桌面ELF符号要求超过Debian 12 glibc 2.36基线")
			}
		}
	}
	return nil
}

// validateLinuxDesktopEntry 校验 freedesktop.org .desktop 桌面启动器语法与关键字段契约。
func validateLinuxDesktopEntry(filePath string) error {
	info, err := regular(filePath)
	if err != nil {
		return err
	}
	if info.Size() == 0 || info.Size() > 64<<10 {
		return errors.New("DisplayKvm.desktop 为空或过大")
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	return parseLinuxDesktopEntryBytes(data)
}

func parseLinuxDesktopEntryBytes(data []byte) error {
	if len(data) == 0 || !utf8.Valid(data) || strings.ContainsAny(string(data), "\x00\r") {
		return errors.New("DisplayKvm.desktop 含非法字符或非UTF-8编码")
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	inGroup := false
	values := make(map[string]string)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !inGroup {
			if line != "[Desktop Entry]" {
				return errors.New("DisplayKvm.desktop 必须以 [Desktop Entry] 开头")
			}
			inGroup = true
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			return errors.New("DisplayKvm.desktop 不允许包含额外分组")
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return errors.New("DisplayKvm.desktop 键值对格式无效")
		}
		if _, dup := values[key]; dup {
			return fmt.Errorf("DisplayKvm.desktop 存在重复键：%s", key)
		}
		values[key] = val
	}
	if !inGroup {
		return errors.New("DisplayKvm.desktop 缺少 [Desktop Entry] 节头")
	}
	if values["Type"] != "Application" || values["Name"] != "DisplayKVM" || values["Icon"] != "displaykvm" || values["Terminal"] != "false" || values["StartupWMClass"] != "displaykvm" {
		return errors.New("DisplayKvm.desktop 核心字段不符合 freedesktop.org 约定")
	}
	execVal := values["Exec"]
	if execVal != "displaykvm" && !strings.HasPrefix(execVal, "displaykvm ") {
		return errors.New("DisplayKvm.desktop Exec 字段必须指向 displaykvm")
	}
	categories := values["Categories"]
	if categories == "" || !strings.HasSuffix(categories, ";") {
		return errors.New("DisplayKvm.desktop Categories 字段格式无效")
	}
	catSet := map[string]bool{}
	for _, cat := range strings.Split(strings.TrimSuffix(categories, ";"), ";") {
		if cat == "" {
			return errors.New("DisplayKvm.desktop Categories 含空分类")
		}
		catSet[cat] = true
	}
	if !catSet["Utility"] || !catSet["Settings"] || !catSet["System"] {
		return errors.New("DisplayKvm.desktop Categories 缺少预期主分类")
	}
	return nil
}

// validateLinuxDesktopIcon 校验 Linux 应用图标为合法且尺寸固定为 512x512 的 PNG。
func validateLinuxDesktopIcon(filePath string) error {
	info, err := regular(filePath)
	if err != nil {
		return err
	}
	if info.Size() == 0 || info.Size() > 8<<20 {
		return errors.New("displaykvm.png 为空或过大")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return fmt.Errorf("displaykvm.png 不是有效PNG：%w", err)
	}
	if cfg.Width != 512 || cfg.Height != 512 {
		return fmt.Errorf("displaykvm.png 尺寸必须为512x512（当前：%dx%d）", cfg.Width, cfg.Height)
	}
	return nil
}

// verifyLinuxDesktopStageWhitelist 严格限制暂存目录只能包含预期三份原件，拒绝任意夹带文件或链接。
func verifyLinuxDesktopStageWhitelist(stageDir string) error {
	if err := noLinks(stageDir); err != nil {
		return err
	}
	expected := map[string]bool{
		"displaykvm":         false,
		"DisplayKvm.desktop": false,
		"displaykvm.png":     false,
	}
	err := filepath.WalkDir(stageDir, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := noLinks(p); err != nil {
			return err
		}
		rel, err := filepath.Rel(stageDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			if !entry.IsDir() {
				return errors.New("Linux桌面暂存目录无效")
			}
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return fmt.Errorf("Linux桌面暂存目录含未允许的目录或特殊文件：%s", rel)
		}
		if _, ok := expected[rel]; !ok {
			return fmt.Errorf("Linux桌面暂存目录含未允许的文件：%s", rel)
		}
		expected[rel] = true
		return nil
	})
	if err != nil {
		return err
	}
	for name, seen := range expected {
		if !seen {
			return fmt.Errorf("Linux桌面暂存目录缺少必需文件：%s", name)
		}
	}
	return nil
}

// verifyLinuxDesktopPayloadWhitelist 严格核验打包目录仅含白名单内的顶层文件及许可子树。
func verifyLinuxDesktopPayloadWhitelist(payloadDir string) error {
	if err := noLinks(payloadDir); err != nil {
		return err
	}
	requiredTop := map[string]bool{
		"displaykvm":         false,
		"DisplayKvm.desktop": false,
		"displaykvm.png":     false,
		"LICENSE":            false,
		"NOTICE":             false,
		"README.txt":         false,
		"manifest.json":      false,
		"SHA256SUMS":         false,
	}
	hasProjectLicense := false
	hasGoLicense := false
	hasFrontendLicense := false
	err := filepath.WalkDir(payloadDir, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := noLinks(p); err != nil {
			return err
		}
		rel, err := filepath.Rel(payloadDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if entry.IsDir() {
			if rel == "licenses" || rel == "licenses/displaykvm-desktop" || strings.HasPrefix(rel, "licenses/displaykvm-desktop/") {
				return nil
			}
			return fmt.Errorf("Linux桌面载荷含未允许目录：%s", rel)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("Linux桌面载荷含非常规文件：%s", rel)
		}
		if _, ok := requiredTop[rel]; ok {
			requiredTop[rel] = true
			return nil
		}
		if strings.HasPrefix(rel, "licenses/displaykvm-desktop/") {
			if rel == "licenses/displaykvm-desktop/project/LICENSE" {
				hasProjectLicense = true
			}
			if rel == "licenses/displaykvm-desktop/go/LICENSE" {
				hasGoLicense = true
			}
			if rel == "licenses/displaykvm-desktop/frontend/frontend-licenses.json" {
				hasFrontendLicense = true
			}
			return nil
		}
		return fmt.Errorf("Linux桌面载荷含未允许文件：%s", rel)
	})
	if err != nil {
		return err
	}
	for name, seen := range requiredTop {
		if !seen {
			return fmt.Errorf("Linux桌面载荷缺少必需文件：%s", name)
		}
	}
	if !hasProjectLicense || !hasGoLicense || !hasFrontendLicense {
		return errors.New("Linux桌面载荷缺少项目许可、Go工具链许可或前端许可清单")
	}
	return nil
}

func recordLinuxDesktop(repo, runDir, version, target, expectedToolchain string) error {
	if !validLabel(version) || (target != "linux-amd64" && target != "linux-arm64") {
		return errors.New("Linux桌面版本或目标无效")
	}
	arch := strings.TrimPrefix(target, "linux-")
	stageDir := filepath.Join(runDir, "stage")
	if err := verifyLinuxDesktopStageWhitelist(stageDir); err != nil {
		return err
	}
	binPath := filepath.Join(stageDir, "displaykvm")
	if err := linuxDesktopELF(binPath, arch); err != nil {
		return err
	}
	if err := validateLinuxDesktopEntry(filepath.Join(stageDir, "DisplayKvm.desktop")); err != nil {
		return err
	}
	if err := validateLinuxDesktopIcon(filepath.Join(stageDir, "displaykvm.png")); err != nil {
		return err
	}
	record, _, err := inspect(binPath, "stage/displaykvm", expectedToolchain, projectModule+"/desktop", "linux", arch, "1", linuxDesktopTags)
	if err != nil {
		return err
	}
	if record.Main.Path != projectModule+"/desktop" {
		return errors.New("Linux桌面不属于桌面模块")
	}
	revision, modified, sourceHash, err := buildSource(repo)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, "build.json"), buildRecord{
		Schema:              1,
		Toolchain:           expectedToolchain,
		VersionLabel:        version,
		SourceRevision:      revision,
		SourceModified:      modified,
		SourceContentSHA256: sourceHash,
		Binaries:            []binaryRecord{record},
	})
}

func linuxDesktopInput(repo, app string) (string, string, error) {
	if !filepath.IsAbs(app) {
		app = filepath.Join(repo, app)
	}
	app = filepath.Clean(app)
	stageDir := filepath.Dir(app)
	buildRun := filepath.Dir(stageDir)
	if filepath.Base(app) != "displaykvm" || filepath.Base(stageDir) != "stage" ||
		filepath.Dir(buildRun) != filepath.Join(repo, "build", "out") || !validLabel(filepath.Base(buildRun)) {
		return "", "", errors.New("Linux桌面输入必须为build/out单个构建编号内的stage/displaykvm")
	}
	if err := noLinks(buildRun); err != nil {
		return "", "", err
	}
	marker := filepath.Join(buildRun, ".displaykvm-run")
	if _, err := regular(marker); err != nil {
		return "", "", err
	}
	owner, err := os.ReadFile(marker)
	if err != nil {
		return "", "", err
	}
	if string(owner) != "displaykvm-linux-desktop-build-v1\n" {
		return "", "", errors.New("Linux桌面构建目录身份不匹配")
	}
	if _, err := regular(app); err != nil {
		return "", "", err
	}
	return app, buildRun, nil
}

func validateLinuxDesktopBuildRecord(gui buildRecord) (binaryRecord, error) {
	if len(gui.Binaries) != 1 || gui.SourceRevision == "" || !linuxHash(gui.SourceContentSHA256) {
		return binaryRecord{}, errors.New("Linux桌面构建记录缺少唯一二进制或完整来源摘要")
	}
	g := gui.Binaries[0]
	if g.Entry != projectModule+"/desktop" || g.Main.Path != projectModule+"/desktop" ||
		g.File != "stage/displaykvm" || g.GOOS != "linux" || (g.GOARCH != "amd64" && g.GOARCH != "arm64") ||
		g.CGO != "1" || !buildTagsMatch(g.Tags, linuxDesktopTags) {
		return binaryRecord{}, errors.New("Linux桌面角色、架构、CGO或构建标签契约不符")
	}
	return g, nil
}

func packageLinuxDesktop(repo, runDir, app, expectedToolchain string) error {
	binPath, buildRun, err := linuxDesktopInput(repo, app)
	if err != nil {
		return err
	}
	stageDir := filepath.Dir(binPath)
	if err := verifyLinuxDesktopStageWhitelist(stageDir); err != nil {
		return err
	}
	gui, err := readBuild(filepath.Join(buildRun, "build.json"), expectedToolchain)
	if err != nil {
		return err
	}
	record, err := validateLinuxDesktopBuildRecord(gui)
	if err != nil {
		return err
	}
	revision, modified, sourceHash, err := buildSource(repo)
	if err != nil {
		return err
	}
	if gui.SourceRevision != revision || gui.SourceModified != modified || gui.SourceContentSHA256 != sourceHash {
		return errors.New("Linux桌面构建来源与当前源码树不一致")
	}
	if err := linuxDesktopELF(binPath, record.GOARCH); err != nil {
		return err
	}
	desktopEntry := filepath.Join(stageDir, "DisplayKvm.desktop")
	desktopIcon := filepath.Join(stageDir, "displaykvm.png")
	if err := validateLinuxDesktopEntry(desktopEntry); err != nil {
		return err
	}
	if err := validateLinuxDesktopIcon(desktopIcon); err != nil {
		return err
	}
	actualGUI, _, err := inspect(binPath, "stage/displaykvm", expectedToolchain, projectModule+"/desktop", "linux", record.GOARCH, "1", linuxDesktopTags)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(actualGUI, record) {
		return errors.New("Linux桌面程序已偏离构建记录")
	}

	name := "displaykvm-desktop-" + gui.VersionLabel + "-linux-" + record.GOARCH
	payload, err := preparePayload(repo, runDir, name)
	if err != nil {
		return err
	}
	gomodCache := filepath.Join(repo, "desktop", ".cache", "gomod")
	if err := noLinks(gomodCache); err != nil {
		return err
	}
	destBin := filepath.Join(payload, "displaykvm")
	if err := copyFile(binPath, destBin); err != nil {
		return err
	}
	copiedHash, err := digest(destBin)
	if err != nil {
		return err
	}
	if copiedHash != record.SHA256 {
		return errors.New("Linux桌面程序在复制期间变化")
	}
	if err := copyFile(desktopEntry, filepath.Join(payload, "DisplayKvm.desktop")); err != nil {
		return err
	}
	if err := copyFile(desktopIcon, filepath.Join(payload, "displaykvm.png")); err != nil {
		return err
	}
	record.File = "displaykvm"
	if err := collectLicenses(repo, runDir, gomodCache, payload, "licenses/displaykvm-desktop", expectedToolchain, &record, destBin); err != nil {
		return err
	}
	frontendLicenses, err := collectFrontendLicenses(repo, payload, "licenses/displaykvm-desktop")
	if err != nil {
		return err
	}

	readme := "Linux 桌面候选版（未签名；Debian 12 / glibc 2.36 基线，真实桌面运行、托盘、热键、登录启动与硬件仍待实机验收）\n" +
		"版本标签：" + gui.VersionLabel + "；目标：linux-" + record.GOARCH + "；源码提交：" + gui.SourceRevision + "\n" +
		"本包包含 Wails v3.1.0（GTK3 / WebKit2GTK 4.1）桌面界面 displaykvm、启动器 DisplayKvm.desktop 与图标 displaykvm.png。\n" +
		"运行前提：目标系统需提供 glibc >= 2.36、GTK 3、WebKit2GTK 4.1 及对应桌面会话环境，并搭配同架构 Linux 核心包内的 displaykvmd 后台使用。\n" +
		"安装建议：\n" +
		"  1. 将本包与同架构 Linux 核心包解压后，把 displaykvm（桌面）与 displaykvmd（后台）放入同一用户可控目录（例如 ~/.local/lib/displaykvm/ 或 ~/bin/）。\n" +
		"  2. 将 displaykvm.png 复制到 ~/.local/share/icons/hicolor/512x512/apps/displaykvm.png。\n" +
		"  3. 将 DisplayKvm.desktop 复制到 ~/.local/share/applications/DisplayKvm.desktop，并按实际路径更新 Exec= 字段。\n" +
		"卸载方式：删除上述已复制文件与解压目录即可；默认设置文件保留于 ~/.config/displaykvm/settings.json，锁/历史/端点目录保留于 os.UserConfigDir()/DisplayKVM（即 $XDG_CONFIG_HOME/DisplayKVM，默认 ~/.config/DisplayKVM）。\n" +
		"首次启动：直接启动 displaykvm 时若未检测到正在运行的后台，会自动拉起同目录随包 displaykvmd；也可先在终端运行 displaykvmd -settings /absolute/settings.json，保持后台运行后再启动 displaykvm。\n" +
		"完整构建信息、来源与许可见 manifest.json、licenses/，文件校验见 SHA256SUMS。\n"
	if err := writeFile(filepath.Join(payload, "README.txt"), []byte(readme)); err != nil {
		return err
	}

	manifest := packageRecord{
		Schema: 1,
		Label:  gui.VersionLabel,
		Status: "candidate; unsigned; Linux desktop runtime/tray/hotkeys/login/hardware not verified",
		App: map[string]string{
			"target":                "linux-" + record.GOARCH,
			"baseline":              "debian-12-glibc-2.36",
			"desktop_entry":         "DisplayKvm.desktop",
			"icon":                  "displaykvm.png",
			"source_revision":       gui.SourceRevision,
			"source_modified":       fmt.Sprint(gui.SourceModified),
			"source_content_sha256": gui.SourceContentSHA256,
			"gui_build_run":         filepath.Base(buildRun),
			"runtime_requirements":  "glibc >= 2.36; GTK 3 + WebKit2GTK 4.1; pair with matching Linux core displaykvmd",
		},
		Binaries:         []binaryRecord{record},
		FrontendLicenses: frontendLicenses,
	}
	if err := finishPayload(payload, manifest); err != nil {
		return err
	}
	if err := verifyLinuxDesktopPayloadWhitelist(payload); err != nil {
		return err
	}
	archive, err := makeArchive(payload, filepath.Join(runDir, "dist"), false)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, "dist", "archives.json"), []archiveRecord{archive})
}

// verifyLinuxDesktopArchive 在不解压落盘的情况下流式核验 Linux 桌面 tar.gz 归档白名单、
// 清单字段、.desktop 语法、512x512 PNG 图标以及 SHA256SUMS 一致性。
func verifyLinuxDesktopArchive(archivePath, version, arch string) error {
	if !validLabel(version) || (arch != "amd64" && arch != "arm64") {
		return errors.New("Linux桌面归档版本或架构参数无效")
	}
	rootName := "displaykvm-desktop-" + version + "-linux-" + arch
	if filepath.Base(archivePath) != rootName+".tar.gz" {
		return errors.New("Linux桌面归档文件名与版本或架构不符")
	}
	if _, err := regular(archivePath); err != nil {
		return err
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	requiredTop := map[string]bool{
		"displaykvm":         false,
		"DisplayKvm.desktop": false,
		"displaykvm.png":     false,
		"LICENSE":            false,
		"NOTICE":             false,
		"README.txt":         false,
		"manifest.json":      false,
		"SHA256SUMS":         false,
	}
	seenEntries := map[string]bool{}
	actualHashes := map[string]string{}
	var manifestBytes, sumsBytes, desktopBytes, iconBytes []byte
	hasProjectLicense := false
	hasGoLicense := false
	hasFrontendLicense := false

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := hdr.Name
		if !linuxPath(name) || seenEntries[name] {
			return fmt.Errorf("Linux桌面归档含重复或非法路径：%s", name)
		}
		seenEntries[name] = true
		if name == rootName {
			if hdr.Typeflag != tar.TypeDir {
				return errors.New("Linux桌面归档根条目必须为目录")
			}
			continue
		}
		if !strings.HasPrefix(name, rootName+"/") {
			return fmt.Errorf("Linux桌面归档含越界条目：%s", name)
		}
		rel := strings.TrimPrefix(name, rootName+"/")
		if hdr.Typeflag == tar.TypeDir {
			if rel == "licenses" || rel == "licenses/displaykvm-desktop" || strings.HasPrefix(rel, "licenses/displaykvm-desktop/") {
				continue
			}
			return fmt.Errorf("Linux桌面归档含未允许目录：%s", rel)
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("Linux桌面归档含链接或特殊条目：%s", rel)
		}
		allowed := false
		if _, ok := requiredTop[rel]; ok {
			requiredTop[rel] = true
			allowed = true
		} else if strings.HasPrefix(rel, "licenses/displaykvm-desktop/") {
			allowed = true
			if rel == "licenses/displaykvm-desktop/project/LICENSE" {
				hasProjectLicense = true
			}
			if rel == "licenses/displaykvm-desktop/go/LICENSE" {
				hasGoLicense = true
			}
			if rel == "licenses/displaykvm-desktop/frontend/frontend-licenses.json" {
				hasFrontendLicense = true
			}
		}
		if !allowed {
			return fmt.Errorf("Linux桌面归档含未允许文件：%s", rel)
		}
		if rel == "displaykvm" && hdr.Mode&0111 == 0 {
			return errors.New("Linux桌面归档内 displaykvm 缺少执行权限")
		}
		if hdr.Size <= 0 {
			return fmt.Errorf("Linux桌面归档文件为空：%s", rel)
		}
		h := sha256.New()
		switch rel {
		case "manifest.json", "SHA256SUMS", "DisplayKvm.desktop", "displaykvm.png":
			data, err := io.ReadAll(io.LimitReader(tr, 8<<20+1))
			if err != nil {
				return err
			}
			if int64(len(data)) > 8<<20 {
				return fmt.Errorf("Linux桌面归档元数据或资源文件过大：%s", rel)
			}
			h.Write(data)
			switch rel {
			case "manifest.json":
				manifestBytes = data
			case "SHA256SUMS":
				sumsBytes = data
			case "DisplayKvm.desktop":
				desktopBytes = data
			case "displaykvm.png":
				iconBytes = data
			}
		default:
			if _, err := io.Copy(h, tr); err != nil {
				return err
			}
		}
		if rel != "SHA256SUMS" {
			actualHashes[rel] = hex.EncodeToString(h.Sum(nil))
		}
	}

	for name, seen := range requiredTop {
		if !seen {
			return fmt.Errorf("Linux桌面归档缺少必需文件：%s", name)
		}
	}
	if !hasProjectLicense || !hasGoLicense || !hasFrontendLicense {
		return errors.New("Linux桌面归档缺少项目许可、Go工具链许可或前端许可清单")
	}
	if err := parseLinuxDesktopEntryBytes(desktopBytes); err != nil {
		return err
	}
	cfg, err := png.DecodeConfig(strings.NewReader(string(iconBytes)))
	if err != nil || cfg.Width != 512 || cfg.Height != 512 {
		return errors.New("Linux桌面归档内 displaykvm.png 无效或尺寸非512x512")
	}
	var manifest packageRecord
	dec := json.NewDecoder(strings.NewReader(string(manifestBytes)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return fmt.Errorf("Linux桌面归档manifest.json无效：%w", err)
	}
	if manifest.Schema != 1 || manifest.Label != version || manifest.App["target"] != "linux-"+arch ||
		manifest.App["baseline"] != "debian-12-glibc-2.36" || !linuxHash(manifest.App["source_content_sha256"]) ||
		len(manifest.Binaries) != 1 {
		return errors.New("Linux桌面归档manifest.json元数据不符合契约")
	}
	binRec := manifest.Binaries[0]
	if binRec.File != "displaykvm" || binRec.Entry != projectModule+"/desktop" ||
		binRec.GOOS != "linux" || binRec.GOARCH != arch || binRec.CGO != "1" ||
		!buildTagsMatch(binRec.Tags, linuxDesktopTags) || binRec.SHA256 != actualHashes["displaykvm"] {
		return errors.New("Linux桌面归档manifest.json二进制记录不匹配")
	}
	// 校验 SHA256SUMS 完整覆盖归档内除 SHA256SUMS 外的全部文件。
	sumLines := strings.Split(strings.TrimSuffix(string(sumsBytes), "\n"), "\n")
	if len(sumLines) != len(actualHashes) {
		return errors.New("Linux桌面归档SHA256SUMS条目数与文件数不符")
	}
	checked := map[string]bool{}
	for _, line := range sumLines {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 || !linuxHash(parts[0]) || checked[parts[1]] {
			return errors.New("Linux桌面归档SHA256SUMS格式无效或重复")
		}
		if actualHashes[parts[1]] != parts[0] {
			return fmt.Errorf("Linux桌面归档SHA256SUMS摘要不匹配：%s", parts[1])
		}
		checked[parts[1]] = true
	}
	return nil
}
