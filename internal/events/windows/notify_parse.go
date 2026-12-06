package windows

import (
	"encoding/binary"
	"unicode/utf16"

	"github.com/orzlee/displayKvm/internal/model"
)

const (
	dbtDeviceInterface  = 5
	maxNativeBuffer     = 1 << 20
	broadcastHeaderSize = 12
	broadcastNameOffset = 28
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var usbInterfaceGUID = winGUID{0xa5dcbf10, 0x6530, 0x11d2, [8]byte{0x90, 0x1f, 0x00, 0xc0, 0x4f, 0xb9, 0x51, 0xed}}

// parseBroadcastHeader 从 DEV_BROADCAST_HDR 原始字节中解码缓冲区总长度与设备类型。
func parseBroadcastHeader(raw []byte) (size uint32, deviceType uint32, err error) {
	if len(raw) < broadcastHeaderSize {
		return 0, 0, model.NewError(model.CodeIO, "Windows设备通知头长度不足", nil)
	}
	size = binary.LittleEndian.Uint32(raw[0:4])
	deviceType = binary.LittleEndian.Uint32(raw[4:8])
	return size, deviceType, nil
}

// parseBroadcastInterfacePath 解析已复制到 Go 切片中的 DEV_BROADCAST_DEVICEINTERFACE_W 数据，
// 仅放行 USB 设备接口 GUID 并解码以 NUL 结尾的 UTF-16LE 设备路径。
func parseBroadcastInterfacePath(raw []byte) (string, bool, error) {
	size, deviceType, err := parseBroadcastHeader(raw)
	if err != nil {
		return "", false, err
	}
	if deviceType != dbtDeviceInterface {
		return "", false, nil
	}
	if size < broadcastNameOffset+2 || size > maxNativeBuffer || (size-broadcastNameOffset)%2 != 0 || uint32(len(raw)) < size {
		return "", false, model.NewError(model.CodeIO, "Windows设备通知缓冲区大小无效", nil)
	}
	classGUID := winGUID{
		Data1: binary.LittleEndian.Uint32(raw[12:16]),
		Data2: binary.LittleEndian.Uint16(raw[16:18]),
		Data3: binary.LittleEndian.Uint16(raw[18:20]),
	}
	copy(classGUID.Data4[:], raw[20:28])
	if classGUID != usbInterfaceGUID {
		return "", false, nil
	}
	nameBytes := raw[broadcastNameOffset:size]
	units := make([]uint16, 0, len(nameBytes)/2)
	for i := 0; i < len(nameBytes); i += 2 {
		char := binary.LittleEndian.Uint16(nameBytes[i : i+2])
		if char == 0 {
			if len(units) == 0 {
				return "", false, model.NewError(model.CodeIO, "Windows USB设备通知路径为空", nil)
			}
			return string(utf16.Decode(units)), true, nil
		}
		units = append(units, char)
	}
	return "", false, model.NewError(model.CodeIO, "Windows设备通知路径没有终止符", nil)
}
