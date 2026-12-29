package update

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/settings"
)

const (
	DefaultLockTimeout          = 5 * time.Second
	DefaultStopTimeout          = 3 * time.Second
	MaxJitterDuration           = 15 * time.Minute
	ReleaseManifestAssetName    = "release-manifest.json"
	ReleaseManifestSigAssetName = "release-manifest.json.sig"
)

// TriggerMode 指定显式触发更新的行为模式。
type TriggerMode string

const (
	TriggerModeCheckOnly    TriggerMode = "check_only"
	TriggerModeStageInstall TriggerMode = "stage_install"
)

// ReleaseFetcher 抽象 GitHubClient 网络入口，便于单测注入确定性替身或本地 TLS 服务。
type ReleaseFetcher interface {
	CheckLatestRelease(ctx context.Context, req CheckRequest) (CheckResult, error)
	FetchSmallAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error)
}

type TriggerRequest struct {
	Mode              TriggerMode
	Force             bool
	DesktopInstallDir string
}

type StageRequest struct {
	Release    *ReleaseInfo
	Manifest   *ReleaseManifest
	Signature  *ReleaseManifestSignature
	Assets     []ManifestAsset
	Topology   TopologyResult
	StateDir   string
	InstallDir string
}

type StageResult struct {
	StagedDir        string
	StagedMetaSHA256 string
}

type ManagerOptions struct {
	Client                   ReleaseFetcher
	StateDir, InstallDir     string
	SelfExe, GOOS, GOARCH    string
	CurrentVersion           string
	IsDevBuild               *bool
	TrustedKeys              map[string][32]byte
	ExpectedRepo, Role       string
	InitialSettings          settings.UpdateSettings
	NowFunc                  func() time.Time
	JitterFunc               func(time.Duration) time.Duration
	StageFunc                func(context.Context, StageRequest) (StageResult, error)
	AutostartDesktopPathFunc func(context.Context) string
	ReadBuildInfoFunc        func(string) (*debug.BuildInfo, error)
	EvalSymlinksFunc         func(string) (string, error)
	StatFunc                 func(string) (os.FileInfo, error)
	LockTimeout              time.Duration
	OnStateChange            func(State)
}

// Manager 负责跨进程锁协调、周期检查调度、崩溃自愈与状态机持久化。
type Manager struct {
	client             ReleaseFetcher
	stateDir           string
	installDir         string
	selfExe            string
	goos, goarch       string
	currentVersion     string
	isDev              bool
	trustedKeys        map[string][32]byte
	expectedRepo, role string
	now                func() time.Time
	jitter             func(time.Duration) time.Duration
	stageFunc          func(context.Context, StageRequest) (StageResult, error)
	autostartDesktopFn func(context.Context) string
	readBuildInfoFn    func(string) (*debug.BuildInfo, error)
	evalSymlinksFn     func(string) (string, error)
	statFn             func(string) (os.FileInfo, error)
	lockTimeout        time.Duration
	onStateChange      func(State)

	mu             sync.RWMutex
	cfg            settings.UpdateSettings
	state          State
	lastDesktopDir string
	running        bool
	cancel         context.CancelFunc
	doneCh         chan struct{}
	reloadCh       chan struct{}
}

