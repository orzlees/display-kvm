// Package darwin提供用户显式配置的外部m1ddc适配，不安装、搜索或注册工具。
// 工具具备命令不等于显示器链路已验证；具体SoC、端口、扩展坞和显示器仍需实测。
package darwin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/backend"
	"github.com/orzlee/displayKvm/internal/model"
)

// Backend仅适配Apple Silicon上的m1ddc命令。每次操作重新枚举并用UUID选择，
// 不保存原生句柄，也不负责上层唯一写入者的排队、重试或持久身份匹配。
type Backend struct {
	toolPath string
	runner   CommandRunner
	goos     string
	goarch   string
}

var (
	_ backend.Backend       = (*Backend)(nil)
	_ backend.VCPController = (*Backend)(nil)
)

// New要求用户提供可执行文件的绝对路径；空路径保持未配置，不查询PATH。
// runner为nil时使用标准库执行器；注入实现也必须在返回前完成取消和资源清理。
// 当前进程在Rosetta下报告amd64时保守拒绝，不据此宣称Intel或转译执行受支持。
func New(toolPath string, runner CommandRunner) *Backend {
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Backend{toolPath: toolPath, runner: runner, goos: runtime.GOOS, goarch: runtime.GOARCH}
}

func (b *Backend) Name() string { return "darwin" }

func (b *Backend) availability(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return model.NewError(model.CodeCanceled, "m1ddc操作在启动命令前已取消或超时", err)
	}
	if b.goos != "darwin" || b.goarch != "arm64" {
		return model.NewError(model.CodeBackendUnavailable, "m1ddc后端仅适用于macOS Apple Silicon；Intel及其他运行架构未支持", nil)
	}
	if !filepath.IsAbs(b.toolPath) || strings.IndexByte(b.toolPath, 0) >= 0 {
		return model.NewError(model.CodeBackendUnavailable, "m1ddc未配置有效绝对路径，请显式指定用户自备的可执行文件", nil)
	}
	if b.runner == nil {
		return model.NewError(model.CodeBackendUnavailable, "m1ddc命令执行器未配置", nil)
	}
	return nil
}

func (b *Backend) Enumerate(ctx context.Context) ([]model.Device, error) {
	output, err := b.run(ctx, "枚举显示器", "display", "list")
	if err != nil {
		// 上游无外接屏时以非零退出返回这条明确文本；仅识别这一完整输出，
		// 工具缺失、权限拒绝、取消或其他枚举失败不能被当成空列表吞掉。
		if model.CodeOf(err) == model.CodeTransport && strings.TrimSpace(output.Stdout) == "No external display found, aborting" && strings.TrimSpace(output.Stderr) == "" {
			slog.Debug("m1ddc未检测到外接显示器", "backend", b.Name(), "displays", 0)
			return []model.Device{}, nil
		}
		slog.Warn("m1ddc枚举显示器失败", "backend", b.Name(), "code", model.CodeOf(err), "error", err)
		return nil, err
	}
	devices, err := parseDisplays(output)
	if err != nil {
		slog.Warn("解析m1ddc显示器枚举输出失败", "backend", b.Name(), "code", model.CodeOf(err), "error", err)
		return nil, err
	}
	slog.Debug("m1ddc枚举显示器完成", "backend", b.Name(), "displays", len(devices))
	return devices, nil
}

// Capabilities报告当前工具和枚举对象可用时本适配器能执行的协议，不探测或
// 推断具体链路是否接受DDC。CanReadInput仅保留标准VCP 0x60读回能力；
// LG专用输入协议（lg_input_alt）在实测硬件（如LG ULTRAGEAR）上执行m1ddc get input-alt
// 会返回非端口编号的状态值（如63328而非144/145/208/209），不具备可靠读回，
// 因此ReadInput对ProtocolLGInputAlt一律返回unsupported_operation（与Windows后端一致）。
// LG alternate只在方案显式选择时使用，品牌、OS和枚举成功均不作为硬件支持证据。
func (b *Backend) Capabilities(ctx context.Context, device model.Device) (model.DeviceCapabilities, error) {
	if err := b.validateDevice(ctx, device); err != nil {
		return model.DeviceCapabilities{UnavailableReason: err.Error()}, err
	}
	return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP, model.ProtocolLGInputAlt}, CanReadInput: true}, nil
}

