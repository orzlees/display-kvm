package loginstart

import (
	"fmt"
	"strings"
)

// encodeXDGDesktopString 对 XDG .desktop 字符串层做转义（\ 与 \t），
// 并拒绝可能破坏行式结构或引入注入的 \x00/\r/\n 控制字符。
func encodeXDGDesktopString(value string) (string, error) {
	if strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("desktop 值包含非法控制字符")
	}
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(r)
		}
	}
	return builder.String(), nil
}

// decodeXDGDesktopString 按 XDG 字符串层语义还原转义序列；原始未转义的
// \x00/\r/\n 直接拒绝，而经 \n/\r 还原的控制字符交由 Exec 解析入口拦截。
func decodeXDGDesktopString(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", fmt.Errorf("desktop 值包含非法控制字符")
	}
	var builder strings.Builder
	builder.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			builder.WriteByte(raw[i])
			continue
		}
		if i+1 >= len(raw) {
			return "", fmt.Errorf("desktop 值存在未闭合转义")
		}
		i++
		switch raw[i] {
		case '\\':
			builder.WriteByte('\\')
		case 's':
			builder.WriteByte(' ')
		case 'n':
			builder.WriteByte('\n')
		case 't':
			builder.WriteByte('\t')
		case 'r':
			builder.WriteByte('\r')
		default:
			return "", fmt.Errorf("desktop 值包含未知转义 \\%c", raw[i])
		}
	}
	return builder.String(), nil
}

// XDG Desktop Entry 规范要求 Exec 中字面量 % 转义为 %%；含空格、反引号或保留字符的参数
// 需用双引号包裹，并在双引号内转义 "、`、$、\，最后整体再做 desktop 字符串层转义。
func encodeXDGDesktopExecArg(arg string) (string, error) {
	if strings.ContainsAny(arg, "\x00\r\n") {
		return "", fmt.Errorf("Exec 参数包含非法控制字符")
	}
	escapedPercent := strings.ReplaceAll(arg, "%", "%%")
	needsQuote := escapedPercent == "" || strings.ContainsAny(escapedPercent, " \t\"'`\\><~|&;$*?#()=")
	if !needsQuote {
		return escapedPercent, nil
	}
	var builder strings.Builder
	builder.Grow(len(escapedPercent) + 2)
	builder.WriteByte('"')
	for i := 0; i < len(escapedPercent); i++ {
		switch escapedPercent[i] {
		case '"', '`', '$', '\\':
			builder.WriteByte('\\')
		}
		builder.WriteByte(escapedPercent[i])
	}
	builder.WriteByte('"')
	return builder.String(), nil
}

func encodeXDGDesktopExec(args []string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("Exec 参数不能为空")
	}
	encoded := make([]string, len(args))
	for i, arg := range args {
		value, err := encodeXDGDesktopExecArg(arg)
		if err != nil {
			return "", err
		}
		encoded[i] = value
	}
	return strings.Join(encoded, " "), nil
}

func decodeXDGDesktopExec(value string) ([]string, error) {
	// 在入口统一拦截控制字符（同时覆盖双引号内外），防止外部 .desktop
	// 经 decodeXDGDesktopString 将 \n/\r 还原后混入 Exec 参数。
	if strings.ContainsAny(value, "\x00\r\n") {
		return nil, fmt.Errorf("Exec 包含非法控制字符")
	}
	var args []string
	i := 0
	for i < len(value) {
		for i < len(value) && (value[i] == ' ' || value[i] == '\t') {
			i++
		}
		if i >= len(value) {
			break
		}
		var token strings.Builder
		if value[i] == '"' {
			i++
			closed := false
			for i < len(value) {
				ch := value[i]
				if ch == '"' {
					i++
					closed = true
					break
				}
				if ch == '\\' {
					if i+1 >= len(value) {
						return nil, fmt.Errorf("Exec 引号内存在未闭合转义")
					}
					i++
					switch value[i] {
					case '"', '`', '$', '\\':
						token.WriteByte(value[i])
					default:
						return nil, fmt.Errorf("Exec 引号内存在非法转义 \\%c", value[i])
					}
					i++
					continue
				}
				if ch == '%' {
					if i+1 >= len(value) || value[i+1] != '%' {
						return nil, fmt.Errorf("Exec 包含未转义字段码")
					}
					token.WriteByte('%')
					i += 2
					continue
				}
				token.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("Exec 存在未闭合双引号")
			}
			if i < len(value) && value[i] != ' ' && value[i] != '\t' {
				return nil, fmt.Errorf("Exec 引号后缺少分隔空格")
			}
		} else {
			for i < len(value) && value[i] != ' ' && value[i] != '\t' {
				ch := value[i]
				if strings.IndexByte("\"'`\\><~|&;$*?#()=", ch) >= 0 {
					return nil, fmt.Errorf("Exec 未加引号参数包含保留字符 %q", ch)
				}
				if ch == '%' {
					if i+1 >= len(value) || value[i+1] != '%' {
						return nil, fmt.Errorf("Exec 包含未转义字段码")
					}
					token.WriteByte('%')
					i += 2
					continue
				}
				token.WriteByte(ch)
				i++
			}
		}
		args = append(args, token.String())
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("Exec 不能为空")
	}
	return args, nil
}

// 严格解析 .desktop 文件的 [Desktop Entry] 键值对：未知键、重复键、额外分组、
// 注释或空行均视为格式无效，调用方据此拒绝覆盖或误删外部文件。
func parseXDGDesktopEntry(data []byte) (map[string]string, error) {
	if strings.ContainsAny(string(data), "\x00\r") {
		return nil, fmt.Errorf("desktop 文件包含非法控制字符")
	}
	text := strings.TrimSuffix(string(data), "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || lines[0] != "[Desktop Entry]" {
		return nil, fmt.Errorf("desktop 文件缺少 [Desktop Entry] 节头")
	}
	values := make(map[string]string)
	for _, line := range lines[1:] {
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			return nil, fmt.Errorf("desktop 文件包含额外分组、注释或空行")
		}
		key, rawValue, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return nil, fmt.Errorf("desktop 键值对格式无效")
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("desktop 文件存在重复键 %s", key)
		}
		decoded, err := decodeXDGDesktopString(rawValue)
		if err != nil {
			return nil, err
		}
		values[key] = decoded
	}
	return values, nil
}
