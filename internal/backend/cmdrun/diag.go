package cmdrun

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxDiagBytes 是诊断日志中单条外部输出允许保留的最大字节数（4 KiB），
// 避免最大 1 MiB 的子进程原始输出直接进入 cause 字符串或滚动日志。
const MaxDiagBytes = 4096

// MaxFirstLineScanBytes 限制首条非空行提取前扫描的最大前缀字节数（2 KiB），
// 避免无换行 1 MiB 单行输出触发全串 Split/遍历与正则大内存分配。
const MaxFirstLineScanBytes = 2048

// MaxPublicErrorSummaryRunes 是对外公共错误消息中命令摘要允许保留的最大字符数。
const MaxPublicErrorSummaryRunes = 160

const diagTruncatedMarker = "...[已截断]"

// SummaryOptions 定义从双流输出中选择诊断首行的优先级策略。
type SummaryOptions struct {
	// PreferStdout 为 true 时优先使用 stdout 首条非空行；为 false 时优先使用 stderr。
	PreferStdout bool
	// SkipStdoutPrefixes 仅在 PreferStdout 为 true 且 stderr 存在非空行时生效：
	// 若 stdout 首行命中任一非空前缀（如 m1ddc 的 "Writing " 进度行），改用 stderr 诊断行。
	SkipStdoutPrefixes []string
}

// DarwinSummaryOptions 匹配 m1ddc 的输出习惯：优先 stdout，
// 若 stdout 首行为 "Writing " 进度前缀且 stderr 有内容则回退 stderr。
var DarwinSummaryOptions = SummaryOptions{
	PreferStdout:       true,
	SkipStdoutPrefixes: []string{"Writing "},
}

// LinuxSummaryOptions 匹配 ddcutil 的输出习惯：优先 stderr，为空时回退 stdout。
var LinuxSummaryOptions = SummaryOptions{
	PreferStdout: false,
}

// absolutePathPattern 匹配 POSIX 绝对路径、家目录简写路径、Windows 盘符路径与 Windows UNC 路径。
// 仅在行首或常见分隔符后生效，避免误伤 "I/O" 等普通斜杠文本。
var absolutePathPattern = regexp.MustCompile(`(?i)(^|[\s:='"(\[])(?:[a-z]:[\\/][^\s:,'"()]+|\\\\[a-z0-9._-]+\\[^\s:,'"()]+|~\/[^\s:,'"()]+|\/[a-z0-9._-]+(?:\/[^\s:,'"()]*)*)`)

// TruncateDiag 将诊断文本按 UTF-8 字符边界安全截断至 limit 字节（limit <= 0 时取 MaxDiagBytes），
// 发生截断时附加截断标记，且仅应用于双流文本展示/日志，不得破坏 %w 错误链。
func TruncateDiag(text string, limit int) string {
	if limit <= 0 {
		limit = MaxDiagBytes
	}
	if len(text) <= limit {
		return text
	}
	if limit <= len(diagTruncatedMarker) {
		return truncateUTF8Bytes(text, limit)
	}
	return truncateUTF8Bytes(text, limit-len(diagTruncatedMarker)) + diagTruncatedMarker
}

// FirstNonEmptyLineBounded 在进入 strings.Cut 循环前先按 UTF-8 边界将 text 切片至 maxScan
// （maxScan <= 0 时取 MaxFirstLineScanBytes），再顺序扫描并返回首个去空白后非空的行。
func FirstNonEmptyLineBounded(text string, maxScan int) string {
	if maxScan <= 0 {
		maxScan = MaxFirstLineScanBytes
	}
	rest := truncateUTF8Bytes(text, maxScan)
	for rest != "" {
		line, next, found := strings.Cut(rest, "\n")
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
		if !found {
			break
		}
		rest = next
	}
	return ""
}

// RedactPaths 将文本中的 POSIX、家目录、Windows 盘符与 Windows UNC 路径脱敏为 "[路径]"，
// 保留如 "I/O" 之类的普通斜杠词组。
func RedactPaths(text string) string {
	return absolutePathPattern.ReplaceAllString(text, "${1}[路径]")
}

// SummarizeCommandError 从命令 stdout/stderr 中按 opts 选出首条有效诊断行，
// 替换 toolPath（及有效父目录）并脱敏本地与 UNC 路径、折叠控制字符与连续空格，
// 最终按 rune 截断至 MaxPublicErrorSummaryRunes。
func SummarizeCommandError(stdout, stderr, toolPath, toolLabel string, opts SummaryOptions) string {
	stdoutLine := FirstNonEmptyLineBounded(stdout, MaxFirstLineScanBytes)
	stderrLine := FirstNonEmptyLineBounded(stderr, MaxFirstLineScanBytes)
	var line string
	if opts.PreferStdout {
		line = stdoutLine
		if (line == "" || hasAnyPrefix(stdoutLine, opts.SkipStdoutPrefixes)) && stderrLine != "" {
			line = stderrLine
		}
	} else {
		line = stderrLine
		if line == "" {
			line = stdoutLine
		}
	}
	if line == "" {
		return ""
	}
	label := strings.TrimSpace(toolLabel)
	if label == "" {
		label = "[工具]"
	}
	if toolPath != "" {
		line = strings.ReplaceAll(line, toolPath, label)
	}
	// 先执行通用路径脱敏，防止先替换父目录导致同父目录兄弟子路径残留 "[路径]/..." 后缀；
	// 再以父目录字面量替换兜底含空格目录场景。
	line = RedactPaths(line)
	if toolPath != "" {
		if dir := filepath.Dir(toolPath); dir != "" && dir != "." && dir != string(filepath.Separator) {
			line = strings.ReplaceAll(line, dir, "[路径]")
		}
	}
	summary := collapseWhitespaceAndControls(line)
	if summary == "" {
		return ""
	}
	runes := []rune(summary)
	if len(runes) > MaxPublicErrorSummaryRunes {
		return string(runes[:MaxPublicErrorSummaryRunes-3]) + "..."
	}
	return summary
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if prefix != "" && strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func collapseWhitespaceAndControls(line string) string {
	var cleaned strings.Builder
	cleaned.Grow(len(line))
	lastSpace := false
	for _, r := range line {
		if unicode.IsControl(r) || r == ' ' {
			if !lastSpace {
				cleaned.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		lastSpace = false
		cleaned.WriteRune(r)
	}
	return strings.TrimSpace(cleaned.String())
}

// truncateUTF8Bytes 按不超过 maxBytes 的 UTF-8 字符起始边界切片，避免截断多字节字符。
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	if end == 0 {
		return ""
	}
	return s[:end]
}
