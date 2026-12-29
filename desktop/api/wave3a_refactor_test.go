package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/orzlee/displayKvm/desktop/views/startup"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

type probeReadBackend struct {
	readDocFn func(ctx context.Context, path string) (settings.Snapshot, error)
}

func (b *probeReadBackend) Read(context.Context) (startup.State, error) {
	return startup.State{ConfigKnown: true}, nil
}

func (b *probeReadBackend) Save(context.Context, startup.SaveRequest) (startup.SaveResult, error) {
	return startup.SaveResult{}, nil
}

func (b *probeReadBackend) ReadDocument(ctx context.Context, path string) (settings.Snapshot, error) {
	if b.readDocFn != nil {
		return b.readDocFn(ctx, path)
	}
	return settings.Snapshot{}, errors.New("unexpected ReadDocument")
}

func (b *probeReadBackend) SaveDocument(context.Context, string, settings.Document, settings.Revision) (settings.SaveResult, error) {
	return settings.SaveResult{}, nil
}

func TestSettingsModulePrepareLocalWriteRefreshLockFree(t *testing.T) {
	t.Parallel()

	diskDoc := settings.NewDocument()
	diskDoc.Desktop.Theme = "dark"
	diskDoc.Desktop.Language = "en"

	readCount := 0
	var mod *settingsModule
	backend := &probeReadBackend{
		readDocFn: func(_ context.Context, path string) (settings.Snapshot, error) {
			readCount++
			// 断言 ReadDocument 期间未持有 settingsModule.mu（无锁 IO 红线）。
			if !mod.mu.TryLock() {
				t.Fatal("ReadDocument 执行期间持有 settingsModule.mu，违反无锁 IO 红线")
			}
			mod.mu.Unlock()
			return settings.Snapshot{
				Path:     path,
				Revision: "disk-rev-2",
				Document: diskDoc,
			}, nil
		},
	}
	mod = newSettingsModule(nil, backend, nil)
	mod.loaded = true
	mod.revision = 7
	mod.path = "/tmp/settings.json"
	mod.unsavedDocument = false
	mod.documentRevision = "disk-rev-1"

	expRev := uint64(7)
	snap, err := mod.prepareLocalWrite(context.Background(), localWriteOptions{
		expectedRevision: &expRev,
		checkUncertain:   true,
		checkFileUnknown: true,
	})
	if err != nil {
		t.Fatalf("prepareLocalWrite 意外失败: %v", err)
	}
	if readCount != 1 {
		t.Fatalf("期望 ReadDocument 调用 1 次，实际 %d", readCount)
	}
	if snap.documentRevision != "disk-rev-2" || snap.document.Desktop.Theme != "dark" {
		t.Fatalf("期望刷新到最新磁盘基线，实际 rev=%q theme=%q", snap.documentRevision, snap.document.Desktop.Theme)
	}
	if mod.revision != 7 {
		t.Fatalf("refreshWriteBaseline 不得递增 m.revision，期望 7 实际 %d", mod.revision)
	}
}

func TestSettingsModulePrepareLocalWritePreconditions(t *testing.T) {
	t.Parallel()

	called := false
	backend := &probeReadBackend{
		readDocFn: func(context.Context, string) (settings.Snapshot, error) {
			called = true
			return settings.Snapshot{}, nil
		},
	}
	mod := newSettingsModule(nil, backend, nil)
	mod.loaded = true
	mod.revision = 3
	mod.path = "/tmp/settings.json"
	mod.unsavedDocument = false
	mod.uncertain = true
	mod.fileUnknown = "/tmp/settings.json"

	wrongRev := uint64(2)
	_, err := mod.prepareLocalWrite(context.Background(), localWriteOptions{
		expectedRevision: &wrongRev,
		revisionErrMsg:   "自定义版本错",
		skipRefresh:      true,
	})
	var ae *apiError
	if !errors.As(err, &ae) || ae.status != http.StatusConflict || ae.field != "revision" || ae.message != "自定义版本错" {
		t.Fatalf("期望 409 revision 冲突，实际 %v", err)
	}
	if called {
		t.Fatal("skipRefresh=true 时不应调用 ReadDocument")
	}

	rightRev := uint64(3)
	if _, err := mod.prepareLocalWrite(context.Background(), localWriteOptions{
		expectedRevision: &rightRev,
		checkUncertain:   true,
		skipRefresh:      true,
	}); !errors.As(err, &ae) || ae.status != http.StatusConflict {
		t.Fatalf("期望 uncertain 触发 409，实际 %v", err)
	}

	mod.uncertain = false
	// checkFileUnknown=false 时允许放行（用于坏文件态下关闭开机自启逃生路径）。
	snap, err := mod.prepareLocalWrite(context.Background(), localWriteOptions{
		expectedRevision: &rightRev,
		checkUncertain:   true,
		checkFileUnknown: false,
		skipRefresh:      true,
	})
	if err != nil || snap.fileUnknown != "/tmp/settings.json" {
		t.Fatalf("checkFileUnknown=false 应放行并透传 fileUnknown，实际 snap=%+v err=%v", snap, err)
	}

	if _, err := mod.prepareLocalWrite(context.Background(), localWriteOptions{
		expectedRevision: &rightRev,
		checkFileUnknown: true,
		fileUnknownMsg:   "未知写拦停",
		skipRefresh:      true,
	}); !errors.As(err, &ae) || ae.status != http.StatusConflict || ae.message != "未知写拦停" {
		t.Fatalf("期望 checkFileUnknown=true 返回 409，实际 %v", err)
	}
}

