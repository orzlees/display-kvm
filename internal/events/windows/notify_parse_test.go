package windows

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func buildBroadcastInterfacePacket(deviceType uint32, class winGUID, name string, includeNUL bool) []byte {
	units := utf16.Encode([]rune(name))
	if includeNUL {
		units = append(units, 0)
	}
	total := broadcastNameOffset + len(units)*2
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(total))
	binary.LittleEndian.PutUint32(buf[4:8], deviceType)
	binary.LittleEndian.PutUint32(buf[12:16], class.Data1)
	binary.LittleEndian.PutUint16(buf[16:18], class.Data2)
	binary.LittleEndian.PutUint16(buf[18:20], class.Data3)
	copy(buf[20:28], class.Data4[:])
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[broadcastNameOffset+i*2:], u)
	}
	return buf
}

func TestParseBroadcastInterfacePath(t *testing.T) {
	wantPath := `\\?\USB#VID_046D&PID_C52B#123456#{a5dcbf10-6530-11d2-901f-00c04fb951ed}`
	raw := buildBroadcastInterfacePacket(dbtDeviceInterface, usbInterfaceGUID, wantPath, true)
	got, relevant, err := parseBroadcastInterfacePath(raw)
	if err != nil || !relevant || got != wantPath {
		t.Fatalf("unexpected result: path=%q relevant=%v err=%v", got, relevant, err)
	}

	// Non-USB GUID should be ignored without error.
	otherGUID := usbInterfaceGUID
	otherGUID.Data1++
	other := buildBroadcastInterfacePacket(dbtDeviceInterface, otherGUID, wantPath, true)
	if _, relevant, err := parseBroadcastInterfacePath(other); err != nil || relevant {
		t.Fatalf("expected non-USB GUID to be ignored, got relevant=%v err=%v", relevant, err)
	}

	// Non-interface device type should be ignored without error.
	nonInterface := buildBroadcastInterfacePacket(2, usbInterfaceGUID, wantPath, true)
	if _, relevant, err := parseBroadcastInterfacePath(nonInterface); err != nil || relevant {
		t.Fatalf("expected non-interface broadcast to be ignored, got relevant=%v err=%v", relevant, err)
	}

	// Missing NUL terminator must fail.
	noNul := buildBroadcastInterfacePacket(dbtDeviceInterface, usbInterfaceGUID, wantPath, false)
	if _, _, err := parseBroadcastInterfacePath(noNul); err == nil {
		t.Fatal("expected error when NUL terminator is missing")
	}

	// Empty path must fail.
	empty := buildBroadcastInterfacePacket(dbtDeviceInterface, usbInterfaceGUID, "", true)
	if _, _, err := parseBroadcastInterfacePath(empty); err == nil {
		t.Fatal("expected error for empty USB path")
	}
}
