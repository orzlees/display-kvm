package winsec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestValidateDLLName(t *testing.T) {
	for _, valid := range []string{"kernel32.dll", "advapi32.dll", "atiadlxx.dll", "nvapi64.dll", "user32.dll"} {
		if err := ValidateDLLName(valid); err != nil {
			t.Fatalf("合法DLL名被拒绝 %q: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", ".", "..", `..\evil.dll`, `sub/evil.dll`, `C:\Windows\System32\kernel32.dll`, "evil\x00.dll", "a..b.dll"} {
		if err := ValidateDLLName(invalid); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("非法DLL名未拒绝 %q: %v", invalid, err)
		}
	}
}

func TestDecodeUTF16(t *testing.T) {
	for _, bad := range [][]uint16{
		{'a'},
		{0xd800, 0},
		{0xdc00, 0},
		{'x', 0xd83d, 'y', 0},
	} {
		if _, err := DecodeUTF16(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("损坏UTF-16未拒绝 %v: %v", bad, err)
		}
	}
	got, err := DecodeUTF16([]uint16{'C', ':', '\\', 0xd83d, 0xde00, 0, 'X'})
	if err != nil || got != `C:\😀` {
		t.Fatalf("有效UTF-16解码错误: got=%q err=%v", got, err)
	}
}

func TestOwnerAllowedAndTrustedSID(t *testing.T) {
	const current = "S-1-5-21-111-222-333-1001"
	cases := []struct {
		name      string
		owner     string
		private   bool
		configDir bool
		ancestor  bool
	}{
		{"current", current, true, true, true},
		{"system", LocalSystemSID, false, true, true},
		{"admins", AdministratorsSID, false, true, true},
		{"trusted-installer", TrustedInstallerSID, false, false, true},
		{"other-user", "S-1-5-21-111-222-333-1002", false, false, false},
		{"everyone", "S-1-1-0", false, false, false},
		{"empty", "", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := OwnerAllowed(tc.owner, current, OwnerCurrentOnly); got != tc.private {
				t.Fatalf("OwnerCurrentOnly(%q)=%v want=%v", tc.owner, got, tc.private)
			}
			if got := OwnerAllowed(tc.owner, current, OwnerCurrentOrAdmin); got != tc.configDir {
				t.Fatalf("OwnerCurrentOrAdmin(%q)=%v want=%v", tc.owner, got, tc.configDir)
			}
			if got := OwnerAllowed(tc.owner, current, OwnerTrustedSystem); got != tc.ancestor {
				t.Fatalf("OwnerTrustedSystem(%q)=%v want=%v", tc.owner, got, tc.ancestor)
			}
		})
	}
}

func TestPrivateSDDL(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	if got := PrivateSDDL(sid, false); got != "O:S-1-5-21-1-2-3-1001D:P(A;;FA;;;S-1-5-21-1-2-3-1001)" {
		t.Fatalf("文件SDDL不符合预期: %s", got)
	}
	if got := PrivateSDDL(sid, true); got != "O:S-1-5-21-1-2-3-1001D:P(A;OICI;FA;;;S-1-5-21-1-2-3-1001)" {
		t.Fatalf("目录SDDL不符合预期: %s", got)
	}
}

func TestExpandFileGenericMask(t *testing.T) {
	expanded, unknown := ExpandFileGenericMask(GenericAll)
	if expanded != FileAllAccess || unknown {
		t.Fatalf("GENERIC_ALL展开错误: mask=0x%x unknown=%v", expanded, unknown)
	}
	expanded, unknown = ExpandFileGenericMask(GenericWrite)
	if expanded&DangerousDirectoryWriteMask == 0 || unknown {
		t.Fatalf("GENERIC_WRITE展开后应命中危险写位: mask=0x%x unknown=%v", expanded, unknown)
	}
	expanded, unknown = ExpandFileGenericMask(GenericRead | GenericExecute)
	if expanded&DangerousFileWriteMask != 0 || unknown {
		t.Fatalf("GENERIC_READ|EXECUTE不应命中危险写位: mask=0x%x unknown=%v", expanded, unknown)
	}
	if _, unknown := ExpandFileGenericMask(0x01000000); !unknown {
		t.Fatal("未知权限高位未被标记")
	}
}

