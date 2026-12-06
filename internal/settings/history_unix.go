//go:build darwin || linux

package settings

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/orzlee/displayKvm/internal/model"
)

// ensurePrivateHistoryDir 在用户配置目录下逐级创建并核验 DisplayKVM/history/<hash> 私有目录（0700、非符号链接、归属当前用户）。
// 不对外部已存在的系统父目录做 chmod，仅确保我们创建并持有的私有子树满足 0700 私有权限。
func ensurePrivateHistoryDir(configDir, bucketHash string) (string, error) {
	base := filepath.Clean(configDir)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", model.NewError(model.CodeIO, "创建配置历史基础目录失败", err)
	}
	uid := uint32(os.Getuid())
	dir := base
	for _, seg := range []string{"DisplayKVM", "history", bucketHash} {
		dir = filepath.Join(dir, seg)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", model.NewError(model.CodeIO, "创建私有配置历史目录失败", err)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", model.NewError(model.CodeIO, "核验私有配置历史目录失败", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != uid || info.Mode().Perm() != 0o700 {
			return "", model.NewError(model.CodePermissionDenied, "配置历史目录必须属于当前用户、非符号链接且权限为0700", nil)
		}
	}
	return dir, nil
}

// atomicWritePrivateFile 使用同目录 0600 临时文件 + fsync + 原子替换写入私有历史文件，拒绝符号链接目标。
func atomicWritePrivateFile(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, _, err := ReadManagedFile(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".displaykvm-history-*")
	if err != nil {
		return model.NewError(model.CodeIO, "创建配置历史临时文件失败", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	defer tmp.Close()

	if err := tmp.Chmod(0o600); err != nil {
		return model.NewError(model.CodePermissionDenied, "设置配置历史临时文件0600权限失败", err)
	}
	if n, err := tmp.Write(data); err != nil || n != len(data) {
		return model.NewError(model.CodeIO, "写入配置历史临时文件失败", errors.Join(err, io.ErrShortWrite))
	}
	if err := tmp.Sync(); err != nil {
		return model.NewError(model.CodeIO, "同步配置历史临时文件失败", err)
	}
	if err := tmp.Close(); err != nil {
		return model.NewError(model.CodeIO, "关闭配置历史临时文件失败", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, _, err := ReadManagedFile(path); err != nil {
		return err
	}
	return commitManagedTemporary(tmpPath, path)
}
