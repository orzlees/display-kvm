//go:build windows

package settings

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/orzlee/displayKvm/internal/model"
	"github.com/orzlee/displayKvm/internal/winsec"
)

// ensurePrivateHistoryDir 在 Windows 上使用 winsec 私有 DACL 逐级创建 DisplayKVM\history\<hash> 目录。
func ensurePrivateHistoryDir(configDir, bucketHash string) (string, error) {
	sid, err := winsec.CurrentUserSID()
	if err != nil {
		return "", model.NewError(model.CodePermissionDenied, "获取当前用户SID失败", err)
	}
	attrs, release, err := winsec.PrivateSecurityAttributes(sid, true)
	if err != nil {
		return "", model.NewError(model.CodePermissionDenied, "构造私有历史目录安全属性失败", err)
	}
	defer func() { _ = release() }()

	base := filepath.Clean(configDir)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", model.NewError(model.CodeIO, "创建配置历史基础目录失败", err)
	}
	dir := base
	for _, seg := range []string{"DisplayKVM", "history", bucketHash} {
		dir = filepath.Join(dir, seg)
		if err := windowsCreateDirectoryWithSecurity(dir, attrs); err != nil && !errors.Is(err, os.ErrExist) {
			return "", model.NewError(model.CodeIO, "创建Windows私有配置历史目录失败", err)
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", model.NewError(model.CodePermissionDenied, "Windows配置历史目录无效或为重解析点", err)
		}
	}
	return dir, nil
}

// atomicWritePrivateFile 在私有历史目录内通过临时文件同步后原子替换，并拒绝符号链接目标。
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