// encodeTestSID 按 Windows 二进制 SID 布局编码测试 SID（用于跨平台单测）。
func encodeTestSID(t *testing.T, sid string) []byte {
	t.Helper()
	parts := strings.Split(sid, "-")
	if len(parts) < 3 || parts[0] != "S" {
		t.Fatalf("非法测试SID: %s", sid)
	}
	rev, err := strconv.ParseUint(parts[1], 10, 8)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := strconv.ParseUint(parts[2], 10, 48)
	if err != nil {
		t.Fatal(err)
	}
	subs := parts[3:]
	out := make([]byte, 8+4*len(subs))
	out[0] = byte(rev)
	out[1] = byte(len(subs))
	for i := 0; i < 6; i++ {
		out[2+i] = byte(auth >> (8 * (5 - i)))
	}
	for i, s := range subs {
		val, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		binary.LittleEndian.PutUint32(out[8+4*i:], uint32(val))
	}
	return out
}

func decodeTestSID(raw []byte) (string, error) {
	if len(raw) < 8 || raw[0] != 1 {
		return "", fmt.Errorf("%w: 无效测试SID", ErrSecurityViolation)
	}
	count := int(raw[1])
	if len(raw) < 8+4*count {
		return "", fmt.Errorf("%w: 测试SID长度不足", ErrSecurityViolation)
	}
	var auth uint64
	for i := 0; i < 6; i++ {
		auth = (auth << 8) | uint64(raw[2+i])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "S-%d-%d", raw[0], auth)
	for i := 0; i < count; i++ {
		sub := binary.LittleEndian.Uint32(raw[8+4*i:])
		fmt.Fprintf(&b, "-%d", sub)
	}
	return b.String(), nil
}

func buildTestACE(t *testing.T, aceType, aceFlags byte, mask uint32, sid string) []byte {
	t.Helper()
	sidBytes := encodeTestSID(t, sid)
	ace := make([]byte, 8+len(sidBytes))
	ace[0] = aceType
	ace[1] = aceFlags
	binary.LittleEndian.PutUint16(ace[2:4], uint16(len(ace)))
	binary.LittleEndian.PutUint32(ace[4:8], mask)
	copy(ace[8:], sidBytes)
	return ace
}

func buildTestACL(revision byte, aces ...[]byte) []byte {
	total := 8
	for _, ace := range aces {
		total += len(ace)
	}
	acl := make([]byte, total)
	acl[0] = revision
	binary.LittleEndian.PutUint16(acl[2:4], uint16(total))
	binary.LittleEndian.PutUint16(acl[4:6], uint16(len(aces)))
	offset := 8
	for _, ace := range aces {
		copy(acl[offset:], ace)
		offset += len(ace)
	}
	return acl
}

