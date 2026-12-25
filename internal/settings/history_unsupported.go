//go:build !darwin && !linux && !windows

package settings

import (
	"context"

	"github.com/orzlee/displayKvm/internal/model"
)

func ensurePrivateHistoryDir(_, _ string) (string, error) {
	return "", model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有配置历史目录", nil)
}

func atomicWritePrivateFile(_ context.Context, _ string, _ []byte) error {
	return model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有配置历史写入", nil)
}

func tryLockHistoryFile(_, _, _ string, _ bool) (func(), bool, error) {
	return nil, false, model.NewError(model.CodeUnsupportedOperation, "当前平台不支持配置历史跨进程锁", nil)
}
