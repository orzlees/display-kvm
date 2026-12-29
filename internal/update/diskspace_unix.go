//go:build darwin || linux

package update

import (
	"fmt"
	"math"
	"os"
	"syscall"
)

// unixReadOnlyMountFlag 对应 Darwin MNT_RDONLY (0x1) 与 Linux ST_RDONLY (0x1)。
const unixReadOnlyMountFlag = uint64(0x1)

// AvailableDiskBytes 查询目标路径所在卷的可用空间（字节）及是否为只读挂载卷。
func AvailableDiskBytes(path string) (uint64, bool, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false, fmt.Errorf("查询卷空间失败: %w", err)
	}
	readOnly := isReadOnlyMount(uint64(st.Flags))
	if st.Bsize <= 0 {
		return 0, readOnly, fmt.Errorf("文件系统块大小无效: %d", st.Bsize)
	}
	bsize := uint64(st.Bsize)
	if st.Bavail > math.MaxUint64/bsize {
		return math.MaxUint64, readOnly, nil
	}
	return st.Bavail * bsize, readOnly, nil
}

func isReadOnlyMount(flags uint64) bool {
	return flags&unixReadOnlyMountFlag != 0
}

// isSameVolume 通过比对两个路径的底层设备号 St_dev 判定是否处于同一文件系统卷。
func isSameVolume(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, fmt.Errorf("检查路径卷属性失败 (%s): %w", a, err)
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, fmt.Errorf("检查路径卷属性失败 (%s): %w", b, err)
	}
	sa, oka := ia.Sys().(*syscall.Stat_t)
	sb, okb := ib.Sys().(*syscall.Stat_t)
	if !oka || !okb {
		return false, fmt.Errorf("无法读取文件底层设备标识")
	}
	return sa.Dev == sb.Dev, nil
}
