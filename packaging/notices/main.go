// notices只服务离线构建与许可收集，不属于产品入口，也不执行目标二进制。
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/macho"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"
)

const minToolchain = "go1.27.5"
const projectModule = "github.com/orzlee/displayKvm"

var (
	goReleaseVersionRe    = regexp.MustCompile(`^go(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:\.(0|[1-9][0-9]*))?$`)
	goPrereleaseVersionRe = regexp.MustCompile(`^go(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:beta|rc)[1-9][0-9]*$`)
)

type licenseFile struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// 与third_party/m1ddc/SOURCE.json的固定原字节对应；不能只信随包清单自报的哈希，
// 否则替换来源或许可后再重写清单仍会被接受。更新版本须同时审核源码、recipe与这些pin。
const m1ddcSourceSHA256 = "148224cba5b8e6b573db67d62570b24763fc78580a76152413e53d140a750407"
const m1ddcLicenseSHA256 = "b01d3d1de4baa142bb3746588e70814d04eae071d104f8aff580f88e30bb4547"

var m1ddcUpstreamFiles = [...]licenseFile{
	{File: "Makefile", SHA256: "336e0bd09cd6328fd9dfae08a018a9b349cfe25000c6a95f135da92df7a5c01d"},
	{File: "LICENSE", SHA256: m1ddcLicenseSHA256},
	{File: "README.md", SHA256: "d24debe644f97bfc92d309a2105e0248d2119359bb31380d7c5b1e7096f1a730"},
	{File: "headers/i2c.h", SHA256: "7e0ae57dccbe53d84ddbc4c10f3efc036a06269583b788a854a89f8de81d326d"},
	{File: "headers/ioregistry.h", SHA256: "10a4833144b6168afa978f8ac63da30fe6dc67df24d881f22cb58f8a6e2b5ad2"},
	{File: "headers/utils.h", SHA256: "fcd87a2495f5bb7ca1d86253e3bab7ee1758f939c079106bf81c8bcaf6599b64"},
	{File: "sources/i2c.m", SHA256: "0f21bfb03a9f851f4dec72d6df1eae1809fe8ec49b0b74d3f4b9be601c2902d6"},
	{File: "sources/ioregistry.m", SHA256: "39bbc789169aa1d7132bfc3da6005f8e5aeb41052195992181e7c61addcfe0a8"},
	{File: "sources/m1ddc.m", SHA256: "37794b3c9d0831796496a11500f33b12c3c1a05f781d94c90c9762727b50f678"},
}

type moduleRecord struct {
	Path        string        `json:"path"`
	Version     string        `json:"version"`
	Sum         string        `json:"sum,omitempty"`
	Replacement *moduleRecord `json:"replacement,omitempty"`
	Licenses    []licenseFile `json:"licenses,omitempty"`
}

type binaryRecord struct {
	File         string            `json:"file"`
	SHA256       string            `json:"sha256"`
	GoVersion    string            `json:"go_version"`
	Entry        string            `json:"entry"`
	GOOS         string            `json:"goos"`
	GOARCH       string            `json:"goarch"`
	CGO          string            `json:"cgo_enabled"`
	Tags         string            `json:"tags"`
	Settings     map[string]string `json:"settings"`
	Main         moduleRecord      `json:"main"`
	Dependencies []moduleRecord    `json:"dependencies"`
	GoLicense    []licenseFile     `json:"go_license,omitempty"`
}

// 原生工具不具备Go构建信息，单独记录固定来源和签名后的真实字节；不能将其混入Go入口清单。
// 来源清单与完整许可沿用file/sha256结构，复制到归档后仍可逐项复核，且不泄露本机源码路径。
type nativeToolRecord struct {
	Name           string        `json:"name"`
	File           string        `json:"file"`
	SHA256         string        `json:"sha256"`
	GOOS           string        `json:"goos"`
	GOARCH         string        `json:"goarch"`
	Version        string        `json:"version"`
	Repository     string        `json:"repository"`
	Tag            string        `json:"tag"`
	Commit         string        `json:"commit"`
	License        string        `json:"license"`
	SourceManifest licenseFile   `json:"source_manifest"`
	Licenses       []licenseFile `json:"licenses"`
	Sources        []licenseFile `json:"sources"`
}

type nativeToolManifest struct {
	Schema int                `json:"schema_version"`
	Tools  []nativeToolRecord `json:"tools"`
}

type buildRecord struct {
	Schema              int            `json:"schema_version"`
	Toolchain           string         `json:"toolchain"`
	VersionLabel        string         `json:"archive_label"`
	SourceRevision      string         `json:"source_revision,omitempty"`
	SourceModified      bool           `json:"source_modified,omitempty"`
	SourceContentSHA256 string         `json:"source_content_sha256,omitempty"`
	Binaries            []binaryRecord `json:"binaries"`
	LinuxPayloads       []licenseFile  `json:"linux_payloads,omitempty"`
}

type packageRecord struct {
	Schema           int                   `json:"schema_version"`
	Label            string                `json:"archive_label"`
	Status           string                `json:"status"`
	App              map[string]string     `json:"app,omitempty"`
	Binaries         []binaryRecord        `json:"binaries"`
	NativeTools      []nativeToolRecord    `json:"native_tools,omitempty"`
	LinuxPayload     *linuxPayloadManifest `json:"linux_payload,omitempty"`
	FrontendLicenses []licenseFile         `json:"frontend_licenses,omitempty"`
}

// K01 冻结的前端许可清单结构（精确 5/6/2 键，配合 DisallowUnknownFields 拒绝额外字段）。
type frontendLicenseFileEntry struct {
	Path   *string `json:"path"`
	SHA256 *string `json:"sha256"`
}

type frontendLicensePackage struct {
	Name         *string                    `json:"name"`
	Version      *string                    `json:"version"`
	License      *string                    `json:"license"`
	Integrity    *string                    `json:"integrity"`
	Dev          *bool                      `json:"dev"`
	LicenseFiles []frontendLicenseFileEntry `json:"license_files"`
}

type frontendLicenseManifest struct {
	SchemaVersion          *int                     `json:"schema_version"`
	Source                 *string                  `json:"source"`
	RuntimeDependencyCount *int                     `json:"runtime_dependency_count"`
	TotalLockedPackages    *int                     `json:"total_locked_packages"`
	Packages               []frontendLicensePackage `json:"packages"`
}

type listModule struct {
	Path    string
	Version string
	Sum     string
	Dir     string
	Replace *listModule
	Error   *struct{ Err string }
}

type listPackage struct {
	ImportPath string
	Dir        string
	Module     *listModule
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }
}

