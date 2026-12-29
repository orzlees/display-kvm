package update

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
)

const (
	// EnvUpdateReexec 防止接力助手拉起新版（或失败保活拉起原版）后二次触发冷启动提交的进程级单次防重入环境变量。
	EnvUpdateReexec = "DISPLAYKVM_UPDATE_REEXEC"
)

// ColdStartOptions 配置冷启动早入口提交检查的可选覆盖参数（生产传零值即可）。
type ColdStartOptions struct {
	StateDir         string
	InstallDir       string
	AppBundleDir     string
	CurrentVersion   string
	GOOS             string
	IsDaemonBusyFunc func() bool
	ExitFunc         func(int)
	StartRelayFunc   func(exe string, args []string) error
	Now              func() time.Time
}

// StartRelayOptions 配置校验并脱离启动暂存接力助手的参数（桌面协调重启与冷启动共用）。
type StartRelayOptions struct {
	Role      string
	StateDir  string
	RawArgs   []string
	GOOS      string
	StartFunc func(exe string, args []string) error
}

// VerifyStagedRelay 复验暂存目录 staged-ready.json 摘要、接力助手白名单相对路径、普通文件属性及实际 SHA-256。
func VerifyStagedRelay(meta StagedReadyMeta, expectedMetaSHA256 string) error {
	if expectedMetaSHA256 != "" && !verifyStageDirMetaMatches(meta.StagedDir, expectedMetaSHA256) {
		return errors.New("暂存目录 staged-ready.json 摘要与状态目录不一致")
	}
	if !isAllowedRelayRelPath(meta.RelayRelPath) || !isLowerHex(meta.RelaySHA256, 64) {
		return errors.New("接力助手相对路径或预期摘要无效")
	}
	relaySrc := filepath.Join(meta.StagedDir, filepath.FromSlash(meta.RelayRelPath))
	if !fileExistsRegular(relaySrc) {
		return errors.New("暂存接力助手缺失或为符号链接")
	}
	gotSHA, _, err := hashFileSHA256(relaySrc)
	if err != nil || gotSHA != meta.RelaySHA256 {
		return errors.New("暂存接力助手 SHA-256 校验失败")
	}
	return nil
}

// StartVerifiedRelay 复验暂存目录 staged-ready.json 摘要与固定相对路径接力助手 SHA-256，
// 在 Windows 复制至同卷父目录 .displaykvm-relay-*.exe，全平台以 os.TempDir() 为工作目录脱离拉起接力助手。
func StartVerifiedRelay(meta StagedReadyMeta, expectedMetaSHA256 string, opts StartRelayOptions) error {
	if err := VerifyStagedRelay(meta, expectedMetaSHA256); err != nil {
		return err
	}
	goos := firstNonEmpty(opts.GOOS, runtime.GOOS)
	relayExe, cleanupCopy, err := prepareVerifiedRelayExecutable(meta, goos)
	if err != nil {
		return err
	}
	relayArgs := buildRelayCLIArgs(opts.Role, opts.StateDir, meta.InstallDir, os.Getpid(), currentProcessStartTime(), opts.RawArgs)
	startFn := opts.StartFunc
	if startFn == nil {
		startFn = startDetachedRelay
	}
	if err := startFn(relayExe, relayArgs); err != nil {
		if cleanupCopy != "" {
			_ = os.Remove(cleanupCopy)
		}
		return err
	}
	return nil
}

// SameInstallDir 按目标平台路径语义判断两个安装目录是否指向同一位置。
func SameInstallDir(goos, a, b string) bool {
	return topoSameDir(firstNonEmpty(goos, runtime.GOOS), a, b)
}

