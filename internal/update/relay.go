package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	FlagInternalUpdateRelay   = "--internal-update-relay"
	RelayLogFileName          = "update-relay.log"
	MaxRelayLogBytes          = 1 * 1024 * 1024
	DefaultRelayParentTimeout = 25 * time.Second
	DefaultRelayLockTimeout   = 25 * time.Second
)

var defaultRelayLaunchBackoffs = []time.Duration{
	100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond, 1600 * time.Millisecond,
}

// RelayRuntimeOptions 配置 --internal-update-relay 接力助手的可注入钩子（生产传零值即可）。
type RelayRuntimeOptions struct {
	StopIdleDaemonFunc func(context.Context) error
	CommitFunc         func(StagedReadyMeta, CommitOptions) error
	LaunchFunc         func(exe string, args []string, env []string) error
	WaitParentFunc     func(pid int, startNano int64, timeout time.Duration) error
	WaitParentTimeout  time.Duration
	LockTimeout        time.Duration
	Backoffs           []time.Duration
	GOOS               string
	SleepFunc          func(time.Duration)
}

type relayInvocation struct {
	CallerRole          string
	StateDir            string
	InstallDir          string
	ParentPID           int
	ParentStartUnixNano int64
	RawArgs             []string
}

// RunRelayFromArgs 仅当 args 首个参数为 --internal-update-relay 时接管执行：
// 等父进程彻底退出 -> 阻塞获取 update.lock -> 幂等 DCL 提交（失败回滚并重拉原版保活）-> 释锁 -> 指数退避拉起新版。
func RunRelayFromArgs(args []string, opts RelayRuntimeOptions) (bool, int) {
	if len(args) == 0 || args[0] != FlagInternalUpdateRelay {
		return false, 0
	}
	started := time.Now()
	cfg, err := parseRelayArgs(args[1:])
	if err != nil {
		return true, 2
	}
	goos := normalizeRelayOptions(&opts)
	logRelay(cfg.StateDir, "start", fmt.Sprintf("role=%s parent_pid=%d", cfg.CallerRole, cfg.ParentPID))

	if err := opts.WaitParentFunc(cfg.ParentPID, cfg.ParentStartUnixNano, opts.WaitParentTimeout); err != nil {
		logRelay(cfg.StateDir, "parent_wait_timeout", err.Error())
		return true, 1
	}
	logRelay(cfg.StateDir, "parent_exited", fmt.Sprintf("elapsed=%s", time.Since(started)))

	ctx, cancel := context.WithTimeout(context.Background(), opts.LockTimeout+30*time.Second)
	defer cancel()
	var commitFailed, lockFailed bool
	lock, err := AcquireLockBlocking(ctx, cfg.StateDir, opts.LockTimeout)
	if err != nil {
		// 父进程已彻底退出，严禁直接返回导致“双退消失”；记录锁超时并带单次 REEXEC 标志重拉原版保活。
		logRelay(cfg.StateDir, "lock_failed", err.Error())
		commitFailed, lockFailed = true, true
	} else {
		commitFailed = executeRelayLockedCommit(ctx, cfg, goos, opts.StopIdleDaemonFunc, opts.CommitFunc)
		_ = lock.Release()
	}

	var exe string
	var argv []string
	var injectReexec bool
	if lockFailed {
		// lock_failed 时 staged-ready.json 未被消费，macOS 亦必须直拉可执行文件并注入 REEXEC=1 防重入死循环。
		exe, argv = buildDirectRelaunchCommand(cfg.CallerRole, cfg.InstallDir, cfg.RawArgs, goos)
		injectReexec = true
	} else {
		exe, argv, injectReexec = BuildRelaunchCommand(cfg.CallerRole, cfg.InstallDir, cfg.RawArgs, goos)
	}
	env := os.Environ()
	if injectReexec {
		env = withSingleEnv(env, EnvUpdateReexec, "1")
	}
	if err := relaunchWithBackoff(exe, argv, env, opts.Backoffs, opts.LaunchFunc, opts.SleepFunc); err != nil {
		logRelay(cfg.StateDir, "relaunch_failed", err.Error())
		return true, 1
	}
	stage := "relaunch_ok"
	if lockFailed {
		stage = "lock_failed_keepalive_relaunch_ok"
	} else if commitFailed {
		stage = "rollback_keepalive_relaunch_ok"
	}
	logRelay(cfg.StateDir, stage, fmt.Sprintf("role=%s total_elapsed=%s", cfg.CallerRole, time.Since(started)))
	return true, 0
}