func (b *Backend) ReadInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.InputObservation, error) {
	if err := scheme.Validate(); err != nil {
		return model.InputObservation{}, err
	}
	if err := b.availability(ctx); err != nil {
		return model.InputObservation{}, err
	}
	if scheme.Protocol == model.ProtocolLGInputAlt {
		// 实测LG显示器经m1ddc get input-alt返回的状态值（如63328）并非真实端口编号，
		// 不能作为切屏写后确认或预览恢复依据；与Windows后端保持一致，直接拒绝私有协议读回。
		return model.InputObservation{}, model.NewError(model.CodeUnsupportedOperation, "LG专用输入协议（lg_input_alt）未提供可靠读回，不能用于预览预读或自动确认", nil)
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.InputObservation{}, err
	}
	field, err := inputField(scheme.Protocol)
	if err != nil {
		return model.InputObservation{}, err
	}
	output, err := b.run(ctx, "读取输入", "display", device.BackendID, "get", field)
	if err != nil {
		slog.Warn("m1ddc读取显示器输入失败", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "code", model.CodeOf(err), "error", err)
		return model.InputObservation{}, err
	}
	valueText := strings.TrimSpace(output.Stdout)
	value, parseErr := strconv.ParseUint(valueText, 10, 16)
	if parseErr != nil || value == 0 || !decimalDigits(valueText) {
		return model.InputObservation{}, invalidOutput("读取输入", output, parseErr)
	}
	input := uint16(value)
	slog.Debug("m1ddc读取显示器输入完成", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", input)
	return model.InputObservation{Value: &input, ObservedAt: time.Now()}, nil
}

func (b *Backend) SetInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.WriteReceipt, error) {
	if err := scheme.Validate(); err != nil {
		return model.WriteReceipt{}, err
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.WriteReceipt{}, err
	}
	field, err := inputField(scheme.Protocol)
	if err != nil {
		return model.WriteReceipt{}, err
	}
	value := strconv.FormatUint(uint64(scheme.Value), 10)
	output, err := b.run(ctx, "发送输入切换", "display", device.BackendID, "set", field, value)
	if err != nil {
		// 进程失败或被终止不能撤销已经送达显示器的DDC；也不能证明尚未发送。
		// 失败时不填发送时间，上层须保留原错误并按unknown处理不确定提交，禁止盲重试。
		slog.Warn("m1ddc发送输入切换失败", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", scheme.Value, "code", model.CodeOf(err), "error", err)
		return model.WriteReceipt{}, err
	}
	if strings.TrimSpace(output.Stdout) != "Writing "+value {
		return model.WriteReceipt{}, invalidOutput("发送输入切换，无法确认提交", output, nil)
	}
	// 上游Writing和零退出只提供传输提交证据，不能推出读回相同或画面已切换。
	// 时间记录于命令成功完成后；后续确认必须再取得不早于此时间的独立读回。
	slog.Info("m1ddc已提交显示器输入切换", "backend", b.Name(), "device_id", device.BackendID, "protocol", scheme.Protocol, "value", scheme.Value)
	return model.WriteReceipt{SentAt: time.Now()}, nil
}

func inputField(protocol model.InputProtocol) (string, error) {
	switch protocol {
	case model.ProtocolVCP:
		return "input", nil
	case model.ProtocolLGInputAlt:
		return "input-alt", nil
	default:
		return "", model.NewError(model.CodeUnsupportedProtocol, "m1ddc后端不支持该输入协议", nil)
	}
}

// GetVCP将标准MCCS VCP码映射为m1ddc子命令名并依次读取当前值与最大值。
// 允许0值（如0%亮度、0音量）；max失败时若未取消则退化为MaxValue=nil，避免非连续特性误报整体失败。
func (b *Backend) GetVCP(ctx context.Context, device model.Device, code uint8) (model.VCPObservation, error) {
	if err := b.availability(ctx); err != nil {
		return model.VCPObservation{}, err
	}
	field, err := vcpField(code)
	if err != nil {
		return model.VCPObservation{}, err
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.VCPObservation{}, err
	}
	output, err := b.run(ctx, "读取VCP特性", "display", device.BackendID, "get", field)
	if err != nil {
		slog.Warn("m1ddc读取VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "code", model.CodeOf(err), "error", err)
		return model.VCPObservation{}, err
	}
	valueText := strings.TrimSpace(output.Stdout)
	value, parseErr := strconv.ParseUint(valueText, 10, 16)
	if parseErr != nil || !decimalDigits(valueText) {
		return model.VCPObservation{}, invalidOutput("读取VCP特性", output, parseErr)
	}
	observation := model.VCPObservation{
		Code:       code,
		Value:      uint16(value),
		ObservedAt: time.Now(),
	}
	maxOutput, maxErr := b.run(ctx, "读取VCP最大值", "display", device.BackendID, "max", field)
	if maxErr != nil {
		if ctx.Err() != nil {
			return observation, maxErr
		}
		slog.Debug("m1ddc读取VCP最大值降级忽略", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", observation.Value)
		return observation, nil
	}
	maxText := strings.TrimSpace(maxOutput.Stdout)
	if decimalDigits(maxText) {
		if maxValue, err := strconv.ParseUint(maxText, 10, 16); err == nil && maxValue > 0 {
			m := uint16(maxValue)
			observation.MaxValue = &m
		}
	}
	slog.Debug("m1ddc读取VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", observation.Value, "has_max", observation.MaxValue != nil)
	return observation, nil
}

// SetVCP使用十进制参数调用m1ddc set命令（m1ddc通过atoi解析参数，不能传十六进制），允许写入0值。
func (b *Backend) SetVCP(ctx context.Context, device model.Device, code uint8, value uint16) error {
	if err := b.availability(ctx); err != nil {
		return err
	}
	field, err := vcpField(code)
	if err != nil {
		return err
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return err
	}
	valueText := strconv.FormatUint(uint64(value), 10)
	output, err := b.run(ctx, "写入VCP特性", "display", device.BackendID, "set", field, valueText)
	if err != nil {
		slog.Warn("m1ddc写入VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", value, "code", model.CodeOf(err), "error", err)
		return err
	}
	if strings.TrimSpace(output.Stdout) != "Writing "+valueText {
		return invalidOutput("写入VCP特性，无法确认提交", output, nil)
	}
	slog.Debug("m1ddc写入VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", fmt.Sprintf("0x%02X", code), "value", value)
	return nil
}

// vcpField按随包m1ddc v1.3.1的attrCodeFromCommand白名单映射标准DDC地址0x51特性码；
// 未知特性码不能透传原始字节，必须明确返回unsupported_operation。
func vcpField(code uint8) (string, error) {
	switch code {
	case model.VCPBrightness:
		return "luminance", nil
	case model.VCPContrast:
		return "contrast", nil
	case 0x16:
		return "red", nil
	case 0x18:
		return "green", nil
	case 0x1A:
		return "blue", nil
	case 0x60:
		return "input", nil
	case model.VCPVolume:
		return "volume", nil
	case model.VCPMute:
		return "mute", nil
	case 0xD6:
		return "standby", nil
	case 0xE7:
		return "kvm", nil
	case 0xE8:
		return "pbp-input", nil
	case 0xE9:
		return "pbp", nil
	case 0xF3:
		return "asus-kvm", nil
	default:
		return "", model.NewError(model.CodeUnsupportedOperation, "m1ddc不支持该VCP特性码", nil)
	}
}

func (b *Backend) validateDevice(ctx context.Context, device model.Device) error {
	devices, err := b.Enumerate(ctx)
	if err != nil {
		return err
	}
	for _, current := range devices {
		if current == device {
			return nil
		}
	}
	return model.NewError(model.CodeNotFound, "m1ddc当前枚举中不存在原设备，请重新枚举和绑定；未发送输入命令", nil)
}

// 只依赖上游普通list头行，不将未保证稳定的详细字段解释成持久身份。
// 序号随插拔重排，因此选择时用本次系统UUID；系统UUID和Path仍只是当前候选，
// 不承诺跨端口、重启或系统更新保持不变。重新枚举与执行间仍可能热拔插，
// 上游找不到UUID时须报错，绝不能退回序号或主显示器。
var displayLine = regexp.MustCompile(`^\[([1-9][0-9]*)\] (.+) \(([0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12})\)$`)

func parseDisplays(output CommandOutput) ([]model.Device, error) {
	if strings.TrimSpace(output.Stdout) == "" {
		return nil, invalidOutput("枚举显示器", output, nil)
	}
	var devices []model.Device
	seenUUIDs, seenOrdinals := make(map[string]bool), make(map[uint64]bool)
	for _, line := range strings.Split(strings.TrimSpace(output.Stdout), "\n") {
		parts := displayLine.FindStringSubmatch(strings.TrimSpace(line))
		if parts == nil {
			return nil, invalidOutput("枚举显示器", output, nil)
		}
		ordinal, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil || seenOrdinals[ordinal] {
			return nil, invalidOutput("枚举显示器", output, err)
		}
		seenOrdinals[ordinal] = true
		uuid := strings.ToUpper(parts[3])
		if seenUUIDs[uuid] {
			return nil, model.NewError(model.CodeIdentityAmbiguous, "m1ddc枚举返回重复系统UUID，不能唯一选择显示器", nil)
		}
		seenUUIDs[uuid] = true
		devices = append(devices, model.Device{BackendID: "uuid=" + uuid, Name: parts[2], Identity: model.IdentityHints{Path: "m1ddc:uuid:" + uuid}})
	}
	return devices, nil
}

func decimalDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func invalidOutput(stage string, output CommandOutput, cause error) error {
	// 原始输出可能含本机路径或设备信息，只放进不序列化的根因，公共错误保留阶段。
	if cause == nil {
		cause = errors.New("命令退出成功但输出不符合已核对的m1ddc格式")
	}
	return model.NewError(model.CodeTransport, "m1ddc"+stage+"输出无效，不能据此确认操作结果", fmt.Errorf("stdout=%q stderr=%q: %w", output.Stdout, output.Stderr, cause))
}

func (b *Backend) run(ctx context.Context, stage string, args ...string) (CommandOutput, error) {
	if err := b.availability(ctx); err != nil {
		return CommandOutput{}, err
	}
	output, err := b.runner.Run(ctx, b.toolPath, args...)
	// 注入传输也需守住输出边界；真实执行器会在捕获过程中限量并终止过量进程。
	if len(output.Stdout) > MaxCommandOutputBytes || len(output.Stderr) > MaxCommandOutputBytes-len(output.Stdout) {
		return CommandOutput{}, model.NewError(model.CodeMessageTooLarge, "m1ddc"+stage+"输出超过上限", err)
	}
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
	}
	if err == nil {
		return output, nil
	}
	code := model.CodeOf(err)
	if code == model.CodeInternal {
		code = model.CodeTransport
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		code = model.CodeBackendUnavailable
	} else if errors.Is(err, os.ErrPermission) {
		code = model.CodePermissionDenied
	} else if code == model.CodeTransport {
		text := strings.TrimSpace(output.Stdout)
		switch {
		case text == "Could not find a suitable external display.":
			code = model.CodeUnreachable
		case strings.HasPrefix(text, "The specified display does not exist."):
			code = model.CodeNotFound
		}
	}
	// m1ddc没有结构化DDC错误码；保留非零退出、原始输出和阶段，不据字符串
	// 猜测所有失败均为unsupported、权限不足或未发送，也不在此处重试或协议回退。
	// 将脱敏且截断的单行摘要写入公共Message，使DDC communication failure等真实原因能经IPC透传到CLI与桌面端。
	cause := fmt.Errorf("m1ddc%s；stdout=%q；stderr=%q: %w", stage, output.Stdout, output.Stderr, err)
	message := "m1ddc" + stage + "失败；命令执行错误不能证明输入切换未发送"
	if summary := summarizeCommandError(output, b.toolPath); summary != "" {
		message = "m1ddc" + stage + "失败：" + summary + "（命令执行错误不能证明输入切换未发送）"
	}
	return output, model.NewError(code, message, cause)
}

const maxPublicErrorSummaryRunes = 160

// absolutePathPattern匹配POSIX绝对路径、家目录简写路径及Windows盘符路径，
// 仅在起始位置或常见分隔符后生效，避免误伤如"I/O"之类的普通斜杠文本。
var absolutePathPattern = regexp.MustCompile(`(?i)(^|[\s:='"(\[])(?:[a-z]:[\\/][^\s:,'"()]+|~\/[^\s:,'"()]+|\/[a-z0-9._-]+(?:\/[^\s:,'"()]*)*)`)

// summarizeCommandError从m1ddc失败输出中提取首条有效诊断文本，脱敏本地绝对路径并截断为单行，
// 确保公共错误消息既保留具体失败原因（如DDC communication failure），又不泄露本机目录结构。
func summarizeCommandError(output CommandOutput, toolPath string) string {
	line := firstNonEmptyLine(output.Stdout)
	stderrLine := firstNonEmptyLine(output.Stderr)
	if line == "" || (strings.HasPrefix(line, "Writing ") && stderrLine != "") {
		line = stderrLine
	}
	if line == "" {
		return ""
	}
	if toolPath != "" {
		line = strings.ReplaceAll(line, toolPath, "m1ddc")
		if dir := filepath.Dir(toolPath); dir != "" && dir != "." && dir != string(filepath.Separator) {
			line = strings.ReplaceAll(line, dir, "[路径]")
		}
	}
	line = absolutePathPattern.ReplaceAllString(line, "${1}[路径]")
	var cleaned strings.Builder
	cleaned.Grow(len(line))
	lastSpace := false
	for _, r := range line {
		if r < 0x20 || r == 0x7f {
			if !lastSpace {
				cleaned.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if r == ' ' {
			if lastSpace {
				continue
			}
			lastSpace = true
			cleaned.WriteByte(' ')
			continue
		}
		lastSpace = false
		cleaned.WriteRune(r)
	}
	summary := strings.TrimSpace(cleaned.String())
	if summary == "" {
		return ""
	}
	runes := []rune(summary)
	if len(runes) > maxPublicErrorSummaryRunes {
		return string(runes[:maxPublicErrorSummaryRunes-3]) + "..."
	}
	return summary
}

func firstNonEmptyLine(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}
