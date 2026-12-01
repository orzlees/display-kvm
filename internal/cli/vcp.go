package cli

import (
	"context"
	"encoding/json"
	"flag"
	"strconv"
	"strings"

	"github.com/orzlee/displayKvm/internal/model"
)

func (r *runner) vcp(ctx context.Context, args []string) (string, outcome) {
	if len(args) == 0 {
		return "vcp", failure(usageError("command", "VCP命令必须指定get或set；使用help查看用法"))
	}
	command := "vcp " + args[0]
	switch args[0] {
	case "get":
		return command, r.vcpGet(ctx, args[1:])
	case "set":
		return command, r.vcpSet(ctx, args[1:])
	default:
		return command, failure(usageError("command", "未知VCP命令；只允许get或set"))
	}
}

// parseVCPCode同时支持人类可读预设名（brightness/contrast/volume/mute）与十进制/0x十六进制特性码。
// 0为MCCS保留值，不作为合法特性码接受。
func parseVCPCode(raw string) (uint8, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, usageError("code", "必须指定VCP特性码（如brightness/contrast/volume/mute或0x10/16）")
	}
	switch strings.ToLower(trimmed) {
	case "brightness", "luminance":
		return model.VCPBrightness, nil
	case "contrast":
		return model.VCPContrast, nil
	case "volume":
		return model.VCPVolume, nil
	case "mute":
		return model.VCPMute, nil
	}
	parsed, err := strconv.ParseUint(trimmed, 0, 8)
	if err != nil || parsed == 0 {
		return 0, usageError("code", "VCP特性码必须为1至255（支持十进制或0x十六进制）或已知预设(brightness/contrast/volume/mute)")
	}
	return uint8(parsed), nil
}

func (r *runner) vcpGet(ctx context.Context, args []string) outcome {
	fs := r.flags("vcp get")
	display := fs.String("display", "", "显示器逻辑ID")
	codeRaw := fs.String("code", "", "VCP特性码（brightness/contrast/volume/mute或1..255/0x01..0xFF）")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if !model.ValidID(*display) {
		return failure(usageError("display", "必须指定有效显示器逻辑ID"))
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	code, err := parseVCPCode(*codeRaw)
	if err != nil {
		return failure(err)
	}
	req := model.VCPReadRequest{DisplayID: model.DisplayID(*display), Code: code}
	if err := req.Validate(); err != nil {
		return failure(err)
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, _, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "无法编码VCP读取请求", err))
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementVCPGet,
		ExpectedGeneration: gen,
		Data:               payload,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "VCP读取响应运行代与请求不符", nil))
	}
	var result model.VCPResult
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return failure(model.NewError(model.CodeTransport, "VCP读取响应载荷无效", err))
	}
	if err := result.Validate(); err != nil || result.DisplayID != req.DisplayID || result.Code != req.Code || result.Observation == nil {
		return failure(model.NewError(model.CodeTransport, "VCP读取结果缺少有效观测或与请求不符", err))
	}
	return outcome{data: struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Result     model.VCPResult         `json:"result"`
	}{Generation: response.Generation, Result: result}}
}

func (r *runner) vcpSet(ctx context.Context, args []string) outcome {
	fs := r.flags("vcp set")
	display := fs.String("display", "", "显示器逻辑ID")
	codeRaw := fs.String("code", "", "VCP特性码（brightness/contrast/volume/mute或1..255/0x01..0xFF）")
	valueRaw := fs.String("value", "", "目标值0..65535（支持十进制或0x十六进制，显式允许0）")
	generation := fs.String("generation", "", "运行代ID，省略时自动读取当前运行代")
	if err := parse(fs, args); err != nil {
		return r.parseFailure(err)
	}
	if !model.ValidID(*display) {
		return failure(usageError("display", "必须指定有效显示器逻辑ID"))
	}
	if *generation != "" && !model.ValidID(*generation) {
		return failure(usageError("generation", "运行代ID无效"))
	}
	code, err := parseVCPCode(*codeRaw)
	if err != nil {
		return failure(err)
	}
	// 通过fs.Visit区分未传--value与显式传入--value 0，确保0值亮度/音量/静音合法下发而省略参数被拒绝。
	hasValue := false
	fs.Visit(func(entry *flag.Flag) {
		if entry.Name == "value" {
			hasValue = true
		}
	})
	if !hasValue || strings.TrimSpace(*valueRaw) == "" {
		return failure(usageError("value", "设置VCP必须显式指定--value（允许0至65535）"))
	}
	parsedValue, err := strconv.ParseUint(strings.TrimSpace(*valueRaw), 0, 16)
	if err != nil {
		return failure(usageError("value", "VCP目标值必须为0至65535（支持十进制或0x十六进制）"))
	}
	req := model.VCPWriteRequest{DisplayID: model.DisplayID(*display), Code: code, Value: uint16(parsedValue)}
	if err := req.Validate(); err != nil {
		return failure(err)
	}
	c, err := r.connect(ctx)
	if err != nil {
		return failure(err)
	}
	gen, _, err := resolveGeneration(ctx, c, *generation)
	if err != nil {
		return failure(err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return failure(model.NewError(model.CodeInternal, "无法编码VCP写入请求", err))
	}
	response, err := managementCall(ctx, c, model.ManagementRequest{
		Action:             model.ManagementVCPSet,
		ExpectedGeneration: gen,
		Data:               payload,
	})
	if err != nil {
		return failure(err)
	}
	if response.Generation != gen {
		return failure(model.NewError(model.CodeTransport, "VCP写入响应运行代与请求不符", nil))
	}
	var result model.VCPResult
	if err := model.DecodeJSON(response.Data, &result); err != nil {
		return failure(model.NewError(model.CodeTransport, "VCP写入响应载荷无效", err))
	}
	if err := result.Validate(); err != nil || result.DisplayID != req.DisplayID || result.Code != req.Code || result.Value == nil || *result.Value != req.Value || result.SentAt == nil {
		return failure(model.NewError(model.CodeTransport, "VCP写入结果与请求不符或缺少发送回执", err))
	}
	return outcome{data: struct {
		Generation model.RuntimeGeneration `json:"generation"`
		Result     model.VCPResult         `json:"result"`
		Note       string                  `json:"note"`
	}{
		Generation: response.Generation,
		Result:     result,
		Note:       "VCP写入已提交到后台唯一队列；不会自动重试，实际效果取决于显示器固件支持",
	}}
}
