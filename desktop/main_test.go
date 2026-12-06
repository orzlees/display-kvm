package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orzlee/displayKvm/desktop/api"
	"github.com/orzlee/displayKvm/desktop/app/host"
	"github.com/orzlee/displayKvm/internal/loginstart"
	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/settings"
)

func TestHostAndHotkeyBridgeAdapters(t *testing.T) {
	theme := host.NewThemeManager(host.ThemeLight)
	events := host.NewEventBridge()
	hAdapter := hostBridgeAdapter{theme: theme, events: events}

	if err := hAdapter.SetTheme(host.ThemeDark); err != nil {
		t.Fatalf("SetTheme 失败：%v", err)
	}
	if theme.Theme() != host.ThemeDark {
		t.Fatalf("ThemeManager 未同步更新：%q", theme.Theme())
	}
	if err := hAdapter.SetTheme("invalid"); err == nil {
		t.Fatal("非法主题枚举必须报错")
	}
	// 未绑定原生事件总线前 EmitEvent 必须安全空转，不得 panic。
	hAdapter.EmitEvent(host.EventDesktopState, map[string]any{"ok": true})
	hAdapter.EmitEvent(host.EventDesktopLanguage, map[string]any{"skip": true})
	hAdapter.EmitEvent(host.EventDesktopTheme, map[string]any{"skip": true})

	hkMgr := host.NewHotkeyManager(nil)
	hkAdapter := hotkeyBridgeAdapter{manager: hkMgr}

	bindings := []settings.HotkeyBinding{
		{
			ID:          "hk-1",
			Enabled:     true,
			Accelerator: "Ctrl+Alt+1",
			Action:      model.SwitchRequest{TargetID: "mac", GroupID: "desk"},
		},
		{
			ID:          "hk-dup",
			Enabled:     true,
			Accelerator: "Alt+Ctrl+1",
			Action:      model.SwitchRequest{TargetID: "pc", GroupID: "desk"},
		},
		{
			ID:          "hk-off",
			Enabled:     false,
			Accelerator: "Ctrl+Alt+2",
			Action:      model.SwitchRequest{TargetID: "pc", GroupID: "desk"},
		},
	}
	statuses := hkAdapter.Sync(bindings)
	if len(statuses) != 3 {
		t.Fatalf("热键状态数量错误：%d", len(statuses))
	}
	if statuses[1].State != api.HotkeyStatusConflict || statuses[1].Reason == "" {
		t.Fatalf("规范化重复热键必须映射为 conflict 状态并保留原因：%+v", statuses[1])
	}
	if statuses[2].State != api.HotkeyStatusDisabled {
		t.Fatalf("停用热键必须映射为 disabled 状态：%+v", statuses[2])
	}
	if err := hkAdapter.Pause(); err != nil || !hkAdapter.Paused() {
		t.Fatalf("Pause 应进入暂挂态：err=%v paused=%v", err, hkAdapter.Paused())
	}
	if err := hkAdapter.Resume(); err != nil || hkAdapter.Paused() {
		t.Fatalf("Resume 应解除暂挂态：err=%v paused=%v", err, hkAdapter.Paused())
	}
}

type blockingStartupManager struct {
	mu          sync.Mutex
	hasDeadline bool
	profileFn   func(ctx context.Context) (loginstart.ServiceProfile, error)
}

func (m *blockingStartupManager) Profile(ctx context.Context) (loginstart.ServiceProfile, error) {
	_, ok := ctx.Deadline()
	m.mu.Lock()
	m.hasDeadline = ok
	fn := m.profileFn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	<-ctx.Done()
	return loginstart.ServiceProfile{}, ctx.Err()
}

func (m *blockingStartupManager) SaveProfile(context.Context, loginstart.ServiceProfile) (loginstart.Result, error) {
	return loginstart.Result{}, errors.ErrUnsupported
}
func (m *blockingStartupManager) Status(context.Context) (loginstart.Status, error) {
	return loginstart.Status{}, errors.ErrUnsupported
}
func (m *blockingStartupManager) Enable(context.Context, loginstart.Target, string) (loginstart.Result, error) {
	return loginstart.Result{}, errors.ErrUnsupported
}
func (m *blockingStartupManager) Disable(context.Context, loginstart.Target) (loginstart.Result, error) {
	return loginstart.Result{}, errors.ErrUnsupported
}

