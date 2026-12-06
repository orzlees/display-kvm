//go:build !windows

package logging

import (
	"fmt"
	"os"
	"syscall"
)

// openAppendPrivateFile 以仅当前用户可读写权限（0600）并禁止跟随符号链接的方式打开活跃日志文件。
// 使用 O_NOFOLLOW 在内核打开阶段原子阻断符号链接替换，避免 Lstat 到 OpenFile 之间的竞态窗口。
func openAppendPrivateFile(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, fmt.Errorf("logging: active log path %q is not a regular file", path)
	}
	return f, info.Size(), nil
}
