package linux

import (
	"errors"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
	"github.com/orzlee/displayKvm/internal/model"
)

// 样本按2.2.7-release的i2c_report_active_bus简洁输出构造，包含新版连接器字段；
// 测试不调用ddcutil，不把文档中旧版省略字段的示例当作本版本的完整输出。
const displayFixture = "Display 1\n   I2C bus: /dev/i2c-7\n   DRM connector: card0-DP-1\n   drm_connector_id: 95\n   Monitor: DEL:DELL P2411H:SERIAL7\n"

// 3.0.2样本由官方源码i2c_report_active_bus的简洁格式构造，非实机采集。
// DRM connector可省略，drm_connector_id仍必须存在；两版共享解析器，不能放宽未知字段。
const displayFixture302 = "Display 1\n   I2C bus: /dev/i2c-7\n   drm_connector_id: -1\n   Monitor: DEL:DELL P2411H:SERIAL7\n"

func TestParseDisplays302SourceFormatAndAbnormalFields(t *testing.T) {
	for _, text := range []string{
		displayFixture302,
		strings.ReplaceAll(displayFixture302, "   drm_connector_id:", "   DRM connector: card0-DP-1\n   drm_connector_id:"),
		strings.ReplaceAll(displayFixture302, "   drm_connector_id: -1\n", ""),
		strings.ReplaceAll(displayFixture, "   drm_connector_id: 95\n", ""),
		displayFixture302 + "   Future field: value\n   MCCS version: 2.2\n",
	} {
		devices, err := parseDisplays(CommandOutput{Stdout: text})
		if err != nil || len(devices) != 1 || devices[0] != fixtureDevice() {
			t.Fatalf("合法 2.x/3.x 格式（含可选 drm_connector_id 及未知辅助字段）应解析成功：%+v %v", devices, err)
		}
	}
	for _, text := range []string{
		strings.ReplaceAll(displayFixture302, "drm_connector_id: -1", "drm_connector_id: -2"),
		strings.ReplaceAll(displayFixture302, "drm_connector_id: -1", "drm_connector_id: unknown"),
		strings.ReplaceAll(displayFixture302, "   Monitor:", "   DRM connector: card0/DP-1\n   Monitor:"),
		displayFixture302 + "   drm_connector_id: 95\n",
		displayFixture302 + "   : empty-key\n",
	} {
		devices, err := parseDisplays(CommandOutput{Stdout: text})
		if model.CodeOf(err) != model.CodeTransport || len(devices) != 0 {
			t.Fatalf("异常关键字段不得返回部分设备：%+v %v", devices, err)
		}
	}
}

func TestParseDisplaysKeepsSeparateBusesAndMissingSerials(t *testing.T) {
	text := strings.ReplaceAll(displayFixture, ":SERIAL7", ":") + "\n" +
		"Display 2\n I2C bus: /dev/i2c-8\n drm_connector_id: 0\n Monitor: DEL:DELL P2411H:\n"
	devices, err := parseDisplays(CommandOutput{Stdout: text})
	if err != nil || len(devices) != 2 {
		t.Fatalf("相同型号及空序列号仍须保留两个候选：%+v, %v", devices, err)
	}
	if devices[0].BackendID != "i2c-7" || devices[1].BackendID != "i2c-8" || devices[0].Identity.Path != "/dev/i2c-7" {
		t.Fatalf("设备必须按总线标识而非易变显示序号选择：%+v", devices)
	}
	if devices[0].Identity.Manufacturer != "DEL" || devices[0].Identity.Serial != "" || devices[0].Name != "DELL P2411H" || devices[0].Identity.ProductCode != "" || devices[0].Identity.EDIDSHA256 != "" {
		t.Fatalf("只填实际取得的身份字段，不能把型号冒充产品代码或EDID：%+v", devices[0])
	}
}

