package ipc

import (
	"encoding/binary"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	windowsRenameFlagsPOSIXReplace uint32 = 3 // FILE_RENAME_FLAG_REPLACE_IF_EXISTS(1) | FILE_RENAME_FLAG_POSIX_SEMANTICS(2)
	windowsRenameMaxUTF16Units     int    = 32768
)

// encodeWindowsRenameInfo 按 Win32 FILE_RENAME_INFO 精确内存布局将 NUL 结尾的 UTF-16 路径编码为字节切片，
// 避免通过 unsafe.Pointer 将字节缓冲强转为结构体指针。
// 64 位布局（ptrSize=8）：Flags@0, RootDirectory@8, FileNameLength@16, FileName@20（最小 24 字节）。
// 32 位布局（ptrSize=4）：Flags@0, RootDirectory@4, FileNameLength@8, FileName@12（最小 16 字节）。
func encodeWindowsRenameInfo(name []uint16, ptrSize int) ([]byte, error) {
	var lengthOffset, nameOffset int
	switch ptrSize {
	case 4:
		lengthOffset, nameOffset = 8, 12
	case 8:
		lengthOffset, nameOffset = 16, 20
	default:
		return nil, model.NewError(model.CodeInvalidRequest, "不支持的Windows指针宽度", nil)
	}
	if len(name) < 2 || len(name) > windowsRenameMaxUTF16Units || name[len(name)-1] != 0 {
		return nil, model.NewError(model.CodeInvalidRequest, "原子发布目标UTF-16路径长度或终止符无效", nil)
	}
	for _, ch := range name[:len(name)-1] {
		if ch == 0 {
			return nil, model.NewError(model.CodeInvalidRequest, "原子发布目标UTF-16路径包含内部NUL", nil)
		}
	}
	buffer := make([]byte, nameOffset+2*len(name))
	binary.LittleEndian.PutUint32(buffer[0:4], windowsRenameFlagsPOSIXReplace)
	// RootDirectory 保持零值（相对/完整路径由 FileName 决定）。
	binary.LittleEndian.PutUint32(buffer[lengthOffset:lengthOffset+4], uint32(2*(len(name)-1)))
	for index, value := range name {
		offset := nameOffset + 2*index
		binary.LittleEndian.PutUint16(buffer[offset:offset+2], value)
	}
	return buffer, nil
}
