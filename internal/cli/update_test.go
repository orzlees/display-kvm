package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
	"github.com/orzlee/displayKvm/internal/update"
)

type stubReleaseFetcher struct {
	checkRes update.CheckResult
	checkErr error
	calls    int
}

func (s *stubReleaseFetcher) CheckLatestRelease(context.Context, update.CheckRequest) (update.CheckResult, error) {
	s.calls++
	return s.checkRes, s.checkErr
}

func (s *stubReleaseFetcher) FetchSmallAsset(context.Context, string, int64) ([]byte, error) {
	return nil, update.ErrAssetNotFound
}

func testRealDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(d); err == nil {
		d = resolved
	}
	return d
}

func newTestSettingsStore(t *testing.T, root string) func() (*settings.Store, error) {
	t.Helper()
	return func() (*settings.Store, error) {
		return settings.NewStore(settings.Options{
			Environment: func() (settings.Environment, error) {
				return settings.Environment{ConfigDir: root, UID: os.Getuid()}, nil
			},
		})
	}
}

func writeTestSettingsFile(t *testing.T, path string, doc settings.Document) {
	t.Helper()
	var buf bytes.Buffer
	if err := settings.Encode(&buf, doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVersionCommandJSONAndText(t *testing.T) {
	var stdout, stderr bytes.Buffer
	stateDir := filepath.Join(testRealDir(t), "update")
	code := Run(context.Background(), []string{"version", "--json"}, Options{
		Stdout:         &stdout,
		Stderr:         &stderr,
		UpdateStateDir: func() (string, error) { return stateDir, nil },
	})
	if code != ExitOK || stderr.Len() != 0 {
		t.Fatalf("version --json 失败: code=%d stderr=%q out=%q", code, stderr.String(), stdout.String())
	}
	env := decodeEnvelope(t, stdout.String())
	if string(env["command"]) != `"version"` || string(env["ok"]) != "true" {
		t.Fatalf("version 外壳异常: %s", stdout.String())
	}
	var data versionData
	if err := json.Unmarshal(env["data"], &data); err != nil {
		t.Fatal(err)
	}
	if data.Version != buildinfo.Version || data.UpdaterSchemaVersion != buildinfo.UpdaterSchemaVersion || data.GOOS == "" || data.GOARCH == "" || data.Topology == "" || data.TrustedKeyIDs == nil {
		t.Fatalf("version 字段不完整: %+v", data)
	}
}

func TestUpdateConfigReadUpdateAndValidation(t *testing.T) {
	root := testRealDir(t)
	stateDir := filepath.Join(root, "update")
	cfgPath := filepath.Join(root, "settings.json")
	writeTestSettingsFile(t, cfgPath, settings.NewDocument())

	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := Run(context.Background(), args, Options{
			Stdout:         &out,
			Stderr:         &errBuf,
			NewSettings:    newTestSettingsStore(t, root),
			UpdateStateDir: func() (string, error) { return stateDir, nil },
			SettingsPath:   func() string { return cfgPath },
		})
		return code, out.String(), errBuf.String()
	}

	// 1) 不传修改参数：只读打印当前默认配置，且不回写磁盘
	code, out, errText := runCLI("update", "config", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("update config 读取失败: code=%d err=%q out=%q", code, errText, out)
	}
	var readData updateConfigReadData
	if err := json.Unmarshal(decodeEnvelope(t, out)["data"], &readData); err != nil {
		t.Fatal(err)
	}
	if !readData.SettingsLoaded || readData.Customized || readData.Config != settings.DefaultUpdateSettings() {
		t.Fatalf("读取默认配置不符: %+v", readData)
	}

	// 2) 非法周期 2 天与非法布尔值 maybe 均返回 ExitUsage 且不改盘
	code, out, _ = runCLI("update", "config", "--interval-days", "2", "--json")
	if code != ExitUsage {
		t.Fatalf("非法周期应返回 ExitUsage，实际 code=%d out=%q", code, out)
	}
	beforeInvalid, _ := os.ReadFile(cfgPath)
	code, out, _ = runCLI("update", "config", "--auto-check", "maybe", "--json")
	if code != ExitUsage {
		t.Fatalf("非法布尔值 maybe 应返回 ExitUsage，实际 code=%d out=%q", code, out)
	}
	afterInvalid, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(beforeInvalid, afterInvalid) {
		t.Fatal("非法布尔参数不应改写磁盘文件")
	}

	// 3) 空格分隔传参（--auto-check false --auto-install true --interval-days 7）必须正确生效
	code, out, errText = runCLI("update", "config", "--auto-check", "false", "--auto-install", "true", "--interval-days", "7", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("空格传参 update config 失败: code=%d err=%q out=%q", code, errText, out)
	}
	rawSpace, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	loadedSpace, err := settings.Load(bytes.NewReader(rawSpace))
	wantSpace := settings.UpdateSettings{AutoCheck: false, AutoInstall: true, IncludePrerelease: false, CheckIntervalDays: 7}
	if err != nil || loadedSpace.Update == nil || *loadedSpace.Update != wantSpace {
		t.Fatalf("空格传参落盘不符: got=%+v want=%+v err=%v", loadedSpace.Update, wantSpace, err)
	}

	// 4) 等号传参（--auto-check=false 等）原子落盘后重读验证精确保留
	code, out, errText = runCLI("update", "config", "--auto-check=false", "--auto-install=false", "--include-prerelease=true", "--interval-days=15", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("update config 保存失败: code=%d err=%q out=%q", code, errText, out)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := settings.Load(bytes.NewReader(raw))
	if err != nil || loaded.Update == nil {
		t.Fatalf("重读已保存 settings.json 失败: doc=%+v err=%v", loaded, err)
	}
	want := settings.UpdateSettings{AutoCheck: false, AutoInstall: false, IncludePrerelease: true, CheckIntervalDays: 15}
	if *loaded.Update != want {
		t.Fatalf("落盘 update 配置不符: got=%+v want=%+v", *loaded.Update, want)
	}
}

func TestClassifyUpdateError_LockBusyMapsToRetryableTimeout(t *testing.T) {
	err := classifyUpdateError(update.ErrLockBusy)
	var mErr *model.Error
	if !strings.Contains(err.Error(), update.ErrLockBusy.Error()) {
		t.Fatalf("错误消息丢失原意: %v", err)
	}
	if got := model.CodeOf(err); got != model.CodeTimeout {
		t.Fatalf("ErrLockBusy 应映射为 CodeTimeout，实际 %s", got)
	}
	if code := exitCode(err); code != ExitTimeout {
		t.Fatalf("ErrLockBusy 退出码应为 ExitTimeout(%d)，实际 %d", ExitTimeout, code)
	}
	if ok := func() bool {
		if e, ok := err.(*model.Error); ok {
			mErr = e
			return e.Retryable
		}
		return false
	}(); !ok || mErr == nil {
		t.Fatalf("ErrLockBusy 必须标记 Retryable=true: %+v", err)
	}
}

func TestUpdateStatusAndCheckOffline(t *testing.T) {
	root := testRealDir(t)
	stateDir := filepath.Join(root, "update")
	cfgPath := filepath.Join(root, "settings.json")
	writeTestSettingsFile(t, cfgPath, settings.NewDocument())

	fetcher := &stubReleaseFetcher{
		checkRes: update.CheckResult{
			ETag: `"etag-cli"`,
			Release: &update.ReleaseInfo{
				ID:          1,
				TagName:     "v99.0.0",
				PublishedAt: "2026-12-29T00:00:00Z",
				HTMLURL:     "https://github.com/orzlees/display-kvm/releases/tag/v99.0.0",
				Body:        "CLI check test",
			},
		},
	}

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"update", "check", "--json"}, Options{
		Stdout:          &out,
		Stderr:          &errBuf,
		NewSettings:     newTestSettingsStore(t, root),
		UpdateStateDir:  func() (string, error) { return stateDir, nil },
		SettingsPath:    func() string { return cfgPath },
		NewUpdateClient: func() (update.ReleaseFetcher, error) { return fetcher, nil },
		Now:             func() time.Time { return fixedTime },
	})
	if code != ExitOK || fetcher.calls != 1 {
		t.Fatalf("update check 失败: code=%d calls=%d out=%q err=%q", code, fetcher.calls, out.String(), errBuf.String())
	}
	var checked update.State
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &checked); err != nil {
		t.Fatal(err)
	}
	if checked.TargetVersion != "v99.0.0" || (checked.Status != update.StatusAvailableManualOnly && checked.Status != update.StatusAvailable) {
		t.Fatalf("update check 状态不符: %+v", checked)
	}

	// update status 应读回刚刚落盘的状态快照与配置
	out.Reset()
	errBuf.Reset()
	code = Run(context.Background(), []string{"update", "status", "--json"}, Options{
		Stdout:         &out,
		Stderr:         &errBuf,
		NewSettings:    newTestSettingsStore(t, root),
		UpdateStateDir: func() (string, error) { return stateDir, nil },
		SettingsPath:   func() string { return cfgPath },
	})
	if code != ExitOK {
		t.Fatalf("update status 失败: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	var statusResp updateStatusData
	if err := json.Unmarshal(decodeEnvelope(t, out.String())["data"], &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.State.TargetVersion != "v99.0.0" || !statusResp.SettingsLoaded {
		t.Fatalf("update status 内容不符: %+v", statusResp)
	}
}

func TestPassiveUpdateNotice_LockFreeStderrOnlyAndSuppressions(t *testing.T) {
	origVer := buildinfo.Version
	buildinfo.Version = "v26.01.01"
	t.Cleanup(func() { buildinfo.Version = origVer })

	root := testRealDir(t)
	stateDir := filepath.Join(root, "update")
	if err := update.WriteStateAtomic(stateDir, update.State{
		SchemaVersion: update.StateSchemaVersion,
		Status:        update.StatusAvailable,
		TargetVersion: "v26.02.01",
	}); err != nil {
		t.Fatal(err)
	}

	// 即使其他进程正持有 update.lock，被动提示必须无锁读取成功！
	lock, err := update.TryAcquireLock(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	f := &fakeClient{cfg: fixtureConfig()}
	runWithNotice := func(args ...string) (int, string, string, time.Duration) {
		var out, errBuf bytes.Buffer
		start := time.Now()
		code := Run(context.Background(), args, Options{
			Stdout:         &out,
			Stderr:         &errBuf,
			Connect:        func(string) (Client, error) { return f, nil },
			UpdateStateDir: func() (string, error) { return stateDir, nil },
			Now:            func() time.Time { return fixedTime },
		})
		return code, out.String(), errBuf.String(), time.Since(start)
	}

	// 1) 普通非 JSON 命令：仅 Stderr 输出单行中文提示，Stdout 不受污染，退出码为 ExitOK
	t.Setenv(EnvNoUpdateNotice, "")
	code, out, errText, elapsed := runWithNotice("list")
	if code != ExitOK {
		t.Fatalf("list 失败: code=%d err=%q", code, errText)
	}
	if strings.Contains(out, "v26.02.01") || strings.Contains(out, "提示：") {
		t.Fatalf("被动提示绝不能污染 Stdout: %q", out)
	}
	if !strings.Contains(errText, "v26.02.01") || strings.Count(strings.TrimSpace(errText), "\n") != 0 {
		t.Fatalf("Stderr 应输出单行中文更新提示，实际: %q", errText)
	}
	if elapsed > 50*time.Millisecond {
		t.Logf("注意：单次 CLI 含无锁被动提示耗时 %v", elapsed)
	}

	// 2) --json 必须完全静默（不输出任何提示到 Stdout 或 Stderr）
	code, out, errText, _ = runWithNotice("list", "--json")
	if code != ExitOK || errText != "" {
		t.Fatalf("--json 模式绝不能输出被动提示: code=%d stderr=%q", code, errText)
	}
	_ = decodeEnvelope(t, out)

	// 3) help / list --help / version / update status 均必须抑制被动提示
	for _, cmd := range [][]string{{"help"}, {"list", "--help"}, {"version"}, {"update", "status"}} {
		_, _, errText, _ = runWithNotice(cmd...)
		if strings.Contains(errText, "提示：") {
			t.Fatalf("命令 %v 应抑制被动提示，实际 stderr=%q", cmd, errText)
		}
	}

	// 4) DISPLAYKVM_NO_UPDATE_NOTICE=1 必须抑制被动提示
	t.Setenv(EnvNoUpdateNotice, "1")
	code, _, errText, _ = runWithNotice("list")
	if code != ExitOK || errText != "" {
		t.Fatalf("设置 %s=1 后应完全抑制被动提示，实际 stderr=%q", EnvNoUpdateNotice, errText)
	}

	// 5) 状态与版本边界矩阵：等于/低于当前版本与 up_to_date 抑制；staged_pending_restart 与 available_manual_only 正常单行提示
	t.Setenv(EnvNoUpdateNotice, "")
	for _, tc := range []struct {
		name       string
		status     update.UpdateStatus
		targetVer  string
		wantSubstr string
	}{
		{"同版本抑制", update.StatusAvailable, "v26.01.01", ""},
		{"旧版本抑制", update.StatusAvailable, "v26.00.99", ""},
		{"up_to_date抑制", update.StatusUpToDate, "v26.02.01", ""},
		{"staged_pending_restart提示", update.StatusStagedPendingRestart, "v26.02.01", "已就绪"},
		{"available_manual_only提示", update.StatusAvailableManualOnly, "v26.02.01", "需手动更新"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := update.WriteStateAtomic(stateDir, update.State{
				SchemaVersion: update.StateSchemaVersion,
				Status:        tc.status,
				TargetVersion: tc.targetVer,
			}); err != nil {
				t.Fatal(err)
			}
			code, out, errText, _ := runWithNotice("list")
			if code != ExitOK {
				t.Fatalf("list 失败: code=%d", code)
			}
			if strings.Contains(out, "提示：") {
				t.Fatalf("Stdout 不应含提示: %q", out)
			}
			if tc.wantSubstr == "" {
				if errText != "" {
					t.Fatalf("%s 应静默，实际 stderr=%q", tc.name, errText)
				}
			} else if !strings.Contains(errText, tc.wantSubstr) || strings.Count(strings.TrimSpace(errText), "\n") != 0 {
				t.Fatalf("%s 期望单行包含 %q，实际 stderr=%q", tc.name, tc.wantSubstr, errText)
			}
		})
	}
}
