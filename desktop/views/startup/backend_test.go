package startup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/orzlee/displayKvm/internal/loginstart"
)

type fakeLoginManager struct {
	status       loginstart.Status
	statusErr    error
	profile      loginstart.ServiceProfile
	profileErr   error
	profileCalls int
	saveRes      loginstart.Result
	saveErr      error
	enableRes    loginstart.Result
	enableErr    error
	disableRes   loginstart.Result
	disableErr   error
}

func (f *fakeLoginManager) Profile(context.Context) (loginstart.ServiceProfile, error) {
	f.profileCalls++
	return f.profile, f.profileErr
}
func (f *fakeLoginManager) SaveProfile(context.Context, loginstart.ServiceProfile) (loginstart.Result, error) {
	return f.saveRes, f.saveErr
}
func (f *fakeLoginManager) Status(context.Context) (loginstart.Status, error) {
	return f.status, f.statusErr
}
func (f *fakeLoginManager) Enable(context.Context, loginstart.Target, string) (loginstart.Result, error) {
	return f.enableRes, f.enableErr
}
func (f *fakeLoginManager) Disable(context.Context, loginstart.Target) (loginstart.Result, error) {
	return f.disableRes, f.disableErr
}

type startupLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []slog.Record
}

func (h *startupLogHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.min }
func (h *startupLogHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, rec.Clone())
	h.mu.Unlock()
	return nil
}
func (h *startupLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *startupLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *startupLogHandler) snapshot() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]slog.Record, len(h.records))
	copy(out, h.records)
	return out
}

// TestStartupBackendStructuredLoggingLevels 验证开机自启后端的日志分级：
// 正常读取与成功启用在默认 warn 级别下零噪音；读取异常、版本冲突与启用失败记录结构化 slog.Warn。
func TestStartupBackendStructuredLoggingLevels(t *testing.T) {
	handler := &startupLogHandler{min: slog.LevelWarn}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := false
	tr := true
	mgr := &fakeLoginManager{
		status: loginstart.Status{
			Service: loginstart.ItemStatus{Enabled: &f},
			Desktop: loginstart.ItemStatus{Enabled: &f},
		},
		profileErr: os.ErrNotExist,
		enableRes: loginstart.Result{
			Saved: &tr,
			Status: loginstart.Status{
				Desktop: loginstart.ItemStatus{Enabled: &tr},
			},
		},
	}
	b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")

	st, err := b.Read(context.Background())
	if err != nil {
		t.Fatalf("正常 Read 不应失败: %v", err)
	}
	res, err := b.Save(context.Background(), SaveRequest{
		DesktopEnabled: &tr,
		Expected:       st,
	})
	if err != nil || !res.Desktop.Succeeded {
		t.Fatalf("正常启用桌面自启失败: res=%+v err=%v", res, err)
	}
	if got := len(handler.snapshot()); got != 0 {
		t.Fatalf("默认 warn 级别下正常 Read/Save 不应有日志噪音，实际=%d", got)
	}

	// 触发版本冲突 Warn。
	_, _ = b.Save(context.Background(), SaveRequest{
		DesktopEnabled: &f,
		Expected:       State{Version: "stale-version"},
	})
	// 触发自启失败 Warn。
	mgr.enableRes = loginstart.Result{Saved: &f}
	mgr.enableErr = errors.New("launchctl failed")
	_, _ = b.Save(context.Background(), SaveRequest{
		DesktopEnabled: &tr,
		Expected:       st,
	})
	// 触发读取失败 Warn。
	mgr.statusErr = errors.New("status read failed")
	_, _ = b.Read(context.Background())

	var sawStale, sawEnableFail, sawReadFail bool
	for _, r := range handler.snapshot() {
		if r.Level != slog.LevelWarn {
			continue
		}
		if strings.Contains(r.Message, "版本过期") {
			sawStale = true
		}
		if strings.Contains(r.Message, "变更开机自启状态未确认成功") {
			sawEnableFail = true
		}
		if strings.Contains(r.Message, "读取本地开机自启与配置档案存在错误") {
			sawReadFail = true
		}
	}
	if !sawStale || !sawEnableFail || !sawReadFail {
		t.Fatalf("缺少预期 Warn 日志: stale=%v enableFail=%v readFail=%v", sawStale, sawEnableFail, sawReadFail)
	}
}