func TestDiffSettingsPatchLockedPreservesRuntimeAndHotkeys(t *testing.T) {
	t.Parallel()

	mod := newSettingsModule(nil, nil, nil)
	mod.document.Desktop.Language = "en"
	mod.document.Desktop.Theme = "light"
	mod.document.Runtime.ToolPath = "/usr/local/bin/m1ddc"
	mod.document.Desktop.Hotkeys = []settings.HotkeyBinding{{ID: "hk-1", Accelerator: "Ctrl+Alt+1"}}

	sameLang := "en"
	noop := mod.diffSettingsPatchLocked(settingsPutRequest{Language: &sameLang})
	if noop.docChanged || noop.prefChanged || noop.historyStepsChanged {
		t.Fatalf("未变化字段不应标记变更: %+v", noop)
	}

	newTheme := "dark"
	newSteps := 25
	diff := mod.diffSettingsPatchLocked(settingsPutRequest{
		Theme:           &newTheme,
		HistoryMaxSteps: &newSteps,
	})
	if !diff.docChanged || !diff.prefChanged || !diff.historyStepsChanged {
		t.Fatalf("期望同时标记偏好与历史步数变更: %+v", diff)
	}
	if diff.candidate.Runtime.ToolPath != "/usr/local/bin/m1ddc" || len(diff.candidate.Desktop.Hotkeys) != 1 {
		t.Fatalf("普通设置补丁不得改动 Runtime 或 Hotkeys: %+v", diff.candidate)
	}
}

func TestApplyRuntimePatchAndValidateLogOpenDirPath(t *testing.T) {
	t.Parallel()

	base := settings.NewDocument()
	base.Runtime.ToolPath = "/existing/tool"
	base.Runtime.BusctlPath = "/usr/bin/busctl"

	tool := "  /opt/m1ddc  "
	cand, patch := applyRuntimePatch(base, runtimePutRequest{ToolPath: &tool})
	if patch.empty() || cand.Runtime.ToolPath != "/opt/m1ddc" || cand.Runtime.BusctlPath != "/usr/bin/busctl" {
		t.Fatalf("局部更新应保留未提交字段并裁剪空格: cand=%+v patch=%+v", cand.Runtime, patch)
	}

	_, emptyPatch := applyRuntimePatch(base, runtimePutRequest{})
	if !emptyPatch.empty() {
		t.Fatal("空请求应返回 empty patch")
	}

	invalidPaths := []string{
		"",
		"relative/logs",
		`\\server\share\logs`,
		"//server/share/logs",
		`\/server/share`,
		`/\server/share`,
		"/tmp/bad\x00dir",
		"/tmp/bad\ndir",
	}
	for _, p := range invalidPaths {
		if _, err := validateLogOpenDirPath(p); err == nil {
			t.Fatalf("路径 %q 应被拒绝", p)
		}
	}
	absDir := filepath.Join(t.TempDir(), "logs")
	got, err := validateLogOpenDirPath(absDir)
	if err != nil || got != filepath.Clean(absDir) {
		t.Fatalf("合法绝对路径应通过校验: got=%q err=%v", got, err)
	}
}

