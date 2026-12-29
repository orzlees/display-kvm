package update

import (
	"context"
	"errors"
	"fmt"

	"github.com/orzlee/displayKvm/internal/settings"
)

func (m *Manager) applyCheckResult(
	ctx context.Context,
	st *State,
	cfg settings.UpdateSettings,
	topo TopologyResult,
	prevStatus UpdateStatus,
	res CheckResult,
	req TriggerRequest,
	periodic bool,
) (State, error) {
	checkNow := m.now().UTC()
	st.LastCheckedAt = &checkNow
	st.ETag = res.ETag
	st.ETagIncludePrerelease = cfg.IncludePrerelease
	st.LastErrorCode, st.LastErrorMessage, st.LastErrorAt = "", "", nil

	if res.NotModified {
		if prevStatus == "" || IsActiveStatus(prevStatus) || prevStatus == StatusFailed || prevStatus == StatusAppliedRelaunching {
			st.Status = StatusUpToDate
		} else {
			st.Status = prevStatus
		}
		st.Holder = nil
		return st.Clone(), m.persistAndNotify(*st)
	}
	if res.NoFormalRelease || res.Release == nil {
		st.Status, st.Reason, st.Holder = StatusUpToDate, "no_formal_release", nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		return st.Clone(), m.persistAndNotify(*st)
	}
	err := m.evaluateAndAdvance(ctx, st, cfg, topo, res.Release, req, periodic)
	return st.Clone(), err
}

func (m *Manager) evaluateAndAdvance(
	ctx context.Context,
	st *State,
	cfg settings.UpdateSettings,
	topo TopologyResult,
	rel *ReleaseInfo,
	req TriggerRequest,
	periodic bool,
) error {
	st.TargetVersion, st.TargetPrerelease = rel.TagName, rel.Prerelease
	st.PublishedAt, st.ReleaseURL = rel.PublishedAt, rel.HTMLURL
	st.ReleaseNotes = TruncateReleaseNotes(rel.Body)

	cmpRes, cmpErr := CompareVersion(rel.TagName, m.currentVersion)
	if cmpErr != nil {
		return m.failState(st, "version_invalid", cmpErr.Error(), cmpErr)
	}
	if cmpRes <= 0 {
		st.Status, st.Reason, st.Holder = StatusUpToDate, "", nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		if cmpRes < 0 {
			st.Reason = string(ReasonDowngradeRejected)
		}
		return m.persistAndNotify(*st)
	}

	assets, assetErr := TargetAssets(topo.Topology, m.goos, m.goarch, rel.TagName)
	if topo.ManualOnly || assetErr != nil {
		st.Status, st.DiagnosticCode, st.Holder = StatusAvailableManualOnly, topo.DiagnosticCode, nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		st.Reason = firstNonEmpty(topo.Reason, fmt.Sprint(assetErr))
		return m.persistAndNotify(*st)
	}
	st.AssetNames = assets

	rawManifest, rawSig, fetchErr := m.fetchManifestAndSig(ctx, rel)
	if fetchErr != nil {
		if ctx.Err() != nil {
			m.handleCancelLocked(st, st.InstallDir)
			return errors.Join(ctx.Err(), m.persistAndNotify(*st))
		}
		return m.failState(st, "manifest_fetch_failed", fetchErr.Error(), fetchErr)
	}
	return m.advanceAfterEligibility(ctx, st, cfg, topo, rel, assets, rawManifest, rawSig, req, periodic)
}

