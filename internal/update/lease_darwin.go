//go:build darwin

package update

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func platformProcessStartTime(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	// kill(pid, 0) 返回 EPERM 表示进程属于其他用户（即原同用户持锁进程已死亡且 PID 被复用）。
	if err := syscall.Kill(pid, 0); err != nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "stat=,lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC"}
	out, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	return parseDarwinPSStatAndLstart(string(out))
}

// parseDarwinPSStatAndLstart 解析 `ps -o stat=,lstart=` 输出：
// 按首个空白拆分 stat 与保留内部空格的 lstart（防止破坏 `Mon Jan  5` 单数日双空格），
// 显式拒绝 Z（僵尸）/X（死亡）进程误判存活。
func parseDarwinPSStatAndLstart(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	idx := strings.IndexAny(trimmed, " \t")
	if idx <= 0 {
		return 0, false
	}
	stat := trimmed[:idx]
	if strings.HasPrefix(stat, "Z") || strings.HasPrefix(stat, "X") {
		return 0, false
	}
	lstart := strings.TrimLeft(trimmed[idx:], " \t")
	if lstart == "" {
		return 0, false
	}
	ts, err := time.Parse(time.ANSIC, lstart)
	if err != nil {
		return 0, false
	}
	return ts.UTC().UnixNano(), true
}