func TestParseDisplaysRejectsAmbiguousAndMalformedOutput(t *testing.T) {
	tests := []struct {
		name string
		text string
		code model.ErrorCode
	}{
		{"empty", "", model.CodeTransport},
		{"unknown_line", displayFixture + "unrecognized output\n", model.CodeTransport},
		{"missing_bus", strings.ReplaceAll(displayFixture, "   I2C bus: /dev/i2c-7\n", ""), model.CodeTransport},
		{"missing_monitor", strings.ReplaceAll(displayFixture, "   Monitor: DEL:DELL P2411H:SERIAL7\n", ""), model.CodeTransport},
		{"bad_bus", strings.ReplaceAll(displayFixture, "/dev/i2c-7", "/dev/i2c-7;reboot"), model.CodeTransport},
		{"large_bus", strings.ReplaceAll(displayFixture, "/dev/i2c-7", "/dev/i2c-256"), model.CodeTransport},
		{"duplicate_bus", displayFixture + strings.ReplaceAll(displayFixture, "Display 1", "Display 2"), model.CodeIdentityAmbiguous},
		{"duplicate_ordinal", displayFixture + strings.ReplaceAll(displayFixture, "i2c-7", "i2c-8"), model.CodeIdentityAmbiguous},
		{"duplicate_field", strings.ReplaceAll(displayFixture, "   Monitor:", "   I2C bus: /dev/i2c-9\n   Monitor:"), model.CodeTransport},
		{"bad_monitor", strings.ReplaceAll(displayFixture, "DEL:DELL P2411H:SERIAL7", "DEL:missing-delimiter"), model.CodeTransport},
		{"nul", displayFixture + "\x00", model.CodeTransport},
		{"partial_empty_marker", displayFixture + "No displays found.\n", model.CodeTransport},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			devices, err := parseDisplays(CommandOutput{Stdout: tt.text})
			if model.CodeOf(err) != tt.code || len(devices) != 0 {
				t.Fatalf("异常枚举不得返回部分设备：devices=%+v err=%v want=%s", devices, err, tt.code)
			}
		})
	}
}

func TestParseDisplaysExplicitEmptyAndInvalidBlocks(t *testing.T) {
	devices, err := parseDisplays(CommandOutput{Stdout: "No displays found.\n"})
	if err != nil || len(devices) != 0 {
		t.Fatalf("明确无设备应为空列表：%+v %v", devices, err)
	}
	invalid := "Invalid display\n I2C bus: /dev/i2c-8\n drm_connector_id: 0\n Monitor: DEL:DELL P2411H:SERIAL8\n"
	devices, err = parseDisplays(CommandOutput{Stdout: displayFixture + "\n" + invalid})
	if err != nil || len(devices) != 1 || devices[0].BackendID != "i2c-7" {
		t.Fatalf("无效DDC对象不得被当作可操作显示器：%+v %v", devices, err)
	}
	devices, err = parseDisplays(CommandOutput{Stdout: invalid})
	if err != nil || len(devices) != 0 {
		t.Fatalf("仅有明确无效对象时不得虚构设备：%+v %v", devices, err)
	}
}

func TestParseInputUsesHexAndRejectsUnknownStatus(t *testing.T) {
	for text, want := range map[string]uint16{
		"VCP 60 SNC x11\n":             17,
		"VCP 60 SNC x0f\n":             15,
		"VCP 60 SNC xFFFF\n":           65535,
		"VCP 60 CNC xff xff x00 x11\n": 17,
		"VCP 60 CNC x01 x02 x0f x12\n": 0x0f12,
		"VCP 60 CNC x0 x0 x0 xf\n":     15,
	} {
		value, err := parseInput(CommandOutput{Stdout: text})
		if err != nil || value != want {
			t.Fatalf("SNC/CNC值按十六进制解码：%q => %d %v", text, value, err)
		}
	}
	for _, text := range []string{
		"",
		"VCP 60 ERR\n",
		"VCP 60 C 17 100\n",
		"VCP 61 SNC x11\n",
		"VCP 60 SNC 17\n",
		"VCP 60 SNC x00\n",
		"VCP 60 SNC x10000\n",
		"VCP 60 SNC x11 extra\n",
		"VCP 60 CNC xff xff x00 x00\n",
		"VCP 60 CNC xff xff x00\n",
		"VCP 60 CNC xff xff x00 x11 x22\n",
		"VCP 60 CNC x100 x00 x00 x11\n",
		"VCP 60 CNC 00 x00 x00 x11\n",
		"VCP 60\nSNC x11\n",
		"VCP 60 SNC x11\nVCP 60 SNC x12\n",
	} {
		if _, err := parseInput(CommandOutput{Stdout: text}); model.CodeOf(err) != model.CodeTransport {
			t.Fatalf("未知/异常读回不能宣称成功或不支持：%q %v", text, err)
		}
	}
}