type archiveRecord struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "包装准备失败：", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return errors.New("缺少record-core、record-desktop、record-windows、record-linux-desktop、core、desktop、windows或linux-desktop模式")
	}
	mode := os.Args[1]
	switch mode {
	case "sign-manifest":
		return runSignManifest(os.Args[2:])
	case "verify-manifest":
		return runVerifyManifest(os.Args[2:])
	}
	flags := flag.NewFlagSet("notices", flag.ContinueOnError)
	repoFlag := flags.String("repo", "", "项目根")
	runFlag := flags.String("run", "", "本次独占目录")
	version := flags.String("version", "", "归档标签，不注入程序版本")
	app := flags.String("app", "", "既有macOS应用包、Windows桌面程序或Linux桌面程序")
	coreRun := flags.String("core-run", "", "Windows配套核心构建目录")
	target := flags.String("target", "", "Windows或Linux桌面目标")
	linuxRun := flags.String("linux-tools-run", "", "build/out下已完成的原生Linux工具目录")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("不接受位置参数")
	}
	repo, err := filepath.Abs(*repoFlag)
	if err != nil || *repoFlag == "" {
		return errors.New("缺少项目根")
	}
	actual, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		return fmt.Errorf("无法读取当前Go工具链版本：%w", err)
	}
	verifiedToolchain, err := validateToolchain(runtime.Version(), string(actual), os.Getenv("DISPLAYKVM_GO_VERSION"))
	if err != nil {
		return err
	}
	// record-desktop 支持默认 desktop/bin/DisplayKvm.app，不要求 --run 或 .displaykvm-run；
	// 路径合法性与快照映射统一由 desktopAppPath + desktopBuildSnapshotPath 收口。
	if mode == "record-desktop" {
		if *app == "" {
			return errors.New("缺少桌面应用包路径")
		}
		if *runFlag != "" || *version != "" || *coreRun != "" || *target != "" || *linuxRun != "" {
			return errors.New("record-desktop仅接受--repo与--app")
		}
		return recordDesktop(repo, *app, verifiedToolchain)
	}
	runDir, err := filepath.Abs(*runFlag)
	if err != nil || *runFlag == "" {
		return errors.New("缺少运行目录")
	}
	if filepath.Dir(runDir) != filepath.Join(repo, "build", "out") || !validLabel(filepath.Base(runDir)) {
		return errors.New("运行目录必须为build/out下的单个合法编号")
	}
	if err := noLinks(runDir); err != nil {
		return err
	}
	marker := filepath.Join(runDir, ".displaykvm-run")
	if _, err := regular(marker); err != nil {
		return err
	}
	owner, err := os.ReadFile(marker)
	if err != nil {
		return err
	}
	expectedOwner := "displaykvm-core-v1\n"
	switch mode {
	case "desktop":
		expectedOwner = "displaykvm-desktop-v1\n"
	case "record-windows":
		expectedOwner = "displaykvm-windows-build-v1\n"
	case "windows":
		expectedOwner = "displaykvm-windows-v1\n"
	case "record-linux-desktop":
		expectedOwner = "displaykvm-linux-desktop-build-v1\n"
	case "linux-desktop":
		expectedOwner = "displaykvm-linux-desktop-v1\n"
	}
	if string(owner) != expectedOwner {
		return errors.New("运行目录身份不匹配")
	}
	switch mode {
	case "record-core":
		if !validLabel(*version) {
			return errors.New("归档标签无效")
		}
		binaries, err := coreBinaries(runDir, verifiedToolchain)
		if err != nil {
			return err
		}
		if err := stageLinux(runDir, *linuxRun, binaries); err != nil {
			return err
		}
		linuxPayloads, err := linuxBuildRecords(runDir, binaries)
		if err != nil {
			return err
		}
		revision, modified, sourceHash, err := buildSource(repo)
		if err != nil {
			return err
		}
		return writeJSON(filepath.Join(runDir, "build.json"), buildRecord{Schema: 1, Toolchain: verifiedToolchain, VersionLabel: *version, SourceRevision: revision, SourceModified: modified, SourceContentSHA256: sourceHash, Binaries: binaries, LinuxPayloads: linuxPayloads})
	case "record-windows":
		return recordWindows(repo, runDir, *version, *target, verifiedToolchain)
	case "record-linux-desktop":
		return recordLinuxDesktop(repo, runDir, *version, *target, verifiedToolchain)
	case "core":
		return packageCore(repo, runDir, verifiedToolchain)
	case "desktop":
		return packageDesktop(repo, runDir, *app, verifiedToolchain)
	case "windows":
		return packageWindows(repo, runDir, *app, *coreRun, verifiedToolchain)
	case "linux-desktop":
		return packageLinuxDesktop(repo, runDir, *app, verifiedToolchain)
	default:
		return errors.New("未知模式")
	}
}

