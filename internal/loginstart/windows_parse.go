package loginstart

import (
	"debug/buildinfo"
	"debug/pe"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/orzlee/displayKvm/internal/model"
)

// decodeWindowsRunUTF16 解析 Windows 注册表 REG_SZ 的 UTF-16LE 原始字节。
// 使用纯标准库 unicode/utf16 以便跨平台测试，并反向重编码拦截孤立代理项。
func decodeWindowsRunUTF16(raw []byte) (string, error) {
	if len(raw) < 2 || len(raw) > maxStartupBytes || len(raw)%2 != 0 {
		return "", model.NewError(model.CodePermissionDenied, "同名Run值不是本功能的明确REG_SZ命令", nil)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	if units[len(units)-1] != 0 {
		return "", model.NewError(model.CodePermissionDenied, "Run值缺少字符串结束符", nil)
	}
	body := units[:len(units)-1]
	for _, unit := range body {
		if unit == 0 {
			return "", model.NewError(model.CodePermissionDenied, "Run值包含隐藏的额外命令数据", nil)
		}
	}
	runes := utf16.Decode(body)
	// 非法代理项不能在解码时静默变成替换字符，否则读回字符串看似相同，
	// 实际注册表字节却可能属于另一条命令，破坏精确归属与写后核实。
	if !slices.Equal(utf16.Encode(runes), body) {
		return "", model.NewError(model.CodePermissionDenied, "Run值包含无效UTF-16命令数据", nil)
	}
	return string(runes), nil
}

// validateWindowsLocalDirPath 纯词法校验 Windows 本地盘绝对目录路径，
// 不依赖在非 Windows 宿主上失效的 filepath.VolumeName/IsAbs/Dir/Clean。
// 返回从卷根起算的正序累积完整路径切片，paths[0] 固定为 "X:\"，输入 "C:\" 返回 ["C:\"]。
func validateWindowsLocalDirPath(directory string) ([]string, error) {
	if len(directory) < 3 || !isASCIILetter(directory[0]) || directory[1] != ':' || directory[2] != '\\' {
		return nil, model.NewError(model.CodePermissionDenied, "登录启动路径只支持明确的本地盘绝对目录，不接受UNC、设备或相对路径", nil)
	}
	rest := directory[3:]
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch < 0x20 || strings.IndexByte("/:\"%*?<>|", ch) >= 0 {
			return nil, model.NewError(model.CodePermissionDenied, "登录启动路径包含非法分隔符、流标记或控制字符", nil)
		}
	}
	volume := directory[:3]
	if rest == "" {
		return []string{volume}, nil
	}
	if strings.HasSuffix(rest, `\`) {
		return nil, model.NewError(model.CodePermissionDenied, "登录启动路径不接受非卷根末尾反斜杠", nil)
	}
	parts := strings.Split(rest, `\`)
	paths := make([]string, 0, len(parts)+1)
	paths = append(paths, volume)
	current := volume
	for i, component := range parts {
		if component == "" || component == "." || component == ".." {
			return nil, model.NewError(model.CodePermissionDenied, "登录启动路径不接受重复反斜杠或相对目录段", nil)
		}
		if strings.TrimRight(component, " .") != component {
			return nil, model.NewError(model.CodePermissionDenied, "登录启动路径不接受末尾空格或点的目录别名", nil)
		}
		if i == 0 {
			current += component
		} else {
			current += `\` + component
		}
		paths = append(paths, current)
	}
	return paths, nil
}

func isASCIILetter(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// validateWindowsPEHeader 校验 PE 文件头与目标架构及可执行标记匹配，拒绝 DLL 与未知架构。
func validateWindowsPEHeader(header pe.FileHeader, wantGOARCH, name string) error {
	var wantMachine uint16
	switch wantGOARCH {
	case "amd64":
		wantMachine = pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		wantMachine = pe.IMAGE_FILE_MACHINE_ARM64
	case "386":
		wantMachine = pe.IMAGE_FILE_MACHINE_I386
	default:
		return model.NewError(model.CodeInvalidConfig, fmt.Sprintf("不支持的目标Windows架构：%s（%s）", wantGOARCH, name), nil)
	}
	if header.Machine != wantMachine || header.Characteristics&pe.IMAGE_FILE_DLL != 0 || header.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 {
		return model.NewError(model.CodeInvalidConfig, "同包程序架构或可执行类型不匹配："+name, nil)
	}
	return nil
}

// validateBinaryBuildInfo 强校验 Go 构建入口路径及 GOOS/GOARCH 精确相等，供三端共用。
func validateBinaryBuildInfo(info *buildinfo.BuildInfo, expectedEntry, wantGOOS, wantGOARCH, name string) error {
	if info == nil {
		return model.NewError(model.CodeInvalidConfig, "无法核实应用程序的真实Go入口："+name, nil)
	}
	if expectedEntry == "" || wantGOOS == "" || wantGOARCH == "" {
		return model.NewError(model.CodeInvalidConfig, "预期构建入口或平台不能为空："+name, nil)
	}
	if info.Path != expectedEntry {
		return model.NewError(model.CodeInvalidConfig, fmt.Sprintf("应用程序%s入口不匹配：实际%s，预期%s", name, info.Path, expectedEntry), nil)
	}
	var goos, goarch string
	var hasGOOS, hasGOARCH bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			if hasGOOS {
				return model.NewError(model.CodeInvalidConfig, "应用程序包含重复GOOS构建信息："+name, nil)
			}
			goos, hasGOOS = setting.Value, true
		case "GOARCH":
			if hasGOARCH {
				return model.NewError(model.CodeInvalidConfig, "应用程序包含重复GOARCH构建信息："+name, nil)
			}
			goarch, hasGOARCH = setting.Value, true
		}
	}
	if goos != wantGOOS || goarch != wantGOARCH {
		return model.NewError(model.CodeInvalidConfig, fmt.Sprintf("应用程序%s构建平台不匹配：实际%s/%s，预期%s/%s", name, goos, goarch, wantGOOS, wantGOARCH), nil)
	}
	return nil
}