func TestParseVCPContinuousAndSimpleNonContinuous(t *testing.T) {
	obs, err := parseVCP(CommandOutput{Stdout: "VCP 10 C 50 100\n"}, model.VCPBrightness)
	if err != nil || obs.Code != model.VCPBrightness || obs.Value != 50 || obs.MaxValue == nil || *obs.MaxValue != 100 {
		t.Fatalf("连续特性解析失败：%+v err=%v", obs, err)
	}
	zeroC, err := parseVCP(CommandOutput{Stdout: "VCP 10 C 0 100\n"}, model.VCPBrightness)
	if err != nil || zeroC.Value != 0 || zeroC.MaxValue == nil || *zeroC.MaxValue != 100 {
		t.Fatalf("连续特性0值应合法：%+v err=%v", zeroC, err)
	}
	snc, err := parseVCP(CommandOutput{Stdout: "VCP 8D SNC x01\n"}, model.VCPMute)
	if err != nil || snc.Code != model.VCPMute || snc.Value != 1 || snc.MaxValue != nil {
		t.Fatalf("简单非连续特性解析失败：%+v err=%v", snc, err)
	}
	zeroSNC, err := parseVCP(CommandOutput{Stdout: "VCP 8d SNC x00\n"}, model.VCPMute)
	if err != nil || zeroSNC.Value != 0 || zeroSNC.MaxValue != nil {
		t.Fatalf("非连续特性0值应合法：%+v err=%v", zeroSNC, err)
	}
	for _, tc := range []struct {
		code uint8
		text string
	}{
		{model.VCPBrightness, ""},
		{model.VCPBrightness, "VCP 10 ERR\n"},
		{model.VCPBrightness, "VCP 12 C 50 100\n"},
		{model.VCPBrightness, "VCP 10 C 50\n"},
		{model.VCPBrightness, "VCP 10 C -1 100\n"},
		{model.VCPBrightness, "VCP 10 C 50 65536\n"},
		{model.VCPMute, "VCP 8D SNC 01\n"},
		{model.VCPMute, "VCP 8D SNC x10000\n"},
		{model.VCPBrightness, "VCP 10 C 50 100\nVCP 10 C 60 100\n"},
		{model.VCPBrightness, "VCP 10 CNC x00 x00 x00\n"},
		{model.VCPBrightness, "VCP 10 CNC x00 x00 x00 x01 x02\n"},
		{model.VCPBrightness, "VCP 10 CNC 00 x00 x00 x01\n"},
		{model.VCPBrightness, "VCP 10 CNC xzz x00 x00 x01\n"},
		{model.VCPBrightness, "VCP 10 CNC x100 x00 x00 x01\n"},
		{model.VCPBrightness, "VCP 10 CNC x00 x100 x00 x01\n"},
		{model.VCPBrightness, "VCP 10 CNC x00 x00 x100 x01\n"},
		{model.VCPBrightness, "VCP 10 CNC x00 x00 x00 x100\n"},
	} {
		if _, err := parseVCP(CommandOutput{Stdout: tc.text}, tc.code); model.CodeOf(err) != model.CodeTransport {
			t.Fatalf("异常VCP输出应被拒绝：code=0x%02X text=%q err=%v", tc.code, tc.text, err)
		}
	}
}

