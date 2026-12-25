package linux

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
	"github.com/orzlee/displayKvm/internal/model"
)

var (
	displayHeader = regexp.MustCompile(`^Display ([1-9][0-9]*)$`)
	i2cPath       = regexp.MustCompile(`^/dev/i2c-(0|[1-9][0-9]{0,2})$`)
	manufacturer  = regexp.MustCompile(`^[A-Z]{3}$`)
	connectorName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	connectorID   = regexp.MustCompile(`^-?[0-9]+$`)
	inputValue    = regexp.MustCompile(`^x([0-9a-fA-F]{1,4})$`)
	cncByteValue  = regexp.MustCompile(`^x([0-9a-fA-F]{1,2})$`)
)

type displayBlock struct {
	active        bool
	valid         bool
	bus           string
	name          string
	mfg           string
	serial        string
	monitorSeen   bool
	connectorSeen bool
	idSeen        bool
}

// parseDisplays只接受2.2.7-release的简洁枚举字段；该版本除旧文档示例中的
// I2C bus/Monitor外，还输出drm_connector_id及可选DRM connector。
// 显示序号仅用于检测损坏输出，连接器可能因重复EDID被上游误关联，均不用于选屏。
// 总线只标识当前候选，不能作为持久身份；任何异常都丢弃整个结果，避免部分列表误绑定。
func parseDisplays(output CommandOutput) ([]model.Device, error) {
	text := strings.TrimSpace(output.Stdout)
	if text == "No displays found." {
		return []model.Device{}, nil
	}
	if text == "" || !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\x1b") {
		return nil, invalidOutput("枚举显示器", output, nil)
	}
	devices := make([]model.Device, 0)
	seenBuses := make(map[string]bool)
	seenOrdinals := make(map[uint64]bool)
	var block displayBlock
	// 按块完成后才添加候选；非工作状态即使带有有效EDID，也不能获得读写资格。
	finish := func() error {
		if !block.active {
			return nil
		}
		if block.bus != "" {
			if seenBuses[block.bus] {
				return model.NewError(model.CodeIdentityAmbiguous, "ddcutil返回重复I2C总线，不能唯一选择显示器", nil)
			}
			seenBuses[block.bus] = true
		}
		if !block.valid {
			return nil
		}
		// 部分 ddcutil 2.x/3.x 版本或无 DRM 关联环境可能省略 drm_connector_id，
		// 只要具备有效 I2C bus 与 Monitor 身份字段即满足选屏所需事实。
		if block.bus == "" || !block.monitorSeen {
			return invalidOutput("枚举显示器，设备字段缺失", output, nil)
		}
		// 部分显示器型号段为空；在块结束时统一回退总线名，兼容 Monitor 早于 I2C bus 的字段顺序。
		name := block.name
		if name == "" {
			name = strings.TrimPrefix(block.bus, "/dev/")
		}
		devices = append(devices, model.Device{
			BackendID: strings.TrimPrefix(block.bus, "/dev/"),
			Name:      name,
			Identity: model.IdentityHints{
				Manufacturer: block.mfg,
				Serial:       block.serial,
				Path:         block.bus,
			},
		})
		return nil
	}
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if parts := displayHeader.FindStringSubmatch(line); parts != nil {
			if err := finish(); err != nil {
				return nil, err
			}
			ordinal, err := strconv.ParseUint(parts[1], 10, 64)
			if err != nil {
				return nil, invalidOutput("枚举显示器，显示序号无效", output, err)
			}
			if seenOrdinals[ordinal] {
				return nil, model.NewError(model.CodeIdentityAmbiguous, "ddcutil返回重复显示序号，不能确认枚举完整性", nil)
			}
			seenOrdinals[ordinal] = true
			block = displayBlock{active: true, valid: true}
			continue
		}
		switch line {
		case "Invalid display", "Busy display", "Removed display", "Phantom display", "DDC_disabled":
			if err := finish(); err != nil {
				return nil, err
			}
			block = displayBlock{active: true}
			continue
		}
		if !block.active {
			return nil, invalidOutput("枚举显示器，字段缺少设备头", output, nil)
		}
		key, value, found := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !found || key == "" {
			return nil, invalidOutput("枚举显示器，未知行", output, nil)
		}
		switch key {
		case "I2C bus":
			parts := i2cPath.FindStringSubmatch(value)
			if parts == nil || block.bus != "" {
				return nil, invalidOutput("枚举显示器，总线格式无效或重复", output, nil)
			}
			bus, err := strconv.ParseUint(parts[1], 10, 8)
			if err != nil {
				return nil, invalidOutput("枚举显示器，总线超出2.2.7支持范围", output, err)
			}
			block.bus = "/dev/i2c-" + strconv.FormatUint(bus, 10)
		case "Monitor":
			parts := strings.SplitN(value, ":", 3)
			if block.monitorSeen || len(parts) != 3 || !manufacturer.MatchString(parts[0]) {
				return nil, invalidOutput("枚举显示器，身份字段无效或重复", output, nil)
			}
			block.monitorSeen = true
			block.mfg, block.name, block.serial = parts[0], strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
		case "DRM connector":
			if block.connectorSeen || !connectorName.MatchString(value) {
				return nil, invalidOutput("枚举显示器，连接器字段无效或重复", output, nil)
			}
			block.connectorSeen = true
		case "drm_connector_id":
			id, err := strconv.ParseInt(value, 10, 32)
			if block.idSeen || !connectorID.MatchString(value) || err != nil || id < -1 {
				return nil, invalidOutput("枚举显示器，连接器编号无效或重复", output, err)
			}
			block.idSeen = true
		case "Associated non-phantom display":
			if block.valid || value == "" {
				return nil, invalidOutput("枚举显示器，影子设备关联无效", output, nil)
			}
		default:
			// 忽略 ddcutil 2.x/3.x 在 detect --brief 中新增的非关键 key: value 辅助字段，
			// 保持关键身份字段（I2C bus / Monitor / DRM connector / drm_connector_id）严格校验。
			continue
		}
	}
	if err := finish(); err != nil {
		return nil, err
	}
	return devices, nil
}

