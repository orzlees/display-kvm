package linux

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/orzlee/displayKvm/internal/model"
)

type udevRecord struct {
	kind       model.EventKind
	device     model.USBDevice
	identified bool
}

const (
	minSystemdMajorVersion = 252
	maxUdevLineBytes       = 64 << 10
	maxUdevRecordBytes     = 64 << 10
	maxUSBDevices          = 4096
)

func isASCIIUint(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseSystemdMajor 解析 systemd 主版本号（兼容 "252" 与 "255.4" 形式）。
// Debian 12 / Ubuntu 24.04 及更新发行版均已提供 >= 252 的 udevadm/busctl 就绪协议，
// 放宽为主版本 >= 252 可避免主流 Linux 发行版因非 257/258 被误拒。
func parseSystemdMajor(token string) (int, error) {
	majorStr, rest, hasDot := strings.Cut(token, ".")
	if !isASCIIUint(majorStr) {
		return 0, model.NewError(model.CodeUnsupportedVersion, "systemd版本格式无效", nil)
	}
	if hasDot {
		for _, segment := range strings.Split(rest, ".") {
			if !isASCIIUint(segment) {
				return 0, model.NewError(model.CodeUnsupportedVersion, "systemd版本格式无效", nil)
			}
			if _, err := strconv.Atoi(segment); err != nil {
				return 0, model.NewError(model.CodeUnsupportedVersion, "systemd版本格式无效", err)
			}
		}
	}
	major, err := strconv.Atoi(majorStr)
	if err != nil {
		return 0, model.NewError(model.CodeUnsupportedVersion, "systemd版本格式无效", err)
	}
	if major < minSystemdMajorVersion {
		return 0, model.NewError(model.CodeUnsupportedVersion, "需要systemd 252及以上版本", nil)
	}
	return major, nil
}

func checkUdevVersion(data []byte) error {
	v := strings.TrimSpace(string(data))
	if _, err := parseSystemdMajor(v); err != nil {
		return model.NewError(model.CodeUnsupportedVersion, "udevadm就绪协议要求systemd 252及以上版本", err)
	}
	return nil
}

func udevInfrastructure() error {
	return checkUdevInfrastructure("/run/udev/control", "/proc/net/unix")
}

func checkUdevInfrastructure(controlPath, procUnixPath string) error {
	info, err := os.Stat(controlPath)
	if err != nil {
		return commandError(context.Background(), err, "无法确认udev服务控制socket")
	}
	if info.Mode()&os.ModeSocket == 0 {
		return model.NewError(model.CodeDaemonUnavailable, "udev控制路径不是服务socket", nil)
	}
	file, err := os.Open(procUnixPath)
	if err != nil {
		return commandError(context.Background(), err, "无法核查udev控制socket是否仍有监听者")
	}
	data, readErr := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	closeErr := file.Close()
	if readErr != nil {
		return model.NewError(model.CodeIO, "读取udev服务监听状态失败", readErr)
	}
	if closeErr != nil {
		return model.NewError(model.CodeIO, "关闭udev服务状态句柄失败", closeErr)
	}
	if len(data) > 1<<20 {
		return model.NewError(model.CodeMessageTooLarge, "系统Unix socket状态超过容量限制", nil)
	}
	// /proc/net/unix 已表明监听者位于当前网络命名空间，无需再访问非 root 常遭 EACCES 的 /proc/1/ns/net。
	if !hasUdevListenerFor(data, controlPath) {
		return model.NewError(model.CodeDaemonUnavailable, "udev控制socket没有当前网络命名空间中的活跃监听者", nil)
	}
	return nil
}

func hasUdevListener(data []byte) bool {
	return hasUdevListenerFor(data, "/run/udev/control")
}

func hasUdevListenerFor(data []byte, controlPath string) bool {
	// 文件系统里可能遗留已经没有服务进程持有的socket。读取内核监听表而非向
	// root控制接口发送ping，可以识别这种缺席，同时不要求提升普通用户权限。
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 8 || fields[7] != controlPath || fields[4] != "0005" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err == nil && flags&0x10000 != 0 {
			return true
		}
	}
	return false
}

func parseUdevRecord(fields map[string]string) (*udevRecord, error) {
	if fields["SUBSYSTEM"] != "usb" || fields["DEVTYPE"] != "usb_device" {
		return nil, nil
	}
	var kind model.EventKind
	switch fields["ACTION"] {
	case "add":
		kind = model.EventUSBAdded
	case "remove":
		kind = model.EventUSBRemoved
	default:
		return nil, nil
	}
	p := fields["DEVPATH"]
	if !strings.HasPrefix(p, "/devices/") || path.Clean(p) != p || len(p) > 1024 {
		return nil, model.NewError(model.CodeUnsupportedProtocol, "udev设备路径缺失或无效", nil)
	}
	r := &udevRecord{kind: kind, device: model.USBDevice{Path: p, Serial: fields["ID_SERIAL_SHORT"]}}
	if len(r.device.Serial) > 1024 {
		return nil, model.NewError(model.CodeMessageTooLarge, "USB序列号超过容量限制", nil)
	}
	vendor, product := fields["ID_VENDOR_ID"], fields["ID_MODEL_ID"]
	if vendor == "" || product == "" {
		if raw := fields["PRODUCT"]; raw != "" {
			parts := strings.Split(raw, "/")
			if len(parts) != 3 {
				return nil, model.NewError(model.CodeUnsupportedProtocol, "USB PRODUCT属性格式无效", nil)
			}
			vendor, product = parts[0], parts[1]
		}
	}
	if vendor == "" && product == "" && kind == model.EventUSBRemoved {
		return r, nil
	}
	v, e1 := strconv.ParseUint(vendor, 16, 16)
	pn, e2 := strconv.ParseUint(product, 16, 16)
	if e1 != nil || e2 != nil {
		return nil, model.NewError(model.CodeUnsupportedProtocol, "USB设备缺少有效VID/PID身份", nil)
	}
	r.device.VendorID, r.device.ProductID, r.identified = uint16(v), uint16(pn), true
	return r, nil
}

