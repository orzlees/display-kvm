//go:build darwin || linux

package update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

var (
	relayPipeMu     sync.Mutex
	relayWritePipes []*os.File // 保持写端在父进程存活期间不被 GC 关闭，确保 os.Exit(0) 时内核原子交付 EOF
)

func startDetachedRelay(relayExe string, args []string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("创建接力退出通知管道失败: %w", err)
	}
	cmd := exec.Command(relayExe, args...)
	cmd.Dir = os.TempDir()
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		return fmt.Errorf("脱离启动接力助手失败: %w", err)
	}
	_ = r.Close()
	relayPipeMu.Lock()
	relayWritePipes = append(relayWritePipes, w)
	relayPipeMu.Unlock()
	return nil
}

func waitForParentExit(parentPID int, parentStartUnixNano int64, timeout time.Duration) error {
	eofCh := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, os.Stdin)
		eofCh <- err
	}()
	timer := time.NewTimer(timeout)
	select {
	case err := <-eofCh:
		timer.Stop()
		if err != nil {
			return fmt.Errorf("等待父进程管道 EOF 失败: %w", err)
		}
	case <-timer.C:
		return fmt.Errorf("等待父进程 %d 退出管道 EOF 超时 (%s)", parentPID, timeout)
	}

	// 管道关闭后仍以 kill(pid, 0) == ESRCH 复核父进程已彻底退出（上限 3s），绝不盲拉撞单实例锁。
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(parentPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if parentStartUnixNano > 0 && !IsHolderAlive(HolderLease{PID: parentPID, StartedAtUnixNano: parentStartUnixNano}) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("父进程 %d 在 EOF 后 3s 内仍未退出", parentPID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func launchDetachedTarget(exe string, args []string, env []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
