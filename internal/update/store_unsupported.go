//go:build !darwin && !linux && !windows

package update

import "github.com/orzlee/displayKvm/internal/model"

func ensurePrivateStateDir(string) error {
	return model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有更新状态目录", nil)
}

func readPrivateStateFile(string, int64) ([]byte, error) {
	return nil, model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有更新状态存储", nil)
}

func writePrivateFileAtomic(string, string, []byte) error {
	return model.NewError(model.CodeUnsupportedOperation, "当前平台不支持私有更新状态存储", nil)
}

// TryAcquireLock 在未支持平台上明确返回不支持错误。
func TryAcquireLock(string) (*LockHandle, error) {
	return nil, model.NewError(model.CodeUnsupportedOperation, "当前平台不支持更新排他锁", nil)
}

// Release 释放锁句柄。
func (l *LockHandle) Release() error { return nil }

func createPrivateStageDir(string) error {
	return model.NewError(model.CodeUnsupportedOperation, "当前平台不支持创建私有暂存目录", nil)
}

func syncDirBestEffort(string) error { return nil }
