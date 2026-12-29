package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

func marshalUpdateStatusResp(t *testing.T, data model.ManagementUpdateStatusData) model.ManagementResponse {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return model.ManagementResponse{Generation: "run-cli-ipc", Data: raw}
}

func TestVersionCommand_OnlineDaemonAndOfflineFallback(t *testing.T) {
	stateDir := testRealDir(t)
	f := &fakeClient{
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			if req.Action != model.ManagementUpdateGet {
				t.Fatalf("unexpected action: %s", req.Action)
			}
			return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
				DaemonVersion:        "v26.03.09",
				DaemonCommit:         "abcdef123456",
				UpdaterSchemaVersion: buildinfo.UpdaterSchemaVersion,
				Topology:             string(update.TopologyCoreOnly),
				TrustedKeyIDs:        []string{},
				Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1},
				State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusIdle)},
			}), nil
		},
	}

	// 1. 后台在线：附带 daemon_version 与 daemon_commit
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"version", "--json"}, Options{
		Stdout:         &out,
		Stderr:         &errBuf,
		Connect:        func(string) (Client, error) { return f, nil },
		UpdateStateDir: func() (string, error) { return stateDir, nil },
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("在线 version --json 失败: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
	var data versionData
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &data); err != nil {
		t.Fatal(err)
	}
	if data.DaemonVersion != "v26.03.09" || data.DaemonCommit != "abcdef123456" {
		t.Fatalf("在线 version 缺少 daemon_version/daemon_commit: %+v", data)
	}

	// 2. 后台离线：静默忽略，仍返回 ExitOK 且不填 daemon_version
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"version", "--json"}, Options{
		Stdout:         &out,
		Stderr:         &errBuf,
		Connect:        func(string) (Client, error) { return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil) },
		UpdateStateDir: func() (string, error) { return stateDir, nil },
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("离线 version --json 失败: code=%d stderr=%q", code, errBuf.String())
	}
	data = versionData{}
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &data); err != nil {
		t.Fatal(err)
	}
	if data.DaemonVersion != "" || data.Version == "" {
		t.Fatalf("离线 version 字段异常: %+v", data)
	}
}