func normalizeRelayOptions(opts *RelayRuntimeOptions) string {
	if opts.WaitParentTimeout <= 0 {
		opts.WaitParentTimeout = DefaultRelayParentTimeout
	}
	if opts.LockTimeout <= 0 {
		opts.LockTimeout = DefaultRelayLockTimeout
	}
	if opts.CommitFunc == nil {
		opts.CommitFunc = CommitStagedUpdate
	}
	if opts.WaitParentFunc == nil {
		opts.WaitParentFunc = waitForParentExit
	}
	if opts.LaunchFunc == nil {
		opts.LaunchFunc = launchDetachedTarget
	}
	if opts.SleepFunc == nil {
		opts.SleepFunc = time.Sleep
	}
	if len(opts.Backoffs) == 0 {
		opts.Backoffs = defaultRelayLaunchBackoffs
	}
	return firstNonEmpty(opts.GOOS, runtime.GOOS)
}

func executeRelayLockedCommit(ctx context.Context, cfg relayInvocation, goos string, stopIdleFn func(context.Context) error, commitFn func(StagedReadyMeta, CommitOptions) error) bool {
	meta, digest, err := ReadAndVerifyStagedReady(cfg.StateDir, cfg.InstallDir, "")
	if errors.Is(err, os.ErrNotExist) {
		logRelay(cfg.StateDir, "skip_already_committed", "staged-ready.json 已被兄弟接力助手消费")
		return false
	}
	if err != nil || meta == nil {
		failRelayCommit(cfg, nil, "staged_invalid", "staged_invalid", fmt.Sprint(err))
		return true
	}
	if stopIdleFn != nil {
		if stopErr := stopIdleFn(ctx); stopErr != nil {
			logRelay(cfg.StateDir, "stop_idle_daemon_warn", stopErr.Error())
		}
	}
	st := loadStateForRelay(cfg.StateDir)
	lease := CurrentProcessLease(RoleRelay)
	st.Status, st.Holder, st.Reason = StatusApplying, &lease, ""
	_ = WriteStateAtomic(cfg.StateDir, st)

	if commitErr := commitFn(*meta, CommitOptions{StateDir: cfg.StateDir, ExpectedMetaSHA256: digest, GOOS: goos}); commitErr != nil {
		failRelayCommit(cfg, &st, "commit_failed", "commit_failed_rolled_back", commitErr.Error())
		return true
	}
	st.Status, st.Reason, st.Holder = StatusAppliedRelaunching, "", nil
	st.StagedDir, st.StagedMetaSHA256 = "", ""
	st.LastErrorCode, st.LastErrorMessage, st.LastErrorAt = "", "", nil
	_ = WriteStateAtomic(cfg.StateDir, st)
	logRelay(cfg.StateDir, "commit_ok", fmt.Sprintf("version=%s", meta.Version))
	return false
}

// failRelayCommit 统一处理接力提交失败与无效暂存：消费 staged-ready.json、清扫孤儿暂存目录、
// 归零 StagedDir/StagedMetaSHA256/Holder 并原子落盘 failed 状态，避免冷启动反复死循环或遗留脏目录。
func failRelayCommit(cfg relayInvocation, st *State, code, logStage, msg string) {
	if st == nil {
		loaded := loadStateForRelay(cfg.StateDir)
		st = &loaded
	}
	removeStagedReadyIfRegular(StagedReadyPath(cfg.StateDir))
	_ = CleanupOrphanStageDirs(stageCandidateRoots(cfg.StateDir, cfg.InstallDir), "")
	now := time.Now().UTC()
	st.Status, st.Reason, st.Holder = StatusFailed, code, nil
	st.StagedDir, st.StagedMetaSHA256 = "", ""
	st.LastErrorCode, st.LastErrorMessage, st.LastErrorAt = code, msg, &now
	_ = WriteStateAtomic(cfg.StateDir, *st)
	logRelay(cfg.StateDir, logStage, msg)
}