func (m *Manager) advanceAfterEligibility(
	ctx context.Context,
	st *State,
	cfg settings.UpdateSettings,
	topo TopologyResult,
	rel *ReleaseInfo,
	assets []string,
	rawManifest, rawSig []byte,
	req TriggerRequest,
	periodic bool,
) error {
	elig, matchedAssets := m.evaluateAssets(rel.TagName, assets, rawManifest, rawSig)
	switch elig.Outcome {
	case OutcomeAvailableManualOnly:
		st.Status, st.Reason, st.Holder = StatusAvailableManualOnly, string(elig.Reason), nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		persistErr := m.persistAndNotify(*st)
		if req.Mode == TriggerModeStageInstall {
			return errors.Join(fmt.Errorf("%s: %s", elig.Reason, elig.Message), persistErr)
		}
		return persistErr
	case OutcomeRejected:
		return m.failState(st, string(elig.Reason), elig.Message, errors.New(elig.Message))
	case OutcomeUpToDate:
		st.Status, st.Reason, st.Holder = StatusUpToDate, "", nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		return m.persistAndNotify(*st)
	}

	// 若磁盘已存在同版本（或更新版本）的完整 staged-ready.json 与完好接力助手，保持 staged_pending_restart，
	// 防止 HTTP 200 重查把就绪态倒退为 available 或重复下载暂存。
	if meta, digest, rErr := verifyManagerStagedReady(m.stateDir, st.InstallDir, st.StagedMetaSHA256); rErr == nil && meta != nil {
		if stagedCmp, cErr := CompareVersion(rel.TagName, meta.Version); cErr == nil && stagedCmp <= 0 {
			applyVerifiedStagedMeta(st, meta, digest)
			return m.persistAndNotify(*st)
		}
	}

	shouldStage := false
	if req.Mode == TriggerModeStageInstall {
		// 显式 stage_install：只要 8 项签名与环境硬门禁全部通过，即使 cfg.AutoInstall == false 也允许推进暂存。
		if m.stageFunc == nil {
			st.Status, st.Reason, st.Holder = StatusAvailable, "", nil
			st.StagedDir, st.StagedMetaSHA256 = "", ""
			return errors.Join(errors.New("当前尚未挂载更新暂存执行器"), m.persistAndNotify(*st))
		}
		shouldStage = true
	} else if periodic {
		shouldStage = cfg.EffectiveAutoInstall(len(m.trustedKeys) > 0, true, m.isDev) && m.stageFunc != nil
	}
	if !shouldStage {
		st.Status, st.Reason, st.Holder = StatusAvailable, "", nil
		st.StagedDir, st.StagedMetaSHA256 = "", ""
		return m.persistAndNotify(*st)
	}
	return m.runStage(ctx, st, StageRequest{
		Release: rel, Manifest: elig.Manifest, Signature: elig.Signature,
		Assets: matchedAssets, Topology: topo, StateDir: m.stateDir, InstallDir: st.InstallDir,
	})
}

func (m *Manager) evaluateAssets(tag string, names []string, rawManifest, rawSig []byte) (EligibilityResult, []ManifestAsset) {
	var first EligibilityResult
	matched := make([]ManifestAsset, 0, len(names))
	for _, name := range names {
		res := EvaluateReleaseEligibility(EligibilityInput{
			CurrentVersion: m.currentVersion, ReleaseTag: tag, ExpectedAssetName: name,
			ExpectedRepo: m.expectedRepo, IsDevBuild: m.isDev, TrustedKeys: m.trustedKeys,
			RawManifest: rawManifest, RawSignature: rawSig,
		})
		if res.Outcome != OutcomeEligible {
			return res, nil
		}
		if first.Manifest == nil {
			first = res
		}
		if res.Asset != nil {
			matched = append(matched, *res.Asset)
		}
	}
	return first, matched
}

