// Package update 实现版本解析、离线 Ed25519 清单签验与 GitHub Releases 更新检查。
package update

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// Version 表示解析后的 CalVer/SemVer 版本号。
// 核心 3 段允许前导零（如 v26.01.05 == v26.1.5），BuildMeta 不参与大小比较。
type Version struct {
	Major, Minor, Patch uint64
	Prerelease          []string
	BuildMeta           string
}

// ParseVersion 严格解析 [vV]?<major>.<minor>.<patch>[-<prerelease>][+<buildmeta>]。
// 拒绝空白、控制字符、负号、空段、非 ASCII 数字及 uint64 溢出。
func ParseVersion(raw string) (Version, error) {
	if raw == "" || hasSpaceOrControl(raw) {
		return Version{}, fmt.Errorf("版本号为空或含空白/控制字符: %q", raw)
	}
	s := raw
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	var buildMeta string
	if before, after, hasBuild := strings.Cut(s, "+"); hasBuild {
		if !isValidBuildMeta(after) {
			return Version{}, fmt.Errorf("构建元数据无效: %q", raw)
		}
		buildMeta, s = after, before
	}
	s, preRaw, hasPre := strings.Cut(s, "-")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("版本核心段必须为 3 段: %q", raw)
	}
	var core [3]uint64
	for i, p := range parts {
		if !isASCIIDigits(p) {
			return Version{}, fmt.Errorf("版本核心段必须为非负 ASCII 数字: %q", raw)
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return Version{}, fmt.Errorf("版本核心段溢出: %q", raw)
		}
		core[i] = n
	}
	var preStrs []string
	if hasPre {
		var err error
		if preStrs, err = parsePrerelease(preRaw, raw); err != nil {
			return Version{}, err
		}
	}
	return Version{Major: core[0], Minor: core[1], Patch: core[2], Prerelease: preStrs, BuildMeta: buildMeta}, nil
}

// CompareVersion 解析并比较两个版本字符串，返回 -1、0 或 1。
func CompareVersion(a, b string) (int, error) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, fmt.Errorf("解析版本 a 失败: %w", err)
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, fmt.Errorf("解析版本 b 失败: %w", err)
	}
	return va.Compare(vb), nil
}

// Compare 按 SemVer/CalVer 优先级比较两个版本，忽略 BuildMeta。
func (v Version) Compare(other Version) int {
	if c := cmp.Or(cmp.Compare(v.Major, other.Major), cmp.Compare(v.Minor, other.Minor), cmp.Compare(v.Patch, other.Patch)); c != 0 {
		return c
	}
	aPre, bPre := v.Prerelease, other.Prerelease
	if len(aPre) == 0 || len(bPre) == 0 {
		if len(aPre) == len(bPre) {
			return 0
		}
		if len(aPre) == 0 {
			return 1
		}
		return -1
	}
	for i := range min(len(aPre), len(bPre)) {
		if c := cmpPreIdent(aPre[i], bPre[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(aPre), len(bPre))
}

// IsPrerelease 报告版本是否携带预发布段。
func (v Version) IsPrerelease() bool { return len(v.Prerelease) > 0 }

// Normalized 返回去除 v/V 前缀、消除核心段前导零并剥离 +buildmeta 后的规范化字符串。
func (v Version) Normalized() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Prerelease) == 0 {
		return base
	}
	return base + "-" + strings.Join(v.Prerelease, ".")
}

func parsePrerelease(preRaw, raw string) ([]string, error) {
	if preRaw == "" {
		return nil, fmt.Errorf("预发布段不能为空: %q", raw)
	}
	parts := strings.Split(preRaw, ".")
	for _, seg := range parts {
		if seg == "" || !allBytesIn(seg, false) {
			return nil, fmt.Errorf("预发布标识无效: %q", raw)
		}
		if isASCIIDigits(seg) {
			if _, err := strconv.ParseUint(seg, 10, 64); err != nil {
				return nil, fmt.Errorf("预发布数字段溢出: %q", raw)
			}
		}
	}
	return parts, nil
}

func cmpPreIdent(a, b string) int {
	aNum, aErr := strconv.ParseUint(a, 10, 64)
	bNum, bErr := strconv.ParseUint(b, 10, 64)
	aIsNum, bIsNum := isASCIIDigits(a) && aErr == nil, isASCIIDigits(b) && bErr == nil
	switch {
	case aIsNum && bIsNum:
		return cmp.Compare(aNum, bNum)
	case aIsNum:
		return -1
	case bIsNum:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

func hasSpaceOrControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isValidBuildMeta(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if seg == "" || !allBytesIn(seg, false) {
			return false
		}
	}
	return true
}

func allBytesIn(s string, allowDot bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-' || (allowDot && c == '.')) {
			return false
		}
	}
	return true
}
