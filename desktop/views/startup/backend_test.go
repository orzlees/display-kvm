package startup

import (
	"context"
	"errors"
	"log/slog"
	"os"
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
	saveRes      loginstart.Result
	saveErr      error
	enableRes    loginstart.Result
	enableErr    error
	disableRes   loginstart.Result
	disableErr   error
}

func (f *fakeLoginManager) Profile(context.Context) (loginstart.ServiceProfile, error) {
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
		enableRes:  loginstart.Result{Saved: &tr},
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
