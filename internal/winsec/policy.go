package winsec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// 固定 Windows 系统主体 SID，不得由目录当前属主或环境变量动态推导信任边界。
const (
	LocalSystemSID      = "S-1-5-18"
	AdministratorsSID   = "S-1-5-32-544"
	TrustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// Windows 文件/目录访问掩码、ACE 标志与驱动器类型常量（跨平台可见以支持策略单测）。
const (
	ReadControl    uint32 = 0x00020000
	ReadAttributes uint32 = 0x00000080
	Delete         uint32 = 0x00010000
	FileAllAccess  uint32 = 0x001f01ff

	GenericAll     uint32 = 0x10000000
	GenericExecute uint32 = 0x20000000
	GenericWrite   uint32 = 0x40000000
	GenericRead    uint32 = 0x80000000

	InheritOnlyACE byte = 0x08

	// DangerousDirectoryWriteMask 覆盖可删除/改写当前目录、修改 DACL/属主、
	// 删除子项或操作重解析点的权限位；不包含 FILE_ADD_SUBDIRECTORY(0x4)，
	// 因 MS-FSA 规定仅持有 0x4 无法替换既有子项或设置重解析点，新子项仍会逐级核验。
	DangerousDirectoryWriteMask uint32 = Delete | 0x00040000 | 0x00080000 | 0x40 | 0x2 | 0x10 | 0x100

	// DangerousFileWriteMask 在目录危险写位基础上额外包含 FILE_APPEND_DATA(0x4)，
	// 文件场景下该位可追加修改文件内容，必须拒绝。
	DangerousFileWriteMask uint32 = DangerousDirectoryWriteMask | 0x4

	DriveRemovable uint32 = 2
	DriveFixed     uint32 = 3
)

var (
	// ErrSecurityViolation 表示对象所有者、DACL 或安全描述符不满足策略要求。
	ErrSecurityViolation = errors.New("winsec: 安全策略校验失败")
	// ErrInvalidInput 表示传入的 DLL 名称、UTF-16 缓冲区或安全参数非法。
	ErrInvalidInput = errors.New("winsec: 参数无效")
)

// ViolationError 承载所有者或 DACL 校验拒绝的结构化诊断信息，便于调用方保留分类与排错上下文。
type ViolationError struct {
	Reason       string
	OwnerSID     string
	CurrentSID   string
	PrincipalSID string
	HasACE       bool
	ACEType      uint8
	ACEFlags     uint8
	ACEMask      uint32
}

func (e *ViolationError) Error() string {
	if e == nil {
		return ErrSecurityViolation.Error()
	}
	return e.Reason
}

func (e *ViolationError) Unwrap() error { return ErrSecurityViolation }

// OwnerPolicy 定义允许的对象所有者范围。
type OwnerPolicy int

const (
	// OwnerCurrentOnly 仅允许当前用户 SID（私有目录、私有文件、配置锁文件）。
	OwnerCurrentOnly OwnerPolicy = iota
	// OwnerCurrentOrAdmin 允许当前用户、SYSTEM 或 Administrators（例如提升令牌创建的既有 ConfigDir）。
	OwnerCurrentOrAdmin
	// OwnerTrustedSystem 允许当前用户、SYSTEM、Administrators 或 TrustedInstaller（更高层祖先目录）。
	OwnerTrustedSystem
)

// DACLPolicy 定义 Windows 对象所有者与 DACL 的校验策略。
type DACLPolicy struct {
	CurrentSID string
	Owner      OwnerPolicy
	// StrictPrivate 要求 DACL 仅包含 1 条针对当前用户的非继承独占完全控制（FILE_ALL_ACCESS）允许条目。
	StrictPrivate bool
	// PrivateOnly 要求仅当前用户可被授予非零访问权限（允许拒绝条目与仅继承条目）。
	PrivateOnly bool
	// AllowAddSubdirectory 允许非可信主体在目录上仅持有 FILE_ADD_SUBDIRECTORY(0x4)；
	// 文件场景必须为 false。
	AllowAddSubdirectory bool
	// RejectUnknownMaskBits 展开 GENERIC_* 后若仍存在超出 FILE_ALL_ACCESS 的未知位则拒绝。
	RejectUnknownMaskBits bool
}

// ValidateDLLName 校验系统 DLL 仅为基础文件名，禁止路径分隔符、盘符、父目录引用或 NUL 字符，
// 防止通过拼接相对路径逃逸出可信系统目录。
func ValidateDLLName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) || strings.ContainsRune(name, 0) || strings.Contains(name, "..") {
		return fmt.Errorf("%w: 系统DLL名称无效: %q", ErrInvalidInput, name)
	}
	return nil
}

