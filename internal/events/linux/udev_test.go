package linux

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/model"
)

func TestUdevVersionReadinessCompatibility(t *testing.T) {
	for _, v := range []string{"252\n", "255\n", "255.4\n", "257\n", "258\n", "259\n", "260\n"} {
		if err := checkUdevVersion([]byte(v)); err != nil {
			t.Fatalf("systemd >= 252 应通过版本校验: %q %v", v, err)
		}
	}
	for _, v := range []string{"251\n", "249\n", "0\n", "", "garbage", "252.\n", "v252\n", "252 extra\n"} {
		if err := checkUdevVersion([]byte(v)); model.CodeOf(err) != model.CodeUnsupportedVersion {
			t.Fatalf("低于252或无效版本未拒绝: %q %v", v, err)
		}
	}
}

func TestUSBDatabaseAndDRMSeparation(t *testing.T) {
	devices, err := parseUSBDatabase([]byte(usbDatabase + "P: /devices/drm/card0\nE: SUBSYSTEM=drm\nE: DEVPATH=/devices/drm/card0\n\n"))
	if err != nil || len(devices) != 1 || devices["/devices/usb1/1-2"].VendorID != 0x1234 {
		t.Fatalf("数据库解析错误: %+v %v", devices, err)
	}
	for _, fields := range []map[string]string{
		{"ACTION": "change", "SUBSYSTEM": "drm", "DEVPATH": "/devices/drm/card0"},
		{"ACTION": "add", "SUBSYSTEM": "usb", "DEVTYPE": "usb_interface", "DEVPATH": "/devices/usb1/1-2:1.0"},
	} {
		r, err := parseUdevRecord(fields)
		if err != nil || r != nil {
			t.Fatalf("显示变化/USB接口被当成USB设备: %+v %v", r, err)
		}
	}
	if _, err := parseUdevRecord(map[string]string{"ACTION": "add", "SUBSYSTEM": "usb", "DEVTYPE": "usb_device", "DEVPATH": "/devices/x", "PRODUCT": "wrong"}); err == nil {
		t.Fatal("缺失身份被伪造为零")
	}
}

func TestConfirmedEmptyUSBDistinctFromUnknown(t *testing.T) {
	devices, err := parseUSBDatabase(nil)
	if err != nil || devices == nil || len(devices) != 0 {
		t.Fatalf("已确认空列表语义错误: %+v %v", devices, err)
	}
}

func TestUdevControlSocketMustHaveLiveKernelListener(t *testing.T) {
	live := []byte("Num RefCount Protocol Flags Type St Inode Path\n000: 00000002 00000000 00010000 0005 01 123 /run/udev/control\n")
	if !hasUdevListener(live) {
		t.Fatal("活跃的udev顺序包监听者未识别")
	}
	for _, data := range [][]byte{nil, []byte("000: 00000002 00000000 00000000 0005 01 123 /run/udev/control\n"), []byte("000: 00000002 00000000 00010000 0005 01 123 /other/socket\n")} {
		if hasUdevListener(data) {
			t.Fatal("残留路径或其他socket被当成udev服务")
		}
	}
}