func isKeptUdevKey(key string) bool {
	switch key {
	case "DEVPATH", "SUBSYSTEM", "DEVTYPE", "ID_SERIAL_SHORT", "ID_VENDOR_ID", "ID_MODEL_ID", "PRODUCT":
		return true
	default:
		return false
	}
}

// readUdevLine 读取单行（去掉结尾 \n 与可选 \r）。skip 为 true 时直接丢弃超长非 USB 行，保证 O(1) 内存。
func readUdevLine(reader *bufio.Reader, lineBuf *[]byte, skip bool) (string, bool, error) {
	if skip {
		empty := true
		for {
			chunk, err := reader.ReadSlice('\n')
			trimmed := bytes.TrimSuffix(chunk, []byte{'\n'})
			trimmed = bytes.TrimSuffix(trimmed, []byte{'\r'})
			if len(trimmed) > 0 {
				empty = false
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if err == io.EOF {
				if empty {
					return "", true, nil
				}
				return "skip", false, nil
			}
			if err != nil {
				return "", false, model.NewError(model.CodeIO, "读取udev数据库失败", err)
			}
			if empty {
				return "", false, nil
			}
			return "skip", false, nil
		}
	}
	*lineBuf = (*lineBuf)[:0]
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(*lineBuf)+len(chunk) > maxUdevLineBytes {
			// 允许仅结尾换行符落在 maxUdevLineBytes+1 字节处。
			trimmed := bytes.TrimSuffix(chunk, []byte{'\n'})
			trimmed = bytes.TrimSuffix(trimmed, []byte{'\r'})
			if len(*lineBuf)+len(trimmed) > maxUdevLineBytes {
				return "", false, model.NewError(model.CodeMessageTooLarge, "udev数据库行超过限制", nil)
			}
		}
		*lineBuf = append(*lineBuf, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if len(*lineBuf) == 0 {
				return "", true, nil
			}
			trimmed := bytes.TrimSuffix(*lineBuf, []byte{'\r'})
			return string(trimmed), false, nil
		}
		if err != nil {
			return "", false, model.NewError(model.CodeIO, "读取udev数据库失败", err)
		}
		trimmed := bytes.TrimSuffix(*lineBuf, []byte{'\n'})
		trimmed = bytes.TrimSuffix(trimmed, []byte{'\r'})
		return string(trimmed), false, nil
	}
}

func parseUSBDatabaseStream(r io.Reader) (map[string]model.USBDevice, error) {
	devices := make(map[string]model.USBDevice)
	fields := make(map[string]string, 8)
	recordBytes := 0
	skip := false
	resetRecord := func() {
		clear(fields)
		recordBytes = 0
	}
	setField := func(key, value string) error {
		nextBytes := recordBytes
		if prev, exists := fields[key]; exists {
			nextBytes -= len(prev)
		} else {
			nextBytes += len(key)
		}
		nextBytes += len(value)
		if nextBytes > maxUdevRecordBytes {
			return model.NewError(model.CodeMessageTooLarge, "udev数据库记录属性超过容量限制", nil)
		}
		fields[key] = value
		recordBytes = nextBytes
		return nil
	}
	flush := func() error {
		defer func() {
			skip = false
			resetRecord()
		}()
		if skip || len(fields) == 0 {
			return nil
		}
		if fields["SUBSYSTEM"] != "usb" || fields["DEVTYPE"] != "usb_device" {
			return nil
		}
		fields["ACTION"] = "add"
		rec, err := parseUdevRecord(fields)
		if err != nil {
			return err
		}
		if rec != nil {
			if _, exists := devices[rec.device.Path]; !exists && len(devices) >= maxUSBDevices {
				return model.NewError(model.CodeMessageTooLarge, "USB设备总数超过容量限制", nil)
			}
			devices[rec.device.Path] = rec.device
		}
		return nil
	}

	reader := bufio.NewReaderSize(r, 4096)
	lineBuf := make([]byte, 0, 256)
	for {
		line, eof, err := readUdevLine(reader, &lineBuf, skip)
		if err != nil {
			return nil, err
		}
		if eof {
			break
		}
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		if skip {
			continue
		}
		if len(line) < 3 || line[1:3] != ": " || line[0] < 'A' || line[0] > 'Z' {
			return nil, model.NewError(model.CodeUnsupportedProtocol, "udev数据库记录格式无效", nil)
		}
		switch line[0] {
		case 'P':
			if err := setField("DEVPATH", line[3:]); err != nil {
				return nil, err
			}
		case 'U':
			// 前置 U:/T: 标记可在扫描属性前排除非 USB 记录，避免无意义解析与缓存。
			if line[3:] != "usb" {
				skip = true
				resetRecord()
			}
		case 'T':
			if line[3:] != "usb_device" {
				skip = true
				resetRecord()
			}
		case 'E':
			key, value, ok := strings.Cut(line[3:], "=")
			if !ok {
				return nil, model.NewError(model.CodeUnsupportedProtocol, "udev数据库属性格式错误", nil)
			}
			if (key == "SUBSYSTEM" && value != "usb") || (key == "DEVTYPE" && value != "usb_device") {
				skip = true
				resetRecord()
				continue
			}
			if isKeptUdevKey(key) {
				if err := setField(key, value); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return devices, nil
}

func parseUSBDatabase(data []byte) (map[string]model.USBDevice, error) {
	return parseUSBDatabaseStream(bytes.NewReader(data))
}
