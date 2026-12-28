package winsec

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// formatSIDBytes 按 Windows 原生 SID 文本格式将二进制 SID 编码为字符串（S-1-<auth>-<sub0>-...）。
// 仅接受 Revision=1、SubAuthorityCount<=15 且总长度严格等于 8+4*SubAuthorityCount 的完整缓冲区。
func formatSIDBytes(raw []byte) (string, error) {
	if len(raw) < 8 || len(raw) > 68 {
		return "", fmt.Errorf("%w: SID字节长度无效(%d)", ErrInvalidInput, len(raw))
	}
	if raw[0] != 1 {
		return "", fmt.Errorf("%w: 不支持的SID版本(%d)", ErrInvalidInput, raw[0])
	}
	subCount := int(raw[1])
	if subCount > 15 {
		return "", fmt.Errorf("%w: SID子权限数量超限(%d)", ErrInvalidInput, subCount)
	}
	if len(raw) != 8+4*subCount {
		return "", fmt.Errorf("%w: SID字节长度与子权限数量不匹配(len=%d subCount=%d)", ErrInvalidInput, len(raw), subCount)
	}
	var authority uint64
	for _, b := range raw[2:8] {
		authority = (authority << 8) | uint64(b)
	}
	var b strings.Builder
	b.Grow(16 + subCount*11)
	b.WriteString("S-1-")
	// IdentifierAuthority 小于 2^32 时输出十进制；达到或超过 2^32（高 16 位非零）时，
	// Windows 原生 RtlConvertSidToUnicodeString / ConvertSidToStringSidW 实际输出无前导零的
	// 大写十六进制（如 S-1-0x28651FE848-12-72-9-110），与 [MS-DTYP] §2.4.2.1 ABNF 的
	// 12HEXDIG 存在差异，此处以真实 Win32 API 行为为准。
	if authority < 0x100000000 {
		b.WriteString(strconv.FormatUint(authority, 10))
	} else {
		fmt.Fprintf(&b, "0x%X", authority)
	}
	for i := 0; i < subCount; i++ {
		sub := binary.LittleEndian.Uint32(raw[8+4*i : 12+4*i])
		b.WriteByte('-')
		b.WriteString(strconv.FormatUint(uint64(sub), 10))
	}
	return b.String(), nil
}
