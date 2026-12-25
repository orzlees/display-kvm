package cmdrun

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateDiagRespectsLimitAndUTF8Boundary(t *testing.T) {
	short := "short diagnostic"
	if got := TruncateDiag(short, 0); got != short {
		t.Fatalf("未超限时不应修改：%q", got)
	}

	large := strings.Repeat("你", MaxDiagBytes)
	got := TruncateDiag(large, 0)
	if !utf8.ValidString(got) {
		t.Fatalf("截断结果必须保持合法 UTF-8")
	}
	if len(got) > MaxDiagBytes {
		t.Fatalf("默认截断超出 MaxDiagBytes：%d > %d", len(got), MaxDiagBytes)
	}
	if !strings.HasSuffix(got, diagTruncatedMarker) {
		t.Fatalf("超限结果须附带截断标记：%q", got[len(got)-32:])
	}

	// 验证 limit 小于等于截断标记长度时仍严格守住字节上限与 UTF-8 边界。
	tiny := TruncateDiag("你好世界", 5)
	if len(tiny) > 5 || !utf8.ValidString(tiny) || tiny != "你" {
		t.Fatalf("极小 limit 截断异常：%q (len=%d)", tiny, len(tiny))
	}
}

func TestFirstNonEmptyLineBounded(t *testing.T) {
	if got := FirstNonEmptyLineBounded("\n  \t\r\n  first real line  \nsecond\n", 0); got != "first real line" {
		t.Fatalf("应跳过前导空行并去空白：%q", got)
	}
	if got := FirstNonEmptyLineBounded("   \n\t\n", 0); got != "" {
		t.Fatalf("全空白应返回空串：%q", got)
	}

	// 1 MiB 无换行 ASCII 单行：须先按 2048 字节切片再 Cut。
	oneMiBASCII := strings.Repeat("a", 1<<20)
	gotASCII := FirstNonEmptyLineBounded(oneMiBASCII, 0)
	if len(gotASCII) != MaxFirstLineScanBytes {
		t.Fatalf("1 MiB 无换行单行应被限制在 %d 字节，实际 %d", MaxFirstLineScanBytes, len(gotASCII))
	}

	// 1 MiB 无换行多字节 UTF-8 单行：须在字符边界处截断。
	oneMiBUTF8 := strings.Repeat("你", (1<<20)/3)
	gotUTF8 := FirstNonEmptyLineBounded(oneMiBUTF8, 0)
	if !utf8.ValidString(gotUTF8) || len(gotUTF8) > MaxFirstLineScanBytes || len(gotUTF8) == 0 {
		t.Fatalf("UTF-8 无换行单行截断不合法：len=%d valid=%v", len(gotUTF8), utf8.ValidString(gotUTF8))
	}

	// 超出扫描窗的非空行不会被读取。
	pastWindow := strings.Repeat(" ", MaxFirstLineScanBytes) + "hidden error\n"
	if got := FirstNonEmptyLineBounded(pastWindow, 0); got != "" {
		t.Fatalf("超出 maxScan 字节窗口后的内容不应返回：%q", got)
	}
}

func TestSummarizeCommandErrorStreamStrategies(t *testing.T) {
	// Darwin 策略：优先 stdout；命中 "Writing " 且 stderr 非空时回退 stderr。
	if got := SummarizeCommandError("DDC communication failure\n", "ignored stderr\n", "/opt/bin/m1ddc", "m1ddc", DarwinSummaryOptions); got != "DDC communication failure" {
		t.Fatalf("Darwin 策略应优先 stdout：%q", got)
	}
	if got := SummarizeCommandError("Writing 18\n", "I/O timeout on display\n", "/opt/bin/m1ddc", "m1ddc", DarwinSummaryOptions); got != "I/O timeout on display" {
		t.Fatalf("Darwin 策略遇 Writing 前缀且 stderr 非空时应回退 stderr：%q", got)
	}
	if got := SummarizeCommandError("Writing 18\n", "   \n", "/opt/bin/m1ddc", "m1ddc", DarwinSummaryOptions); got != "Writing 18" {
		t.Fatalf("Darwin 策略 stderr 为空时保留 Writing 行：%q", got)
	}

	// Linux 策略：优先 stderr，为空时回退 stdout。
	if got := SummarizeCommandError("stdout hint\n", "stderr failure\n", "/usr/bin/ddcutil", "ddcutil", LinuxSummaryOptions); got != "stderr failure" {
		t.Fatalf("Linux 策略应优先 stderr：%q", got)
	}
	if got := SummarizeCommandError("No displays found\n", "\n  \n", "/usr/bin/ddcutil", "ddcutil", LinuxSummaryOptions); got != "No displays found" {
		t.Fatalf("Linux 策略 stderr 为空时应回退 stdout：%q", got)
	}
	if got := SummarizeCommandError(" \n", "\t\n", "/usr/bin/ddcutil", "ddcutil", LinuxSummaryOptions); got != "" {
		t.Fatalf("双流均为空白时应返回空串：%q", got)
	}
}