func TestStartupBackendReusesStatusProfileAndFallsBackWhenNil(t *testing.T) {
	f := false
	tr := true
	profilePath := filepath.Join(t.TempDir(), "settings.json")
	mgr := &fakeLoginManager{
		status: loginstart.Status{
			Service: loginstart.ItemStatus{Enabled: &f},
			Desktop: loginstart.ItemStatus{Enabled: &tr},
			Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
		},
		saveRes: loginstart.Result{
			Saved: &tr,
			Status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &tr},
				Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
			},
		},
	}
	b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")

	state, err := b.Read(context.Background())
	if err != nil {
		t.Fatalf("Read 不应失败: %v", err)
	}
	if mgr.profileCalls != 0 {
		t.Fatalf("status.Profile 非 nil 时不应二次调用 Profile，实际=%d", mgr.profileCalls)
	}
	if !state.ConfigKnown || !state.ProfileExists || state.ConfigPath != profilePath {
		t.Fatalf("未正确复用 status.Profile: %+v", state)
	}
	type itemVersion struct{ Supported, Known, Enabled bool }
	encoded, err := json.Marshal(struct {
		ConfigPath                 string
		ConfigKnown, ProfileExists bool
		Service, Desktop           itemVersion
	}{
		profilePath, true, true,
		itemVersion{true, true, false},
		itemVersion{true, true, true},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantVersion := fmt.Sprintf("%x", sha256.Sum256(encoded))
	if state.Version != wantVersion {
		t.Fatalf("State.Version 哈希结构变更: got=%s want=%s", state.Version, wantVersion)
	}

	res, err := b.Save(context.Background(), SaveRequest{ConfigPath: &profilePath, Expected: state})
	if err != nil || !res.Configuration.Succeeded || res.Latest == nil {
		t.Fatalf("Save 应复用状态并返回 Latest: res=%+v err=%v", res, err)
	}
	if mgr.profileCalls != 0 {
		t.Fatalf("Save 返回 status.Profile 非 nil 时不应调用 Profile，实际=%d", mgr.profileCalls)
	}

	mgr.status.Profile = nil
	mgr.profile = loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath}
	state, err = b.Read(context.Background())
	if err != nil || !state.ConfigKnown || !state.ProfileExists || state.ConfigPath != profilePath {
		t.Fatalf("status.Profile 为 nil 时回退 Profile 失败: state=%+v err=%v", state, err)
	}
	if mgr.profileCalls != 1 {
		t.Fatalf("status.Profile 为 nil 时应恰好回退调用 1 次 Profile，实际=%d", mgr.profileCalls)
	}
}

