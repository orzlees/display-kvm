//go:build !windows

package host

import (
	"os/exec"
	"syscall"
)

// configureDetachedDaemon 让随包 displaykvmd 脱离桌面进程组独立运行，避免关闭窗口或退出信号误杀后台，
// 同时把标准输入输出重定向至空设备（cmd.Stdin/Stdout/Stderr=nil 在 Go os/exec 中自动绑定 /dev/null），不阻塞 GUI。
func configureDetachedDaemon(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
