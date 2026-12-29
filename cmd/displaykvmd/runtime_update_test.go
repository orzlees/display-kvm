package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/client"
	"github.com/orzlee/displayKvm/internal/diagnostics"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/switcher"
	"github.com/orzlee/displayKvm/internal/update"
)

type stubDaemonReleaseFetcher struct {
	checkFn func(context.Context, update.CheckRequest) (update.CheckResult, error)
	smallFn func(context.Context, string, int64) ([]byte, error)
}

func (s *stubDaemonReleaseFetcher) CheckLatestRelease(ctx context.Context, req update.CheckRequest) (update.CheckResult, error) {
	if s.checkFn != nil {
		return s.checkFn(ctx, req)
	}
	return update.CheckResult{NoFormalRelease: true}, nil
}

func (s *stubDaemonReleaseFetcher) FetchSmallAsset(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if s.smallFn != nil {
		return s.smallFn(ctx, rawURL, maxBytes)
	}
	return nil, update.ErrAssetNotFound
}

func decodeUpdateStatus(t *testing.T, resp model.ManagementResponse) model.ManagementUpdateStatusData {
	t.Helper()
	var out model.ManagementUpdateStatusData
	if err := model.DecodeJSON(resp.Data, &out); err != nil {
		t.Fatalf("解码 ManagementUpdateStatusData 失败: %v", err)
	}
	if err := out.Validate(); err != nil {
		t.Fatalf("ManagementUpdateStatusData 校验失败: %v", err)
	}
	return out
}