// NewManager 构造更新调度器并尝试加载既有状态快照（缺失时以 idle 启动）。
func NewManager(opts ManagerOptions) (*Manager, error) {
	stateDir := opts.StateDir
	if stateDir == "" {
		var err error
		if stateDir, err = DefaultStateDir(); err != nil {
			return nil, err
		}
	}
	cfg := opts.InitialSettings
	if cfg == (settings.UpdateSettings{}) {
		cfg = settings.DefaultUpdateSettings()
	} else if err := settings.ValidateUpdateSettings(cfg); err != nil {
		return nil, err
	}
	client := opts.Client
	if client == nil {
		var err error
		if client, err = NewGitHubClient(GitHubClientOptions{}); err != nil {
			return nil, err
		}
	}
	m := &Manager{
		client: client, stateDir: stateDir, installDir: opts.InstallDir, selfExe: opts.SelfExe,
		goos: firstNonEmpty(opts.GOOS, runtime.GOOS), goarch: firstNonEmpty(opts.GOARCH, runtime.GOARCH),
		currentVersion: firstNonEmpty(opts.CurrentVersion, buildinfo.Version),
		isDev:          buildinfo.IsDevBuild(), trustedKeys: opts.TrustedKeys,
		expectedRepo: firstNonEmpty(opts.ExpectedRepo, buildinfo.ReleaseRepo),
		role:         firstNonEmpty(opts.Role, RoleDaemon),
		now:          opts.NowFunc, jitter: opts.JitterFunc, stageFunc: opts.StageFunc,
		autostartDesktopFn: opts.AutostartDesktopPathFunc, readBuildInfoFn: opts.ReadBuildInfoFunc,
		evalSymlinksFn: opts.EvalSymlinksFunc, statFn: opts.StatFunc,
		lockTimeout: opts.LockTimeout, onStateChange: opts.OnStateChange,
		cfg: cfg, state: NewIdleState(), reloadCh: make(chan struct{}, 1),
	}
	if opts.IsDevBuild != nil {
		m.isDev = *opts.IsDevBuild
	}
	if m.trustedKeys == nil {
		m.trustedKeys = buildinfo.TrustedUpdatePublicKeys()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.jitter == nil {
		m.jitter = cryptoRandJitter
	}
	if m.lockTimeout <= 0 {
		m.lockTimeout = DefaultLockTimeout
	}
	if diskState, err := ReadStateSnapshot(StateFilePath(stateDir)); err == nil {
		m.state = diskState
	}
	return m, nil
}

// Snapshot 返回当前内存中的状态快照深拷贝（无锁/短读锁，不触发磁盘或网络 I/O）。
func (m *Manager) Snapshot() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state.Clone()
}

// CurrentSettings 返回当前生效的更新策略副本。
func (m *Manager) CurrentSettings() settings.UpdateSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// StateDir 返回管理器绑定的跨进程更新私有状态目录。
func (m *Manager) StateDir() string { return m.stateDir }

// DetectCurrentTopology 按当前已知桌面安装目录执行一次确定性安装拓扑探测。
func (m *Manager) DetectCurrentTopology(ctx context.Context) TopologyResult {
	m.mu.RLock()
	lastDir := firstNonEmpty(m.lastDesktopDir, m.state.LastDesktopInstallDir)
	m.mu.RUnlock()
	return m.detectTopology(ctx, lastDir)
}

// SyncDesktopInstallDir 记录桌面端上报的最新安装目录（非阻塞）：
// 若目录非空且发生变化，先更新内存态，再以非阻塞 TryAcquireLock 最佳努力同步至磁盘状态快照。
func (m *Manager) SyncDesktopInstallDir(dir string) {
	if dir == "" {
		return
	}
	m.mu.Lock()
	if m.lastDesktopDir == dir && m.state.LastDesktopInstallDir == dir {
		m.mu.Unlock()
		return
	}
	m.lastDesktopDir = dir
	m.state.LastDesktopInstallDir = dir
	m.mu.Unlock()

	lock, err := TryAcquireLock(m.stateDir)
	if err != nil {
		return
	}
	defer func() { _ = lock.Release() }()
	st := NewIdleState()
	if diskState, readErr := ReadStateSnapshot(StateFilePath(m.stateDir)); readErr == nil {
		st = diskState
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return
	}
	if st.LastDesktopInstallDir == dir {
		return
	}
	st.LastDesktopInstallDir = dir
	if WriteStateAtomic(m.stateDir, st) == nil {
		m.setMemoryState(st)
	}
}

func (m *Manager) setMemoryState(st State) {
	m.mu.Lock()
	m.state = st.Clone()
	m.mu.Unlock()
}

// ReloadSettings 热重载更新策略并立即唤醒周期调度器重新计算定时。
func (m *Manager) ReloadSettings(cfg settings.UpdateSettings) error {
	if err := settings.ValidateUpdateSettings(cfg); err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
	select {
	case m.reloadCh <- struct{}{}:
	default:
	}
	return nil
}

// Start 启动后台周期检查循环。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return errors.New("更新调度器已在运行")
	}
	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	m.running, m.cancel, m.doneCh = true, cancel, doneCh
	go m.loop(runCtx, doneCh)
	return nil
}

