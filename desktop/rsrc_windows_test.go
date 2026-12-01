package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestWindowsSysoAndIconAssets(t *testing.T) {
	// 1. 核验矢量源文件存在且包含有效 SVG 根节点
	for _, svgPath := range []string{
		"assets/icons/app-icon.svg",
		"assets/icons/tray-template.svg",
	} {
		raw, err := os.ReadFile(svgPath)
		if err != nil {
			t.Fatalf("读取矢量图标失败 %s：%v", svgPath, err)
		}
		if !strings.Contains(string(raw), "<svg") || !strings.Contains(string(raw), "</svg>") {
			t.Fatalf("矢量图标内容无效 %s", svgPath)
		}
	}

	// 2. 核验 macOS AppIcon.icns 魔数头、长度与标准多尺寸块
	verifyAppIconICNS(t, "build/darwin/AppIcon.icns")

	// 3. 核验 macOS Info.plist 已声明 CFBundleIconFile = AppIcon
	plistBytes, err := os.ReadFile("build/darwin/Info.plist")
	if err != nil {
		t.Fatalf("读取 Info.plist 失败：%v", err)
	}
	plistText := string(plistBytes)
	if !strings.Contains(plistText, "<key>CFBundleIconFile</key>") || !strings.Contains(plistText, "<string>AppIcon</string>") {
		t.Fatal("build/darwin/Info.plist 缺少 CFBundleIconFile=AppIcon 声明")
	}

	// 4. 核验 Windows appicon.ico（16/24/32/48/64/128/256 多分辨率）
	icoPayloads := verifyAppIconICO(t, "build/windows/appicon.ico", []int{16, 24, 32, 48, 64, 128, 256})

	// 5. 核验 amd64 / arm64 两份 .syso 的 COFF 头、重定位类型与 RT_GROUP_ICON 资源 ID=3 硬门禁
	verifyWindowsSyso(t, "rsrc_windows_amd64.syso", 0x8664, 0x0003, 3, icoPayloads)
	verifyWindowsSyso(t, "rsrc_windows_arm64.syso", 0xAA64, 0x0002, 3, icoPayloads)
}

func verifyAppIconICNS(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	if len(data) < 8 || string(data[:4]) != "icns" {
		t.Fatalf("%s 缺少有效 icns 魔数头：len=%d", path, len(data))
	}
	totalLen := binary.BigEndian.Uint32(data[4:8])
	if int(totalLen) != len(data) {
		t.Fatalf("%s 头声明长度与文件实际长度不符：header=%d actual=%d", path, totalLen, len(data))
	}
	chunks := map[string]int{}
	for off := 8; off < len(data); {
		if off+8 > len(data) {
			t.Fatalf("%s 在偏移 %d 处块头截断", path, off)
		}
		chunkType := string(data[off : off+4])
		chunkLen := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if chunkLen < 8 || off+chunkLen > len(data) {
			t.Fatalf("%s 块 %q 长度非法：%d", path, chunkType, chunkLen)
		}
		chunks[chunkType] = chunkLen
		off += chunkLen
	}
	// iconutil 对 16..1024 标准 iconset 会生成涵盖 16/32/64/128/256/512/1024 的块类型
	for _, required := range []string{"ic07", "ic08", "ic09", "ic10", "ic11", "ic12", "ic13", "ic14"} {
		if chunks[required] <= 8 {
			t.Fatalf("%s 缺少必需图标块 %s（现有块：%v）", path, required, chunks)
		}
	}
}