func TestParseDisplaysEmptyModelFallbackAndFieldOrder(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{"empty_model_bus_first", "Display 1\n   I2C bus: /dev/i2c-7\n   Monitor: DEL::SERIAL7\n"},
		{"empty_model_monitor_first", "Display 1\n   Monitor: DEL::SERIAL7\n   I2C bus: /dev/i2c-7\n"},
		{"whitespace_model_monitor_first", "Display 1\n   Monitor: DEL:   :SERIAL7\n   I2C bus: /dev/i2c-7\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			devices, err := parseDisplays(CommandOutput{Stdout: tt.text})
			if err != nil || len(devices) != 1 {
				t.Fatalf("空型号应回退总线名：devices=%+v err=%v", devices, err)
			}
			if devices[0].Name != "i2c-7" || devices[0].BackendID != "i2c-7" || devices[0].Identity.Manufacturer != "DEL" || devices[0].Identity.Serial != "SERIAL7" {
				t.Fatalf("回退字段不符：%+v", devices[0])
			}
		})
	}
	// 仍须拒绝非法厂商码与缺失三段冒号分隔。
	for _, bad := range []string{
		"Display 1\n   I2C bus: /dev/i2c-7\n   Monitor: del::SERIAL7\n",
		"Display 1\n   I2C bus: /dev/i2c-7\n   Monitor: DEL:\n",
	} {
		if _, err := parseDisplays(CommandOutput{Stdout: bad}); model.CodeOf(err) != model.CodeTransport {
			t.Fatalf("非法Monitor字段仍应被拒绝：%q err=%v", bad, err)
		}
	}
}

func TestParseVCPContinuousZeroMaxAndCNC(t *testing.T) {
	for _, text := range []string{"VCP 10 C 0 0\n", "VCP 10 C 5 0\n"} {
		obs, err := parseVCP(CommandOutput{Stdout: text}, model.VCPBrightness)
		if err != nil || obs.MaxValue != nil {
			t.Fatalf("C格式maximum==0应返回MaxValue==nil：%q => %+v err=%v", text, obs, err)
		}
	}
	cncCases := []struct {
		text string
		want uint16
	}{
		{"VCP 10 CNC xff xff x00 x32\n", 0x0032},
		{"VCP 10 CNC x01 x02 x0a x0b\n", 0x0a0b},
		{"VCP 10 CNC x0 x1 x2 xf\n", 0x020f},
		{"VCP 10 CNC xff xff x00 x00\n", 0x0000},
	}
	for _, tc := range cncCases {
		obs, err := parseVCP(CommandOutput{Stdout: tc.text}, model.VCPBrightness)
		if err != nil || obs.Value != tc.want || obs.MaxValue != nil {
			t.Fatalf("CNC解析失败：%q => %+v err=%v want=%#x max=nil", tc.text, obs, err, tc.want)
		}
	}
}

func TestInvalidOutputTruncatesStreamsAndPreservesCauseChain(t *testing.T) {
	sentinel := errors.New("底层解析哨兵")
	bigOut := strings.Repeat("a", cmdrun.MaxDiagBytes*2)
	bigErr := strings.Repeat("b", cmdrun.MaxDiagBytes*2)
	err := invalidOutput("测试阶段", CommandOutput{Stdout: bigOut, Stderr: bigErr}, sentinel)
	if !errors.Is(err, sentinel) {
		t.Fatalf("必须保留%%w原始错误链：%v", err)
	}
	cause := errors.Unwrap(err)
	if cause == nil || len(cause.Error()) >= len(bigOut)+len(bigErr) {
		t.Fatalf("双流诊断输出应已截断：len=%d", len(cause.Error()))
	}
	if !strings.Contains(cause.Error(), "[已截断]") {
		t.Fatalf("截断后应含截断标记：%q", cause.Error())
	}
}