func TestUpdateStatusAndConfig_OnlineIPC(t *testing.T) {
	root := testRealDir(t)
	cfgPath := root + "/settings.json"
	stateDir := root + "/update"

	var mu sync.Mutex
	curCfg := model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: true, CheckIntervalDays: 1}
	settingsSetCalls := 0
	f := &fakeClient{
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Action {
			case model.ManagementUpdateGet:
				return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.04.01",
					UpdaterSchemaVersion: 1,
					Topology:             string(update.TopologyLinuxMerged),
					TrustedKeyIDs:        []string{"prod-2026-01"},
					BusyForRestart:       true,
					BusyReason:           "active_trial",
					Config:               curCfg,
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: string(update.StatusAvailable), TargetVersion: "v26.05.00"},
				}), nil
			case model.ManagementSettingsSet:
				var sr model.ManagementSettingsUpdateRequest
				if err := model.DecodeJSON(req.Data, &sr); err != nil {
					t.Fatalf("解码 settings_set 失败: %v", err)
				}
				if sr.Update == nil {
					t.Fatal("settings_set 缺少 Update 补丁")
				}
				if sr.Update.AutoCheck != nil {
					curCfg.AutoCheck = *sr.Update.AutoCheck
				}
				if sr.Update.AutoInstall != nil {
					curCfg.AutoInstall = *sr.Update.AutoInstall
				}
				if sr.Update.CheckIntervalDays != nil {
					curCfg.CheckIntervalDays = *sr.Update.CheckIntervalDays
				}
				settingsSetCalls++
				raw, _ := json.Marshal(model.ManagementSettingsUpdateResult{HistoryMaxSteps: 10})
				return model.ManagementResponse{Generation: "run-cli-ipc", Data: raw}, nil
			default:
				t.Fatalf("未预期的管理动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), args, Options{
			Stdout:         &out,
			Stderr:         &errBuf,
			Connect:        func(string) (Client, error) { return f, nil },
			SettingsPath:   func() string { return cfgPath },
			UpdateStateDir: func() (string, error) { return stateDir, nil },
		})
		return code, out.String(), errBuf.String()
	}

	// 1. update status --json 在线走 ManagementUpdateGet
	code, out, errText := runCLI("update", "status", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("在线 update status 失败: code=%d err=%q out=%q", code, errText, out)
	}
	var stData updateStatusData
	if err := json.Unmarshal(decodeEnvelope(t, out)["data"], &stData); err != nil {
		t.Fatal(err)
	}
	if stData.Source != "daemon" || !stData.DaemonConnected || stData.DaemonVersion != "v26.04.01" || !stData.BusyForRestart || stData.BusyReason != "active_trial" {
		t.Fatalf("在线 update status 字段不符: %+v", stData)
	}

	// 2. update config 只读在线走 ManagementUpdateGet
	code, out, errText = runCLI("update", "config", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("在线 update config 读取失败: code=%d err=%q", code, errText)
	}
	var readData updateConfigReadData
	if err := json.Unmarshal(decodeEnvelope(t, out)["data"], &readData); err != nil {
		t.Fatal(err)
	}
	if readData.Source != "daemon" || !readData.Config.AutoCheck {
		t.Fatalf("在线 update config 读取字段不符: %+v", readData)
	}

	// 3. update config 写入在线走 ManagementSettingsSet
	code, out, errText = runCLI("update", "config", "--auto-check", "false", "--interval-days", "15", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("在线 update config 写入失败: code=%d err=%q out=%q", code, errText, out)
	}
	if settingsSetCalls != 1 {
		t.Fatalf("期望调用 settings_set 1 次，实际 %d", settingsSetCalls)
	}
	var saveData updateConfigSaveData
	if err := json.Unmarshal(decodeEnvelope(t, out)["data"], &saveData); err != nil {
		t.Fatal(err)
	}
	if saveData.Source != "daemon" || saveData.Saved == nil || !*saveData.Saved || saveData.Config.AutoCheck || saveData.Config.CheckIntervalDays != 15 {
		t.Fatalf("在线 update config 保存结果不符: %+v", saveData)
	}
}

