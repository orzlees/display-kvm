package host

import (
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orzlee/displayKvm/internal/update"
)

const ReleaseURLPrefix = update.ReleaseRepoURLPrefix

// UpdateBridge 为桌面 API 提供可选的冷启动连接就绪探测、协调退出与安全外链打开能力，
// 不修改既有 HostBridge 签名以保持纯 Go API 契约测试零破坏。
type UpdateBridge struct {
	mu                 sync.Mutex
	initialConnectDone atomic.Bool
	cancelApp          func()
	quit               func()
	openURL            func(string) error
	quitOnce           sync.Once
}

func NewUpdateBridge(cancelApp func()) *UpdateBridge {
	return &UpdateBridge{
		cancelApp: cancelApp,
		openURL:   openExternalURL,
	}
}

func (b *UpdateBridge) markInitialDaemonConnectDone() {
	if b != nil {
		b.initialConnectDone.Store(true)
	}
}

func (b *UpdateBridge) bindQuit(quit func()) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.quit = quit
	b.mu.Unlock()
}

// InitialDaemonConnectDone 返回桌面启动后的首次后台连接/拉起流程是否已完成。
func (b *UpdateBridge) InitialDaemonConnectDone() bool {
	return b != nil && b.initialConnectDone.Load()
}

// RequestQuitForUpdate 在指定延迟后先取消应用根上下文再触发 Wails 宿主退出，确保 HTTP 202 响应完整送达前端。
func (b *UpdateBridge) RequestQuitForUpdate(delay time.Duration) {
	if b == nil {
		return
	}
	b.quitOnce.Do(func() {
		runQuit := func() {
			b.mu.Lock()
			cancelApp := b.cancelApp
			quit := b.quit
			b.mu.Unlock()
			if cancelApp != nil {
				cancelApp()
			}
			if quit != nil {
				quit()
			}
		}
		if delay <= 0 {
			go runQuit()
			return
		}
		time.AfterFunc(delay, runQuit)
	})
}

// OpenReleaseURL 严格校验官方 GitHub 发布页前缀后在默认浏览器中打开外链。
func (b *UpdateBridge) OpenReleaseURL(rawURL string) error {
	if err := ValidateReleaseURL(rawURL); err != nil {
		return err
	}
	opener := openExternalURL
	if b != nil {
		b.mu.Lock()
		if b.openURL != nil {
			opener = b.openURL
		}
		b.mu.Unlock()
	}
	return opener(rawURL)
}

// ValidateReleaseURL 委托给 internal/update.ValidateReleaseURL 执行官方仓库发布页白名单校验。
func ValidateReleaseURL(rawURL string) error {
	return update.ValidateReleaseURL(rawURL)
}

func openReleaseCommandForOS(goos, rawURL string) (string, []string, error) {
	switch goos {
	case "darwin":
		return "open", []string{rawURL}, nil
	case "linux":
		return "xdg-open", []string{rawURL}, nil
	case "windows":
		return "rundll32.exe", []string{"url.dll,FileProtocolHandler", rawURL}, nil
	default:
		return "", nil, fmt.Errorf("当前平台 %s 暂不支持打开外部浏览器", goos)
	}
}

func openExternalURL(rawURL string) error {
	bin, args, err := openReleaseCommandForOS(runtime.GOOS, rawURL)
	if err != nil {
		return err
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("未找到系统浏览器启动命令 %s：%w", bin, err)
	}
	cmd := exec.Command(resolved, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开外部发布页失败：%w", err)
	}
	go func() {
		if waitErr := cmd.Wait(); waitErr != nil {
			slog.Debug("打开外部链接进程退出返回非零状态", "command", bin, "error", waitErr)
		}
	}()
	return nil
}