// Stop 在有界超时内取消在途检查/暂存任务并等待调度协程退出。
func (m *Manager) Stop(timeout time.Duration) error {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return nil
	}
	cancel, doneCh := m.cancel, m.doneCh
	m.running, m.cancel, m.doneCh = false, nil, nil
	m.mu.Unlock()

	cancel()
	if timeout <= 0 {
		timeout = DefaultStopTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-doneCh:
		return nil
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

func (m *Manager) loop(ctx context.Context, doneCh chan struct{}) {
	defer close(doneCh)
	for {
		m.mu.RLock()
		cfg, st := m.cfg, m.state.Clone()
		m.mu.RUnlock()
		if !cfg.AutoCheck {
			select {
			case <-ctx.Done():
				return
			case <-m.reloadCh:
				continue
			}
		}
		timer := time.NewTimer(m.nextCheckDelay(cfg, st))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-m.reloadCh:
			timer.Stop()
			continue
		case <-timer.C:
		}
		_, _ = m.triggerInternal(ctx, TriggerRequest{Mode: TriggerModeCheckOnly}, true)
	}
}

func (m *Manager) nextCheckDelay(cfg settings.UpdateSettings, st State) time.Duration {
	now := m.now().UTC()
	target := now
	if st.LastCheckedAt != nil {
		target = st.LastCheckedAt.UTC().Add(time.Duration(cfg.CheckIntervalDays) * 24 * time.Hour)
	}
	if st.NextAllowedCheckAt != nil && st.NextAllowedCheckAt.UTC().After(target) {
		target = st.NextAllowedCheckAt.UTC()
	}
	wait := max(target.Sub(now), 0)
	return wait + max(m.jitter(MaxJitterDuration), 0)
}

// Trigger 显式触发一次检查（check_only）或显式下载暂存（stage_install）。
func (m *Manager) Trigger(ctx context.Context, req TriggerRequest) (State, error) {
	if req.Mode == "" {
		req.Mode = TriggerModeCheckOnly
	}
	if req.Mode != TriggerModeCheckOnly && req.Mode != TriggerModeStageInstall {
		return m.Snapshot(), fmt.Errorf("不支持的更新触发模式: %q", req.Mode)
	}
	return m.triggerInternal(ctx, req, false)
}

func (m *Manager) triggerInternal(ctx context.Context, req TriggerRequest, periodic bool) (State, error) {
	lock, err := AcquireLockBlocking(ctx, m.stateDir, m.lockTimeout)
	if err != nil {
		return m.Snapshot(), err
	}
	defer func() { _ = lock.Release() }()

	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	st, topo, installDir, backoffErr, skip := m.prepareLockedState(ctx, req, cfg, periodic)
	if backoffErr != nil || skip {
		return st.Clone(), backoffErr
	}

	prevStatus := st.Status
	lease := CurrentProcessLease(m.role)
	st.Status, st.Holder = StatusChecking, &lease
	if err := m.persistAndNotify(st); err != nil {
		return st.Clone(), err
	}
	etag := st.ETag
	if m.shouldBypassETag(st, prevStatus, cfg, topo, req, periodic) {
		etag = ""
	}
	res, err := m.client.CheckLatestRelease(ctx, CheckRequest{IncludePrerelease: cfg.IncludePrerelease, ETag: etag})
	if err != nil {
		return m.handleCheckError(ctx, &st, installDir, err)
	}
	return m.applyCheckResult(ctx, &st, cfg, topo, prevStatus, res, req, periodic)
}