// MaybeCommitOnColdStart 在进程冷启动最早期（早于 Wails/单实例锁/配置加载/IPC 建链）
// 执行 <0.5ms 无锁快检；若发现校验完好的新版本暂存更新，则校验固定相对路径接力助手 SHA-256 并脱离拉起，
// 成功后立即退出原进程（不提前在父进程抢/释 update.lock，杜绝双退风险）。
func MaybeCommitOnColdStart(role string, rawArgs []string, opts ColdStartOptions) bool {
	// 入口首行读并立即 Unsetenv，防止重入标志向后续子进程（如桌面拉起后台或原生工具）泄露。
	reexec := os.Getenv(EnvUpdateReexec) == "1"
	_ = os.Unsetenv(EnvUpdateReexec)

	goos := firstNonEmpty(opts.GOOS, runtime.GOOS)
	installDir, appBundleDir := resolveColdStartDirs(opts, goos)
	cleanupDirs := postUpdateCleanupDirs(installDir, appBundleDir)

	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		if stateDir, err = DefaultStateDir(); err != nil {
			return false
		}
	}

	// <0.5ms 无锁快检：单次 Lstat 确认 staged-ready.json 是否存在且为普通文件。
	readyPath := StagedReadyPath(stateDir)
	info, lstatErr := os.Lstat(readyPath)
	hasStaged := lstatErr == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0

	// 仅在 reexec 或无待提交暂存时，经非阻塞锁 + 二次 Lstat 确认后才清理旧备份，绝不并发误删在途回滚备份或接力副本。
	if reexec || !hasStaged {
		cleanupBackupsIfUnlocked(stateDir, cleanupDirs)
		return false
	}

	meta, digest, err := ReadAndVerifyStagedReady(stateDir, installDir, "")
	if err != nil || meta == nil {
		return false
	}
	// 防止 macOS 同处 /Applications/ 的其他 .app 误接管非本安装目录的暂存更新。
	if installDir == "" || !topoSameDir(goos, meta.InstallDir, installDir) {
		return false
	}
	curVer := firstNonEmpty(opts.CurrentVersion, buildinfo.Version)
	if cmp, err := CompareVersion(meta.Version, curVer); err != nil || cmp <= 0 {
		return false
	}
	if !verifyStageDirMetaMatches(meta.StagedDir, digest) {
		return false
	}
	if opts.IsDaemonBusyFunc != nil && opts.IsDaemonBusyFunc() {
		return false
	}

	if err := StartVerifiedRelay(*meta, digest, StartRelayOptions{
		Role:      role,
		StateDir:  stateDir,
		RawArgs:   rawArgs,
		GOOS:      goos,
		StartFunc: opts.StartRelayFunc,
	}); err != nil {
		return false
	}
	exitFn := opts.ExitFunc
	if exitFn == nil {
		exitFn = os.Exit
	}
	exitFn(0)
	return true
}

func cleanupBackupsIfUnlocked(stateDir string, dirs []string) {
	if stateDir == "" || !hasAnyPostUpdateBackup(dirs...) {
		return
	}
	lock, err := TryAcquireLock(stateDir)
	if err != nil {
		// ErrLockBusy 或目录未就绪/异常均静默跳过，绝不阻塞冷启动或误删在途回滚备份。
		return
	}
	defer func() { _ = lock.Release() }()
	// 持锁后二次 Lstat 确认 staged-ready.json 确实不存在，再安全清理已完成升级的旧备份。
	if _, err := os.Lstat(StagedReadyPath(stateDir)); !errors.Is(err, os.ErrNotExist) {
		return
	}
	_ = CleanupPostUpdateBackups(dirs...)
}

func resolveColdStartDirs(opts ColdStartOptions, goos string) (string, string) {
	installDir := opts.InstallDir
	appBundleDir := opts.AppBundleDir
	if installDir == "" {
		if selfExe, err := os.Executable(); err == nil && selfExe != "" {
			if resolved, err := filepath.EvalSymlinks(selfExe); err == nil && resolved != "" {
				selfExe = resolved
			}
			installDir = filepath.Dir(filepath.Clean(selfExe))
		}
	}
	if appBundleDir == "" && goos == "darwin" {
		appBundleDir = macOSAppBundleFromInstallDir(installDir)
	}
	return installDir, appBundleDir
}