func (m *Manager) fetchManifestAndSig(ctx context.Context, rel *ReleaseInfo) ([]byte, []byte, error) {
	if len(m.trustedKeys) == 0 || m.isDev {
		return nil, nil, nil
	}
	var manifestURL, sigURL string
	for _, a := range rel.Assets {
		if a.Name == ReleaseManifestAssetName {
			manifestURL = a.BrowserDownloadURL
		} else if a.Name == ReleaseManifestSigAssetName {
			sigURL = a.BrowserDownloadURL
		}
	}
	if manifestURL == "" || sigURL == "" {
		return nil, nil, nil
	}
	rawManifest, err := m.client.FetchSmallAsset(ctx, manifestURL, MaxManifestBytes)
	if err != nil {
		if errors.Is(err, ErrAssetNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	rawSig, err := m.client.FetchSmallAsset(ctx, sigURL, MaxSignatureBytes)
	if err != nil {
		if errors.Is(err, ErrAssetNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	return rawManifest, rawSig, nil
}

func (m *Manager) runStage(ctx context.Context, st *State, req StageRequest) error {
	st.Status = StatusStaging
	if err := m.persistAndNotify(*st); err != nil {
		return err
	}
	res, err := m.stageFunc(ctx, req)
	if ctx.Err() != nil {
		m.handleCancelLocked(st, req.InstallDir)
		return errors.Join(ctx.Err(), m.persistAndNotify(*st))
	}
	if err != nil {
		if meta, digest, rErr := ReadAndVerifyStagedReady(m.stateDir, req.InstallDir, st.StagedMetaSHA256); rErr == nil && meta != nil {
			_ = CleanupOrphanStageDirs(stageCandidateRoots(m.stateDir, req.InstallDir), meta.StagedDir)
			applyVerifiedStagedMeta(st, meta, digest)
			return errors.Join(err, m.persistAndNotify(*st))
		}
		_ = CleanupOrphanStageDirs(stageCandidateRoots(m.stateDir, req.InstallDir), "")
		return m.failState(st, "stage_failed", err.Error(), err)
	}
	st.Status, st.Reason, st.Holder = StatusStagedPendingRestart, "", nil
	st.StagedDir, st.StagedMetaSHA256 = res.StagedDir, res.StagedMetaSHA256
	st.LastErrorCode, st.LastErrorMessage, st.LastErrorAt = "", "", nil
	return m.persistAndNotify(*st)
}

func (m *Manager) handleCheckError(ctx context.Context, st *State, installDir string, err error) (State, error) {
	if ctx.Err() != nil {
		m.handleCancelLocked(st, installDir)
		return st.Clone(), errors.Join(ctx.Err(), m.persistAndNotify(*st))
	}
	var rlErr *RateLimitError
	if errors.As(err, &rlErr) {
		now := m.now().UTC()
		resetAt := rlErr.ResetAt.UTC()
		if !resetAt.After(now) {
			resetAt = now.Add(MaxJitterDuration)
		}
		st.NextAllowedCheckAt = &resetAt
		failErr := m.failState(st, "rate_limited", rlErr.Error(), err)
		return st.Clone(), failErr
	}
	failErr := m.failState(st, "check_failed", err.Error(), err)
	return st.Clone(), failErr
}

func (m *Manager) handleCancelLocked(st *State, installDir string) {
	if meta, digest, err := ReadAndVerifyStagedReady(m.stateDir, installDir, st.StagedMetaSHA256); err == nil && meta != nil {
		_ = CleanupOrphanStageDirs(stageCandidateRoots(m.stateDir, installDir), meta.StagedDir)
		applyVerifiedStagedMeta(st, meta, digest)
		return
	}
	_ = CleanupOrphanStageDirs(stageCandidateRoots(m.stateDir, installDir), "")
	st.Status, st.Reason, st.StagedDir, st.StagedMetaSHA256, st.Holder = StatusIdle, "canceled", "", "", nil
}

func applyVerifiedStagedMeta(st *State, meta *StagedReadyMeta, digest string) {
	st.Status, st.Reason, st.Holder = StatusStagedPendingRestart, "", nil
	st.StagedDir, st.StagedMetaSHA256 = meta.StagedDir, digest
	if meta.Version != "" {
		st.TargetVersion = meta.Version
	}
	if len(meta.AssetNames) > 0 {
		st.AssetNames = append([]string(nil), meta.AssetNames...)
	}
}

func verifyManagerStagedReady(stateDir, installDir, expectedSHA256 string) (*StagedReadyMeta, string, error) {
	meta, digest, err := ReadAndVerifyStagedReady(stateDir, installDir, expectedSHA256)
	if err != nil || meta == nil {
		return nil, "", err
	}
	if err := VerifyStagedRelay(*meta, digest); err != nil {
		return nil, "", err
	}
	return meta, digest, nil
}

func (m *Manager) failState(st *State, code, msg string, cause error) error {
	// 落盘失败态前核验暂存指针：已失效或与磁盘 staged-ready.json 不匹配时归零，避免残留悬空路径。
	if st.StagedDir != "" || st.StagedMetaSHA256 != "" {
		meta, _, err := verifyManagerStagedReady(m.stateDir, st.InstallDir, st.StagedMetaSHA256)
		if err != nil || meta == nil || (st.StagedDir != "" && meta.StagedDir != st.StagedDir) {
			st.StagedDir, st.StagedMetaSHA256 = "", ""
		}
	}
	now := m.now().UTC()
	st.Status, st.Reason, st.Holder = StatusFailed, code, nil
	st.LastErrorCode, st.LastErrorMessage, st.LastErrorAt = code, msg, &now
	return errors.Join(cause, m.persistAndNotify(*st))
}

func (m *Manager) persistAndNotify(st State) error {
	err := WriteStateAtomic(m.stateDir, st)
	m.mu.Lock()
	m.state = st.Clone()
	cb := m.onStateChange
	m.mu.Unlock()
	if cb != nil {
		cb(st.Clone())
	}
	return err
}

func (m *Manager) detectTopology(ctx context.Context, lastDesktopDir string) TopologyResult {
	var autostartExe string
	if m.autostartDesktopFn != nil {
		autostartExe = m.autostartDesktopFn(ctx)
	}
	return DetectTopology(DetectOptions{
		SelfExe: m.selfExe, GOOS: m.goos, GOARCH: m.goarch,
		EvalSymlinksFunc: m.evalSymlinksFn, StatFunc: m.statFn, ReadBuildInfoFunc: m.readBuildInfoFn,
		AutostartDesktopExe: autostartExe, LastDesktopInstallDir: lastDesktopDir,
	})
}
