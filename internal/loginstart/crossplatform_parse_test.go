package loginstart

import (
	"debug/buildinfo"
	"debug/pe"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/orzlee/displayKvm/internal/model"
)

func encodeUTF16LEWithNUL(units []uint16) []byte {
	withNUL := append(append([]uint16(nil), units...), 0)
	out := make([]byte, len(withNUL)*2)
	for i, u := range withNUL {
		out[2*i] = byte(u)
		out[2*i+1] = byte(u >> 8)
	}
	return out
}

func TestXDGDesktopStringEncodeDecode(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"DisplayKVM", "DisplayKVM"},
		{`a\b` + "\tc", `a\\b\tc`},
		{"/opt/`id`/displaykvm", "/opt/`id`/displaykvm"},
		{"中文 应用", "中文 应用"},
	}
	for _, tc := range cases {
		encoded, err := encodeXDGDesktopString(tc.raw)
		if err != nil {
			t.Fatalf("encodeXDGDesktopString(%q) 失败: %v", tc.raw, err)
		}
		if encoded != tc.want {
			t.Fatalf("encodeXDGDesktopString(%q)=%q，期望=%q", tc.raw, encoded, tc.want)
		}
		decoded, err := decodeXDGDesktopString(encoded)
		if err != nil || decoded != tc.raw {
			t.Fatalf("decodeXDGDesktopString(%q)=%q err=%v，期望=%q", encoded, decoded, err, tc.raw)
		}
	}

	if got, err := decodeXDGDesktopString(`a\sb\nc\td\re\\`); err != nil || got != "a b\nc\td\re\\" {
		t.Fatalf("decodeXDGDesktopString 标准转义异常: got=%q err=%v", got, err)
	}

	for _, bad := range []string{"a\x00b", "a\rb", "a\nb"} {
		if _, err := encodeXDGDesktopString(bad); err == nil {
			t.Fatalf("encodeXDGDesktopString 应拒绝非法控制字符 %q", bad)
		}
		if _, err := decodeXDGDesktopString(bad); err == nil {
			t.Fatalf("decodeXDGDesktopString 应拒绝原始非法控制字符 %q", bad)
		}
	}
	for _, bad := range []string{`trailing\`, `bad\x`, "backtick\\`"} {
		if _, err := decodeXDGDesktopString(bad); err == nil {
			t.Fatalf("decodeXDGDesktopString 应拒绝非法转义 %q", bad)
		}
	}
}

func TestXDGDesktopExecBacktickAndEscapingRoundTrip(t *testing.T) {
	backtickOnly, err := encodeXDGDesktopExecArg("/opt/`id`/displaykvm")
	if err != nil {
		t.Fatalf("encodeXDGDesktopExecArg 反引号路径失败: %v", err)
	}
	if want := "\"/opt/\\`id\\`/displaykvm\""; backtickOnly != want {
		t.Fatalf("仅含反引号路径未按预期加引号转义: got=%q want=%q", backtickOnly, want)
	}

	cases := [][]string{
		{"/opt/displaykvm/displaykvm", "--login-start"},
		{"/opt/`id`/displaykvm", "--login-start"},
		{"`whoami`", ""},
		{"/home/alice/My Apps/displaykvmd", "-startup-profile", "/home/alice/My Config/DisplayKVM/startup.json"},
		{`/home/alice/a$b\c"d%e` + "`f`/displaykvmd", "-startup-profile", `/home/alice/100% dir/startup.json`},
		{"/opt/tab\tdir/displaykvm", "--login-start"},
	}
	for _, args := range cases {
		execVal, err := encodeXDGDesktopExec(args)
		if err != nil {
			t.Fatalf("encodeXDGDesktopExec(%q) 失败: %v", args, err)
		}
		encodedLine, err := encodeXDGDesktopString(execVal)
		if err != nil {
			t.Fatalf("encodeXDGDesktopString(%q) 失败: %v", execVal, err)
		}
		decodedLine, err := decodeXDGDesktopString(encodedLine)
		if err != nil {
			t.Fatalf("decodeXDGDesktopString(%q) 失败: %v", encodedLine, err)
		}
		got, err := decodeXDGDesktopExec(decodedLine)
		if err != nil || !reflect.DeepEqual(got, args) {
			t.Fatalf("Exec 往返不一致: want=%q got=%q err=%v", args, got, err)
		}
	}

	if _, err := encodeXDGDesktopExec(nil); err == nil {
		t.Fatal("encodeXDGDesktopExec 应拒绝空参数切片")
	}
	for _, bad := range []string{"/opt/a\x00b", "/opt/a\rb", "/opt/a\nb"} {
		if _, err := encodeXDGDesktopExecArg(bad); err == nil {
			t.Fatalf("encodeXDGDesktopExecArg 应拒绝控制字符 %q", bad)
		}
		if _, err := encodeXDGDesktopExec([]string{bad}); err == nil {
			t.Fatalf("encodeXDGDesktopExec 应拒绝控制字符 %q", bad)
		}
	}
}