func TestNormalizeAndValidateBatchBindItems(t *testing.T) {
	t.Parallel()

	if _, err := normalizeAndValidateBatchBindItems(nil); err == nil {
		t.Fatal("空批量绑定列表应被拒绝")
	}
	tooMany := make([]displayBatchBindItem, 65)
	if _, err := normalizeAndValidateBatchBindItems(tooMany); err == nil {
		t.Fatal("超过 64 条批量绑定应被拒绝")
	}
	if _, err := normalizeAndValidateBatchBindItems([]displayBatchBindItem{
		{DisplayID: "disp-1", BackendID: "b1", Name: strings.Repeat("a", 257)},
	}); err == nil {
		t.Fatal("超长显示器名称应被拒绝")
	}
	if _, err := normalizeAndValidateBatchBindItems([]displayBatchBindItem{
		{DisplayID: "disp-1", BackendID: "b1"},
		{DisplayID: "disp-1", BackendID: "b2"},
	}); err == nil {
		t.Fatal("重复 display_id 应被拒绝")
	}
	if _, err := normalizeAndValidateBatchBindItems([]displayBatchBindItem{
		{DisplayID: "disp-1", BackendID: "b1"},
		{DisplayID: "disp-2", BackendID: "b1"},
	}); err == nil {
		t.Fatal("重复 backend_id 应被拒绝")
	}

	items := []displayBatchBindItem{
		{DisplayID: model.DisplayID("disp-1"), BackendID: "  dev-a  ", Name: "  Main  "},
	}
	reqIDs, err := normalizeAndValidateBatchBindItems(items)
	if err != nil {
		t.Fatalf("合法批量绑定意外失败: %v", err)
	}
	if len(reqIDs) != 1 || reqIDs[0] != "dev-a" || items[0].Name != "Main" {
		t.Fatalf("应原位裁剪空白并返回 requiredIDs: reqIDs=%v items=%+v", reqIDs, items)
	}
}

func runRuntimePutOnlineConflictCase(t *testing.T, mutateDuringHistoryList func(m *settingsModule)) {
	t.Helper()
	activePath := filepath.Join(t.TempDir(), "settings.json")
	var updateCalls atomic.Int32
	var srv *Server

	_, p := newPipelineTestService(t, func(_ context.Context, req model.ManagementRequest) (model.ManagementResponse, error) {
		switch req.Action {
		case model.ManagementHistoryList:
			// 模拟在锁外判定在线活动路径期间发生并发写推进 revision 或标记 fileUnknown。
			mutateDuringHistoryList(srv.settingsMod)
			raw, _ := json.Marshal(model.ManagementHistoryListResponse{SettingsPath: activePath})
			return model.ManagementResponse{Generation: "gen-rt-1", Data: raw}, nil
		case model.ManagementSettingsSet:
			updateCalls.Add(1)
			raw, _ := json.Marshal(model.ManagementSettingsUpdateResult{SettingsPath: activePath})
			return model.ManagementResponse{Generation: "gen-rt-1", Data: raw}, nil
		default:
			return model.ManagementResponse{Generation: "gen-rt-1"}, nil
		}
	})

	doc := settings.NewDocument()
	backend := &blockingStartupBackend{
		state: startup.State{
			ConfigPath:    activePath,
			ConfigKnown:   true,
			ProfileExists: true,
		},
		doc:    doc,
		docRev: "rev-rt-1",
	}
	var err error
	srv, err = NewServer(Options{Service: p.service, Settings: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	if err := srv.settingsMod.ensureLoaded(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv.settingsMod.mu.Lock()
	startRev := srv.settingsMod.revision
	srv.settingsMod.mu.Unlock()

	body := fmt.Sprintf(`{"revision":%d,"tool_path":"/usr/local/bin/m1ddc"}`, startRev)
	req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1/api/v1/settings/runtime", strings.NewReader(body))
	req.Header.Set(TokenHeader, srv.Token())
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("期望并发冲突返回 409 Conflict，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if got := updateCalls.Load(); got != 0 {
		t.Fatalf("并发冲突拦截后绝不应调用 UpdateSettings，实际调用 %d 次", got)
	}
}

func TestSettingsRuntimePutOnlineConcurrentConflict(t *testing.T) {
	t.Run("HistoryList期间revision推进返回409且不调UpdateSettings", func(t *testing.T) {
		runRuntimePutOnlineConflictCase(t, func(m *settingsModule) {
			m.mu.Lock()
			m.revision++
			m.mu.Unlock()
		})
	})
	t.Run("HistoryList期间fileUnknown置位返回409且不调UpdateSettings", func(t *testing.T) {
		runRuntimePutOnlineConflictCase(t, func(m *settingsModule) {
			m.mu.Lock()
			m.fileUnknown = "/tmp/unknown-settings.json"
			m.mu.Unlock()
		})
	})
}