func TestCheckUdevInfrastructureWithoutPID1Netns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix domain socket udev 基础设施夹具仅在 Unix 运行")
	}
	// unix socket 路径受 sun_path 长度限制，使用短目录避免 macOS 路径超长。
	dir, err := os.MkdirTemp("/tmp", "dk-udev-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "control")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	procUnix := filepath.Join(dir, "unix")
	live := "Num RefCount Protocol Flags Type St Inode Path\n000: 00000002 00000000 00010000 0005 01 123 " + sockPath + "\n"
	if err := os.WriteFile(procUnix, []byte(live), 0600); err != nil {
		t.Fatal(err)
	}
	// 不依赖 /proc/1/ns/net（非 root 在 Linux 会触发 EACCES），在 macOS 下也能直接验证正向路径。
	if err := checkUdevInfrastructure(sockPath, procUnix); err != nil {
		t.Fatalf("活跃监听者且无 /proc/1/ns/net 时不应失败: %v", err)
	}

	dead := "Num RefCount Protocol Flags Type St Inode Path\n000: 00000002 00000000 00000000 0005 01 123 " + sockPath + "\n"
	if err := os.WriteFile(procUnix, []byte(dead), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkUdevInfrastructure(sockPath, procUnix); model.CodeOf(err) != model.CodeDaemonUnavailable {
		t.Fatalf("无活跃监听者应返回 CodeDaemonUnavailable: %v", err)
	}
}

func TestParseUSBDatabaseStreamFiltersHugeNonUSBRecords(t *testing.T) {
	var b strings.Builder
	// 1) 超 1 MiB 非 USB 杂项记录（带前置 U:/T:，且含超 64KiB 单行与畸形行，必须直接跳过）。
	b.WriteString("P: /devices/pci0000:00/huge-prefixed\n")
	b.WriteString("U: pci\n")
	b.WriteString("E: BIG_LINE=")
	b.WriteString(strings.Repeat("a", 80<<10))
	b.WriteByte('\n')
	b.WriteString("MALFORMED_LINE_AFTER_SKIP\n\n")

	// 2) 无前置 U:/T: 但字母序前置大属性的非 USB 记录（非消费键不计入缓存上限）。
	b.WriteString("P: /devices/drm/huge-late\n")
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&b, "E: AAA_EXTRA_%02d=%s\n", i, strings.Repeat("b", 60<<10))
	}
	b.WriteString("E: SUBSYSTEM=drm\n")
	b.WriteString("E: BIG_AFTER_SUBSYS=")
	b.WriteString(strings.Repeat("c", 80<<10))
	b.WriteString("\n\n")

	// 3) 合法 USB 设备应不受前面 > 1 MiB 非 USB 记录影响。
	b.WriteString(usbDatabase)

	devices, err := parseUSBDatabaseStream(strings.NewReader(b.String()))
	if err != nil {
		t.Fatalf("流式过滤超 1 MiB 非 USB 记录失败: %v", err)
	}
	if len(devices) != 1 || devices["/devices/usb1/1-2"].Serial != "original" {
		t.Fatalf("未正确提取合法 USB 设备: %+v", devices)
	}
}

func TestParseUSBDatabaseStreamEnforcesBounds(t *testing.T) {
	// 单行超 64KiB（未跳过）应有界拒绝。
	oversizedLine := "P: /devices/usb1/1-1\nE: SUBSYSTEM=usb\nE: DEVTYPE=usb_device\nE: ID_SERIAL_SHORT=" + strings.Repeat("x", maxUdevLineBytes+1) + "\n\n"
	if _, err := parseUSBDatabaseStream(strings.NewReader(oversizedLine)); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超长 USB 行未拒绝: %v", err)
	}

	// 单记录累计 7 键属性超 64KiB 应有界拒绝。
	oversizedRecord := "P: /devices/usb1/1-1\nE: SUBSYSTEM=usb\nE: DEVTYPE=usb_device\n" +
		"E: ID_SERIAL_SHORT=" + strings.Repeat("s", 40<<10) + "\n" +
		"E: PRODUCT=" + strings.Repeat("p", 40<<10) + "\n\n"
	if _, err := parseUSBDatabaseStream(strings.NewReader(oversizedRecord)); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("超 64KiB USB 记录未拒绝: %v", err)
	}

	// USB 总数超过 4096 应有界拒绝。
	var many strings.Builder
	for i := 0; i <= maxUSBDevices; i++ {
		fmt.Fprintf(&many, "P: /devices/usb1/dev-%d\nE: SUBSYSTEM=usb\nE: DEVTYPE=usb_device\nE: PRODUCT=1234/5678/100\n\n", i)
	}
	if _, err := parseUSBDatabaseStream(strings.NewReader(many.String())); model.CodeOf(err) != model.CodeMessageTooLarge {
		t.Fatalf("USB 总数超 %d 未拒绝: %v", maxUSBDevices, err)
	}
}
