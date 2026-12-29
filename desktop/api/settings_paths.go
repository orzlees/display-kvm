package api

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/orzlee/displayKvm/internal/model"
)

func normalizeSettingsPathForCompare(abs string) string {
	clean := filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolvedDir, base)
	}
	return clean
}

func sameSettingsFilePath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	if errA != nil {
		absA = filepath.Clean(a)
	}
	absB, errB := filepath.Abs(b)
	if errB != nil {
		absB = filepath.Clean(b)
	}
	if fiA, err1 := os.Stat(absA); err1 == nil {
		if fiB, err2 := os.Stat(absB); err2 == nil {
			if os.SameFile(fiA, fiB) {
				return true
			}
		}
	}
	normA := normalizeSettingsPathForCompare(absA)
	normB := normalizeSettingsPathForCompare(absB)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(normA, normB)
	}
	return normA == normB
}

func (m *settingsModule) daemonConnKey() (connected bool, localGen uint64, mgmtGen model.RuntimeGeneration) {
	if m.server == nil || m.server.service == nil {
		return false, 0, ""
	}
	snap := m.server.service.Snapshot()
	if !snap.Connected {
		return false, 0, ""
	}
	return true, snap.Generation, m.server.service.ManagementGeneration()
}

func (m *settingsModule) cacheDaemonSettingsPath(localGen uint64, mgmtGen model.RuntimeGeneration, settingsPath string) {
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath == "" {
		return
	}
	m.mu.Lock()
	m.cachedDaemonLocalGen = localGen
	m.cachedDaemonMgmtGen = mgmtGen
	m.cachedDaemonSettingsPath = settingsPath
	m.mu.Unlock()
}

// isDaemonActivePath 在锁外判定目标路径是否为在线后台排他持锁的活动配置文件。
// 按 (连接本地代际, 管理运行代) 缓存权威 SettingsPath；仅遇 CodeUnsupportedOperation 或空路径回退 m.state.ConfigPath，
// 其余错误（如 app.ErrBusy、超时）原样透传，绝不吞错退回本地写入撞锁。
func (m *settingsModule) isDaemonActivePath(ctx context.Context, targetPath string) (bool, error) {
	targetPath = strings.TrimSpace(targetPath)
	connected, localGen, mgmtGen := m.daemonConnKey()
	if !connected {
		m.mu.Lock()
		m.cachedDaemonSettingsPath = ""
		m.cachedDaemonLocalGen = 0
		m.cachedDaemonMgmtGen = ""
		m.mu.Unlock()
		return false, nil
	}
	if targetPath == "" {
		return false, nil
	}

	m.mu.Lock()
	cached := ""
	if m.cachedDaemonLocalGen == localGen && m.cachedDaemonMgmtGen == mgmtGen {
		cached = m.cachedDaemonSettingsPath
	}
	fallbackPath := m.state.ConfigPath
	m.mu.Unlock()

	if cached != "" {
		return sameSettingsFilePath(targetPath, cached), nil
	}

	activePath := ""
	list, err := m.server.service.HistoryList(ctx)
	if err != nil {
		if model.CodeOf(err) != model.CodeUnsupportedOperation {
			if stillConnected, _, _ := m.daemonConnKey(); stillConnected {
				return false, err
			}
			return false, nil
		}
		activePath = fallbackPath
	} else if trimmed := strings.TrimSpace(list.SettingsPath); trimmed != "" {
		activePath = trimmed
		// HistoryList 成功后 app.Service 可能已将 ManagementGeneration() 从空串刷新为真实运行代，
		// 重读键后再写入缓存（仅当仍属同一本地连接代际），避免下次请求因 "" != "gen-1" 冗余未命中。
		if stillConnected, curLocalGen, curMgmtGen := m.daemonConnKey(); stillConnected && curLocalGen == localGen {
			m.cacheDaemonSettingsPath(curLocalGen, curMgmtGen, activePath)
		}
	} else {
		activePath = fallbackPath
	}

	if activePath == "" {
		return false, nil
	}
	return sameSettingsFilePath(targetPath, activePath), nil
}

func (m *settingsModule) shouldUseDaemonSettingsRPC(ctx context.Context, savePath string) (bool, error) {
	if m.server == nil || !m.server.daemonConnected() || strings.TrimSpace(savePath) == "" {
		return false, nil
	}
	return m.isDaemonActivePath(ctx, savePath)
}