func TestUpdateCheckAndInstall_OnlineAsyncPollingNeverRestarts(t *testing.T) {
	stateDir := testRealDir(t)

	var mu sync.Mutex
	pollCount := 0
	var lastMode string
	var sawShutdown bool
	modeTarget := update.StatusAvailable

	f := &fakeClient{
		managementFn: func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			switch req.Action {
			case model.ManagementActionShutdown:
				sawShutdown = true
				return model.ManagementResponse{Generation: "run-cli-ipc"}, nil
			case model.ManagementUpdateTrigger:
				var tr model.ManagementUpdateTriggerRequest
				if err := model.DecodeJSON(req.Data, &tr); err != nil {
					t.Fatal(err)
				}
				lastMode = tr.Mode
				pollCount = 0
				initStatus := string(update.StatusChecking)
				if tr.Mode == model.UpdateTriggerModeStageInstall {
					initStatus = string(update.StatusStaging)
				}
				return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.01.01",
					UpdaterSchemaVersion: 1,
					Topology:             string(update.TopologyCoreOnly),
					TrustedKeyIDs:        []string{"prod-2026-01"},
					Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: false, CheckIntervalDays: 1},
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: initStatus, TargetVersion: "v99.0.0"},
				}), nil
			case model.ManagementUpdateGet:
				pollCount++
				st := string(update.StatusChecking)
				if lastMode == model.UpdateTriggerModeStageInstall {
					st = string(update.StatusStaging)
				}
				if pollCount >= 2 {
					st = string(modeTarget)
				}
				return marshalUpdateStatusResp(t, model.ManagementUpdateStatusData{
					DaemonVersion:        "v26.01.01",
					UpdaterSchemaVersion: 1,
					Topology:             string(update.TopologyCoreOnly),
					TrustedKeyIDs:        []string{"prod-2026-01"},
					Config:               model.ManagementUpdateConfig{AutoCheck: true, AutoInstall: false, CheckIntervalDays: 1},
					State:                model.ManagementUpdateState{SchemaVersion: 1, Status: st, TargetVersion: "v99.0.0"},
				}), nil
			default:
				t.Fatalf("未预期动作: %s", req.Action)
				return model.ManagementResponse{}, nil
			}
		},
	}

	// 1. update check --force --json：checking -> 轮询 -> available
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update", "check", "--force", "--json"}, Options{
		Stdout:             &out,
		Stderr:             &errBuf,
		Connect:            func(string) (Client, error) { return f, nil },
		UpdateStateDir:     func() (string, error) { return stateDir, nil },
		UpdatePollInterval: 5 * time.Millisecond,
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("在线 update check 失败: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
	if lastMode != model.UpdateTriggerModeCheckOnly || pollCount < 2 {
		t.Fatalf("update check 轮询行为不符: mode=%q polls=%d", lastMode, pollCount)
	}
	var chkState update.State
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &chkState); err != nil {
		t.Fatal(err)
	}
	if chkState.Status != update.StatusAvailable || chkState.TargetVersion != "v99.0.0" {
		t.Fatalf("update check 终态不符: %+v", chkState)
	}

	// 2. update install --json：staging -> 轮询 -> staged_pending_restart，绝不触发 shutdown/重启
	mu.Lock()
	modeTarget = update.StatusStagedPendingRestart
	mu.Unlock()
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"update", "install", "--json"}, Options{
		Stdout:             &out,
		Stderr:             &errBuf,
		Connect:            func(string) (Client, error) { return f, nil },
		UpdateStateDir:     func() (string, error) { return stateDir, nil },
		UpdatePollInterval: 5 * time.Millisecond,
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("在线 update install 失败: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
	if lastMode != model.UpdateTriggerModeStageInstall || pollCount < 2 {
		t.Fatalf("update install 轮询行为不符: mode=%q polls=%d", lastMode, pollCount)
	}
	if sawShutdown {
		t.Fatal("CLI update install 严禁擅自触发后台 shutdown/重启")
	}
	var instData updateInstallData
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &instData); err != nil {
		t.Fatal(err)
	}
	if instData.Source != "daemon" || !instData.ReadyForRestart || instData.State.Status != update.StatusStagedPendingRestart || !strings.Contains(instData.Note, "不会自动重启") {
		t.Fatalf("在线 update install 输出不符: %+v", instData)
	}
}

type stubSignedFetcher struct {
	rel         *update.ReleaseInfo
	rawManifest []byte
	rawSig      []byte
}

func (s *stubSignedFetcher) CheckLatestRelease(context.Context, update.CheckRequest) (update.CheckResult, error) {
	return update.CheckResult{ETag: `"etag-cli-stage"`, Release: s.rel}, nil
}

func (s *stubSignedFetcher) FetchSmallAsset(_ context.Context, rawURL string, _ int64) ([]byte, error) {
	if strings.HasSuffix(rawURL, ".sig") {
		return s.rawSig, nil
	}
	return s.rawManifest, nil
}