func loadStateForRelay(stateDir string) State {
	if st, err := ReadStateSnapshot(StateFilePath(stateDir)); err == nil {
		return st
	}
	return NewIdleState()
}

// BuildRelaunchCommand 根据调用角色、安装目录与目标平台构造新版（或回滚原版）拉起命令。
// macOS 桌面应用使用 `/usr/bin/open -n <liveApp> [--args rawArgs...]`，其余路径直接拉起可执行文件并注入单次 REEXEC 环境变量。
func BuildRelaunchCommand(role, installDir string, rawArgs []string, goos string) (string, []string, bool) {
	goos = firstNonEmpty(goos, runtime.GOOS)
	if goos == "darwin" && role == RoleDesktop {
		if appBundle := macOSAppBundleFromInstallDir(installDir); appBundle != "" {
			argv := make([]string, 0, 3+len(rawArgs))
			argv = append(argv, "-n", appBundle)
			if len(rawArgs) > 0 {
				argv = append(argv, "--args")
				argv = append(argv, rawArgs...)
			}
			return "/usr/bin/open", argv, false
		}
	}
	exe, argv := buildDirectRelaunchCommand(role, installDir, rawArgs, goos)
	return exe, argv, true
}

func buildDirectRelaunchCommand(role, installDir string, rawArgs []string, goos string) (string, []string) {
	binName := "displaykvmd"
	if role == RoleDesktop {
		binName = "displaykvm"
	}
	if goos == "windows" {
		binName += ".exe"
	}
	return filepath.Join(filepath.Clean(installDir), binName), append([]string(nil), rawArgs...)
}

func relaunchWithBackoff(exe string, argv, env []string, backoffs []time.Duration, launchFn func(string, []string, []string) error, sleepFn func(time.Duration)) error {
	err := launchFn(exe, argv, env)
	for i := 0; err != nil && i < len(backoffs); i++ {
		sleepFn(backoffs[i])
		err = launchFn(exe, argv, env)
	}
	return err
}

func parseRelayArgs(args []string) (relayInvocation, error) {
	var cfg relayInvocation
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			cfg.RawArgs = append([]string(nil), args[i+1:]...)
			break
		}
		if i+1 >= len(args) {
			return cfg, fmt.Errorf("接力参数缺少值: %s", args[i])
		}
		val := args[i+1]
		switch args[i] {
		case "--caller-role":
			cfg.CallerRole = val
		case "--state-dir":
			cfg.StateDir = val
		case "--install-dir":
			cfg.InstallDir = val
		case "--parent-pid":
			pid, err := strconv.Atoi(val)
			if err != nil || pid <= 0 {
				return cfg, errors.New("无效的 --parent-pid")
			}
			cfg.ParentPID = pid
		case "--parent-start-unix-nano":
			ns, err := strconv.ParseInt(val, 10, 64)
			if err != nil || ns <= 0 {
				return cfg, errors.New("无效的 --parent-start-unix-nano")
			}
			cfg.ParentStartUnixNano = ns
		default:
			return cfg, fmt.Errorf("未知接力参数: %s", args[i])
		}
		i++
	}
	if (cfg.CallerRole != RoleDesktop && cfg.CallerRole != RoleDaemon) ||
		!filepath.IsAbs(cfg.StateDir) || !filepath.IsAbs(cfg.InstallDir) ||
		cfg.ParentPID <= 0 || cfg.ParentStartUnixNano <= 0 {
		return cfg, errors.New("接力助手缺少必填参数")
	}
	return cfg, nil
}

func withSingleEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func logRelay(stateDir, stage, msg string) {
	if stateDir == "" {
		return
	}
	logPath := filepath.Join(stateDir, RelayLogFileName)
	if info, err := os.Lstat(logPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return
		}
		if info.Size() >= MaxRelayLogBytes {
			_ = os.Rename(logPath, logPath+".1")
		}
	}
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(formatRelayLogLine(stage, msg))
	_ = f.Close()
}
