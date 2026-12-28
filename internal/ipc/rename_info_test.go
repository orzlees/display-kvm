package ipc

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestEncodeWindowsRenameInfoLayouts(t *testing.T) {
	t.Run("64bit-min-length", func(t *testing.T) {
		name := []uint16{'a', 0}
		buf, err := encodeWindowsRenameInfo(name, 8)
		if err != nil {
			t.Fatalf("编码 64 位最小路径失败: %v", err)
		}
		if len(buf) != 24 {
			t.Fatalf("64 位最小长度不符: got=%d want=24", len(buf))
		}
		if got := binary.LittleEndian.Uint32(buf[0:4]); got != 3 {
			t.Fatalf("Flags=%d want=3", got)
		}
		if got := binary.LittleEndian.Uint32(buf[4:8]); got != 0 {
			t.Fatalf("64 位对齐填充非零: %d", got)
		}
		if got := binary.LittleEndian.Uint64(buf[8:16]); got != 0 {
			t.Fatalf("RootDirectory=%d want=0", got)
		}
		if got := binary.LittleEndian.Uint32(buf[16:20]); got != 2 {
			t.Fatalf("FileNameLength=%d want=2", got)
		}
		if got := binary.LittleEndian.Uint16(buf[20:22]); got != 'a' {
			t.Fatalf("FileName[0]=0x%x want='a'", got)
		}
		if got := binary.LittleEndian.Uint16(buf[22:24]); got != 0 {
			t.Fatalf("FileName[1]=0x%x want=0", got)
		}
	})

	t.Run("32bit-min-length", func(t *testing.T) {
		name := []uint16{'a', 0}
		buf, err := encodeWindowsRenameInfo(name, 4)
		if err != nil {
			t.Fatalf("编码 32 位最小路径失败: %v", err)
		}
		if len(buf) != 16 {
			t.Fatalf("32 位最小长度不符: got=%d want=16", len(buf))
		}
		if got := binary.LittleEndian.Uint32(buf[0:4]); got != 3 {
			t.Fatalf("Flags=%d want=3", got)
		}
		if got := binary.LittleEndian.Uint32(buf[4:8]); got != 0 {
			t.Fatalf("RootDirectory=%d want=0", got)
		}
		if got := binary.LittleEndian.Uint32(buf[8:12]); got != 2 {
			t.Fatalf("FileNameLength=%d want=2", got)
		}
		if got := binary.LittleEndian.Uint16(buf[12:14]); got != 'a' {
			t.Fatalf("FileName[0]=0x%x want='a'", got)
		}
		if got := binary.LittleEndian.Uint16(buf[14:16]); got != 0 {
			t.Fatalf("FileName[1]=0x%x want=0", got)
		}
	})

	t.Run("multi-char-unicode-32-and-64", func(t *testing.T) {
		path := `C:\Users\测试\endpoint.json`
		encoded := append(utf16.Encode([]rune(path)), 0)
		for _, tc := range []struct {
			ptrSize    int
			lenOffset  int
			nameOffset int
		}{
			{4, 8, 12},
			{8, 16, 20},
		} {
			buf, err := encodeWindowsRenameInfo(encoded, tc.ptrSize)
			if err != nil {
				t.Fatalf("ptrSize=%d 编码失败: %v", tc.ptrSize, err)
			}
			wantSize := tc.nameOffset + 2*len(encoded)
			if len(buf) != wantSize {
				t.Fatalf("ptrSize=%d 缓冲长度=%d want=%d", tc.ptrSize, len(buf), wantSize)
			}
			if got := binary.LittleEndian.Uint32(buf[0:4]); got != 3 {
				t.Fatalf("ptrSize=%d Flags=%d want=3", tc.ptrSize, got)
			}
			wantBytes := uint32(2 * (len(encoded) - 1))
			if got := binary.LittleEndian.Uint32(buf[tc.lenOffset : tc.lenOffset+4]); got != wantBytes {
				t.Fatalf("ptrSize=%d FileNameLength=%d want=%d", tc.ptrSize, got, wantBytes)
			}
			decoded := make([]uint16, len(encoded))
			for i := range decoded {
				decoded[i] = binary.LittleEndian.Uint16(buf[tc.nameOffset+2*i : tc.nameOffset+2*i+2])
			}
			if decoded[len(decoded)-1] != 0 {
				t.Fatalf("ptrSize=%d 缺少末尾 NUL", tc.ptrSize)
			}
			if got := string(utf16.Decode(decoded[:len(decoded)-1])); got != path {
				t.Fatalf("ptrSize=%d 解码路径=%q want=%q", tc.ptrSize, got, path)
			}
		}
	})

	t.Run("max-valid-32768-units", func(t *testing.T) {
		name := make([]uint16, 32768)
		for i := 0; i < len(name)-1; i++ {
			name[i] = 'x'
		}
		buf, err := encodeWindowsRenameInfo(name, 8)
		if err != nil {
			t.Fatalf("边界长度 32768 应通过: %v", err)
		}
		if len(buf) != 20+2*32768 {
			t.Fatalf("边界缓冲长度不符: got=%d", len(buf))
		}
		if got := binary.LittleEndian.Uint32(buf[16:20]); got != 2*32767 {
			t.Fatalf("边界 FileNameLength=%d want=%d", got, 2*32767)
		}
	})
}

func TestEncodeWindowsRenameInfoInvalidCases(t *testing.T) {
	tooLong := make([]uint16, 32769)
	for i := 0; i < len(tooLong)-1; i++ {
		tooLong[i] = 'x'
	}

	cases := []struct {
		name    string
		input   []uint16
		ptrSize int
	}{
		{name: "ptrSize-0", input: []uint16{'a', 0}, ptrSize: 0},
		{name: "ptrSize-2", input: []uint16{'a', 0}, ptrSize: 2},
		{name: "ptrSize-16", input: []uint16{'a', 0}, ptrSize: 16},
		{name: "nil-slice", input: nil, ptrSize: 8},
		{name: "empty-slice", input: []uint16{}, ptrSize: 8},
		{name: "single-nul", input: []uint16{0}, ptrSize: 8},
		{name: "single-char-no-nul", input: []uint16{'a'}, ptrSize: 8},
		{name: "double-nul-empty-name", input: []uint16{0, 0}, ptrSize: 8},
		{name: "double-nul-32bit", input: []uint16{0, 0}, ptrSize: 4},
		{name: "embedded-nul", input: []uint16{'a', 0, 'b', 0}, ptrSize: 8},
		{name: "missing-trailing-nul", input: []uint16{'a', 'b'}, ptrSize: 8},
		{name: "over-32768-units", input: tooLong, ptrSize: 8},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := encodeWindowsRenameInfo(tc.input, tc.ptrSize)
			if err == nil || len(buf) != 0 {
				t.Fatalf("非法输入未被拒绝: bufLen=%d err=%v", len(buf), err)
			}
			if model.CodeOf(err) != model.CodeInvalidRequest {
				t.Fatalf("错误码不符: got=%s want=%s", model.CodeOf(err), model.CodeInvalidRequest)
			}
		})
	}
}
