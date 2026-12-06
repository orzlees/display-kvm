//go:build !windows

package host

import (
	"os/exec"
	"syscall"
)

// configureDetachedDaemon 让随包 displaykvmd 脱离桌面进程组独立运行，避免关闭窗口或退出信号误杀后台；
// 标准输入输出由调用方置 nil（Go os/exec 绑定 /dev/null），标准错误接入受限内存缓冲，不阻塞 GUI 或子进程。
func configureDetachedDaemon(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
