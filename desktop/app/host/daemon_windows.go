//go:build windows

package host

import (
	"os/exec"
	"syscall"
)

const (
	windowsCreateNewProcessGroup = 0x00000200
	windowsCreateNoWindow        = 0x08000000
)

// configureDetachedDaemon 在 Windows 下以独立进程组且隐藏控制台窗口方式启动随包 displaykvmd，
// 避免弹出黑框或随桌面前端窗口关闭而被级联终止。
func configureDetachedDaemon(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windowsCreateNewProcessGroup | windowsCreateNoWindow,
	}
}