// DecodeUTF16 严格解码以 NUL 结尾的 UTF-16 切片，拒绝缺失终止符或包含孤立代理项的数据，
// 避免非法代理项被静默替换为 U+FFFD 导致路径或标识比对失真。
func DecodeUTF16(data []uint16) (string, error) {
	end := -1
	for i, value := range data {
		if value == 0 {
			end = i
			break
		}
	}
	if end < 0 {
		return "", fmt.Errorf("%w: UTF-16字段缺少终止符", ErrInvalidInput)
	}
	for offset := 0; offset < end; offset++ {
		value := data[offset]
		if value >= 0xd800 && value <= 0xdbff {
			if offset+1 >= end || data[offset+1] < 0xdc00 || data[offset+1] > 0xdfff {
				return "", fmt.Errorf("%w: UTF-16字段含损坏的代理对", ErrInvalidInput)
			}
			offset++
		} else if value >= 0xdc00 && value <= 0xdfff {
			return "", fmt.Errorf("%w: UTF-16字段含孤立的低代理项", ErrInvalidInput)
		}
	}
	return string(utf16.Decode(data[:end])), nil
}

// IsTrustedSID 判断 candidate 是否属于当前用户或固定的本机可信管理主体。
func IsTrustedSID(candidate, current string) bool {
	if candidate == "" {
		return false
	}
	return candidate == current || candidate == LocalSystemSID || candidate == AdministratorsSID || candidate == TrustedInstallerSID
}

// OwnerAllowed 按指定策略核验对象所有者 SID 是否可信。
func OwnerAllowed(owner, current string, policy OwnerPolicy) bool {
	if owner == "" || current == "" {
		return false
	}
	switch policy {
	case OwnerCurrentOnly:
		return owner == current
	case OwnerCurrentOrAdmin:
		return owner == current || owner == LocalSystemSID || owner == AdministratorsSID
	case OwnerTrustedSystem:
		return IsTrustedSID(owner, current)
	default:
		return false
	}
}

// PrivateSDDL 构造显式指定当前用户为所有者且启用受保护 DACL（D:P）的 SDDL 字符串。
// 管理员提升令牌创建对象时默认所有者可能是 Administrators，必须显式声明 O: 与 D:P。
func PrivateSDDL(sid string, directory bool) string {
	flags := ""
	if directory {
		flags = "OICI"
	}
	return "O:" + sid + "D:P(A;" + flags + ";FA;;;" + sid + ")"
}

// ExpandFileGenericMask 将 Windows 文件/目录的 GENERIC_* 高位权限展开为对应的具体访问位，
// 并报告展开后是否仍残留超出 FILE_ALL_ACCESS 的未知高位。
func ExpandFileGenericMask(mask uint32) (expanded uint32, hasUnknown bool) {
	expanded = mask
	if expanded&GenericAll != 0 {
		expanded |= FileAllAccess
	}
	if expanded&GenericRead != 0 {
		expanded |= 0x00120089
	}
	if expanded&GenericWrite != 0 {
		expanded |= 0x00120116
	}
	if expanded&GenericExecute != 0 {
		expanded |= 0x001200a0
	}
	expanded &^= GenericAll | GenericRead | GenericWrite | GenericExecute
	return expanded, expanded&^FileAllAccess != 0
}