func verifyAppIconICO(t *testing.T, path string, wantSizes []int) [][]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	if len(data) < 6 || string(data[:4]) != "\x00\x00\x01\x00" {
		t.Fatalf("%s ICO 魔数头无效", path)
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count != len(wantSizes) {
		t.Fatalf("%s ICO 条目数不符：got=%d want=%d", path, count, len(wantSizes))
	}
	if len(data) < 6+count*16 {
		t.Fatalf("%s ICO 目录截断", path)
	}

	gotSizes := make([]int, 0, count)
	payloads := make([][]byte, 0, count)
	for i := range count {
		entry := data[6+i*16 : 6+(i+1)*16]
		w := int(entry[0])
		if w == 0 {
			w = 256
		}
		h := int(entry[1])
		if h == 0 {
			h = 256
		}
		if w != h {
			t.Fatalf("%s ICO 第 %d 项非正方形：%dx%d", path, i, w, h)
		}
		sz := binary.LittleEndian.Uint32(entry[8:12])
		off := binary.LittleEndian.Uint32(entry[12:16])
		if int(off+sz) > len(data) || sz < 40 {
			t.Fatalf("%s ICO 第 %d 项越界：off=%d sz=%d len=%d", path, i, off, sz, len(data))
		}
		payload := data[off : off+sz]
		if bytes.HasPrefix(payload, []byte("\x89PNG\r\n\x1a\n")) {
			img, err := png.Decode(bytes.NewReader(payload))
			if err != nil {
				t.Fatalf("%s ICO 第 %d 项 PNG 载荷解码失败：%v", path, i, err)
			}
			if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
				t.Fatalf("%s ICO 第 %d 项 PNG 尺寸与目录不符：got=%v want=%dx%d", path, i, img.Bounds(), w, h)
			}
		} else {
			// 32-bit BGRA DIB：BITMAPINFOHEADER(40B)，biHeight = 2 * h
			biSize := binary.LittleEndian.Uint32(payload[0:4])
			biWidth := int(binary.LittleEndian.Uint32(payload[4:8]))
			biHeight := int(binary.LittleEndian.Uint32(payload[8:12]))
			biBitCount := binary.LittleEndian.Uint16(payload[14:16])
			if biSize != 40 || biWidth != w || biHeight != h*2 || biBitCount != 32 {
				t.Fatalf("%s ICO 第 %d 项 DIB 头无效：size=%d w=%d h=%d bpp=%d", path, i, biSize, biWidth, biHeight, biBitCount)
			}
		}
		gotSizes = append(gotSizes, w)
		payloads = append(payloads, payload)
	}
	if !slices.Equal(gotSizes, wantSizes) {
		t.Fatalf("%s ICO 分辨率列表不符：got=%v want=%v", path, gotSizes, wantSizes)
	}
	return payloads
}

