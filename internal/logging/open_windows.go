//go:build windows

package logging

import (
	"errors"
	"fmt"
	"os"
)

// openAppendPrivateFile 在 Windows 下检查目标路径非符号链接与非目录后以追加模式打开活跃日志文件。
func openAppendPrivateFile(path string) (*os.File, int64, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, 0, fmt.Errorf("logging: active log path %q must not be a symlink", path)
		}
		if !info.Mode().IsRegular() {
			return nil, 0, fmt.Errorf("logging: active log path %q is not a regular file", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, 0, err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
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