// validateSecurityBytes 按 policy 校验对象所有者 SID 与原始二进制 DACL 缓冲区。
// decodeSID 负责验证二进制 SID 合法性并转换为字符串（Windows 上走 IsValidSid + GetLengthSid + formatSIDBytes）。
func validateSecurityBytes(ownerSID string, aclBytes []byte, decodeSID func(raw []byte) (string, error), policy DACLPolicy) error {
	if !OwnerAllowed(ownerSID, policy.CurrentSID, policy.Owner) {
		return &ViolationError{
			Reason:     "对象所有者不符合安全策略",
			OwnerSID:   ownerSID,
			CurrentSID: policy.CurrentSID,
		}
	}
	if len(aclBytes) < 8 {
		return &ViolationError{Reason: "对象DACL长度无效"}
	}
	revision := aclBytes[0]
	if revision != 2 && revision != 4 {
		return &ViolationError{Reason: "对象DACL版本无法安全核验"}
	}
	size := int(binary.LittleEndian.Uint16(aclBytes[2:4]))
	count := int(binary.LittleEndian.Uint16(aclBytes[4:6]))
	if size < 8 || size > len(aclBytes) {
		return &ViolationError{Reason: "对象DACL结构长度无效"}
	}
	if policy.StrictPrivate && count != 1 {
		return &ViolationError{Reason: "私有对象必须仅有当前用户的完整授权"}
	}
	acl := aclBytes[:size]
	offset := 8
	for index := 0; index < count; index++ {
		if offset > len(acl)-4 {
			return &ViolationError{Reason: "DACL条目越界"}
		}
		aceSize := int(binary.LittleEndian.Uint16(acl[offset+2 : offset+4]))
		if aceSize < 4 || aceSize%4 != 0 || aceSize > len(acl)-offset {
			return &ViolationError{Reason: "DACL条目长度无效"}
		}
		ace := acl[offset : offset+aceSize]
		offset += aceSize
		aceType, aceFlags := ace[0], ace[1]

		if !policy.StrictPrivate && aceFlags&InheritOnlyACE != 0 {
			// 例如卷根的 CREATOR OWNER 完全控制仅继承给子项，不授予当前对象权限。
			continue
		}
		var rawMask uint32
		if len(ace) >= 8 {
			rawMask = binary.LittleEndian.Uint32(ace[4:8])
		}
		// 仅允许标准 ACCESS_ALLOWED_ACE(0) 与 ACCESS_DENIED_ACE(1)，拒绝对象/回调等无法证明安全的 ACE。
		if len(ace) < 16 || aceType > 1 || aceFlags&^byte(0x1f) != 0 {
			return &ViolationError{
				Reason:   "DACL包含无法证明安全的条目类型",
				HasACE:   true,
				ACEType:  aceType,
				ACEFlags: aceFlags,
				ACEMask:  rawMask,
			}
		}
		// 标准 ACE 中 SID 紧随 8 字节头，Revision 固定为 1、SubAuthorityCount <= 15，总长严格等于 16 + 4*SubAuthorityCount。
		if ace[8] != 1 || ace[9] > 15 || 16+4*int(ace[9]) != len(ace) {
			return &ViolationError{
				Reason:   "DACL条目的SID边界无效",
				HasACE:   true,
				ACEType:  aceType,
				ACEFlags: aceFlags,
				ACEMask:  rawMask,
			}
		}
		entrySID, err := decodeSID(ace[8:])
		if err != nil {
			return err
		}
		expandedMask, hasUnknown := ExpandFileGenericMask(rawMask)
		if policy.RejectUnknownMaskBits && hasUnknown {
			return &ViolationError{
				Reason:       "DACL包含无法解释的文件授权位",
				HasACE:       true,
				ACEType:      aceType,
				ACEFlags:     aceFlags,
				ACEMask:      rawMask,
				PrincipalSID: entrySID,
			}
		}
		if policy.StrictPrivate {
			if aceType != 0 || aceFlags&InheritOnlyACE != 0 || entrySID != policy.CurrentSID || expandedMask != FileAllAccess {
				return &ViolationError{
					Reason:       "私有对象DACL必须仅授权当前用户完全控制",
					HasACE:       true,
					ACEType:      aceType,
					ACEFlags:     aceFlags,
					ACEMask:      rawMask,
					PrincipalSID: entrySID,
				}
			}
			continue
		}
		// 拒绝条目（ACCESS_DENIED_ACE）仅会收紧权限，不会扩大不可信主体访问面。
		if aceType == 1 {
			continue
		}
		if policy.PrivateOnly {
			if entrySID != policy.CurrentSID && rawMask != 0 {
				return &ViolationError{
					Reason:       "私有对象允许非当前用户主体访问",
					HasACE:       true,
					ACEType:      aceType,
					ACEFlags:     aceFlags,
					ACEMask:      rawMask,
					PrincipalSID: entrySID,
				}
			}
			continue
		}
		if IsTrustedSID(entrySID, policy.CurrentSID) {
			continue
		}
		dangerous := DangerousFileWriteMask
		if policy.AllowAddSubdirectory {
			dangerous = DangerousDirectoryWriteMask
		}
		if expandedMask&dangerous != 0 {
			return &ViolationError{
				Reason:       "对象允许不可信主体改写或替换",
				HasACE:       true,
				ACEType:      aceType,
				ACEFlags:     aceFlags,
				ACEMask:      rawMask,
				PrincipalSID: entrySID,
			}
		}
	}
	return nil
}