func verifyWindowsSyso(t *testing.T, path string, wantMachine uint16, wantRelocType uint16, wantGroupID uint32, wantPayloads [][]byte) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	if len(data) < 60 {
		t.Fatalf("%s COFF 文件过短：len=%d", path, len(data))
	}

	// COFF File Header
	machine := binary.LittleEndian.Uint16(data[0:2])
	numSections := binary.LittleEndian.Uint16(data[2:4])
	if machine != wantMachine {
		t.Fatalf("%s COFF Machine 不符：got=0x%04x want=0x%04x", path, machine, wantMachine)
	}
	if numSections != 1 {
		t.Fatalf("%s COFF 节数量应为 1：got=%d", path, numSections)
	}

	// Section Header ".rsrc"
	sectName := strings.TrimRight(string(data[20:28]), "\x00")
	if sectName != ".rsrc" {
		t.Fatalf("%s 节名应为 .rsrc：got=%q", path, sectName)
	}
	rawSize := binary.LittleEndian.Uint32(data[36:40])
	rawPtr := binary.LittleEndian.Uint32(data[40:44])
	relocPtr := binary.LittleEndian.Uint32(data[44:48])
	numRelocs := int(binary.LittleEndian.Uint16(data[52:54]))
	if int(rawPtr+rawSize) > len(data) || int(relocPtr)+numRelocs*10 > len(data) {
		t.Fatalf("%s COFF 节或重定位表越界", path)
	}

	relocSet := map[uint32]bool{}
	for i := range numRelocs {
		rOff := int(relocPtr) + i*10
		va := binary.LittleEndian.Uint32(data[rOff : rOff+4])
		rType := binary.LittleEndian.Uint16(data[rOff+8 : rOff+10])
		if rType != wantRelocType {
			t.Fatalf("%s 第 %d 条重定位类型不符：got=0x%04x want=0x%04x", path, i, rType, wantRelocType)
		}
		relocSet[va] = true
	}

	rsrc := data[rawPtr : rawPtr+rawSize]
	const (
		rtIcon      = 3
		rtGroupIcon = 14
		subdirFlag  = 0x80000000
	)

	// 解析 3 级资源目录树（Type -> ID -> Lang）
	typeEntries := readResDirEntries(t, path, rsrc, 0)
	iconMap := map[uint32][]byte{}
	groupMap := map[uint32][]byte{}

	for _, te := range typeEntries {
		if te.offset&subdirFlag == 0 {
			t.Fatalf("%s 顶层资源类型 %d 未指向子目录", path, te.id)
		}
		idEntries := readResDirEntries(t, path, rsrc, te.offset&^subdirFlag)
		for _, ie := range idEntries {
			if ie.offset&subdirFlag == 0 {
				t.Fatalf("%s 资源 (%d, %d) 未指向语言子目录", path, te.id, ie.id)
			}
			langEntries := readResDirEntries(t, path, rsrc, ie.offset&^subdirFlag)
			if len(langEntries) != 1 {
				t.Fatalf("%s 资源 (%d, %d) 语言条目数异常：%d", path, te.id, ie.id, len(langEntries))
			}
			deOff := langEntries[0].offset
			if deOff&subdirFlag != 0 || int(deOff+16) > len(rsrc) {
				t.Fatalf("%s 资源 (%d, %d) 数据项偏移非法：0x%x", path, te.id, ie.id, deOff)
			}
			if !relocSet[deOff] {
				t.Fatalf("%s 资源 (%d, %d) 数据项偏移 0x%x 缺少 ADDR32NB 重定位", path, te.id, ie.id, deOff)
			}
			payloadOff := binary.LittleEndian.Uint32(rsrc[deOff : deOff+4])
			payloadSz := binary.LittleEndian.Uint32(rsrc[deOff+4 : deOff+8])
			if int(payloadOff+payloadSz) > len(rsrc) {
				t.Fatalf("%s 资源 (%d, %d) 载荷越界", path, te.id, ie.id)
			}
			payload := rsrc[payloadOff : payloadOff+payloadSz]
			switch te.id {
			case rtIcon:
				iconMap[ie.id] = payload
			case rtGroupIcon:
				groupMap[ie.id] = payload
			}
		}
	}

	// 硬门禁断言：RT_GROUP_ICON 必须固定为资源 ID=3（对齐 Wails v3 LoadIconWithResourceID(handle, 3)）
	groupPayload, ok := groupMap[wantGroupID]
	if !ok || len(groupMap) != 1 {
		t.Fatalf("%s RT_GROUP_ICON 资源 ID 必须唯一且为 %d：got keys=%v", path, wantGroupID, groupMap)
	}
	wantGroupLen := 6 + len(wantPayloads)*14
	if len(groupPayload) != wantGroupLen {
		t.Fatalf("%s RT_GROUP_ICON 长度不符：got=%d want=%d", path, len(groupPayload), wantGroupLen)
	}
	if binary.LittleEndian.Uint16(groupPayload[0:2]) != 0 ||
		binary.LittleEndian.Uint16(groupPayload[2:4]) != 1 ||
		int(binary.LittleEndian.Uint16(groupPayload[4:6])) != len(wantPayloads) {
		t.Fatalf("%s GRPICONDIR 头无效", path)
	}

	for i, wantPayload := range wantPayloads {
		entryOff := 6 + i*14
		nID := uint32(binary.LittleEndian.Uint16(groupPayload[entryOff+12 : entryOff+14]))
		gotPayload, exists := iconMap[nID]
		if !exists {
			t.Fatalf("%s GRPICONDIR 第 %d 项引用的 RT_ICON ID=%d 不存在", path, i, nID)
		}
		if !bytes.Equal(gotPayload, wantPayload) {
			t.Fatalf("%s RT_ICON ID=%d 内容与 appicon.ico 第 %d 项不一致", path, nID, i)
		}
	}
}

type resDirEntry struct {
	id     uint32
	offset uint32
}

func readResDirEntries(t *testing.T, path string, rsrc []byte, off uint32) []resDirEntry {
	t.Helper()
	if int(off+16) > len(rsrc) {
		t.Fatalf("%s 资源目录头越界：off=0x%x", path, off)
	}
	named := int(binary.LittleEndian.Uint16(rsrc[off+12 : off+14]))
	byID := int(binary.LittleEndian.Uint16(rsrc[off+14 : off+16]))
	total := named + byID
	if int(off)+16+total*8 > len(rsrc) {
		t.Fatalf("%s 资源目录条目越界：off=0x%x total=%d", path, off, total)
	}
	out := make([]resDirEntry, 0, total)
	for i := range total {
		eOff := int(off) + 16 + i*8
		out = append(out, resDirEntry{
			id:     binary.LittleEndian.Uint32(rsrc[eOff : eOff+4]),
			offset: binary.LittleEndian.Uint32(rsrc[eOff+4 : eOff+8]),
		})
	}
	return out
}