type mainTestLogHandler struct {
	mu      sync.Mutex
	min     slog.Level
	records []slog.Record
}

func (h *mainTestLogHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.min }
func (h *mainTestLogHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, rec.Clone())
	h.mu.Unlock()
	return nil
}
func (h *mainTestLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *mainTestLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *mainTestLogHandler) warnCount(substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == slog.LevelWarn && (substr == "" || strings.Contains(r.Message, substr)) {
			n++
		}
	}
	return n
}

// TestLoadStartupDesktopPreferencesTimeoutAndParentCancel 回归验证隐患 4：
// 1. manager.Profile 收到的 context 必须带 Deadline，阻塞超时后自动取消、回退默认语言/主题并记录 slog.Warn；
// 2. 父应用上下文提前取消时立即中止，不等待完整超时窗口；
// 3. 正常读取配置文件时正确加载语言/主题/热键且不产生 Warn 噪音。
func TestLoadStartupDesktopPreferencesTimeoutAndParentCancel(t *testing.T) {
	store, err := settings.NewStore(settings.Options{})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Profile阻塞超时自动取消并降级默认值", func(t *testing.T) {
		logs := &mainTestLogHandler{min: slog.LevelWarn}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		mgr := &blockingStartupManager{}
		start := time.Now()
		prefs := loadStartupDesktopPreferences(context.Background(), mgr, store, nil, 60*time.Millisecond)
		elapsed := time.Since(start)

		if !mgr.hasDeadline {
			t.Fatal("传入 manager.Profile 的 context 必须具有 Deadline")
		}
		if elapsed > time.Second {
			t.Fatalf("Profile 超时未能按期返回：elapsed=%v", elapsed)
		}
		if prefs.Language != "system" || prefs.Theme != host.ThemeSystem || len(prefs.Hotkeys) != 0 {
			t.Fatalf("超时后应降级默认偏好设置：%+v", prefs)
		}
		if logs.warnCount("读取选中完整文档位置失败") == 0 {
			t.Fatal("超时降级必须记录 slog.Warn 日志")
		}
	})

	t.Run("父上下文取消立即中止等待", func(t *testing.T) {
		logs := &mainTestLogHandler{min: slog.LevelWarn}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		parentCtx, cancel := context.WithCancel(context.Background())
		mgr := &blockingStartupManager{}
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		prefs := loadStartupDesktopPreferences(parentCtx, mgr, store, nil, 5*time.Second)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("父 context 取消后未立即中止：elapsed=%v", elapsed)
		}
		if prefs.Language != "system" || prefs.Theme != host.ThemeSystem {
			t.Fatalf("父 context 取消后应保持默认偏好：%+v", prefs)
		}
	})

	t.Run("正常读取配置无Warn噪音", func(t *testing.T) {
		logs := &mainTestLogHandler{min: slog.LevelWarn}
		prev := slog.Default()
		slog.SetDefault(slog.New(logs))
		t.Cleanup(func() { slog.SetDefault(prev) })

		cfgPath := filepath.Join(t.TempDir(), "settings.json")
		doc := settings.NewDocument()
		doc.Desktop.Language = "en"
		doc.Desktop.Theme = host.ThemeDark
		var buf bytes.Buffer
		if err := settings.Encode(&buf, doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		mgr := &blockingStartupManager{
			profileFn: func(context.Context) (loginstart.ServiceProfile, error) {
				return loginstart.ServiceProfile{Version: 2, ConfigPath: cfgPath}, nil
			},
		}
		prefs := loadStartupDesktopPreferences(context.Background(), mgr, store, nil, time.Second)
		if prefs.Language != "en" || prefs.Theme != host.ThemeDark {
			t.Fatalf("未能正确加载配置偏好：%+v", prefs)
		}
		if logs.warnCount("") != 0 {
			t.Fatalf("正常启动加载不应输出 Warn 日志，实际=%d", logs.warnCount(""))
		}
	})
}