func TestUpdateInstall_OfflineManualStageWithAutoInstallFalse(t *testing.T) {
	origVer, origExtra := buildinfo.Version, buildinfo.ExtraTrustedKeysJSON
	t.Cleanup(func() {
		buildinfo.Version = origVer
		buildinfo.ExtraTrustedKeysJSON = origExtra
	})

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyJSON, err := json.Marshal(map[string]string{"cli-test-2026": hex.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	buildinfo.Version = "v26.01.01"
	buildinfo.ExtraTrustedKeysJSON = string(keyJSON)

	assetNames, err := update.TargetAssets(update.TopologyCoreOnly, runtime.GOOS, runtime.GOARCH, "v99.0.0")
	if err != nil {
		t.Fatal(err)
	}
	manifest := update.ReleaseManifest{
		SchemaVersion:     buildinfo.UpdaterSchemaVersion,
		Repo:              buildinfo.ReleaseRepo,
		Version:           "v99.0.0",
		Commit:            strings.Repeat("c", 40),
		PublishedAt:       "2026-12-29T00:00:00Z",
		MinUpdaterVersion: "0.0.0",
		Assets:            []update.ManifestAsset{{Name: assetNames[0], Size: 2048, SHA256: strings.Repeat("d", 64)}},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sigBytes := ed25519.Sign(priv, append([]byte(update.ManifestDomainPrefix), rawManifest...))
	rawSig, err := json.Marshal(update.ReleaseManifestSignature{
		SchemaVersion: buildinfo.UpdaterSchemaVersion,
		KeyID:         "cli-test-2026",
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sigBytes),
	})
	if err != nil {
		t.Fatal(err)
	}

	fetcher := &stubSignedFetcher{
		rel: &update.ReleaseInfo{
			ID:      99,
			TagName: "v99.0.0",
			HTMLURL: "https://github.com/orzlees/display-kvm/releases/tag/v99.0.0",
			Assets: []update.ReleaseAsset{
				{Name: update.ReleaseManifestAssetName, BrowserDownloadURL: "https://github.com/dl/release-manifest.json"},
				{Name: update.ReleaseManifestSigAssetName, BrowserDownloadURL: "https://github.com/dl/release-manifest.json.sig"},
			},
		},
		rawManifest: rawManifest,
		rawSig:      rawSig,
	}

	root := testRealDir(t)
	stateDir := root + "/update"
	cfgPath := root + "/settings.json"
	doc := settings.NewDocument()
	// 显式关闭 auto_install=false，验证手动 `update install` 仍可在 8 门禁通过后主动暂存
	doc.SetUpdateSettings(settings.UpdateSettings{AutoCheck: true, AutoInstall: false, IncludePrerelease: false, CheckIntervalDays: 1})
	writeTestSettingsFile(t, cfgPath, doc)

	stageCalled := 0
	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update", "install", "--json"}, Options{
		Stdout:          &out,
		Stderr:          &errBuf,
		Connect:         func(string) (Client, error) { return nil, model.NewError(model.CodeDaemonUnavailable, "offline", nil) },
		NewSettings:     newTestSettingsStore(t, root),
		SettingsPath:    func() string { return cfgPath },
		UpdateStateDir:  func() (string, error) { return stateDir, nil },
		NewUpdateClient: func() (update.ReleaseFetcher, error) { return fetcher, nil },
		NewUpdateStage: func(update.ReleaseFetcher) func(context.Context, update.StageRequest) (update.StageResult, error) {
			return func(_ context.Context, req update.StageRequest) (update.StageResult, error) {
				stageCalled++
				return update.StageResult{StagedDir: root + "/staged-v99"}, nil
			}
		},
		Now: func() time.Time { return fixedTime },
	})
	if code != ExitOK || errBuf.Len() != 0 {
		t.Fatalf("离线 update install 失败: code=%d stderr=%q out=%q", code, errBuf.String(), out.String())
	}
	if stageCalled != 1 {
		t.Fatalf("auto_install=false 时手动 update install 应调用 StageFunc 1 次，实际 %d", stageCalled)
	}
	var instData updateInstallData
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &instData); err != nil {
		t.Fatal(err)
	}
	if instData.Source != "offline" || !instData.ReadyForRestart || instData.State.Status != update.StatusStagedPendingRestart || !strings.Contains(instData.Note, "不会自动重启") {
		t.Fatalf("离线 update install 输出不符: %+v", instData)
	}
}