func TestManagementUpdateGet_BusyReasonsAndNonBlocking(t *testing.T) {
	m, cfg, _, _, physical := managementFixture(t)
	queue, err := switcher.New(physical, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	round := &runtimeRound{generation: "run-upd-busy", life: context.Background(), queue: queue}
	m.current = round

	callGet := func() model.ManagementUpdateStatusData {
		t.Helper()
		resp, err := m.management(context.Background(), round, model.ManagementRequest{Action: model.ManagementUpdateGet})
		if err != nil {
			t.Fatalf("update_get 失败: %v", err)
		}
		return decodeUpdateStatus(t, resp)
	}

	// 1. 空闲态
	st := callGet()
	if st.BusyForRestart || st.BusyReason != "" {
		t.Fatalf("空闲态不应忙: %+v", st)
	}

	// 2. applying_commit（必须穿透 m.applying 统一拒单）
	m.applying = true
	st = callGet()
	m.applying = false
	if !st.BusyForRestart || st.BusyReason != "applying_commit" {
		t.Fatalf("applying 应报 applying_commit: %+v", st)
	}

	// 3. active_preview
	round.activePreview = "preview-1"
	st = callGet()
	round.activePreview = ""
	if !st.BusyForRestart || st.BusyReason != "active_preview" {
		t.Fatalf("activePreview 应报 active_preview: %+v", st)
	}

	// 4. active_trial（未过期报忙，过期自动清理后不忙）
	m.sessions["trial-1"] = &managedSession{
		view:  model.CalibrationSession{ID: "trial-1", Kind: "trial", ExpiresAt: time.Now().Add(time.Minute)},
		trial: &diagnostics.Trial{},
	}
	st = callGet()
	if !st.BusyForRestart || st.BusyReason != "active_trial" {
		t.Fatalf("未过期试切应报 active_trial: %+v", st)
	}
	m.sessions["trial-1"].view.ExpiresAt = time.Now().Add(-time.Second)
	st = callGet()
	if st.BusyForRestart || st.BusyReason != "" {
		t.Fatalf("已过期试切应清理并不报忙: %+v", st)
	}

	// 5. shutting_down
	m.shuttingDown = true
	st = callGet()
	m.shuttingDown = false
	if !st.BusyForRestart || st.BusyReason != "shutting_down" {
		t.Fatalf("shuttingDown 应报 shutting_down: %+v", st)
	}
}

func TestManagementUpdateTrigger_NonBlockingAndSettingsReloadAndHistoryUndo(t *testing.T) {
	m, _, _, _, _ := managementFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(root, "history")})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = hStore

	stateDir := filepath.Join(root, "update")
	blockCh := make(chan struct{})
	fetcher := &stubDaemonReleaseFetcher{
		checkFn: func(ctx context.Context, _ update.CheckRequest) (update.CheckResult, error) {
			select {
			case <-blockCh:
			case <-ctx.Done():
				return update.CheckResult{}, ctx.Err()
			}
			return update.CheckResult{NoFormalRelease: true}, nil
		},
	}
	updMgr, err := update.NewManager(update.ManagerOptions{
		Client:          fetcher,
		StateDir:        stateDir,
		InstallDir:      root,
		Role:            update.RoleDaemon,
		InitialSettings: settings.DefaultUpdateSettings(),
	})
	if err != nil {
		t.Fatal(err)
	}
	m.startUpdateManager(context.Background(), updMgr)
	defer m.stopUpdateManager()

	round := &runtimeRound{generation: "run-upd-trig", life: context.Background()}
	m.current = round

	// 1. 异步非阻塞 update_trigger 必须远快于远端阻塞耗时返回
	trigPayload, _ := json.Marshal(model.ManagementUpdateTriggerRequest{Mode: model.UpdateTriggerModeCheckOnly, Force: true})
	start := time.Now()
	resp, err := m.management(context.Background(), round, model.ManagementRequest{
		Action: model.ManagementUpdateTrigger,
		Data:   trigPayload,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("update_trigger 失败: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("update_trigger 必须非阻塞返回，实际耗时 %v", elapsed)
	}
	st := decodeUpdateStatus(t, resp)
	if st.State.Status != string(update.StatusChecking) {
		t.Fatalf("异步触发后应立即报告 checking 状态，实际 %s", st.State.Status)
	}
	close(blockCh)

	// 2. settings_set 仅改 theme 时保持原 doc.Update == nil（Carbon R2-[P2-3]）
	themeDark := "dark"
	rawTheme, _ := json.Marshal(model.ManagementSettingsUpdateRequest{Theme: &themeDark})
	if _, err := m.updateSettings(context.Background(), rawTheme); err != nil {
		t.Fatalf("更新 theme 失败: %v", err)
	}
	if m.settingsSnapshot.Document.Update != nil {
		t.Fatalf("未传 update 补丁时 doc.Update 必须保持 nil，实际 %+v", m.settingsSnapshot.Document.Update)
	}

	// 3. settings_set 显式修改 update 补丁落盘并热重载 updateManager
	autoFalse := false
	days15 := 15
	rawUpd, _ := json.Marshal(model.ManagementSettingsUpdateRequest{
		Update: &model.ManagementUpdateSettingsPatch{AutoCheck: &autoFalse, CheckIntervalDays: &days15},
	})
	if _, err := m.updateSettings(context.Background(), rawUpd); err != nil {
		t.Fatalf("更新 update 设置失败: %v", err)
	}
	gotCfg := updMgr.CurrentSettings()
	if gotCfg.AutoCheck || gotCfg.CheckIntervalDays != 15 {
		t.Fatalf("updateManager 未热重载新策略: %+v", gotCfg)
	}

	// 4. HistoryUndo 后热联动 reloadUpdateManagerFromSettings 恢复旧配置
	m.settingsSnapshot.Document.Update = nil // 模拟回退后文档恢复默认 update=nil
	m.reloadUpdateManagerFromSettings()
	restoredCfg := updMgr.CurrentSettings()
	if !restoredCfg.AutoCheck || restoredCfg.CheckIntervalDays != 1 {
		t.Fatalf("历史回退后 updateManager 未热恢复默认策略: %+v", restoredCfg)
	}
}

func TestStopUpdateManager_CancelsHalfStageAndPreservesVerifiedStagedReady(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")
	installDir := filepath.Join(root, "install")
	if err := os.MkdirAll(installDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 预先落盘一份校验完好的旧版 staged-ready.json 及其暂存目录
	readyDir := filepath.Join(installDir, update.StageDirPrefix+"v26.01.02-ready001")
	if err := os.MkdirAll(readyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := update.StagedReadyMeta{
		SchemaVersion: update.StateSchemaVersion,
		Version:       "v26.01.02",
		Topology:      update.TopologyCoreOnly,
		InstallDir:    installDir,
		StagedDir:     readyDir,
		AssetNames:    []string{"displaykvm-v26.01.02-linux-amd64.tar.gz"},
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	rawMeta, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(readyDir, update.StagedReadyFileName), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(update.StagedReadyPath(stateDir), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	// 构造真实 Ed25519 签名清单使 stageFunc 进入阻塞状态并创建未完成半成品目录
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var pub32 [32]byte
	copy(pub32[:], pub)
	assetNames, err := update.TargetAssets(update.TopologyCoreOnly, runtime.GOOS, runtime.GOARCH, "v99.0.0")
	if err != nil {
		t.Fatal(err)
	}
	manifestObj := update.ReleaseManifest{
		SchemaVersion:     1,
		Repo:              "orzlees/display-kvm",
		Version:           "v99.0.0",
		Commit:            strings.Repeat("b", 40),
		PublishedAt:       "2026-02-01T10:00:00Z",
		MinUpdaterVersion: "0.0.0",
		Assets:            []update.ManifestAsset{{Name: assetNames[0], Size: 123, SHA256: strings.Repeat("a", 64)}},
	}
	rawManifest, _ := json.Marshal(manifestObj)
	sigPayload := append([]byte(update.ManifestDomainPrefix), rawManifest...)
	sig := ed25519.Sign(priv, sigPayload)
	rawSig, _ := json.Marshal(update.ReleaseManifestSignature{
		SchemaVersion: 1,
		KeyID:         "test-key",
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sig),
	})

	stageStarted := make(chan string, 1)
	isDev := false
	updMgr, err := update.NewManager(update.ManagerOptions{
		Client: &stubDaemonReleaseFetcher{
			checkFn: func(context.Context, update.CheckRequest) (update.CheckResult, error) {
				return update.CheckResult{
					Release: &update.ReleaseInfo{
						ID:      1,
						TagName: "v99.0.0",
						HTMLURL: "https://github.com/orzlees/display-kvm/releases/tag/v99.0.0",
						Assets: []update.ReleaseAsset{
							{Name: update.ReleaseManifestAssetName, BrowserDownloadURL: "https://example.invalid/manifest"},
							{Name: update.ReleaseManifestSigAssetName, BrowserDownloadURL: "https://example.invalid/sig"},
						},
					},
				}, nil
			},
			smallFn: func(_ context.Context, rawURL string, _ int64) ([]byte, error) {
				if rawURL == "https://example.invalid/manifest" {
					return rawManifest, nil
				}
				return rawSig, nil
			},
		},
		StateDir:       stateDir,
		InstallDir:     installDir,
		CurrentVersion: "v26.01.01",
		IsDevBuild:     &isDev,
		TrustedKeys:    map[string][32]byte{"test-key": pub32},
		Role:           update.RoleDaemon,
		StageFunc: func(ctx context.Context, req update.StageRequest) (update.StageResult, error) {
			halfDir := filepath.Join(installDir, update.StageDirPrefix+"v99.0.0-halfbaked")
			_ = os.MkdirAll(halfDir, 0o700)
			stageStarted <- halfDir
			<-ctx.Done()
			return update.StageResult{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	m := newRuntimeManager(options{}, nil, nil, nil)
	m.startUpdateManager(context.Background(), updMgr)

	m.updateMu.Lock()
	m.enqueueUpdateTriggerLocked(update.TriggerRequest{Mode: update.TriggerModeStageInstall, Force: true})
	m.updateMu.Unlock()

	var halfDir string
	select {
	case halfDir = <-stageStarted:
	case <-time.After(5 * time.Second):
		m.stopUpdateManager()
		t.Fatalf("等待 stageFunc 启动超时，当前快照=%+v", updMgr.Snapshot())
	}
	stopStart := time.Now()
	m.stopUpdateManager()
	if elapsed := time.Since(stopStart); elapsed > 3*time.Second {
		t.Fatalf("stopUpdateManager 超出 3s 预算: %v", elapsed)
	}
	if _, err := os.Stat(halfDir); !os.IsNotExist(err) {
		t.Fatalf("停机后未完成半成品目录应被清扫: %s", halfDir)
	}
	if _, err := os.Stat(readyDir); err != nil {
		t.Fatalf("停机不得删除已就绪暂存目录: %v", err)
	}
	if _, err := os.Stat(update.StagedReadyPath(stateDir)); err != nil {
		t.Fatalf("停机不得删除已就绪 staged-ready.json: %v", err)
	}
}

func TestHistoryRollback_RealApplyCommitHotReloadsUpdateManager(t *testing.T) {
	m, cfg, _, root, _ := managementFixture(t)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	histStore, err := settings.NewHistoryStore(settings.HistoryStoreOptions{ConfigDir: filepath.Join(realRoot, "history")})
	if err != nil {
		t.Fatal(err)
	}
	m.historyStore = histStore

	initDoc := m.settingsSnapshot.Document
	initDoc.Configuration = cfg
	targetDoc := initDoc
	targetDoc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: true, AutoInstall: false, IncludePrerelease: true, CheckIntervalDays: 7})

	currentDoc := initDoc
	currentDoc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: false, AutoInstall: true, IncludePrerelease: false, CheckIntervalDays: 15})
	managementSetDocument(t, m, currentDoc)

	entry, recorded, err := histStore.Record(context.Background(), m.settingsSnapshot.Path, targetDoc, currentDoc, "update", 10)
	if err != nil || !recorded || entry == nil {
		t.Fatalf("预置历史快照失败: entry=%+v recorded=%v err=%v", entry, recorded, err)
	}

	updMgr, err := update.NewManager(update.ManagerOptions{
		Client:          &stubDaemonReleaseFetcher{},
		StateDir:        filepath.Join(realRoot, "update"),
		InstallDir:      realRoot,
		Role:            update.RoleDaemon,
		InitialSettings: currentDoc.EffectiveUpdateSettings(),
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	m.startUpdateManager(runCtx, updMgr)
	runDone := make(chan error, 1)
	go func() { runDone <- m.run(runCtx, currentDoc.Configuration, currentDoc.Rules) }()
	t.Cleanup(func() {
		cancelRun()
		select {
		case <-runDone:
		case <-time.After(5 * time.Second):
			t.Error("runtimeManager 未在超时内退出")
		}
	})

	var conn *client.Client
	managementWait(t, func() bool {
		var cErr error
		conn, cErr = client.Connect(root)
		if cErr != nil {
			return false
		}
		resp, mErr := conn.Management(context.Background(), model.ManagementRequest{Action: model.ManagementSnapshotAction})
		return mErr == nil && resp.Snapshot != nil
	})

	// 通过真实 IPC 发起 history_undo，经 applyCommit -> finalizeHistoryRollback -> reloadUpdateManagerFromSettings
	undoResp, err := conn.Management(context.Background(), model.ManagementRequest{Action: model.ManagementHistoryUndo})
	if err != nil || undoResp.Commit == nil {
		t.Fatalf("history_undo 受理失败: resp=%+v err=%v", undoResp, err)
	}
	commitID := undoResp.Commit.ID
	managementWait(t, func() bool {
		stResp, sErr := conn.Management(context.Background(), model.ManagementRequest{
			Action:   model.ManagementCommitStatus,
			CommitID: commitID,
		})
		return sErr == nil && stResp.Commit != nil && stResp.Commit.Phase == model.CommitApplied
	})

	want := targetDoc.EffectiveUpdateSettings()
	if got := updMgr.CurrentSettings(); got != want {
		t.Fatalf("真实 applyCommit 历史回退后 updateManager 未热重载目标配置: got=%+v want=%+v", got, want)
	}
}

func TestManagementUpdateTrigger_CoalescesSlotAndUpgradesStageAndForce(t *testing.T) {
	m, _, _, _, _ := managementFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var callMu []update.CheckRequest
	callCount := 0
	stageCalled := 0
	fetcher := &stubDaemonReleaseFetcher{
		checkFn: func(ctx context.Context, req update.CheckRequest) (update.CheckResult, error) {
			callCount++
			callMu = append(callMu, req)
			if callCount == 1 {
				close(firstEntered)
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return update.CheckResult{}, ctx.Err()
				}
			}
			return update.CheckResult{NoFormalRelease: true}, nil
		},
	}
	updMgr, err := update.NewManager(update.ManagerOptions{
		Client:          fetcher,
		StateDir:        stateDir,
		InstallDir:      root,
		Role:            update.RoleDaemon,
		InitialSettings: settings.DefaultUpdateSettings(),
		StageFunc: func(context.Context, update.StageRequest) (update.StageResult, error) {
			stageCalled++
			return update.StageResult{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.startUpdateManager(context.Background(), updMgr)
	defer m.stopUpdateManager()

	round := &runtimeRound{generation: "run-upd-coalesce", life: context.Background()}
	m.current = round

	trigger := func(mode string, force bool) model.ManagementUpdateStatusData {
		t.Helper()
		payload, _ := json.Marshal(model.ManagementUpdateTriggerRequest{Mode: mode, Force: force})
		resp, err := m.management(context.Background(), round, model.ManagementRequest{
			Action: model.ManagementUpdateTrigger,
			Data:   payload,
		})
		if err != nil {
			t.Fatalf("update_trigger(%s, force=%v) 失败: %v", mode, force, err)
		}
		return decodeUpdateStatus(t, resp)
	}

	// 1. 首次 check_only 进入执行并阻塞
	st1 := trigger(model.UpdateTriggerModeCheckOnly, false)
	if st1.TriggerSeq != 1 || st1.SettingsPath != m.settingsSnapshot.Path {
		t.Fatalf("首次触发序号或配置路径不符: seq=%d path=%q want=%q", st1.TriggerSeq, st1.SettingsPath, m.settingsSnapshot.Path)
	}
	select {
	case <-firstEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("等待首次检查进入阻塞超时")
	}

	// 2. 在途期间连续压入 check_only(false) -> stage_install(true) -> check_only(false)
	// 待执行槽必须无损升级为 stage_install + Force=true，且后续 check_only(false) 不得降级。
	st2 := trigger(model.UpdateTriggerModeCheckOnly, false)
	st3 := trigger(model.UpdateTriggerModeStageInstall, true)
	st4 := trigger(model.UpdateTriggerModeCheckOnly, false)
	if st2.TriggerSeq != 2 || st3.TriggerSeq != 3 || st4.TriggerSeq != 4 {
		t.Fatalf("触发序号应单调递增 2/3/4，实际 %d/%d/%d", st2.TriggerSeq, st3.TriggerSeq, st4.TriggerSeq)
	}

	m.updateMu.Lock()
	pending := m.updatePendingTrigger
	m.updateMu.Unlock()
	if pending == nil || pending.Mode != update.TriggerModeStageInstall || !pending.Force {
		t.Fatalf("待执行槽未正确合并升级为 stage_install + Force=true: %+v", pending)
	}

	close(releaseFirst)

	managementWait(t, func() bool {
		resp, err := m.management(context.Background(), round, model.ManagementRequest{Action: model.ManagementUpdateGet})
		if err != nil {
			return false
		}
		got := decodeUpdateStatus(t, resp)
		return got.CompletedTriggerSeq >= 4 && got.State.Status == string(update.StatusUpToDate)
	})

	if callCount != 2 {
		t.Fatalf("合并后应精确执行 2 轮（首轮 + 合并后的升级轮），实际 %d 轮", callCount)
	}
	_ = stageCalled
}

func TestManagementUpdateTrigger_ReportsLockBusyAndClearsOnNextSuccess(t *testing.T) {
	m, _, _, _, _ := managementFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(root, "update")
	updMgr, err := update.NewManager(update.ManagerOptions{
		Client:          &stubDaemonReleaseFetcher{},
		StateDir:        stateDir,
		InstallDir:      root,
		Role:            update.RoleDaemon,
		InitialSettings: settings.DefaultUpdateSettings(),
		LockTimeout:     40 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	m.startUpdateManager(context.Background(), updMgr)
	defer m.stopUpdateManager()

	round := &runtimeRound{generation: "run-upd-lockbusy", life: context.Background()}
	m.current = round

	// 外部持锁 -> 触发必须推进 CompletedTriggerSeq 并透传 lock_busy 错误，而非吞错。
	lock, err := update.TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	payload, _ := json.Marshal(model.ManagementUpdateTriggerRequest{Mode: model.UpdateTriggerModeCheckOnly, Force: true})
	resp, err := m.management(context.Background(), round, model.ManagementRequest{
		Action: model.ManagementUpdateTrigger,
		Data:   payload,
	})
	if err != nil {
		_ = lock.Release()
		t.Fatalf("update_trigger 失败: %v", err)
	}
	seq1 := decodeUpdateStatus(t, resp).TriggerSeq

	var afterBusy model.ManagementUpdateStatusData
	managementWait(t, func() bool {
		r, err := m.management(context.Background(), round, model.ManagementRequest{Action: model.ManagementUpdateGet})
		if err != nil {
			return false
		}
		afterBusy = decodeUpdateStatus(t, r)
		return afterBusy.CompletedTriggerSeq >= seq1
	})
	if afterBusy.LastTriggerErrorCode != "lock_busy" || afterBusy.LastTriggerError == "" {
		_ = lock.Release()
		t.Fatalf("锁忙失败必须通过 LastTriggerErrorCode/LastTriggerError 透传: %+v", afterBusy)
	}

	// 释放锁后再次触发 -> 成功后清除上次触发错误。
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	resp2, err := m.management(context.Background(), round, model.ManagementRequest{
		Action: model.ManagementUpdateTrigger,
		Data:   payload,
	})
	if err != nil {
		t.Fatalf("第二次 update_trigger 失败: %v", err)
	}
	seq2 := decodeUpdateStatus(t, resp2).TriggerSeq
	var afterOK model.ManagementUpdateStatusData
	managementWait(t, func() bool {
		r, err := m.management(context.Background(), round, model.ManagementRequest{Action: model.ManagementUpdateGet})
		if err != nil {
			return false
		}
		afterOK = decodeUpdateStatus(t, r)
		return afterOK.CompletedTriggerSeq >= seq2
	})
	if afterOK.LastTriggerErrorCode != "" || afterOK.LastTriggerError != "" {
		t.Fatalf("后续成功触发应清空上次触发错误: %+v", afterOK)
	}
}