func TestXDGDesktopExecDecodeRejectsControlCharsAndReserved(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"nul outside quotes", "/opt/a\x00b/displaykvm"},
		{"cr outside quotes", "/opt/a\rb/displaykvm"},
		{"lf outside quotes", "/opt/a\nb/displaykvm"},
		{"nul inside quotes", "\"/opt/a\x00b/displaykvm\""},
		{"cr inside quotes", "\"/opt/a\rb/displaykvm\""},
		{"lf inside quotes", "\"/opt/a\nb/displaykvm\""},
		{"unquoted backtick", "/opt/`id`/displaykvm"},
		{"unquoted dollar", "/opt/$HOME/displaykvm"},
		{"unquoted semicolon", "/opt/a;b"},
		{"unquoted pipe", "/opt/a|b"},
		{"unquoted ampersand", "/opt/a&b"},
		{"unquoted gt", "/opt/a>b"},
		{"unquoted lt", "/opt/a<b"},
		{"unquoted backslash", `/opt/a\b`},
		{"unquoted single quote", "/opt/a'b"},
		{"unquoted equals", "--flag=value"},
		{"unquoted field code", "/opt/displaykvm %f"},
		{"quoted field code", `"/opt/displaykvm %u"`},
		{"trailing percent", "/opt/displaykvm%"},
		{"unclosed quote", `"/opt/displaykvm`},
		{"unclosed escape", `"/opt/displaykvm\`},
		{"illegal escape in quotes", `"/opt/\n"`},
		{"missing space after quote", `"/opt/displaykvm"--login-start`},
		{"empty exec", ""},
		{"whitespace only", " \t "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeXDGDesktopExec(tc.input); err == nil {
				t.Fatalf("decodeXDGDesktopExec(%q) 应返回错误", tc.input)
			}
		})
	}
}

func TestParseXDGDesktopEntryStrictValidation(t *testing.T) {
	execVal, err := encodeXDGDesktopExec([]string{"/opt/`app`/displaykvm", "--login-start"})
	if err != nil {
		t.Fatal(err)
	}
	execLine, err := encodeXDGDesktopString(execVal)
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Version=1.0",
		"Name=DisplayKVM",
		"Exec=" + execLine,
		"Terminal=false",
		"X-DisplayKVM-LoginStart=" + desktopMarkerFallback,
		"X-DisplayKVM-Target=desktop",
	}, "\n") + "\n"
	values, err := parseXDGDesktopEntry([]byte(raw))
	if err != nil {
		t.Fatalf("parseXDGDesktopEntry 合法内容失败: %v", err)
	}
	if len(values) != 7 {
		t.Fatalf("期望 7 个字段，实际 %d: %+v", len(values), values)
	}
	args, err := decodeXDGDesktopExec(values["Exec"])
	if err != nil || !reflect.DeepEqual(args, []string{"/opt/`app`/displaykvm", "--login-start"}) {
		t.Fatalf("解析后 Exec 异常: args=%q err=%v", args, err)
	}

	// 经 desktop 字符串层还原出的 \n/\r 必须在 Exec 入口被拒。
	for _, injected := range []string{
		"[Desktop Entry]\nExec=/opt/a\\nb/displaykvm\n",
		"[Desktop Entry]\nExec=\"/opt/a\\rb/displaykvm\"\n",
	} {
		parsed, err := parseXDGDesktopEntry([]byte(injected))
		if err != nil {
			t.Fatalf("预期 parseXDGDesktopEntry 先还原转义供 Exec 校验: %q err=%v", injected, err)
		}
		if _, err := decodeXDGDesktopExec(parsed["Exec"]); err == nil {
			t.Fatalf("decodeXDGDesktopExec 应拒绝还原后的控制字符: %q", parsed["Exec"])
		}
	}

	badEntries := []string{
		"",
		"[Other]\nType=Application\n",
		"[Desktop Entry]\n\nType=Application\n",
		"[Desktop Entry]\n# comment\nType=Application\n",
		"[Desktop Entry]\nType=Application\n[Extra]\nA=B\n",
		"[Desktop Entry]\nNoEquals\n",
		"[Desktop Entry]\n=val\n",
		"[Desktop Entry]\n Key =val\n",
		"[Desktop Entry]\nType=Application\nType=Link\n",
		"[Desktop Entry]\nExec=/opt/a\rb\n",
		"[Desktop Entry]\nExec=/opt/a\x00b\n",
		"[Desktop Entry]\nName=bad\\q\n",
		"[Desktop Entry]\nType=Application\n\n",
	}
	for _, bad := range badEntries {
		if _, err := parseXDGDesktopEntry([]byte(bad)); err == nil {
			t.Fatalf("parseXDGDesktopEntry 应拒绝非法内容: %q", bad)
		}
	}
}

const desktopMarkerFallback = "io.github.orzlee.displaykvm.loginstart.v1"

func TestDecodeWindowsRunUTF16(t *testing.T) {
	valid := []string{
		"",
		`"C:\Program Files\DisplayKVM\displaykvm.exe" --login-start`,
		`"D:\中文目录\displaykvmd.exe"`,
		"emoji 😀 ok",
		"literal \uFFFD replacement",
	}
	for _, want := range valid {
		raw := encodeUTF16LEWithNUL(utf16.Encode([]rune(want)))
		got, err := decodeWindowsRunUTF16(raw)
		if err != nil || got != want {
			t.Fatalf("decodeWindowsRunUTF16(%q)=%q err=%v", want, got, err)
		}
	}

	badCases := []struct {
		name string
		raw  []byte
	}{
		{"empty", nil},
		{"one byte", []byte{0}},
		{"odd bytes", []byte{'a', 0, 0}},
		{"missing terminator", []byte{'a', 0, 'b', 0}},
		{"embedded nul", []byte{'a', 0, 0, 0, 'b', 0, 0, 0}},
		{"lone high surrogate", encodeUTF16LEWithNUL([]uint16{0xD83D})},
		{"lone low surrogate", encodeUTF16LEWithNUL([]uint16{0xDE00})},
		{"reversed surrogate", encodeUTF16LEWithNUL([]uint16{0xDE00, 0xD83D})},
		{"exceeds maxStartupBytes", make([]byte, maxStartupBytes+2)},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeWindowsRunUTF16(tc.raw); err == nil || model.CodeOf(err) != model.CodePermissionDenied {
				t.Fatalf("decodeWindowsRunUTF16(%s) 应返回 CodePermissionDenied，实际: %v", tc.name, err)
			}
		})
	}
}

func TestValidateWindowsLocalDirPath(t *testing.T) {
	validCases := []struct {
		input string
		want  []string
	}{
		{`C:\`, []string{`C:\`}},
		{`c:\`, []string{`c:\`}},
		{
			`C:\Users\Alice\AppData\Roaming\DisplayKVM`,
			[]string{
				`C:\`,
				`C:\Users`,
				`C:\Users\Alice`,
				`C:\Users\Alice\AppData`,
				`C:\Users\Alice\AppData\Roaming`,
				`C:\Users\Alice\AppData\Roaming\DisplayKVM`,
			},
		},
		{`D:\Program Files\.hidden\v1.0`, []string{`D:\`, `D:\Program Files`, `D:\Program Files\.hidden`, `D:\Program Files\.hidden\v1.0`}},
	}
	for _, tc := range validCases {
		got, err := validateWindowsLocalDirPath(tc.input)
		if err != nil {
			t.Fatalf("validateWindowsLocalDirPath(%q) 失败: %v", tc.input, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("validateWindowsLocalDirPath(%q)=%q，期望=%q", tc.input, got, tc.want)
		}
	}

	invalidCases := []string{
		"",
		"C:",
		`C:Users`,
		`1:\Users`,
		"/Users/Alice",
		"C:/Users",
		`C:\Users/Alice`,
		`\\server\share`,
		`\\?\C:\Users`,
		`\\.\C:\Users`,
		`C:\\Users`,
		`C:\Users\\Alice`,
		`C:\Users\.`,
		`C:\Users\..`,
		`C:\Users\..\Windows`,
		`C:\Users\`,
		`C:\Users\Alice\`,
		`C:\Users\bad `,
		`C:\Users\bad.`,
		`C:\Users\bad. `,
		`C:\Users\...`,
		"C:\\Users\\a\x00b",
		"C:\\Users\\a\tb",
		"C:\\Users\\a\rb",
		"C:\\Users\\a\nb",
		"C:\\Users\\a\x1fb",
		`C:\Users\file:stream`,
		`C:\Users\a"b`,
		`C:\Users\%APPDATA%`,
		`C:\Users\a*b`,
		`C:\Users\a?b`,
		`C:\Users\a<b`,
		`C:\Users\a>b`,
		`C:\Users\a|b`,
	}
	for _, bad := range invalidCases {
		if got, err := validateWindowsLocalDirPath(bad); err == nil || model.CodeOf(err) != model.CodePermissionDenied {
			t.Fatalf("validateWindowsLocalDirPath(%q) 应返回 CodePermissionDenied，实际 got=%q err=%v", bad, got, err)
		}
	}
}