func parseInput(output CommandOutput) (uint16, error) {
	text := strings.TrimSpace(output.Stdout)
	if strings.ContainsAny(text, "\r\n") {
		return 0, invalidOutput("读取输入，响应不是单条记录", output, nil)
	}
	fields := strings.Fields(text)
	if len(fields) < 4 || fields[0] != "VCP" || fields[1] != "60" {
		// 2.2.7的ERR合并了不支持与其他通信失败，不能把它解释成硬件明确不支持。
		return 0, invalidOutput("读取输入，缺少有效VCP观测", output, nil)
	}
	switch fields[2] {
	case "SNC":
		if len(fields) != 4 {
			return 0, invalidOutput("读取输入，缺少有效VCP观测", output, nil)
		}
		parts := inputValue.FindStringSubmatch(fields[3])
		if parts == nil {
			return 0, invalidOutput("读取输入，数值格式无效", output, nil)
		}
		value, err := strconv.ParseUint(parts[1], 16, 16)
		if err != nil || value == 0 {
			return 0, invalidOutput("读取输入，数值超出有效输入范围", output, err)
		}
		return uint16(value), nil
	case "CNC":
		// 默认 ddcutil 静态将 0x60 归类为 SNC，仅用户自定义 UDF 覆盖时可能返回 7 字段 CNC。
		rawBytes, err := parseCNCBytes(fields, "读取输入", output)
		if err != nil {
			return 0, err
		}
		value := uint16(rawBytes[2])<<8 | uint16(rawBytes[3])
		if value == 0 {
			return 0, invalidOutput("读取输入，数值超出有效输入范围", output, nil)
		}
		return value, nil
	default:
		return 0, invalidOutput("读取输入，缺少有效VCP观测", output, nil)
	}
}