func TestStartupBackendSaveLatestAndJSONOmit(t *testing.T) {
	f := false
	tr := true
	mgr := &fakeLoginManager{
		status: loginstart.Status{
			Service: loginstart.ItemStatus{Enabled: &f},
			Desktop: loginstart.ItemStatus{Enabled: &f},
		},
		profileErr: os.ErrNotExist,
		enableRes: loginstart.Result{
			Saved: &tr,
			Status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &tr},
			},
		},
	}
	b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")
	initial, err := b.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// 版本冲突早退分支：Latest 仍非 nil。
	staleRes, err := b.Save(context.Background(), SaveRequest{
		DesktopEnabled: &tr,
		Expected:       State{Version: "stale-version"},
	})
	if err != nil || len(staleRes.Problems) == 0 || staleRes.Latest == nil {
		t.Fatalf("版本冲突早退应保留非空 Latest: res=%+v err=%v", staleRes, err)
	}
	if staleRes.Latest.Version != initial.Version {
		t.Fatalf("早退 Latest 应等于当前读取状态: got=%+v want=%+v", staleRes.Latest, initial)
	}

	// 前置 Problems 拦截分支：Latest 仍非 nil。
	relPath := "relative/settings.json"
	badPathRes, err := b.Save(context.Background(), SaveRequest{ConfigPath: &relPath, Expected: initial})
	if err != nil || len(badPathRes.Problems) == 0 || badPathRes.Latest == nil {
		t.Fatalf("前置校验拦截应保留非空 Latest: res=%+v err=%v", badPathRes, err)
	}

	// 全跳过分支：Latest 仍非 nil。
	noopRes, err := b.Save(context.Background(), SaveRequest{Expected: initial})
	if err != nil || noopRes.Latest == nil || noopRes.Latest.Version != initial.Version {
		t.Fatalf("无写入请求应保留非空 Latest: res=%+v err=%v", noopRes, err)
	}

	// 正常写入分支：Latest 反映最新 saved.Status 且 JSON 不含 latest 字段。
	res, err := b.Save(context.Background(), SaveRequest{DesktopEnabled: &tr, Expected: initial})
	if err != nil || !res.Desktop.Succeeded || res.Latest == nil {
		t.Fatalf("正常写入应返回 Latest: res=%+v err=%v", res, err)
	}
	if !res.Latest.Desktop.Known || !res.Latest.Desktop.Enabled {
		t.Fatalf("Latest 未反映最新桌面自启状态: %+v", res.Latest)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"latest"`) {
		t.Fatalf("SaveResult JSON 不得包含 latest 字段: %s", raw)
	}
}

func TestStartupBackendOutcomeIsolationAndNegativeConfirmations(t *testing.T) {
	f := false
	tr := true
	profilePath := filepath.Join(t.TempDir(), "settings.json")
	otherPath := filepath.Join(t.TempDir(), "other.json")

	t.Run("confirmed targets isolate cross-target errors into deduped warnings", func(t *testing.T) {
		sharedErr := errors.New("desktop status query failed")
		mgr := &fakeLoginManager{
			status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &f},
			},
			profileErr: os.ErrNotExist,
			saveRes: loginstart.Result{
				Saved: &tr,
				Status: loginstart.Status{
					Service: loginstart.ItemStatus{Enabled: &f},
					Desktop: loginstart.ItemStatus{Enabled: &f},
					Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
				},
			},
			saveErr: sharedErr,
			enableRes: loginstart.Result{
				Saved: &tr,
				Status: loginstart.Status{
					Service: loginstart.ItemStatus{Enabled: &tr},
					Desktop: loginstart.ItemStatus{Enabled: &f},
					Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
				},
			},
			enableErr: sharedErr,
		}
		b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")
		st, err := b.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.Save(context.Background(), SaveRequest{
			ConfigPath:     &profilePath,
			ServiceEnabled: &tr,
			Expected:       st,
		})
		if err != nil {
			t.Fatalf("Save 不应返回 err: %v", err)
		}
		if !res.Configuration.Succeeded || res.Configuration.Unknown || res.Configuration.Message != "" || res.Configuration.Diagnostic != nil {
			t.Fatalf("已确认档案项应保持纯净成功: %+v", res.Configuration)
		}
		if !res.Service.Succeeded || res.Service.Unknown || res.Service.Message != "" || res.Service.Diagnostic != nil {
			t.Fatalf("已确认服务项应保持纯净成功: %+v", res.Service)
		}
		if len(res.Problems) != 0 {
			t.Fatalf("跨目标错误严禁写入 Problems: %+v", res.Problems)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Field != "config_path" || res.Warnings[0].Message != sharedErr.Error() {
			t.Fatalf("跨目标错误应去重写入 Warnings 并保留首个 Field: %+v", res.Warnings)
		}

		// 不同错误文本时应按各自 Field 独立保留。
		desktopErr := errors.New("service query failed")
		mgr.enableErr = desktopErr
		mgr.enableRes.Status.Desktop.Enabled = &tr
		res2, err := b.Save(context.Background(), SaveRequest{
			ConfigPath:     &profilePath,
			DesktopEnabled: &tr,
			Expected:       st,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res2.Problems) != 0 || len(res2.Warnings) != 2 {
			t.Fatalf("不同告警应保留两条且不污染 Problems: res=%+v", res2)
		}
		if res2.Warnings[0].Field != "config_path" || res2.Warnings[1].Field != "desktop" {
			t.Fatalf("Warnings Field 不符合预期: %+v", res2.Warnings)
		}
	})

	t.Run("saved true with contradicted enabled is failed not unknown", func(t *testing.T) {
		mgr := &fakeLoginManager{
			status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &f},
				Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
			},
			enableRes: loginstart.Result{
				Saved: &tr,
				Status: loginstart.Status{
					Service: loginstart.ItemStatus{Enabled: &f},
					Desktop: loginstart.ItemStatus{Enabled: &f},
					Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
				},
			},
		}
		b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")
		st, err := b.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.Save(context.Background(), SaveRequest{ServiceEnabled: &tr, Expected: st})
		if err != nil {
			t.Fatal(err)
		}
		if res.Service.Succeeded || res.Service.Unknown || res.Service.Message != "settings.error.system_unsaved" {
			t.Fatalf("回读矛盾时应为确定失败而非成功或未知: %+v", res.Service)
		}
		if len(res.Warnings) != 0 {
			t.Fatalf("未确认目标不应转记 Warnings: %+v", res.Warnings)
		}

		enableErr := errors.New("launchctl enable failed")
		mgr.enableErr = enableErr
		res, err = b.Save(context.Background(), SaveRequest{ServiceEnabled: &tr, Expected: st})
		if err != nil {
			t.Fatal(err)
		}
		if res.Service.Succeeded || res.Service.Unknown || res.Service.Message != enableErr.Error() || res.Service.Diagnostic == nil {
			t.Fatalf("回读矛盾且有错时应保留错误消息与诊断: %+v", res.Service)
		}
	})

	t.Run("saved true with nil enabled and err is failed unknown", func(t *testing.T) {
		saveErr := errors.New("status unavailable after enable")
		mgr := &fakeLoginManager{
			status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &f},
				Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
			},
			enableRes: loginstart.Result{
				Saved: &tr,
				Status: loginstart.Status{
					Service: loginstart.ItemStatus{Enabled: nil},
					Desktop: loginstart.ItemStatus{Enabled: &f},
					Profile: &loginstart.ServiceProfile{Version: 2, ConfigPath: profilePath},
				},
			},
			enableErr: saveErr,
		}
		b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")
		st, err := b.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.Save(context.Background(), SaveRequest{ServiceEnabled: &tr, Expected: st})
		if err != nil {
			t.Fatal(err)
		}
		if res.Service.Succeeded || !res.Service.Unknown || res.Service.Message != saveErr.Error() || res.Service.Diagnostic == nil {
			t.Fatalf("Enabled 为 nil 且有错时应判失败未知并保留错误: %+v", res.Service)
		}
		if len(res.Warnings) != 0 {
			t.Fatalf("未确认目标不应转记 Warnings: %+v", res.Warnings)
		}
	})

	t.Run("save profile with nil profile and non-empty profile message is unconfirmed", func(t *testing.T) {
		mgr := &fakeLoginManager{
			status: loginstart.Status{
				Service: loginstart.ItemStatus{Enabled: &f},
				Desktop: loginstart.ItemStatus{Enabled: &f},
			},
			profileErr: os.ErrNotExist,
			saveRes: loginstart.Result{
				Saved: &tr,
				Status: loginstart.Status{
					Service:        loginstart.ItemStatus{Enabled: &f},
					Desktop:        loginstart.ItemStatus{Enabled: &f},
					Profile:        nil,
					ProfileMessage: "profile plist corrupt",
				},
			},
		}
		b := NewBackend(mgr, nil, "/Applications/DisplayKVM.app")
		st, err := b.Read(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		res, err := b.Save(context.Background(), SaveRequest{
			ConfigPath:     &profilePath,
			ServiceEnabled: &tr,
			Expected:       st,
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Configuration.Succeeded || !res.Configuration.Unknown || res.Configuration.Message != "settings.error.system_unknown" {
			t.Fatalf("Profile 为 nil 且 ProfileMessage 非空时不得确认成功: %+v", res.Configuration)
		}
		if res.Service.Succeeded || res.Service.Message != "settings.error.service_blocked" {
			t.Fatalf("档案未确认时应阻断启用服务: %+v", res.Service)
		}

		// Profile 回读路径不匹配期望时应判确定失败（Unknown=false）。
		mgr.saveRes.Status.Profile = &loginstart.ServiceProfile{Version: 2, ConfigPath: otherPath}
		mgr.saveRes.Status.ProfileMessage = ""
		resMismatch, err := b.Save(context.Background(), SaveRequest{
			ConfigPath: &profilePath,
			Expected:   st,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resMismatch.Configuration.Succeeded || resMismatch.Configuration.Unknown || resMismatch.Configuration.Message != "settings.error.system_unsaved" {
			t.Fatalf("回读路径不一致时应判确定失败: %+v", resMismatch.Configuration)
		}
	})
}
