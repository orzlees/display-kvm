//go:build !darwin && !linux && !windows

package update

import "errors"

// AvailableDiskBytes 在未支持平台上明确返回不支持错误。
func AvailableDiskBytes(string) (uint64, bool, error) {
	return 0, false, errors.ErrUnsupported
}

func isSameVolume(string, string) (bool, error) {
	return false, errors.ErrUnsupported
}