func TestValidateSecurityBytesPolicies(t *testing.T) {
	const (
		current  = "S-1-5-21-10-20-30-1001"
		everyone = "S-1-1-0"
		creator  = "S-1-3-0"
	)
	strictPrivate := DACLPolicy{
		CurrentSID:            current,
		Owner:                 OwnerCurrentOnly,
		StrictPrivate:         true,
		AllowAddSubdirectory:  true,
		RejectUnknownMaskBits: true,
	}
	privateLock := DACLPolicy{
		CurrentSID:           current,
		Owner:                OwnerCurrentOnly,
		PrivateOnly:          true,
		AllowAddSubdirectory: true,
	}
	ancestorDir := DACLPolicy{
		CurrentSID:            current,
		Owner:                 OwnerTrustedSystem,
		AllowAddSubdirectory:  true,
		RejectUnknownMaskBits: true,
	}
	appFile := DACLPolicy{
		CurrentSID:           current,
		Owner:                OwnerTrustedSystem,
		AllowAddSubdirectory: false,
	}

	cases := []struct {
		name    string
		owner   string
		acl     []byte
		policy  DACLPolicy
		allowed bool
	}{
		{
			name:    "strict-private-ok",
			owner:   current,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, current)),
			policy:  strictPrivate,
			allowed: true,
		},
		{
			name:    "strict-private-foreign-owner",
			owner:   everyone,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, current)),
			policy:  strictPrivate,
			allowed: false,
		},
		{
			name:    "strict-private-extra-reader",
			owner:   current,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, current), buildTestACE(t, 0, 0, GenericRead, everyone)),
			policy:  strictPrivate,
			allowed: false,
		},
		{
			name:    "strict-private-empty-dacl",
			owner:   current,
			acl:     buildTestACL(2),
			policy:  strictPrivate,
			allowed: false,
		},
		{
			name:    "strict-private-inherit-only-rejected",
			owner:   current,
			acl:     buildTestACL(2, buildTestACE(t, 0, InheritOnlyACE, FileAllAccess, current)),
			policy:  strictPrivate,
			allowed: false,
		},
		{
			name:    "private-lock-allows-deny-and-inherit-only",
			owner:   current,
			acl:     buildTestACL(2, buildTestACE(t, 1, 0, FileAllAccess, everyone), buildTestACE(t, 0, InheritOnlyACE, GenericAll, creator), buildTestACE(t, 0, 0, FileAllAccess, current)),
			policy:  privateLock,
			allowed: true,
		},
		{
			name:    "private-lock-rejects-everyone-read",
			owner:   current,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, current), buildTestACE(t, 0, 0, 0x1, everyone)),
			policy:  privateLock,
			allowed: false,
		},
		{
			name:    "ancestor-allows-read-and-add-subdir-and-inherit-only",
			owner:   LocalSystemSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, LocalSystemSID), buildTestACE(t, 0, 0, GenericRead|GenericExecute|0x4, everyone), buildTestACE(t, 0, InheritOnlyACE, GenericAll, creator)),
			policy:  ancestorDir,
			allowed: true,
		},
		{
			name:    "ancestor-rejects-generic-write",
			owner:   LocalSystemSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, LocalSystemSID), buildTestACE(t, 0, 0, GenericWrite, everyone)),
			policy:  ancestorDir,
			allowed: false,
		},
		{
			name:    "ancestor-rejects-write-attributes",
			owner:   LocalSystemSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, LocalSystemSID), buildTestACE(t, 0, 0, 0x100, everyone)),
			policy:  ancestorDir,
			allowed: false,
		},
		{
			name:    "ancestor-rejects-delete-child",
			owner:   LocalSystemSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, LocalSystemSID), buildTestACE(t, 0, 0, 0x40, everyone)),
			policy:  ancestorDir,
			allowed: false,
		},
		{
			name:    "ancestor-rejects-object-ace",
			owner:   LocalSystemSID,
			acl:     buildTestACL(4, buildTestACE(t, 5, 0, GenericRead, everyone)),
			policy:  ancestorDir,
			allowed: false,
		},
		{
			name:    "ancestor-rejects-unknown-mask-bits",
			owner:   LocalSystemSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, 0x01000000, LocalSystemSID)),
			policy:  ancestorDir,
			allowed: false,
		},
		{
			name:    "app-file-rejects-append-bit-0x4",
			owner:   AdministratorsSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, AdministratorsSID), buildTestACE(t, 0, 0, 0x4, everyone)),
			policy:  appFile,
			allowed: false,
		},
		{
			name:    "app-file-allows-read-execute",
			owner:   AdministratorsSID,
			acl:     buildTestACL(2, buildTestACE(t, 0, 0, FileAllAccess, AdministratorsSID), buildTestACE(t, 0, 0, GenericRead|GenericExecute, everyone)),
			policy:  appFile,
			allowed: true,
		},
		{
			name:    "corrupt-revision",
			owner:   current,
			acl:     buildTestACL(9, buildTestACE(t, 0, 0, FileAllAccess, current)),
			policy:  strictPrivate,
			allowed: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSecurityBytes(tc.owner, tc.acl, decodeTestSID, tc.policy)
			if (err == nil) != tc.allowed {
				t.Fatalf("校验结果不符: allowed=%v err=%v", tc.allowed, err)
			}
			if err != nil && !errors.Is(err, ErrSecurityViolation) {
				t.Fatalf("安全拒绝错误应匹配 ErrSecurityViolation: %v", err)
			}
		})
	}
}
