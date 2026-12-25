// Package linux适配用户显式提供的外部ddcutil，不安装、捆绑或链接libddcutil。
// 首个输出兼容基线为2.2.7，3.0.2仅增加源码格式适配；具体发行版、权限、端口和显示器链路仍需实机验证。
package linux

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
	"sync"
	"time"

	"github.com/orzlee/displayKvm/internal/backend"
	"github.com/orzlee/displayKvm/internal/backend/cmdrun"
	"github.com/orzlee/displayKvm/internal/model"
)

// SupportedDDCUtilVersion是已核对的外部CLI输出基线，不是自动安装或分发要求。
// 2.2.7-release的COPYING为GPLv2，main.c标注GPL-2.0-or-later；
// 本包只经标准库启动外部进程，不导入上游代码或链接库，不据此外推分发许可结论。
const (
	SupportedDDCUtilVersion = "2.2.7"
	minDDCUtilMajorVersion  = 2
)

var ddcutilVersionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][0-9A-Za-z.-]+)?$`)

// checkDDCUtilVersion 接受语义化主版本 >= 2 的 ddcutil --terse --version 输出，
// 兼容各 Linux 发行版自带的 2.x/3.x 版本，同时对无法解析的异常输出保持失败。
func checkDDCUtilVersion(raw string) error {
	trimmed := strings.TrimSpace(raw)
	matches := ddcutilVersionPattern.FindStringSubmatch(trimmed)
	if matches == nil {
		return model.NewError(model.CodeUnsupportedVersion, "ddcutil版本输出无法解析，需要2.0.0及以上语义化版本", fmt.Errorf("版本输出=%q", raw))
	}
	major, errMajor := strconv.Atoi(matches[1])
	_, errMinor := strconv.Atoi(matches[2])
	_, errPatch := strconv.Atoi(matches[3])
	if errMajor != nil || errMinor != nil || errPatch != nil || major < minDDCUtilMajorVersion {
		return model.NewError(model.CodeUnsupportedVersion, "ddcutil需要主版本2及以上，请核对外部工具版本", fmt.Errorf("版本输出=%q", raw))
	}
	return nil
}

type versionCacheEntry struct {
	path    string
	modTime time.Time
	size    int64
}

type Backend struct {
	toolPath     string
	runner       CommandRunner
	goos         string
	versionMu    sync.Mutex
	versionCache *versionCacheEntry
}

var (
	_ backend.Backend       = (*Backend)(nil)
	_ backend.VCPController = (*Backend)(nil)
)

// New不做I/O，空路径保持未配置；由上层注入用户提供的绝对工具路径。
// runner为nil时使用标准库执行器，注入实现也必须在Run返回前结束进程与资源生命周期。
func New(toolPath string, runner CommandRunner) *Backend {
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Backend{toolPath: toolPath, runner: runner, goos: runtime.GOOS}
}

func (b *Backend) Name() string { return "linux" }

func (b *Backend) availability(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return model.NewError(model.CodeCanceled, "ddcutil操作在启动命令前已取消或超时", err)
	}
	if b.goos != "linux" {
		return model.NewError(model.CodeBackendUnavailable, "ddcutil后端仅适用于Linux", nil)
	}
	if !filepath.IsAbs(b.toolPath) || strings.IndexByte(b.toolPath, 0) >= 0 {
		return model.NewError(model.CodeBackendUnavailable, "ddcutil未配置有效绝对路径，请显式指定用户自备的可执行文件", nil)
	}
	if b.runner == nil {
		return model.NewError(model.CodeBackendUnavailable, "ddcutil命令执行器未配置", nil)
	}
	return nil
}

func (b *Backend) ensureDDCUtilVersion(ctx context.Context) error {
	if err := b.availability(ctx); err != nil {
		return err
	}
	// 仅在工具路径对应常规文件且 os.Stat 成功时启用缓存；测试夹具路径 stat 失败时自然回退执行 --version。
	var cacheKey *versionCacheEntry
	if info, err := os.Stat(b.toolPath); err == nil && info.Mode().IsRegular() {
		key := versionCacheEntry{path: b.toolPath, modTime: info.ModTime(), size: info.Size()}
		b.versionMu.Lock()
		cached := b.versionCache
		b.versionMu.Unlock()
		if cached != nil && cached.path == key.path && cached.modTime.Equal(key.modTime) && cached.size == key.size {
			return nil
		}
		cacheKey = &key
	}
	version, err := b.run(ctx, true, "确认工具版本", "--terse", "--version")
	if err != nil {
		b.clearVersionCache()
		slog.Warn("ddcutil查询版本失败", "backend", b.Name(), "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return err
	}
	if err := checkDDCUtilVersion(version.Stdout); err != nil {
		b.clearVersionCache()
		slog.Warn("ddcutil版本不满足最低要求", "backend", b.Name(), "raw_version", cmdrun.TruncateDiag(strings.TrimSpace(version.Stdout), cmdrun.MaxDiagBytes), "error", err, "cause", diagCause(err))
		return err
	}
	// 仅在版本解析与最低版本校验通过后写入缓存，避免瞬态异常输出被误缓存。
	if cacheKey != nil {
		b.versionMu.Lock()
		b.versionCache = cacheKey
		b.versionMu.Unlock()
	}
	return nil
}

func (b *Backend) clearVersionCache() {
	b.versionMu.Lock()
	b.versionCache = nil
	b.versionMu.Unlock()
}

func (b *Backend) Enumerate(ctx context.Context) ([]model.Device, error) {
	if err := b.ensureDDCUtilVersion(ctx); err != nil {
		return nil, err
	}
	output, err := b.run(ctx, true, "枚举显示器", "detect", "--brief")
	if err != nil {
		slog.Warn("ddcutil枚举显示器失败", "backend", b.Name(), "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return nil, err
	}
	devices, err := parseDisplays(output)
	if err != nil {
		slog.Warn("解析ddcutil显示器枚举输出失败", "backend", b.Name(), "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return nil, err
	}
	slog.Debug("ddcutil枚举显示器完成", "backend", b.Name(), "displays", len(devices))
	return devices, nil
}

// Capabilities只描述本适配器在当前枚举对象上提供的标准VCP读写操作，
// CanReadInput不是显示器响应保证；枚举成功、品牌与OS均不能证明VCP 0x60已实测。
// LG alternate未实现，不把该协议隐式转成标准VCP或尝试其他厂商命令。
func (b *Backend) Capabilities(ctx context.Context, device model.Device) (model.DeviceCapabilities, error) {
	if err := b.validateDevice(ctx, device); err != nil {
		return model.DeviceCapabilities{UnavailableReason: err.Error()}, err
	}
	return model.DeviceCapabilities{Protocols: []model.InputProtocol{model.ProtocolVCP}, CanReadInput: true}, nil
}

func (b *Backend) ReadInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.InputObservation, error) {
	if err := scheme.Validate(); err != nil {
		return model.InputObservation{}, err
	}
	if scheme.Protocol != model.ProtocolVCP {
		return model.InputObservation{}, model.NewError(model.CodeUnsupportedProtocol, "ddcutil后端未实现该输入协议", nil)
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.InputObservation{}, err
	}
	bus, err := busFromBackendID(device.BackendID)
	if err != nil {
		return model.InputObservation{}, err
	}
	output, err := b.run(ctx, true, "读取输入", "--bus", bus, "getvcp", "--terse", "60")
	if err != nil {
		slog.Warn("ddcutil读取显示器输入失败", "backend", b.Name(), "device_id", device.BackendID, "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return model.InputObservation{}, err
	}
	value, err := parseInput(output)
	if err != nil {
		return model.InputObservation{}, err
	}
	slog.Debug("ddcutil读取显示器输入完成", "backend", b.Name(), "device_id", device.BackendID, "value", value)
	return model.InputObservation{Value: &value, ObservedAt: time.Now()}, nil
}

func (b *Backend) SetInput(ctx context.Context, device model.Device, scheme model.InputScheme) (model.WriteReceipt, error) {
	if err := scheme.Validate(); err != nil {
		return model.WriteReceipt{}, err
	}
	if scheme.Protocol != model.ProtocolVCP {
		return model.WriteReceipt{}, model.NewError(model.CodeUnsupportedProtocol, "ddcutil后端未实现该输入协议", nil)
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.WriteReceipt{}, withoutRetry(err)
	}
	bus, err := busFromBackendID(device.BackendID)
	if err != nil {
		return model.WriteReceipt{}, err
	}
	value := strconv.FormatUint(uint64(scheme.Value), 10)
	output, err := b.run(ctx, false, "发送输入切换", "--bus", bus, "setvcp", "60", value, "--noverify")
	if err != nil {
		// 终止或非零退出不能撤销已经送达的DDC，也不能证明未发送；不填成功回执，
		// 由上层保留unknown语义，禁止本后端盲重试、换协议或回退到其他显示器。
		slog.Warn("ddcutil发送输入切换失败", "backend", b.Name(), "device_id", device.BackendID, "value", scheme.Value, "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return model.WriteReceipt{}, err
	}
	if strings.TrimSpace(output.Stdout) != "" {
		return model.WriteReceipt{}, invalidOutput("发送输入切换，无法确认提交", output, nil)
	}
	// 两版上游手册均未保证固定成功回执；只保留零退出且双流无诊断的保守提交条件，
	// 非空输出不得猜测成功。真实回执仍需实机确认，不能从模拟执行器推出上游保证。
	// --noverify禁止内置读回，后续确认须取得不早于此时间的独立观测，不能承诺画面成功。
	slog.Info("ddcutil已提交显示器输入切换", "backend", b.Name(), "device_id", device.BackendID, "value", scheme.Value)
	return model.WriteReceipt{SentAt: time.Now()}, nil
}

// GetVCP通过ddcutil getvcp --terse读取通用VCP特性，支持连续(C)与简单非连续(SNC)格式及0值。
func (b *Backend) GetVCP(ctx context.Context, device model.Device, code uint8) (model.VCPObservation, error) {
	if err := b.availability(ctx); err != nil {
		return model.VCPObservation{}, err
	}
	if code == 0 {
		return model.VCPObservation{}, model.NewError(model.CodeInvalidRequest, "VCP特性码必须为1至255", nil)
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return model.VCPObservation{}, err
	}
	bus, err := busFromBackendID(device.BackendID)
	if err != nil {
		return model.VCPObservation{}, err
	}
	codeHex := fmt.Sprintf("%02X", code)
	output, err := b.run(ctx, true, "读取VCP特性", "--bus", bus, "getvcp", "--terse", codeHex)
	if err != nil {
		slog.Warn("ddcutil读取VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", "0x"+codeHex, "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return model.VCPObservation{}, err
	}
	observation, err := parseVCP(output, code)
	if err != nil {
		return model.VCPObservation{}, err
	}
	observation.ObservedAt = time.Now()
	slog.Debug("ddcutil读取VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", "0x"+codeHex, "value", observation.Value, "has_max", observation.MaxValue != nil)
	return observation, nil
}

// SetVCP通过ddcutil setvcp --noverify写入通用VCP特性，显式允许value==0。
func (b *Backend) SetVCP(ctx context.Context, device model.Device, code uint8, value uint16) error {
	if err := b.availability(ctx); err != nil {
		return err
	}
	if code == 0 {
		return model.NewError(model.CodeInvalidRequest, "VCP特性码必须为1至255", nil)
	}
	if err := b.validateDevice(ctx, device); err != nil {
		return withoutRetry(err)
	}
	bus, err := busFromBackendID(device.BackendID)
	if err != nil {
		return err
	}
	codeHex := fmt.Sprintf("%02X", code)
	val := strconv.FormatUint(uint64(value), 10)
	output, err := b.run(ctx, false, "写入VCP特性", "--bus", bus, "setvcp", codeHex, val, "--noverify")
	if err != nil {
		slog.Warn("ddcutil写入VCP特性失败", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", "0x"+codeHex, "value", value, "code", model.CodeOf(err), "error", err, "cause", diagCause(err))
		return err
	}
	if strings.TrimSpace(output.Stdout) != "" {
		return invalidOutput("写入VCP特性，无法确认提交", output, nil)
	}
	slog.Debug("ddcutil写入VCP特性完成", "backend", b.Name(), "device_id", device.BackendID, "vcp_code", "0x"+codeHex, "value", value)
	return nil
}

func (b *Backend) validateDevice(ctx context.Context, device model.Device) error {
	devices, err := b.Enumerate(ctx)
	if err != nil {
		return err
	}
	for _, current := range devices {
		if current == device {
			// --bus只选择当前总线，不与--mfg/--model/--sn组成原子身份断言。
			// 此次重新枚举减少陈旧绑定误写，但检查与执行之间仍可能发生瞬间设备替换；
			// 相同或缺失EDID字段也不能区分物理设备，必须保留路径绑定与实机验证边界。
			// 本包不把EDIDSHA256传给--edid，后者要求原始EDID而非SHA256摘要。
			return nil
		}
	}
	return model.NewError(model.CodeNotFound, "ddcutil当前枚举中不存在原设备，请重新枚举和绑定；未发送输入命令", nil)
}

var (
	backendBusNumber      = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
	permissionDiagnostic  = regexp.MustCompile(`(?m)(?:^Device /dev/i2c-[0-9]+ is not readable and writable\.\s+Error\s*=.*|/dev/i2c-[0-9]+.*)\b(EACCES|EPERM|Permission denied|Operation not permitted)\b.*$`)
	unreachableDiagnostic = regexp.MustCompile(`(?m)^(No monitor detected on bus /dev/i2c-[0-9]+|Bus /dev/i2c-[0-9]+ (not found|does not exist\.)|Device /dev/i2c-[0-9]+ does not exist\. Error = .+|Display not found|No displays implementing DDC/CI found)$`)
)

func busFromBackendID(backendID string) (string, error) {
	raw, ok := strings.CutPrefix(backendID, "i2c-")
	if !ok || !backendBusNumber.MatchString(raw) {
		return "", model.NewError(model.CodeInvalidRequest, "ddcutil设备总线标识无效", fmt.Errorf("backend_id=%q", backendID))
	}
	bus, err := strconv.ParseUint(raw, 10, 8)
	if err != nil {
		return "", model.NewError(model.CodeInvalidRequest, "ddcutil设备总线号超出范围", fmt.Errorf("backend_id=%q: %w", backendID, err))
	}
	return strconv.FormatUint(bus, 10), nil
}

// withoutRetry 克隆 *model.Error 并强制清除 Retryable，保留 Field 与 cause 链，
// 防止写前 validateDevice 透传只读 Enumerate 的 Retryable=true 标记。
func withoutRetry(err error) error {
	if err == nil {
		return nil
	}
	var classified *model.Error
	if !errors.As(err, &classified) || classified == nil || !classified.Retryable {
		return err
	}
	cloned := model.NewError(classified.Code, classified.Message, classified.Unwrap())
	cloned.Field = classified.Field
	cloned.Retryable = false
	return cloned
}

func diagCause(err error) string {
	cause := errors.Unwrap(err)
	if cause == nil {
		return ""
	}
	return cmdrun.TruncateDiag(cause.Error(), cmdrun.MaxDiagBytes)
}

func (b *Backend) run(ctx context.Context, readonly bool, stage string, args ...string) (CommandOutput, error) {
	if err := b.availability(ctx); err != nil {
		return CommandOutput{}, err
	}
	// 不读取用户ddcutil配置或特征定义，以免隐式选择器、重试和自定义字段改变语义。
	// 2.2.7默认不扫描USB；不传仅在ENABLE_USB构建中存在的--disable-usb选项，
	// 避免把未编译USB支持的合法工具误判为不可用。这里只适配明确的I2C总线。
	argv := append([]string{"--noconfig", "--disable-udf"}, args...)
	output, err := b.runner.Run(ctx, b.toolPath, argv...)
	if ctx.Err() != nil {
		err = errors.Join(ctx.Err(), err)
		msg := "ddcutil" + stage + "已取消或超时"
		if !readonly {
			msg += "；提交结果可能不确定"
		}
		return output, model.NewError(model.CodeCanceled, msg, err)
	}
	// 真实执行器在捕获时限量；注入执行器仍需在解析前遵守相同的共享边界。
	if len(output.Stdout) > MaxCommandOutputBytes || len(output.Stderr) > MaxCommandOutputBytes-len(output.Stdout) {
		return CommandOutput{}, model.NewError(model.CodeMessageTooLarge, "ddcutil"+stage+"输出超过合计1MiB上限", err)
	}
	code := model.CodeOf(err)
	if code == model.CodeInternal {
		code = model.CodeTransport
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		code = model.CodeBackendUnavailable
	} else if errors.Is(err, os.ErrPermission) {
		code = model.CodePermissionDenied
	} else if err == nil || code == model.CodeTransport {
		text := output.Stdout + "\n" + output.Stderr
		switch {
		case permissionDiagnostic.MatchString(text):
			code = model.CodePermissionDenied
		case strings.Contains(text, "Driver i2c_dev must be loaded or builtin"),
			strings.Contains(text, "No /sys/bus/i2c buses that might be used for DDC/CI communication found."),
			strings.Contains(text, "No /dev/i2c devices exist."),
			strings.Contains(text, "ddcutil requires module i2c-dev."):
			code = model.CodeBackendUnavailable
		case unreachableDiagnostic.MatchString(text):
			code = model.CodeUnreachable
		default:
			if err == nil && strings.TrimSpace(output.Stderr) != "" {
				code = model.CodeTransport
			}
		}
		// main.c的detect路径会忽略verify_i2c_access返回值并零退出，
		// 因此已识别诊断或未知stderr也必须失败，不能吞成空设备列表或操作成功。
		if err == nil && code != "" {
			err = errors.New("ddcutil报告诊断，零退出不构成操作成功证据")
		}
	}
	if err == nil {
		return output, nil
	}
	// ERR及非结构化输出不能区分不支持与通信故障；保留根因而不推测硬件能力。
	// 仅对双流文本截断至4096B，严禁重建err破坏%w错误链；原始输出仅放在不序列化的cause中。
	truncStdout := cmdrun.TruncateDiag(output.Stdout, cmdrun.MaxDiagBytes)
	truncStderr := cmdrun.TruncateDiag(output.Stderr, cmdrun.MaxDiagBytes)
	cause := fmt.Errorf("ddcutil%s；stdout=%q；stderr=%q: %w", stage, truncStdout, truncStderr, err)
	summary := cmdrun.SummarizeCommandError(output.Stdout, output.Stderr, b.toolPath, "ddcutil", cmdrun.LinuxSummaryOptions)
	msg := "ddcutil" + stage + "失败"
	if summary != "" {
		msg += "（" + summary + "）"
	}
	if !readonly {
		msg += "；命令错误不能证明输入切换未发送"
	}
	classified := model.NewError(code, msg, cause)
	// Retryable 仅限只读操作的真实瞬时 CodeTransport 失败；写阶段强制保持 false。
	classified.Retryable = readonly && classified.Code == model.CodeTransport
	return output, classified
}