func TestSummarizeCommandErrorRedactsPathsControlsAndTruncates(t *testing.T) {
	toolPath := "/Users/alice/private/tools/m1ddc"
	raw := toolPath + ": I/O error via /Users/alice/secret/cfg, ~/my/conf, C:\\Users\\alice\\app.exe, \\\\fileserver01\\share\\diag.log and /dev/i2c-1\t\x07\x1b   tail"
	got := SummarizeCommandError(raw, "", toolPath, "m1ddc", DarwinSummaryOptions)

	for _, forbidden := range []string{
		toolPath,
		"/Users/alice",
		"secret/cfg",
		"~/my/conf",
		`C:\Users\alice\app.exe`,
		`\\fileserver01\share\diag.log`,
		"/dev/i2c-1",
		"\t",
		"\x07",
		"\x1b",
		"  ",
	} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("摘要泄露敏感路径或未折叠控制/空白字符 %q：%q", forbidden, got)
		}
	}
	if !strings.Contains(got, "m1ddc") {
		t.Fatalf("toolPath 应替换为 toolLabel：%q", got)
	}
	if !strings.Contains(got, "I/O error") {
		t.Fatalf("不应误伤普通斜杠文本 I/O：%q", got)
	}

	// 验证同父目录兄弟子路径不会先替换父目录而残留 "[路径]/..." 后缀。
	siblingGot := SummarizeCommandError("/opt/m1ddc: failed reading /opt/alice/secret.conf", "", "/opt/m1ddc", "m1ddc", DarwinSummaryOptions)
	for _, forbidden := range []string{"/opt/m1ddc", "/opt/alice", "alice", "secret.conf", "[路径]/"} {
		if strings.Contains(siblingGot, forbidden) {
			t.Fatalf("同父目录兄弟路径脱敏残留 %q：%q", forbidden, siblingGot)
		}
	}
	if siblingGot != "m1ddc: failed reading [路径]" {
		t.Fatalf("同父目录兄弟路径摘要异常：%q", siblingGot)
	}

	// 验证超过 160 runes 时按 rune 截断（含多字节中文）。
	longCN := strings.Repeat("错", MaxPublicErrorSummaryRunes+40)
	truncated := SummarizeCommandError(longCN, "", "", "ddcutil", LinuxSummaryOptions)
	if len([]rune(truncated)) != MaxPublicErrorSummaryRunes || !strings.HasSuffix(truncated, "...") {
		t.Fatalf("超长摘要应精确截断为 %d runes 并附省略号：runes=%d got=%q", MaxPublicErrorSummaryRunes, len([]rune(truncated)), truncated)
	}

	// 验证 1 MiB 无换行单行输入也能正常走完 SummarizeCommandError。
	oneMiB := strings.Repeat("x", 1<<20)
	fromOneMiB := SummarizeCommandError(oneMiB, "", "", "m1ddc", DarwinSummaryOptions)
	if len([]rune(fromOneMiB)) != MaxPublicErrorSummaryRunes || !strings.HasSuffix(fromOneMiB, "...") {
		t.Fatalf("1 MiB 单行摘要截断异常：runes=%d", len([]rune(fromOneMiB)))
	}
}