func validLabel(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	first := value[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// 每个路径分量都拒绝链接，既不跟随断链，也不接管用户放入的链接目录。
// 目录由shell以mkdir独占；这里不清理失败现场，不存在递归删除入口。
func noLinks(path string) error {
	path = filepath.Clean(path)
	for {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("路径包含符号链接")
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

func regular(path string) (fs.FileInfo, error) {
	if err := noLinks(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("只接受普通文件")
	}
	return info, nil
}

func digest(path string) (string, error) {
	if _, err := regular(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeFile(path string, data []byte) error {
	if err := noLinks(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	return errors.Join(writeErr, f.Close())
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, append(data, '\n'))
}

func copyFile(source, dest string) error {
	info, err := regular(source)
	if err != nil {
		return err
	}
	if err := noLinks(filepath.Dir(dest)); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	mode := fs.FileMode(0644)
	if info.Mode()&0111 != 0 {
		mode = 0755
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}

func copyTree(source, dest string) error {
	if err := noLinks(source); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("输入树含链接，拒绝包装或复制缓存")
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dest, rel)
		if entry.IsDir() {
			if err := os.MkdirAll(to, 0755); err != nil {
				return err
			}
			return noLinks(to)
		}
		return copyFile(path, to)
	})
}

func publicModule(module debug.Module) moduleRecord {
	r := moduleRecord{Path: module.Path, Version: module.Version, Sum: module.Sum}
	if module.Replace != nil {
		replacement := publicModule(*module.Replace)
		// 本地替换仅在依赖查询确认是项目核心后接受；清单不泄露绝对源目录。
		if replacement.Version == "" {
			replacement.Path = projectModule
			replacement.Version = "(local project)"
		}
		r.Replacement = &replacement
	}
	return r
}

func compareUintStrings(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// isAllowedGoVersion 严格对齐 K02 冻结语法（与 build/lib/common.sh 及 windows-native.ps1 一致）：
// - 正式版：go<major>.<minor>[.<patch>]，无前导零，且 >= (1, 27, 5)
// - 预发布：仅无 patch 段的 go<major>.<minor>(beta|rc)<n>（n >= 1 无前导零），且 major > 1 || (major == 1 && minor >= 28)
// - 拒绝 go1.28rc0 / go1.28beta0 / go1.28alpha1 / go1.28rc / go1.27.5-devel / +meta 等。
func isAllowedGoVersion(ver string) bool {
	if m := goReleaseVersionRe.FindStringSubmatch(ver); m != nil {
		major, minor, patch := m[1], m[2], m[3]
		if patch == "" {
			patch = "0"
		}
		if major == "0" {
			return false
		}
		if major == "1" {
			if minor == "27" {
				return compareUintStrings(patch, "5") >= 0
			}
			return compareUintStrings(minor, "28") >= 0
		}
		return true
	}
	if m := goPrereleaseVersionRe.FindStringSubmatch(ver); m != nil {
		major, minor := m[1], m[2]
		if major == "0" {
			return false
		}
		if major == "1" {
			return compareUintStrings(minor, "28") >= 0
		}
		return true
	}
	return false
}

func validateToolchain(runtimeVer, goEnvVer, override string) (string, error) {
	runtimeVer = strings.TrimSpace(runtimeVer)
	goEnvVer = strings.TrimSpace(goEnvVer)
	if !isAllowedGoVersion(runtimeVer) {
		return "", fmt.Errorf("辅助程序必须由 Go >= %s 构建且符合冻结版本语法（当前：%s）", minToolchain, runtimeVer)
	}
	if !isAllowedGoVersion(goEnvVer) {
		return "", fmt.Errorf("当前Go工具链必须 >= %s 且符合冻结版本语法（当前：%s）", minToolchain, goEnvVer)
	}
	if runtimeVer != goEnvVer {
		return "", fmt.Errorf("当前Go（%s）与辅助程序实际构建工具链（%s）不一致", goEnvVer, runtimeVer)
	}
	if override != "" {
		expected := override
		if !strings.HasPrefix(expected, "go") {
			expected = "go" + expected
		}
		if !isAllowedGoVersion(expected) {
			return "", fmt.Errorf("DISPLAYKVM_GO_VERSION 无效或低于 %s（当前：%s）", minToolchain, override)
		}
		if goEnvVer != expected {
			return "", fmt.Errorf("当前Go工具链（%s）与 DISPLAYKVM_GO_VERSION（%s）不符", goEnvVer, expected)
		}
	}
	return goEnvVer, nil
}

func allowedCoreCGO(goos, program string) []string {
	// macOS 本机架构构建的 displaykvmd 允许启用 CGO=1 以保留 IOKit USB/唤醒事件，
	// 交叉编译时为 CGO=0；其他平台及 displaykvm CLI 严格要求 CGO=0。
	if goos == "darwin" && program == "displaykvmd" {
		return []string{"0", "1"}
	}
	return []string{"0"}
}

// buildTagsMatch 按集合精确比较 Go -tags 参数，允许同一标签集合顺序不同（例如 production,gtk3 与 gtk3,production），
// 同时严格拒绝缺失、重复或额外未预期标签。
func buildTagsMatch(actual, expected string) bool {
	parse := func(raw string) ([]string, bool) {
		if raw == "" {
			return nil, true
		}
		parts := strings.Split(raw, ",")
		seen := make(map[string]bool, len(parts))
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if part == "" || strings.TrimSpace(part) != part || seen[part] {
				return nil, false
			}
			seen[part] = true
			out = append(out, part)
		}
		sort.Strings(out)
		return out, true
	}
	a, okA := parse(actual)
	b, okB := parse(expected)
	return okA && okB && reflect.DeepEqual(a, b)
}

func validateBinaryBuildInfo(info *debug.BuildInfo, expectedToolchain, entry, goos, goarch string, allowedCGO []string, tags string) (string, map[string]string, error) {
	settings := make(map[string]string)
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	actualCGO := settings["CGO_ENABLED"]
	cgoAllowed := false
	for _, candidate := range allowedCGO {
		if actualCGO == candidate {
			cgoAllowed = true
			break
		}
	}
	if info.GoVersion != expectedToolchain || info.Path != entry || settings["GOOS"] != goos || settings["GOARCH"] != goarch || !cgoAllowed || !buildTagsMatch(settings["-tags"], tags) || settings["-trimpath"] != "true" {
		return "", nil, errors.New("二进制工具链、入口、目标、CGO、标签或trimpath与构建契约不符")
	}
	if actualCGO == "1" {
		if goos == "darwin" {
			for _, key := range []string{"CGO_CFLAGS", "CGO_LDFLAGS"} {
				if value, ok := settings[key]; ok && value != "-mmacosx-version-min=13.0" {
					return "", nil, errors.New("CGO参数与构建契约不符")
				}
			}
		} else if !(goos == "linux" && entry == projectModule+"/desktop") {
			// 仅 macOS 目标与 Linux Wails GTK3 桌面允许启用 CGO；Linux/Windows 核心程序仍严格禁用 CGO。
			return "", nil, errors.New("仅darwin或linux桌面目标允许启用CGO")
		}
	}
	if info.Main.Path != projectModule && info.Main.Path != projectModule+"/desktop" {
		return "", nil, errors.New("二进制不属于项目模块")
	}
	return actualCGO, settings, nil
}

func inspect(path, publicPath, expectedToolchain, entry, goos, goarch, cgo, tags string) (binaryRecord, *debug.BuildInfo, error) {
	return inspectWithAllowedCGO(path, publicPath, expectedToolchain, entry, goos, goarch, []string{cgo}, tags)
}

func inspectWithAllowedCGO(path, publicPath, expectedToolchain, entry, goos, goarch string, allowedCGO []string, tags string) (binaryRecord, *debug.BuildInfo, error) {
	hash, err := digest(path)
	if err != nil {
		return binaryRecord{}, nil, err
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return binaryRecord{}, nil, err
	}
	actualCGO, settings, err := validateBinaryBuildInfo(info, expectedToolchain, entry, goos, goarch, allowedCGO, tags)
	if err != nil {
		return binaryRecord{}, nil, err
	}
	r := binaryRecord{File: filepath.ToSlash(publicPath), SHA256: hash, GoVersion: info.GoVersion, Entry: info.Path, GOOS: goos, GOARCH: goarch, CGO: actualCGO, Tags: tags, Main: publicModule(info.Main), Settings: make(map[string]string), Dependencies: []moduleRecord{}}
	// 只导出固定白名单，编译器选项中的本机目录或个人环境不会进入可分发清单。
	for _, key := range []string{"-buildmode", "-compiler", "-trimpath", "-tags", "GOOS", "GOARCH", "CGO_ENABLED", "GOAMD64", "GOARM64", "vcs", "vcs.revision", "vcs.time", "vcs.modified"} {
		if value, ok := settings[key]; ok {
			r.Settings[key] = value
		}
	}
	for _, module := range info.Deps {
		r.Dependencies = append(r.Dependencies, publicModule(*module))
	}
	return r, info, nil
}

func coreBinaries(runDir, expectedToolchain string) ([]binaryRecord, error) {
	root := filepath.Join(runDir, "bin")
	if err := noLinks(root); err != nil {
		return nil, err
	}
	targets, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, errors.New("核心目标为空")
	}
	var records []binaryRecord
	for _, target := range targets {
		parts := strings.Split(target.Name(), "-")
		if !target.IsDir() || len(parts) != 2 || !(parts[0] == "darwin" || parts[0] == "linux" || parts[0] == "windows") || !(parts[1] == "amd64" || parts[1] == "arm64") {
			return nil, errors.New("核心bin中存在未知目标或内容")
		}
		files, err := os.ReadDir(filepath.Join(root, target.Name()))
		if err != nil {
			return nil, err
		}
		if len(files) != 2 {
			return nil, errors.New("每个核心目标必须且只能含CLI和后台")
		}
		for _, program := range []string{"displaykvm", "displaykvmd"} {
			suffix := ""
			if parts[0] == "windows" {
				suffix = ".exe"
			}
			rel := filepath.Join("bin", target.Name(), program+suffix)
			r, _, err := inspectWithAllowedCGO(filepath.Join(runDir, rel), rel, expectedToolchain, projectModule+"/cmd/"+program, parts[0], parts[1], allowedCoreCGO(parts[0], program), "")
			if err != nil {
				return nil, err
			}
			records = append(records, r)
		}
	}
	return records, nil
}

func commandEnv(overrides map[string]string, remove ...string) []string {
	removed := make(map[string]struct{}, len(remove))
	for _, key := range remove {
		removed[key] = struct{}{}
	}
	var env []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if _, drop := removed[key]; drop {
			continue
		}
		if _, replaced := overrides[key]; !replaced {
			env = append(env, item)
		}
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

func linkedModules(repo, runDir, gomodCache string, record binaryRecord, info *debug.BuildInfo) (map[string]*listModule, error) {
	dir, pkg := repo, "./cmd/"+filepath.Base(record.Entry)
	// 桌面包内后台也启用CGO以保留原生事件能力；CGO不能再用来判断所属模块。
	// 只按已核实的实际入口选择桌面模块，后台和CLI继续从根模块查询各自依赖。
	if record.Entry == projectModule+"/desktop" {
		dir, pkg = filepath.Join(repo, "desktop"), "."
	}
	args := []string{"list", "-deps", "-json", "-mod=readonly", "-trimpath", "-buildvcs=false"}
	if record.Tags != "" {
		args = append(args, "-tags="+record.Tags)
	}
	args = append(args, pkg)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	env := map[string]string{"GOENV": "off", "GOWORK": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "GOFLAGS": "", "GOEXPERIMENT": "", "GOOS": record.GOOS, "GOARCH": record.GOARCH, "CGO_ENABLED": record.CGO, "GOAMD64": "v1", "GOARM64": "v8.0", "GOMODCACHE": gomodCache, "GOCACHE": filepath.Join(runDir, "cache", "build"), "GOTMPDIR": filepath.Join(runDir, "cache", "tmp"), "TMPDIR": filepath.Join(runDir, "cache", "tmp")}
	var remove []string
	if record.CGO == "1" && record.GOOS == "darwin" {
		env["MACOSX_DEPLOYMENT_TARGET"] = "13.0"
		env["CGO_CFLAGS"], env["CGO_LDFLAGS"] = "-mmacosx-version-min=13.0", "-mmacosx-version-min=13.0"
		for _, setting := range info.Settings {
			if (setting.Key == "CGO_CFLAGS" || setting.Key == "CGO_LDFLAGS") && setting.Value != "-mmacosx-version-min=13.0" {
				return nil, errors.New("CGO参数与既有入口不一致")
			}
		}
	} else if record.GOOS != "darwin" {
		// 非 darwin 目标必须显式剥离宿主可能继承的 macOS 部署与 CGO 标记，
		// 避免 macOS CI/本地环境下的 -mmacosx-version-min 泄漏给 Linux/Windows 离线 go list。
		remove = []string{"MACOSX_DEPLOYMENT_TARGET", "CGO_CFLAGS", "CGO_LDFLAGS"}
	}
	cmd.Env = commandEnv(env, remove...)
	data, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("离线只读go list失败，不能推测许可载荷；stderr=%q：%w", exit.Stderr, err)
		}
		return nil, fmt.Errorf("离线只读go list失败，不能推测许可载荷：%w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	modules := make(map[string]*listModule)
	entrySeen := false
	for {
		var pkg listPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if pkg.Error != nil || len(pkg.DepsErrors) != 0 {
			return nil, errors.New("依赖查询含包错误")
		}
		if pkg.ImportPath == record.Entry {
			entrySeen = true
		}
		if pkg.Module != nil {
			// Go查询固定版本失败时仍可能填充Dir、Version和Sum，不能据此认定来源有效。
			// 每条包记录须先拒绝模块及替换错误，避免后续同模块记录覆盖失败证据。
			if pkg.Module.Error != nil {
				return nil, fmt.Errorf("模块%s@%s依赖查询失败：%s", pkg.Module.Path, pkg.Module.Version, pkg.Module.Error.Err)
			}
			if pkg.Module.Replace != nil && pkg.Module.Replace.Error != nil {
				return nil, fmt.Errorf("模块%s@%s的替换%s@%s查询失败：%s", pkg.Module.Path, pkg.Module.Version, pkg.Module.Replace.Path, pkg.Module.Replace.Version, pkg.Module.Replace.Error.Err)
			}
			modules[pkg.Module.Path] = pkg.Module
		}
	}
	if !entrySeen {
		return nil, errors.New("依赖查询未找到二进制入口")
	}
	// BuildInfo给出实际链接模块，go list只负责提供相同参数下的来源与替换目录。
	// 不把桌面go.mod的所有require项冒充载荷；两方无法对应即停止包装。
	for _, module := range append([]*debug.Module{&info.Main}, info.Deps...) {
		found := modules[module.Path]
		if found == nil || found.Version != module.Version && module.Version != "(devel)" || module.Sum != "" && found.Sum != module.Sum {
			return nil, errors.New("实际链接模块与依赖来源不匹配")
		}
		if (module.Replace == nil) != (found.Replace == nil) {
			return nil, errors.New("实际模块替换信息不匹配")
		}
		if module.Replace != nil {
			// 本地核心回指在BuildInfo中记为(devel)，go list则省略替换版本。
			// 仅接受两侧都明确回指本项目根的这一组合，不能推广到第三方或其他替换来源。
			localCoreReplacement := module.Path == projectModule && module.Replace.Path == ".." && found.Replace.Path == ".." &&
				module.Replace.Version == "(devel)" && found.Replace.Version == "" &&
				module.Replace.Sum == "" && found.Replace.Sum == "" && filepath.Clean(found.Replace.Dir) == repo
			if module.Replace.Path != found.Replace.Path || module.Replace.Version != found.Replace.Version && !localCoreReplacement || module.Replace.Sum != "" && module.Replace.Sum != found.Replace.Sum {
				return nil, errors.New("实际替换模块与来源不匹配")
			}
		}
	}
	return modules, nil
}

func addLicense(source, payload, rel string) (licenseFile, error) {
	dest := filepath.Join(payload, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return licenseFile{}, err
	}
	if _, err := os.Lstat(dest); err == nil {
		// 桌面主模块与本地替换核心共享项目许可；仅复用字节相同的既有副本，不覆盖。
		existing, err := digest(dest)
		if err != nil {
			return licenseFile{}, err
		}
		original, err := digest(source)
		if err != nil {
			return licenseFile{}, err
		}
		if existing != original {
			return licenseFile{}, errors.New("重复许可目标内容不一致")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := copyFile(source, dest); err != nil {
			return licenseFile{}, err
		}
	} else {
		return licenseFile{}, err
	}
	hash, err := digest(dest)
	if err != nil {
		return licenseFile{}, err
	}
	info, err := os.Stat(dest)
	if err != nil || info.Size() == 0 {
		return licenseFile{}, errors.New("许可文件为空")
	}
	return licenseFile{filepath.ToSlash(rel), hash}, nil
}

func moduleLicenses(repo, gomodCache, payload, prefix string, source *listModule) ([]licenseFile, error) {
	actual := source
	if source.Replace != nil {
		if source.Replace.Version == "" && source.Path != projectModule {
			return nil, errors.New("除核心回指外不接受未锁定的本地模块替换")
		}
		actual = source.Replace
	}
	if source.Path == projectModule || source.Path == projectModule+"/desktop" {
		// 本地replace仅允许核心回指项目根，拒绝从任意私人目录借用许可。
		expected := repo
		if source.Path == projectModule+"/desktop" {
			expected = filepath.Join(repo, "desktop")
		}
		if filepath.Clean(actual.Dir) != expected {
			return nil, errors.New("项目模块目录与许可来源不一致")
		}
		file, err := addLicense(filepath.Join(repo, "LICENSE"), payload, prefix+"/project/LICENSE")
		return []licenseFile{file}, err
	}
	cache := filepath.Clean(gomodCache)
	actualDir := filepath.Clean(actual.Dir)
	rel, err := filepath.Rel(cache, actualDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, errors.New("第三方模块未来自本次隔离模块缓存")
	}
	if err := noLinks(actualDir); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(actual.Path + "@" + actual.Version))
	base := prefix + "/modules/" + hex.EncodeToString(key[:8])
	var files []licenseFile
	licenseSeen := false
	err = filepath.WalkDir(actualDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("模块含链接，许可来源不确定")
		}
		if entry.IsDir() {
			return nil
		}
		name := strings.ToUpper(entry.Name())
		isLicense := strings.HasPrefix(name, "LICENSE") || strings.HasPrefix(name, "LICENCE") || strings.HasPrefix(name, "COPYING")
		if !isLicense && !strings.HasPrefix(name, "NOTICE") {
			return nil
		}
		rel, err := filepath.Rel(actualDir, path)
		if err != nil {
			return err
		}
		file, err := addLicense(path, payload, base+"/"+filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		files = append(files, file)
		licenseSeen = licenseSeen || isLicense
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !licenseSeen {
		return nil, fmt.Errorf("实际模块%s缺少LICENSE/COPYING，停止包装", source.Path)
	}
	return files, nil
}

func collectLicenses(repo, runDir, gomodCache, payload, prefix, expectedToolchain string, record *binaryRecord, binary string) error {
	if err := noLinks(gomodCache); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		return err
	}
	modules, err := linkedModules(repo, runDir, gomodCache, *record, info)
	if err != nil {
		return err
	}
	record.Main.Licenses, err = moduleLicenses(repo, gomodCache, payload, prefix, modules[info.Main.Path])
	if err != nil {
		return err
	}
	for i, module := range info.Deps {
		record.Dependencies[i].Licenses, err = moduleLicenses(repo, gomodCache, payload, prefix, modules[module.Path])
		if err != nil {
			return err
		}
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	// Homebrew的受管工具链入口可能是opt链接，只在确认工具链版本后解析其实际根。
	// 解析后的路径只用于本地读取，不写入清单；工件和输出目录仍拒绝全部链接。
	actualRoot, err := filepath.EvalSymlinks(strings.TrimSpace(string(goroot)))
	if err != nil {
		return err
	}
	actualRoot, err = filepath.Abs(actualRoot)
	if err != nil {
		return err
	}
	goLicense := filepath.Join(actualRoot, "LICENSE")
	if _, err := os.Lstat(goLicense); errors.Is(err, os.ErrNotExist) {
		// Homebrew将GOROOT放在同一安装的libexec中，而Go许可保留在安装根。
		// 只有标准位置缺失，且当前Go真实文件、安装根bin/go与目标构建版本
		// 全部对应时才读取该根的LICENSE；不能向任意上级回溯而误收其他软件许可。
		if filepath.Base(actualRoot) != "libexec" {
			return fmt.Errorf("Go工具链缺少GOROOT/LICENSE：%w", err)
		}
		installRoot := filepath.Dir(actualRoot)
		goPath, err := exec.LookPath("go")
		if err != nil {
			return err
		}
		goPath, err = filepath.Abs(goPath)
		if err != nil {
			return err
		}
		activeGo, err := filepath.EvalSymlinks(goPath)
		if err != nil {
			return err
		}
		installedGo, err := filepath.EvalSymlinks(filepath.Join(installRoot, "bin", "go"))
		if err != nil {
			return err
		}
		// Homebrew的bin/go入口本身也可能是链接，身份判断须统一比较实际文件。
		// 同版本并不证明同源；还需与真实GOROOT内的Go对应且不得逃逸该目录。
		rootGo, err := filepath.EvalSymlinks(filepath.Join(actualRoot, "bin", "go"))
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(actualRoot, rootGo)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return errors.New("GOROOT内的Go实际文件逃逸工具链目录，停止收集许可")
		}
		if activeGo != installedGo || activeGo != rootGo {
			return errors.New("libexec与当前Go不属于同一工具链安装，不能借用上级许可")
		}
		activeInfo, err := buildinfo.ReadFile(activeGo)
		if err != nil {
			return err
		}
		if activeInfo.GoVersion != expectedToolchain || activeInfo.GoVersion != info.GoVersion {
			return errors.New("Go安装与实际二进制构建版本不一致，停止收集许可")
		}
		goLicense = filepath.Join(installRoot, "LICENSE")
	} else if err != nil {
		return err
	}
	file, err := addLicense(goLicense, payload, prefix+"/go/LICENSE")
	if err != nil {
		return err
	}
	record.GoLicense = []licenseFile{file}
	return nil
}

// collectFrontendLicenses 按 K01/K05 严格校验 desktop/uiassets/dist-licenses，
// 拒绝未知字段、尾随数据、dev 混入、空原文列表、路径碰撞/越界、软链与磁盘孤儿文件，
// 并复制到 <payload>/<prefix>/frontend/，返回按路径排序的完整清单（含 frontend-licenses.json 与全部 texts/*）。
func collectFrontendLicenses(repo, payload, prefix string) ([]licenseFile, error) {
	if !linuxPath(prefix) {
		return nil, errors.New("前端许可目标前缀无效")
	}
	base := filepath.Join(repo, "desktop", "uiassets", "dist-licenses")
	if err := noLinks(base); err != nil {
		return nil, fmt.Errorf("前端许可目录缺失或包含符号链接：%w", err)
	}
	baseInfo, err := os.Lstat(base)
	if err != nil || !baseInfo.IsDir() {
		return nil, errors.New("前端许可目录不存在或不是目录")
	}
	manifestPath := filepath.Join(base, "frontend-licenses.json")
	manifestInfo, err := regular(manifestPath)
	if err != nil || manifestInfo.Size() == 0 {
		return nil, errors.New("前端许可清单缺失、为空或包含符号链接")
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	if len(raw) >= 3 && raw[0] == 0xef && raw[1] == 0xbb && raw[2] == 0xbf {
		return nil, errors.New("前端许可清单不允许包含 UTF-8 BOM")
	}
	for _, b := range raw {
		if b == 0 {
			return nil, errors.New("前端许可清单不允许包含 NUL 字节")
		}
	}
	decoder := json.NewDecoder(io.LimitReader(strings.NewReader(string(raw)), 8<<20))
	decoder.DisallowUnknownFields()
	var manifest frontendLicenseManifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("前端许可清单 JSON 无效：%w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("前端许可清单包含多余内容")
	}
	if manifest.SchemaVersion == nil || *manifest.SchemaVersion != 1 ||
		manifest.Source == nil || *manifest.Source != "desktop/frontend/package-lock.json" ||
		manifest.RuntimeDependencyCount == nil || manifest.TotalLockedPackages == nil ||
		manifest.Packages == nil ||
		*manifest.RuntimeDependencyCount != len(manifest.Packages) ||
		*manifest.TotalLockedPackages < *manifest.RuntimeDependencyCount {
		return nil, errors.New("前端许可清单元数据或依赖计数不符合 K01 契约")
	}

	expectedFiles := make(map[string]string)
	expectedLower := make(map[string]bool)
	for _, pkg := range manifest.Packages {
		if pkg.Name == nil || *pkg.Name == "" ||
			pkg.Version == nil || *pkg.Version == "" ||
			pkg.License == nil || *pkg.License == "" ||
			pkg.Integrity == nil ||
			pkg.Dev == nil || *pkg.Dev ||
			len(pkg.LicenseFiles) < 1 {
			return nil, errors.New("前端许可清单存在缺少必填字段、dev:true 或无原文的包条目")
		}
		for _, lf := range pkg.LicenseFiles {
			if lf.Path == nil || lf.SHA256 == nil {
				return nil, errors.New("前端许可原文条目缺少 path 或 sha256")
			}
			rel := *lf.Path
			hash := *lf.SHA256
			if !strings.HasPrefix(rel, "texts/") || !linuxPath(rel) || !linuxHash(hash) {
				return nil, fmt.Errorf("前端许可原文路径或摘要无效：%s", rel)
			}
			lower := strings.ToLower(rel)
			if _, dup := expectedFiles[rel]; dup || expectedLower[lower] {
				return nil, fmt.Errorf("前端许可原文路径重复或大小写冲突：%s", rel)
			}
			expectedFiles[rel] = hash
			expectedLower[lower] = true
		}
	}

	// 双向 1:1 校验磁盘与清单：拒绝任意软链、特殊文件、目录外杂项与未登记的 texts/ 孤儿文件。
	diskTexts := make(map[string]bool)
	manifestSeen := false
	err = filepath.WalkDir(base, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("前端许可目录包含符号链接：%s", p)
		}
		relPath, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relPath)
		if rel == "." {
			return nil
		}
		if entry.IsDir() {
			if rel == "texts" || strings.HasPrefix(rel, "texts/") {
				return nil
			}
			return fmt.Errorf("前端许可目录含未允许子目录：%s", rel)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("前端许可目录含非常规文件：%s", rel)
		}
		if rel == "frontend-licenses.json" {
			manifestSeen = true
			return nil
		}
		if strings.HasPrefix(rel, "texts/") {
			if _, ok := expectedFiles[rel]; !ok {
				return fmt.Errorf("前端许可目录含清单未登记的孤儿原文文件：%s", rel)
			}
			diskTexts[rel] = true
			return nil
		}
		return fmt.Errorf("前端许可目录含未允许文件：%s", rel)
	})
	if err != nil {
		return nil, err
	}
	if !manifestSeen {
		return nil, errors.New("前端许可目录缺少 frontend-licenses.json")
	}
	if len(diskTexts) != len(expectedFiles) {
		return nil, errors.New("前端许可清单登记的原文文件与磁盘 texts/ 不一致")
	}

	// 复制清单与全部 texts/ 原文至 <payload>/<prefix>/frontend/ 并逐项复核非空与 SHA-256。
	var collected []licenseFile
	destBase := prefix + "/frontend"
	mf, err := addLicense(manifestPath, payload, destBase+"/frontend-licenses.json")
	if err != nil {
		return nil, err
	}
	collected = append(collected, mf)

	relPaths := make([]string, 0, len(expectedFiles))
	for rel := range expectedFiles {
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)
	for _, rel := range relPaths {
		src := filepath.Join(base, filepath.FromSlash(rel))
		info, err := regular(src)
		if err != nil || info.Size() == 0 {
			return nil, fmt.Errorf("前端许可原文缺失、为空或为符号链接：%s", rel)
		}
		srcHash, err := digest(src)
		if err != nil {
			return nil, err
		}
		if srcHash != expectedFiles[rel] {
			return nil, fmt.Errorf("前端许可原文 SHA-256 与清单不符：%s", rel)
		}
		copied, err := addLicense(src, payload, destBase+"/"+rel)
		if err != nil {
			return nil, err
		}
		if copied.SHA256 != expectedFiles[rel] {
			return nil, fmt.Errorf("前端许可原文在包装复制期间变化：%s", rel)
		}
		collected = append(collected, copied)
	}
	sort.Slice(collected, func(i, j int) bool { return collected[i].File < collected[j].File })
	return collected, nil
}

func preparePayload(repo, runDir, name string) (string, error) {
	payload := filepath.Join(runDir, "dist", "payload", name)
	if err := os.MkdirAll(filepath.Dir(payload), 0755); err != nil {
		return "", err
	}
	if err := noLinks(filepath.Dir(payload)); err != nil {
		return "", err
	}
	if err := os.Mkdir(payload, 0755); err != nil {
		return "", err
	}
	for _, file := range []struct{ source, dest string }{{filepath.Join(repo, "LICENSE"), "LICENSE"}, {filepath.Join(repo, "packaging", "NOTICE"), "NOTICE"}} {
		if err := copyFile(file.source, filepath.Join(payload, file.dest)); err != nil {
			return "", err
		}
	}
	return payload, nil
}

func packageCore(repo, runDir, expectedToolchain string) error {
	build, err := readBuild(filepath.Join(runDir, "build.json"), expectedToolchain)
	if err != nil {
		return err
	}
	revision, modified, sourceHash, err := buildSource(repo)
	if err != nil {
		return err
	}
	if build.SourceRevision == "" || !linuxHash(build.SourceContentSHA256) ||
		build.SourceRevision != revision || build.SourceModified != modified || build.SourceContentSHA256 != sourceHash {
		return errors.New("核心构建来源与当前源码树不一致")
	}
	actual, err := coreBinaries(runDir, expectedToolchain)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(build.Binaries, actual) {
		return errors.New("核心构建记录与实际二进制不一致")
	}
	linuxPayloads, err := linuxBuildRecords(runDir, actual)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(build.LinuxPayloads, linuxPayloads) {
		return errors.New("Linux原生载荷与核心构建记录不一致")
	}
	gomodCache := filepath.Join(runDir, "cache", "gomod")
	var archives []archiveRecord
	for i := 0; i < len(actual); i += 2 {
		target := actual[i].GOOS + "-" + actual[i].GOARCH
		name := "displaykvm-" + build.VersionLabel + "-" + target
		payload, err := preparePayload(repo, runDir, name)
		if err != nil {
			return err
		}
		records := append([]binaryRecord(nil), actual[i:i+2]...)
		for j := range records {
			source := filepath.Join(runDir, filepath.FromSlash(records[j].File))
			records[j].File = filepath.Base(records[j].File)
			binary := filepath.Join(payload, records[j].File)
			if err := copyFile(source, binary); err != nil {
				return err
			}
			copiedHash, err := digest(binary)
			if err != nil {
				return err
			}
			if copiedHash != records[j].SHA256 {
				return errors.New("二进制在包装复制期间变化，停止生成归档")
			}
			if err := collectLicenses(repo, runDir, gomodCache, payload, "licenses/"+strings.TrimSuffix(records[j].File, ".exe"), expectedToolchain, &records[j], binary); err != nil {
				return err
			}
		}
		manifest := packageRecord{Schema: 1, Label: build.VersionLabel, Status: "candidate; source versions are actual build info; runtime/signing/hardware not verified", App: map[string]string{"source_revision": build.SourceRevision, "source_modified": fmt.Sprint(build.SourceModified), "source_content_sha256": build.SourceContentSHA256, "target": target}, Binaries: records}
		if actual[i].GOOS == "linux" {
			manifest.LinuxPayload, err = packageLinux(filepath.Join(runDir, "linux", actual[i].GOARCH), payload, actual[i].GOARCH)
			if err != nil {
				return err
			}
		}
		if err := finishPayload(payload, manifest); err != nil {
			return err
		}
		archive, err := makeArchive(payload, filepath.Join(runDir, "dist"), actual[i].GOOS == "windows")
		if err != nil {
			return err
		}
		archives = append(archives, archive)
	}
	return writeJSON(filepath.Join(runDir, "dist", "archives.json"), archives)
}

func readPlist(path string) (map[string]string, error) {
	if _, err := regular(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	decoder := xml.NewDecoder(f)
	values := make(map[string]string)
	seenKeys := make(map[string]bool)
	inPlist := false
	seenTopDict := false
	dictDepth := 0
	key := ""
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if local == "plist" {
				if inPlist {
					return nil, errors.New("Info.plist存在嵌套plist")
				}
				inPlist = true
				continue
			}
			if dictDepth == 0 {
				if !inPlist {
					return nil, errors.New("Info.plist缺少plist根元素")
				}
				if local == "dict" {
					if seenTopDict {
						return nil, errors.New("Info.plist存在多个顶层dict")
					}
					seenTopDict = true
					dictDepth = 1
					continue
				}
				return nil, fmt.Errorf("Info.plist顶层出现未预期元素：%s", local)
			}
			if dictDepth == 1 {
				switch local {
				case "key":
					if key != "" {
						return nil, errors.New("Info.plist存在连续key且缺少对应值")
					}
					var k string
					if err := decoder.DecodeElement(&k, &t); err != nil {
						return nil, err
					}
					if k == "" {
						return nil, errors.New("Info.plist存在空key")
					}
					if seenKeys[k] {
						return nil, errors.New("Info.plist字段重复")
					}
					seenKeys[k] = true
					key = k
				case "string":
					if key == "" {
						return nil, errors.New("Info.plist存在无对应key的string")
					}
					var value string
					if err := decoder.DecodeElement(&value, &t); err != nil {
						return nil, err
					}
					values[key], key = value, ""
				default:
					// 非 string 值（如 <true/>、<array>、<dict>、<integer>）整体跳过并复位 key，
					// 防止后续字符串或嵌套 dict 内的键值误挂到上一个顶层 key。
					if key == "" {
						return nil, fmt.Errorf("Info.plist存在无对应key的元素：%s", local)
					}
					key = ""
					if err := decoder.Skip(); err != nil {
						return nil, err
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dict" {
				if dictDepth == 1 && key != "" {
					return nil, errors.New("Info.plist末尾key缺少对应值")
				}
				if dictDepth > 0 {
					dictDepth--
				}
			}
		}
	}
	if !inPlist || !seenTopDict || dictDepth != 0 || key != "" {
		return nil, errors.New("Info.plist结构不完整")
	}
	return values, nil
}

// desktopBuildSnapshotPath 计算 macOS 桌面外部构建快照路径（K03）：
// - 仅 desktop/bin/DisplayKvm.app 映射 desktop/bin/.displaykvm-desktop-build.json；
// - 其余仅放行仓外路径或仓内已双排除的 build/out/<合法编号>/DisplayKvm.app，映射 <dir>/build.json；
// - 拒绝其他仓内未排除目录，防止 build.json 污染 buildSource 指纹。
func desktopBuildSnapshotPath(repo, app string) (string, error) {
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		return "", err
	}
	absRepo = filepath.Clean(absRepo)
	if !filepath.IsAbs(app) {
		app = filepath.Join(absRepo, app)
	}
	absApp, err := filepath.Abs(app)
	if err != nil {
		return "", err
	}
	absApp = filepath.Clean(absApp)
	if filepath.Base(absApp) != "DisplayKvm.app" {
		return "", errors.New("桌面应用目录名必须为DisplayKvm.app")
	}
	legacy := filepath.Join(absRepo, "desktop", "bin", "DisplayKvm.app")
	if absApp == legacy {
		return filepath.Join(absRepo, "desktop", "bin", ".displaykvm-desktop-build.json"), nil
	}
	parent := filepath.Dir(absApp)
	rel, err := filepath.Rel(absRepo, absApp)
	if err != nil {
		return "", err
	}
	insideRepo := rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	if insideRepo {
		if filepath.Dir(parent) != filepath.Join(absRepo, "build", "out") || !validLabel(filepath.Base(parent)) {
			return "", errors.New("仓内桌面快照仅允许位于desktop/bin或build/out单个合法编号下")
		}
	}
	return filepath.Join(parent, "build.json"), nil
}

func recordDesktop(repo, app, expectedToolchain string) error {
	app, err := desktopAppPath(repo, app)
	if err != nil {
		return err
	}
	snapshotPath, err := desktopBuildSnapshotPath(repo, app)
	if err != nil {
		return err
	}
	if err := noLinks(filepath.Dir(snapshotPath)); err != nil {
		return err
	}
	if _, err := os.Lstat(snapshotPath); err == nil {
		return fmt.Errorf("外部构建快照已存在，拒绝覆盖：%s", snapshotPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	plist, err := readPlist(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return err
	}
	if plist["CFBundleExecutable"] != "displaykvm" || !validLabel(plist["CFBundleShortVersionString"]) || !validLabel(plist["CFBundleVersion"]) || plist["LSMinimumSystemVersion"] != "13.0.0" || plist["DisplayKVMStartupVersion"] != "1" {
		return errors.New("Info.plist版本、入口或部署声明不符")
	}
	binaries, err := desktopBinaries(app, expectedToolchain)
	if err != nil {
		return err
	}
	if _, err := bundledTools(app); err != nil {
		return err
	}
	if err := verifyDesktopSignatures(app); err != nil {
		return err
	}
	revision, modified, sourceHash, err := buildSource(repo)
	if err != nil {
		return err
	}
	return writeJSON(snapshotPath, buildRecord{
		Schema:              1,
		Toolchain:           expectedToolchain,
		VersionLabel:        plist["CFBundleShortVersionString"],
		SourceRevision:      revision,
		SourceModified:      modified,
		SourceContentSHA256: sourceHash,
		Binaries:            binaries,
	})
}

func desktopAppPath(repo, app string) (string, error) {
	if !filepath.IsAbs(app) {
		app = filepath.Join(repo, app)
	}
	app = filepath.Clean(app)
	legacy := filepath.Join(repo, "desktop", "bin", "DisplayKvm.app")
	if app != legacy {
		// 新构建独占build/out下的一个编号，且与包装run使用不同身份。
		// 不能将任意外部应用或旧核心/包装目录冒充本次桌面构建输入。
		parent := filepath.Dir(app)
		if filepath.Base(app) != "DisplayKvm.app" || filepath.Dir(parent) != filepath.Join(repo, "build", "out") || !validLabel(filepath.Base(parent)) {
			return "", errors.New("仅包装desktop/bin或build/out单个构建编号内的DisplayKvm.app")
		}
		marker := filepath.Join(parent, ".displaykvm-run")
		if _, err := regular(marker); err != nil {
			return "", err
		}
		owner, err := os.ReadFile(marker)
		if err != nil {
			return "", err
		}
		if string(owner) != "displaykvm-desktop-build-v1\n" {
			return "", errors.New("桌面候选构建目录身份不匹配")
		}
	}
	if err := noLinks(app); err != nil {
		return "", err
	}
	info, err := os.Lstat(app)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("桌面应用必须为真实目录")
	}
	return app, nil
}

func desktopBinaries(app, expectedToolchain string) ([]binaryRecord, error) {
	programs := []struct{ name, entry, module, tags string }{
		{"displaykvm", projectModule + "/desktop", projectModule + "/desktop", "production"},
		{"displaykvmd", projectModule + "/cmd/displaykvmd", projectModule, ""},
		{"displaykvm-cli", projectModule + "/cmd/displaykvm", projectModule, ""},
	}
	// 先检查完整布局，旧单GUI产物必须明确报出缺失程序，不能静默生成不完整清单。
	// 不接受链接、目录或无执行权限的占位文件，也不会执行待包装程序。
	for _, program := range programs {
		path := filepath.Join(app, "Contents", "MacOS", program.name)
		info, err := regular(path)
		if err != nil {
			return nil, fmt.Errorf("桌面程序%s缺失或不是普通文件：%w", program.name, err)
		}
		if info.Mode()&0111 == 0 {
			return nil, fmt.Errorf("桌面程序%s缺少执行权限", program.name)
		}
	}
	var records []binaryRecord
	for _, program := range programs {
		path := filepath.Join(app, "Contents", "MacOS", program.name)
		image, err := macho.Open(path)
		if err != nil {
			return nil, fmt.Errorf("桌面程序%s不是有效Mach-O：%w", program.name, err)
		}
		targetOK := image.Cpu == macho.CpuArm64 && image.Type == macho.TypeExec
		if err := image.Close(); err != nil {
			return nil, err
		}
		if !targetOK {
			return nil, fmt.Errorf("桌面程序%s必须为macOS arm64可执行程序", program.name)
		}
		rel := filepath.Join("DisplayKvm.app", "Contents", "MacOS", program.name)
		record, _, err := inspect(path, rel, expectedToolchain, program.entry, "darwin", "arm64", "1", program.tags)
		if err != nil {
			return nil, fmt.Errorf("桌面程序%s构建信息无效：%w", program.name, err)
		}
		if record.Main.Path != program.module {
			return nil, fmt.Errorf("桌面程序%s不属于预期模块", program.name)
		}
		records = append(records, record)
	}
	return records, nil
}

func bundledTools(app string) ([]nativeToolRecord, error) {
	path := filepath.Join(app, "Contents", "Resources", "bundled-tools.json")
	if _, err := regular(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	decoder := json.NewDecoder(io.LimitReader(f, 1<<20))
	decoder.DisallowUnknownFields()
	var manifest nativeToolManifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("随包工具清单包含多余内容")
	}
	if manifest.Schema != 1 || len(manifest.Tools) != 1 {
		return nil, errors.New("随包工具清单必须且只能包含固定的m1ddc")
	}
	record := manifest.Tools[0]
	want := nativeToolRecord{
		Name: "m1ddc", File: "Contents/MacOS/m1ddc", SHA256: record.SHA256,
		GOOS: "darwin", GOARCH: "arm64", Version: "1.3.1",
		Repository: "https://github.com/waydabber/m1ddc", Tag: "v1.3.1",
		Commit: "7339ceebb03f691b1eaeb8471dca301d215d19c8", License: "MIT",
		SourceManifest: licenseFile{File: "Contents/Resources/licenses/m1ddc/SOURCE.json", SHA256: m1ddcSourceSHA256},
		Licenses:       []licenseFile{{File: "Contents/Resources/licenses/m1ddc/LICENSE", SHA256: m1ddcLicenseSHA256}},
	}
	for _, source := range m1ddcUpstreamFiles {
		want.Sources = append(want.Sources, licenseFile{File: "Contents/Resources/licenses/m1ddc/upstream/" + source.File, SHA256: source.SHA256})
	}
	if !reflect.DeepEqual(record, want) {
		return nil, errors.New("随包工具来源、版本、许可或路径与固定m1ddc契约不符")
	}
	// 构建入口在工具签名后记录哈希；包装必须先核实原件，再核实复制件，不能信任仅改了清单的外部载荷。
	files := append([]licenseFile{{File: record.File, SHA256: record.SHA256}, record.SourceManifest}, record.Licenses...)
	files = append(files, record.Sources...)
	for _, file := range files {
		path := filepath.Join(app, filepath.FromSlash(file.File))
		info, err := regular(path)
		if err != nil {
			return nil, err
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("随包文件%s为空", file.File)
		}
		hash, err := digest(path)
		if err != nil {
			return nil, fmt.Errorf("随包文件%s无效：%w", file.File, err)
		}
		if hash != file.SHA256 {
			return nil, fmt.Errorf("随包文件%s哈希不匹配", file.File)
		}
	}
	binary := filepath.Join(app, filepath.FromSlash(record.File))
	info, err := regular(binary)
	if err != nil {
		return nil, err
	}
	if info.Mode()&0111 == 0 {
		return nil, errors.New("随包m1ddc缺少执行权限")
	}
	image, err := macho.Open(binary)
	if err != nil {
		return nil, fmt.Errorf("随包m1ddc不是有效Mach-O：%w", err)
	}
	targetOK := image.Cpu == macho.CpuArm64 && image.Type == macho.TypeExec
	if err := image.Close(); err != nil {
		return nil, err
	}
	if !targetOK {
		return nil, errors.New("随包m1ddc必须为macOS arm64可执行程序")
	}
	if _, err := buildinfo.ReadFile(binary); err == nil {
		return nil, errors.New("随包m1ddc不能由Go程序冒充")
	}
	// 应用只允许已知代码、图标、许可、来源与签名资源；不能把用户配置或任意非Go可执行文件顺带打入包。
	allowedFiles := map[string]bool{
		"Contents/Info.plist": true, "Contents/_CodeSignature/CodeResources": true,
		"Contents/MacOS/displaykvm": true, "Contents/MacOS/displaykvmd": true,
		"Contents/MacOS/displaykvm-cli": true, "Contents/MacOS/m1ddc": true,
		"Contents/Resources/AppIcon.icns":               true,
		"Contents/Resources/bundled-tools.json":         true,
		"Contents/Resources/licenses/m1ddc/SOURCE.json": true,
		"Contents/Resources/licenses/m1ddc/LICENSE":     true,
	}
	allowedDirs := map[string]bool{
		".": true, "Contents": true, "Contents/MacOS": true, "Contents/Resources": true,
		"Contents/Resources/licenses": true, "Contents/Resources/licenses/m1ddc": true,
		"Contents/_CodeSignature":                            true,
		"Contents/Resources/licenses/m1ddc/upstream":         true,
		"Contents/Resources/licenses/m1ddc/upstream/headers": true,
		"Contents/Resources/licenses/m1ddc/upstream/sources": true,
	}
	for _, source := range record.Sources {
		allowedFiles[source.File] = true
	}
	if err := filepath.WalkDir(app, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(app, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() && allowedDirs[rel] || entry.Type().IsRegular() && allowedFiles[rel] {
			return nil
		}
		return fmt.Errorf("桌面应用含未知文件、目录或链接：%s", rel)
	}); err != nil {
		return nil, err
	}
	// 候选内记录相对应用根，归档记录相对载荷根；只改路径前缀，来源pin及字节哈希保持不变。
	record.File = "DisplayKvm.app/" + record.File
	record.SourceManifest.File = "DisplayKvm.app/" + record.SourceManifest.File
	for i := range record.Licenses {
		record.Licenses[i].File = "DisplayKvm.app/" + record.Licenses[i].File
	}
	for i := range record.Sources {
		record.Sources[i].File = "DisplayKvm.app/" + record.Sources[i].File
	}
	return []nativeToolRecord{record}, nil
}

func verifyBundledCopies(payload string, tools []nativeToolRecord) error {
	for _, tool := range tools {
		files := append([]licenseFile{{File: tool.File, SHA256: tool.SHA256}, tool.SourceManifest}, tool.Licenses...)
		files = append(files, tool.Sources...)
		for _, file := range files {
			hash, err := digest(filepath.Join(payload, filepath.FromSlash(file.File)))
			if err != nil {
				return err
			}
			if hash != file.SHA256 {
				return fmt.Errorf("随包文件%s在包装复制期间变化", file.File)
			}
		}
	}
	return nil
}

func verifyDesktopSignatures(app string) error {
	// 原生工具与三个Go程序均为独立签名对象；源应用和复制件都核对，避免只验证外层资源封印。
	// 这仅证明本地代码签名一致，不证明开发者身份、公证状态或硬件兼容性。
	for _, name := range []string{"displaykvm", "displaykvmd", "displaykvm-cli", "m1ddc"} {
		data, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", filepath.Join(app, "Contents", "MacOS", name)).CombinedOutput()
		if err != nil {
			return fmt.Errorf("桌面程序%s签名验证失败：%s：%w", name, data, err)
		}
	}
	data, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", app).CombinedOutput()
	if err != nil {
		return fmt.Errorf("桌面应用整体签名验证失败：%s：%w", data, err)
	}
	return nil
}

func packageDesktop(repo, runDir, app, expectedToolchain string) error {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return errors.New("桌面仅允许原生macOS arm64包装")
	}
	app, err := desktopAppPath(repo, app)
	if err != nil {
		return err
	}
	snapshotPath, err := desktopBuildSnapshotPath(repo, app)
	if err != nil {
		return err
	}
	snapshot, err := readBuild(snapshotPath, expectedToolchain)
	if err != nil {
		return fmt.Errorf("缺少或无效的桌面外部构建快照：%w", err)
	}
	plist, err := readPlist(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return err
	}
	if plist["CFBundleExecutable"] != "displaykvm" || !validLabel(plist["CFBundleShortVersionString"]) || !validLabel(plist["CFBundleVersion"]) || plist["LSMinimumSystemVersion"] != "13.0.0" || plist["DisplayKVMStartupVersion"] != "1" {
		return errors.New("Info.plist版本、入口或部署声明不符")
	}
	revision, modified, sourceHash, err := buildSource(repo)
	if err != nil {
		return err
	}
	if snapshot.SourceRevision == "" || !linuxHash(snapshot.SourceContentSHA256) ||
		snapshot.SourceRevision != revision || snapshot.SourceModified != modified || snapshot.SourceContentSHA256 != sourceHash {
		return errors.New("桌面构建快照与当前源码树不一致")
	}
	records, err := desktopBinaries(app, expectedToolchain)
	if err != nil {
		return err
	}
	if snapshot.VersionLabel != plist["CFBundleShortVersionString"] || !reflect.DeepEqual(snapshot.Binaries, records) {
		return errors.New("桌面构建快照与实际应用包不一致")
	}
	tools, err := bundledTools(app)
	if err != nil {
		return err
	}
	if err := verifyDesktopSignatures(app); err != nil {
		return err
	}
	name := "displaykvm-desktop-" + plist["CFBundleShortVersionString"] + "-darwin-arm64"
	payload, err := preparePayload(repo, runDir, name)
	if err != nil {
		return err
	}
	if err := copyTree(app, filepath.Join(payload, "DisplayKvm.app")); err != nil {
		return err
	}
	if err := verifyBundledCopies(payload, tools); err != nil {
		return err
	}
	if err := verifyDesktopSignatures(filepath.Join(payload, "DisplayKvm.app")); err != nil {
		return err
	}
	gomodCache := filepath.Join(repo, "desktop", ".cache", "gomod")
	if err := noLinks(gomodCache); err != nil {
		return err
	}
	for i := range records {
		binary := filepath.Join(payload, filepath.FromSlash(records[i].File))
		copiedHash, err := digest(binary)
		if err != nil {
			return err
		}
		if copiedHash != records[i].SHA256 {
			return errors.New("桌面程序在包装复制期间变化，停止生成归档")
		}
		licenseName := filepath.Base(records[i].File)
		if licenseName == "displaykvm" {
			licenseName = "displaykvm-desktop"
		}
		if err := collectLicenses(repo, runDir, gomodCache, payload, "licenses/"+licenseName, expectedToolchain, &records[i], binary); err != nil {
			return err
		}
	}
	frontendLicenses, err := collectFrontendLicenses(repo, payload, "licenses/displaykvm-desktop")
	if err != nil {
		return err
	}
	appInfo := map[string]string{"bundle_version": plist["CFBundleVersion"], "short_version": plist["CFBundleShortVersionString"], "minimum_macos_declaration": plist["LSMinimumSystemVersion"], "bundle_id": plist["CFBundleIdentifier"], "signing": "codesign strict verified for all four programs and app before/after copy; local ad-hoc only, developer identity/notarization not verified"}
	appInfo["target"], appInfo["source_revision"], appInfo["source_modified"], appInfo["source_content_sha256"] = "darwin-arm64", revision, fmt.Sprint(modified), sourceHash
	manifest := packageRecord{Schema: 1, Label: plist["CFBundleShortVersionString"], Status: "candidate; native runtime/notarization/hardware not verified", App: appInfo, Binaries: records, NativeTools: tools, FrontendLicenses: frontendLicenses}
	if err := finishPayload(payload, manifest); err != nil {
		return err
	}
	archive, err := makeArchive(payload, filepath.Join(runDir, "dist"), false)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(runDir, "dist", "archives.json"), []archiveRecord{archive})
}

func finishPayload(payload string, manifest packageRecord) error {
	if err := writeJSON(filepath.Join(payload, "manifest.json"), manifest); err != nil {
		return err
	}
	var lines []string
	err := filepath.WalkDir(payload, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		hash, err := digest(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		lines = append(lines, hash+"  "+filepath.ToSlash(rel)+"\n")
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(lines)
	// 哈希表在最后生成，既不把自身列入，也不把归档哈希塞进归档，避免循环自引用。
	return writeFile(filepath.Join(payload, "SHA256SUMS"), []byte(strings.Join(lines, "")))
}

func makeArchive(payload, dist string, windows bool) (archiveRecord, error) {
	name := filepath.Base(payload) + ".tar.gz"
	if windows {
		name = filepath.Base(payload) + ".zip"
	}
	path := filepath.Join(dist, name)
	if err := noLinks(dist); err != nil {
		return archiveRecord{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return archiveRecord{}, err
	}
	if windows {
		err = writeZip(f, payload)
	} else {
		err = writeTar(f, payload)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return archiveRecord{}, err
	}
	hash, err := digest(path)
	if err != nil {
		return archiveRecord{}, err
	}
	if err := writeFile(path+".sha256", []byte(hash+"  "+name+"\n")); err != nil {
		return archiveRecord{}, err
	}
	return archiveRecord{name, hash}, nil
}

func archiveEntries(payload string, write func(string, string, fs.FileInfo) error) error {
	return filepath.WalkDir(payload, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := noLinks(path); err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("归档包含特殊文件")
		}
		rel, err := filepath.Rel(filepath.Dir(payload), path)
		if err != nil {
			return err
		}
		return write(path, filepath.ToSlash(rel), info)
	})
}

func writeTar(out io.Writer, payload string) error {
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	err := archiveEntries(payload, func(path, name string, info fs.FileInfo) error {
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name, header.Uid, header.Gid, header.Uname, header.Gname = name, 0, 0, "", ""
		header.ModTime, header.AccessTime, header.ChangeTime = time.Unix(0, 0), time.Time{}, time.Time{}
		header.Mode = 0644
		if info.IsDir() || info.Mode()&0111 != 0 {
			header.Mode = 0755
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, f)
		return errors.Join(copyErr, f.Close())
	})
	return errors.Join(err, tw.Close(), gz.Close())
}

func writeZip(out io.Writer, payload string) error {
	zw := zip.NewWriter(out)
	err := archiveEntries(payload, func(path, name string, info fs.FileInfo) error {
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name, header.Method = name, zip.Deflate
		header.Modified = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
		if info.IsDir() {
			header.Name += "/"
			header.SetMode(os.ModeDir | 0755)
		} else if info.Mode()&0111 != 0 {
			header.SetMode(0755)
		} else {
			header.SetMode(0644)
		}
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, f)
		return errors.Join(copyErr, f.Close())
	})
	return errors.Join(err, zw.Close())
}