func postUpdateCleanupDirs(installDir, appBundleDir string) []string {
	var dirs []string
	if installDir != "" {
		dirs = append(dirs, installDir)
	}
	if appBundleDir != "" {
		dirs = append(dirs, filepath.Dir(filepath.Clean(appBundleDir)))
	}
	return dirs
}

func verifyStageDirMetaMatches(stageDir, expectedDigest string) bool {
	p := filepath.Join(stageDir, StagedReadyFileName)
	if !fileExistsRegular(p) {
		return false
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) > MaxStateBytes {
		return false
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]) == expectedDigest
}

// prepareVerifiedRelayExecutable 在通过 VerifyStagedRelay 后定位接力助手路径；
// Windows 上将其复制至同卷父目录 .displaykvm-relay-<runid>.exe 执行（Carbon R4-[P2-1]），绝不锁住 <stagedDir>。
func prepareVerifiedRelayExecutable(meta StagedReadyMeta, goos string) (string, string, error) {
	relaySrc := filepath.Join(meta.StagedDir, filepath.FromSlash(meta.RelayRelPath))
	if goos != "windows" {
		return relaySrc, "", nil
	}
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", "", err
	}
	stageParent := filepath.Dir(filepath.Clean(meta.StagedDir))
	copyPath := filepath.Join(stageParent, relayCopyPrefix+hex.EncodeToString(rnd[:])+relayCopySuffix)
	if err := copyVerifiedFile(relaySrc, copyPath, meta.RelaySHA256); err != nil {
		_ = os.Remove(copyPath)
		return "", "", err
	}
	return copyPath, copyPath, nil
}

func copyVerifiedFile(src, dst, wantSHA string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.CopyBuffer(io.MultiWriter(out, h), in, make([]byte, streamCopyBufSize)); err != nil {
		_ = out.Close()
		return err
	}
	if err := errors.Join(out.Sync(), out.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != wantSHA {
		return errors.New("复制后的 Windows 接力助手 SHA-256 校验失败")
	}
	return nil
}

func isAllowedRelayRelPath(rel string) bool {
	if validateSafeRelPath(rel) != nil {
		return false
	}
	switch filepath.Base(filepath.FromSlash(rel)) {
	case "displaykvmd", "displaykvmd.exe", "displaykvm", "displaykvm.exe":
		return true
	default:
		return false
	}
}

func buildRelayCLIArgs(role, stateDir, installDir string, parentPID int, parentStartNano int64, rawArgs []string) []string {
	args := make([]string, 0, 12+len(rawArgs))
	args = append(args,
		FlagInternalUpdateRelay,
		"--caller-role", role,
		"--state-dir", filepath.Clean(stateDir),
		"--install-dir", filepath.Clean(installDir),
		"--parent-pid", strconv.Itoa(parentPID),
		"--parent-start-unix-nano", strconv.FormatInt(parentStartNano, 10),
		"--",
	)
	args = append(args, rawArgs...)
	return args
}

func macOSAppBundleFromInstallDir(installDir string) string {
	if installDir == "" {
		return ""
	}
	clean := filepath.Clean(installDir)
	if filepath.Base(clean) != "MacOS" {
		return ""
	}
	contents := filepath.Dir(clean)
	if filepath.Base(contents) != "Contents" {
		return ""
	}
	appDir := filepath.Dir(contents)
	if !strings.HasSuffix(filepath.Base(appDir), ".app") {
		return ""
	}
	return appDir
}

func formatRelayLogLine(stage, msg string) string {
	clean := strings.ReplaceAll(strings.ReplaceAll(msg, "\r", " "), "\n", " ")
	return fmt.Sprintf("%s [%s] %s\n", time.Now().UTC().Format(time.RFC3339Nano), stage, clean)
}