// parseVCP解析ddcutil getvcp --terse的通用单行输出：
// 连续特性为"VCP <HEX> C <cur> <max>"，简单非连续特性为"VCP <HEX> SNC x<hex>"，
// 复杂非连续特性为"VCP <HEX> CNC x<mh> x<ml> x<sh> x<sl>"。
// 与输入切换不同，亮度/音量/静音均合法取0值，因此各格式均允许value==0。
func parseVCP(output CommandOutput, code uint8) (model.VCPObservation, error) {
	text := strings.TrimSpace(output.Stdout)
	if strings.ContainsAny(text, "\r\n") {
		return model.VCPObservation{}, invalidOutput("读取VCP特性，响应不是单条记录", output, nil)
	}
	fields := strings.Fields(text)
	if len(fields) < 4 || fields[0] != "VCP" {
		return model.VCPObservation{}, invalidOutput("读取VCP特性，缺少有效VCP观测", output, nil)
	}
	if len(fields[1]) == 0 || len(fields[1]) > 2 {
		return model.VCPObservation{}, invalidOutput("读取VCP特性，特性码格式无效", output, nil)
	}
	parsedCode, err := strconv.ParseUint(fields[1], 16, 8)
	if err != nil || uint8(parsedCode) != code {
		return model.VCPObservation{}, invalidOutput("读取VCP特性，响应特性码与请求不一致", output, err)
	}
	switch fields[2] {
	case "C":
		if len(fields) != 5 {
			return model.VCPObservation{}, invalidOutput("读取VCP特性，连续特性字段数无效", output, nil)
		}
		current, okCur := parseDecimalUint16(fields[3])
		maximum, okMax := parseDecimalUint16(fields[4])
		if !okCur || !okMax {
			return model.VCPObservation{}, invalidOutput("读取VCP特性，连续数值格式无效", output, nil)
		}
		var maxValue *uint16
		if maximum > 0 {
			maxCopy := maximum
			maxValue = &maxCopy
		}
		return model.VCPObservation{Code: code, Value: current, MaxValue: maxValue}, nil
	case "SNC":
		if len(fields) != 4 {
			return model.VCPObservation{}, invalidOutput("读取VCP特性，非连续特性字段数无效", output, nil)
		}
		parts := inputValue.FindStringSubmatch(fields[3])
		if parts == nil {
			return model.VCPObservation{}, invalidOutput("读取VCP特性，非连续数值格式无效", output, nil)
		}
		value, err := strconv.ParseUint(parts[1], 16, 16)
		if err != nil {
			return model.VCPObservation{}, invalidOutput("读取VCP特性，非连续数值超出范围", output, err)
		}
		return model.VCPObservation{Code: code, Value: uint16(value)}, nil
	case "CNC":
		rawBytes, err := parseCNCBytes(fields, "读取VCP特性", output)
		if err != nil {
			return model.VCPObservation{}, err
		}
		// CNC 4 字节为 (mh, ml, sh, sl)，mh/ml 可能为 xff xff 或厂商位域，不能当作十进制上限，强制保持 MaxValue=nil。
		value := uint16(rawBytes[2])<<8 | uint16(rawBytes[3])
		return model.VCPObservation{Code: code, Value: value, MaxValue: nil}, nil
	default:
		return model.VCPObservation{}, invalidOutput("读取VCP特性，缺少有效VCP观测", output, nil)
	}
}

func parseCNCBytes(fields []string, stage string, output CommandOutput) ([4]uint8, error) {
	var rawBytes [4]uint8
	if len(fields) != 7 {
		return rawBytes, invalidOutput(stage+"，复杂非连续特性字段数无效", output, nil)
	}
	for i := range rawBytes {
		parts := cncByteValue.FindStringSubmatch(fields[3+i])
		if parts == nil {
			return rawBytes, invalidOutput(stage+"，复杂非连续数值格式无效", output, nil)
		}
		v, err := strconv.ParseUint(parts[1], 16, 8)
		if err != nil {
			return rawBytes, invalidOutput(stage+"，复杂非连续数值超出单字节范围", output, err)
		}
		rawBytes[i] = uint8(v)
	}
	return rawBytes, nil
}

func parseDecimalUint16(text string) (uint16, bool) {
	if text == "" {
		return 0, false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	value, err := strconv.ParseUint(text, 10, 16)
	if err != nil {
		return 0, false
	}
	return uint16(value), true
}

func invalidOutput(stage string, output CommandOutput, cause error) error {
	if cause == nil {
		cause = errors.New("命令输出不符合已核对的ddcutil 2.2.7格式")
	}
	// 仅对双流文本按4096B截断，严禁重建cause以免破坏%w错误链。
	truncStdout := cmdrun.TruncateDiag(output.Stdout, cmdrun.MaxDiagBytes)
	truncStderr := cmdrun.TruncateDiag(output.Stderr, cmdrun.MaxDiagBytes)
	wrapped := fmt.Errorf("stdout=%q stderr=%q: %w", truncStdout, truncStderr, cause)
	// 路径、序列号及外部程序原始输出只保留在不序列化的根因中，避免进入公共响应。
	err := model.NewError(model.CodeTransport, "ddcutil"+stage+"输出无效，不能据此确认操作结果", wrapped)
	slog.Warn("ddcutil输出解析无效", "backend", "linux", "stage", stage, "code", model.CodeOf(err), "error", err, "cause", cmdrun.TruncateDiag(wrapped.Error(), cmdrun.MaxDiagBytes))
	return err
}
