package host

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

type recordingTrayIconTarget struct {
	template []byte
	icon     []byte
	darkIcon []byte
}

func (r *recordingTrayIconTarget) SetTemplateIcon(icon []byte) { r.template = icon }
func (r *recordingTrayIconTarget) SetIcon(icon []byte)         { r.icon = icon }
func (r *recordingTrayIconTarget) SetDarkModeIcon(icon []byte) { r.darkIcon = icon }

func TestEmbeddedTrayIconsAreValidBinaries(t *testing.T) {
	// 1. macOS 模板 PNG：必须是可解码的 44x44 单色黑色带透明通道 PNG
	darwinImg, err := png.Decode(bytes.NewReader(trayDarwinTemplateIcon))
	if err != nil {
		t.Fatalf("macOS 托盘模板 PNG 解码失败：%v", err)
	}
	if darwinImg.Bounds().Dx() != 44 || darwinImg.Bounds().Dy() != 44 {
		t.Fatalf("macOS 模板图标尺寸应为 44x44：got=%v", darwinImg.Bounds())
	}
	nonTransparent := 0
	for y := darwinImg.Bounds().Min.Y; y < darwinImg.Bounds().Max.Y; y++ {
		for x := darwinImg.Bounds().Min.X; x < darwinImg.Bounds().Max.X; x++ {
			r, g, b, a := darwinImg.At(x, y).RGBA()
			if a > 0 {
				nonTransparent++
				if r != 0 || g != 0 || b != 0 {
					t.Fatalf("macOS Template 图标只能包含单色黑色像素：(%d,%d) rgba=(%d,%d,%d,%d)", x, y, r, g, b, a)
				}
			}
		}
	}
	if nonTransparent == 0 {
		t.Fatal("macOS 模板图标不能为空白图")
	}

	// 2. Linux 高对比度 PNG
	linuxImg, err := png.Decode(bytes.NewReader(trayLinuxIcon))
	if err != nil {
		t.Fatalf("Linux 托盘 PNG 解码失败：%v", err)
	}
	if linuxImg.Bounds().Dx() < 16 || linuxImg.Bounds().Dy() < 16 {
		t.Fatalf("Linux 托盘图标尺寸过小：%v", linuxImg.Bounds())
	}

	// 3. Windows 浅/深双版 ICO：核验头结构与内嵌 16x16 / 32x32 PNG 资源
	for name, data := range map[string][]byte{
		"windows_light": trayWindowsLightIcon,
		"windows_dark":  trayWindowsDarkIcon,
	} {
		verifyICO(t, name, data)
	}
	if bytes.Equal(trayWindowsLightIcon, trayWindowsDarkIcon) {
		t.Fatal("Windows 浅色与深色任务栏 ICO 必须有所区分")
	}
}

func verifyICO(t *testing.T, name string, data []byte) {
	t.Helper()
	if len(data) < 6 || string(data[:4]) != "\x00\x00\x01\x00" {
		t.Fatalf("%s ICO 头无效：len=%d", name, len(data))
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count < 1 || len(data) < 6+count*16 {
		t.Fatalf("%s ICO 目录项数量无效：count=%d len=%d", name, count, len(data))
	}
	for i := range count {
		entry := data[6+i*16 : 6+(i+1)*16]
		size := binary.LittleEndian.Uint32(entry[8:12])
		offset := binary.LittleEndian.Uint32(entry[12:16])
		if int(offset+size) > len(data) {
			t.Fatalf("%s ICO 第 %d 项越界：offset=%d size=%d len=%d", name, i, offset, size, len(data))
		}
		img, err := png.Decode(bytes.NewReader(data[offset : offset+size]))
		if err != nil {
			t.Fatalf("%s ICO 第 %d 项 PNG 载荷无效：%v", name, i, err)
		}
		wantW := int(entry[0])
		if wantW == 0 {
			wantW = 256
		}
		if img.Bounds().Dx() != wantW {
			t.Fatalf("%s ICO 第 %d 项尺寸与目录头不符：got=%d want=%d", name, i, img.Bounds().Dx(), wantW)
		}
	}
}

func TestApplyTrayIconsSelectsPlatformStrategy(t *testing.T) {
	darwin := &recordingTrayIconTarget{}
	applyTrayIcons(darwin, "darwin")
	if len(darwin.template) == 0 || len(darwin.icon) != 0 || len(darwin.darkIcon) != 0 {
		t.Fatal("macOS 托盘必须只调用 SetTemplateIcon")
	}

	win := &recordingTrayIconTarget{}
	applyTrayIcons(win, "windows")
	if len(win.template) != 0 || !bytes.Equal(win.icon, trayWindowsLightIcon) || !bytes.Equal(win.darkIcon, trayWindowsDarkIcon) {
		t.Fatal("Windows 托盘必须同时配置浅色 ICO 与深色 ICO")
	}

	linux := &recordingTrayIconTarget{}
	applyTrayIcons(linux, "linux")
	if len(linux.template) != 0 || !bytes.Equal(linux.icon, trayLinuxIcon) || len(linux.darkIcon) != 0 {
		t.Fatal("Linux 托盘必须调用 SetIcon 并使用高对比度 PNG")
	}
}