func TestValidateWindowsPEHeader(t *testing.T) {
	valid := []struct {
		arch    string
		machine uint16
	}{
		{"amd64", pe.IMAGE_FILE_MACHINE_AMD64},
		{"arm64", pe.IMAGE_FILE_MACHINE_ARM64},
		{"386", pe.IMAGE_FILE_MACHINE_I386},
	}
	for _, tc := range valid {
		header := pe.FileHeader{Machine: tc.machine, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}
		if err := validateWindowsPEHeader(header, tc.arch, "displaykvm.exe"); err != nil {
			t.Fatalf("合法 PE 头(%s)被拒绝: %v", tc.arch, err)
		}
	}

	invalid := []struct {
		name   string
		header pe.FileHeader
		arch   string
	}{
		{"wrong arch", pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_ARM64, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}, "amd64"},
		{"dll flag", pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE | pe.IMAGE_FILE_DLL}, "amd64"},
		{"not executable", pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, Characteristics: 0}, "amd64"},
		{"unknown wantGOARCH", pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}, "riscv64"},
		{"empty wantGOARCH", pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}, ""},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateWindowsPEHeader(tc.header, tc.arch, "displaykvm.exe"); err == nil || model.CodeOf(err) != model.CodeInvalidConfig {
				t.Fatalf("非法 PE 头(%s)应返回 CodeInvalidConfig，实际: %v", tc.name, err)
			}
		})
	}
}