// shouldBypassETag 判定本次检查是否必须忽略旧 ETag（不走 304 保留旧态），
// 防止频道切换、显式暂存、过渡态、本地版本序变化、周期自动安装推进、暂存缺失损坏或拓扑/签验条件变化后卡在陈旧状态。
func (m *Manager) shouldBypassETag(
	st State,
	prevStatus UpdateStatus,
	cfg settings.UpdateSettings,
	topo TopologyResult,
	req TriggerRequest,
	periodic bool,
) bool {
	if st.ETag == "" {
		return false
	}
	if st.ETagIncludePrerelease != cfg.IncludePrerelease || req.Mode == TriggerModeStageInstall {
		return true
	}
	if prevStatus == "" || prevStatus == StatusIdle || IsActiveStatus(prevStatus) ||
		prevStatus == StatusFailed || prevStatus == StatusAppliedRelaunching {
		return true
	}
	cmp, cmpErr := CompareVersion(st.TargetVersion, m.currentVersion)
	if prevStatus == StatusUpToDate {
		return st.Reason != "no_formal_release" && (cmpErr != nil || cmp > 0)
	}
	if cmpErr != nil || cmp <= 0 {
		return true
	}
	if (prevStatus == StatusAvailable || prevStatus == StatusStagedPendingRestart) &&
		(topo.ManualOnly || len(m.trustedKeys) == 0 || m.isDev) {
		return true
	}
	if periodic && prevStatus == StatusAvailable && !topo.ManualOnly &&
		cfg.EffectiveAutoInstall(len(m.trustedKeys) > 0, true, m.isDev) && m.stageFunc != nil {
		return true
	}
	if prevStatus == StatusStagedPendingRestart {
		if _, _, err := verifyManagerStagedReady(m.stateDir, st.InstallDir, st.StagedMetaSHA256); err != nil {
			return true
		}
	}
	if prevStatus == StatusAvailableManualOnly && !topo.ManualOnly {
		switch st.Reason {
		case string(ReasonTrustedKeysUnconfigured):
			return len(m.trustedKeys) > 0
		case string(ReasonDevBuildManualOnly):
			return !m.isDev
		case string(ReasonSignatureUnavailable):
			return false
		default:
			return true
		}
	}
	return false
}

func (m *Manager) prepareLockedState(ctx context.Context, req TriggerRequest, cfg settings.UpdateSettings, periodic bool) (State, TopologyResult, string, error, bool) {
	st := NewIdleState()
	diskState, readErr := ReadStateSnapshot(StateFilePath(m.stateDir))
	switch {
	case readErr == nil:
		st = diskState
	case errors.Is(readErr, os.ErrNotExist):
		// 首次运行尚无状态文件，使用初始 idle 状态。
	default:
		// 非 ENOENT（权限/软链/损坏/IO）必须 Fail-Closed，严禁回退空状态后覆盖磁盘或发请求。
		return m.Snapshot(), TopologyResult{}, "", readErr, false
	}
	m.mu.RLock()
	knownDesktopDir := m.lastDesktopDir
	m.mu.RUnlock()
	if req.DesktopInstallDir != "" {
		st.LastDesktopInstallDir = req.DesktopInstallDir
	} else if knownDesktopDir != "" {
		// SyncDesktopInstallDir 遇锁竞争未能落盘时，以内存最新已知桌面目录优先，防止被旧磁盘值覆盖。
		st.LastDesktopInstallDir = knownDesktopDir
	}
	m.setMemoryState(st)
	topo := m.detectTopology(ctx, st.LastDesktopInstallDir)
	installDir := firstNonEmpty(m.installDir, topo.InstallDir)
	if recovered, _ := RecoverStaleLease(m.stateDir, installDir, &st); recovered {
		_ = m.persistAndNotify(st)
	}
	st.Topology, st.InstallDir = topo.Topology, installDir
	if topo.DiagnosticCode != "" {
		st.DiagnosticCode = topo.DiagnosticCode
	}
	now := m.now().UTC()
	if st.NextAllowedCheckAt != nil && now.Before(st.NextAllowedCheckAt.UTC()) {
		if st.LastErrorCode == "rate_limited" {
			m.setMemoryState(st)
			return st, topo, installDir, &RateLimitError{
				StatusCode: 429, RetryAfter: st.NextAllowedCheckAt.UTC().Sub(now), ResetAt: st.NextAllowedCheckAt.UTC(),
			}, false
		}
		if !req.Force {
			m.setMemoryState(st)
			return st, topo, installDir, nil, true
		}
	}
	// 跨进程/多实例周期检查 DCL：持锁重读后若他人已完成本周期检查，则同步内存状态并直接跳过网络请求。
	if periodic && !req.Force && st.LastCheckedAt != nil {
		nextDue := st.LastCheckedAt.UTC().Add(time.Duration(cfg.CheckIntervalDays) * 24 * time.Hour)
		if now.Before(nextDue) {
			m.setMemoryState(st)
			return st, topo, installDir, nil, true
		}
	}
	return st, topo, installDir, nil, false
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func cryptoRandJitter(maxDur time.Duration) time.Duration {
	if maxDur <= 0 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return time.Duration(binary.LittleEndian.Uint64(b[:]) % uint64(maxDur))
}