func TestValidateBinaryBuildInfo(t *testing.T) {
	makeInfo := func(entry, goos, goarch string) *buildinfo.BuildInfo {
		var settings []debug.BuildSetting
		if goos != "" {
			settings = append(settings, debug.BuildSetting{Key: "GOOS", Value: goos})
		}
		if goarch != "" {
			settings = append(settings, debug.BuildSetting{Key: "GOARCH", Value: goarch})
		}
		return &buildinfo.BuildInfo{Path: entry, Settings: settings}
	}
	const entry = "github.com/orzlee/displayKvm/desktop"
	if err := validateBinaryBuildInfo(makeInfo(entry, "linux", "amd64"), entry, "linux", "amd64", "displaykvm"); err != nil {
		t.Fatalf("合法 BuildInfo 被拒绝: %v", err)
	}

	invalid := []struct {
		name          string
		info          *buildinfo.BuildInfo
		expectedEntry string
		wantGOOS      string
		wantGOARCH    string
	}{
		{"nil info", nil, entry, "linux", "amd64"},
		{"empty expected entry", makeInfo(entry, "linux", "amd64"), "", "linux", "amd64"},
		{"empty wantGOOS", makeInfo(entry, "linux", "amd64"), entry, "", "amd64"},
		{"empty wantGOARCH", makeInfo(entry, "linux", "amd64"), entry, "linux", ""},
		{"wrong entry", makeInfo("github.com/orzlee/displayKvm/cmd/displaykvm", "linux", "amd64"), entry, "linux", "amd64"},
		{"missing GOOS", makeInfo(entry, "", "amd64"), entry, "linux", "amd64"},
		{"missing GOARCH", makeInfo(entry, "linux", ""), entry, "linux", "amd64"},
		{"wrong GOOS", makeInfo(entry, "darwin", "amd64"), entry, "linux", "amd64"},
		{"wrong GOARCH", makeInfo(entry, "linux", "arm64"), entry, "linux", "amd64"},
		{"empty GOOS value", &buildinfo.BuildInfo{Path: entry, Settings: []debug.BuildSetting{{Key: "GOOS", Value: ""}, {Key: "GOARCH", Value: "amd64"}}}, entry, "linux", "amd64"},
		{"duplicate GOOS", &buildinfo.BuildInfo{Path: entry, Settings: []debug.BuildSetting{{Key: "GOOS", Value: "windows"}, {Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "amd64"}}}, entry, "linux", "amd64"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateBinaryBuildInfo(tc.info, tc.expectedEntry, tc.wantGOOS, tc.wantGOARCH, "displaykvm"); err == nil || model.CodeOf(err) != model.CodeInvalidConfig {
				t.Fatalf("非法 BuildInfo(%s)应返回 CodeInvalidConfig，实际: %v", tc.name, err)
			}
		})
	}
}
