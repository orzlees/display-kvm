// Package buildinfo 提供编译期注入的构建身份与更新信任公钥只读视图。
package buildinfo

import (
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

const (
	// UpdaterSchemaVersion 为更新清单与签名文件的冻结模式版本。
	UpdaterSchemaVersion = 1
	// ReleaseRepo 为硬编码官方发布仓库标识。
	ReleaseRepo = "orzlees/display-kvm"
)

// 以下变量由构建脚本通过 -ldflags "-X github.com/orzlee/displayKvm/internal/buildinfo.<Name>=..." 注入。
var (
	Version              = "0.0.0-dev"
	Commit               = ""
	BuildDate            = ""
	ExtraTrustedKeysJSON = ""
)

// defaultTrustedUpdatePublicKeys 为编译进二进制的官方更新信任公钥表（key_id -> 32 字节 Ed25519 公钥）。
// 当前默认置空以保持 Fail-Closed（引导手动更新）；正式发版密钥就绪后按如下结构配置主钥与轮换备钥：
//
//	"prod-2026-01": { ... 32 bytes ... }, // 当前主签名公钥
//	"prod-2026-07": { ... 32 bytes ... }, // 预置轮换备用公钥
var defaultTrustedUpdatePublicKeys = map[string][32]byte{}

// Info 描述当前二进制的只读构建身份快照。
type Info struct {
	Version              string   `json:"version"`
	Commit               string   `json:"commit"`
	BuildDate            string   `json:"build_date"`
	IsDev                bool     `json:"is_dev"`
	UpdaterSchemaVersion int      `json:"updater_schema_version"`
	ReleaseRepo          string   `json:"release_repo"`
	TrustedKeyIDs        []string `json:"trusted_key_ids"`
}

// IsDevBuild 判断当前构建是否为开发态构建。
// 命中空串、"dev"、"(devel)"、"0.0.0-dev" 或版本号包含 "-dev"（不区分大小写）时返回 true。
func IsDevBuild() bool {
	lower := strings.ToLower(strings.TrimSpace(Version))
	if lower == "" || lower == "dev" || lower == "(devel)" || lower == "0.0.0-dev" {
		return true
	}
	return strings.Contains(lower, "-dev")
}

// TrustedUpdatePublicKeys 返回合并内置只读表与 ExtraTrustedKeysJSON 后的公钥映射深拷贝。
// 内置公钥优先级更高且不可被 ExtraTrustedKeysJSON 覆盖；ExtraTrustedKeysJSON 中任何非法 JSON 或非法条目均静默忽略而不 panic。
func TrustedUpdatePublicKeys() map[string][32]byte {
	keys := make(map[string][32]byte, len(defaultTrustedUpdatePublicKeys))
	for id, pub := range defaultTrustedUpdatePublicKeys {
		keys[id] = pub
	}
	rawJSON := strings.TrimSpace(ExtraTrustedKeysJSON)
	if rawJSON == "" {
		return keys
	}
	var extra map[string]string
	if err := json.Unmarshal([]byte(rawJSON), &extra); err != nil {
		return keys
	}
	for id, hexPub := range extra {
		if !isValidKeyID(id) {
			continue
		}
		if _, exists := defaultTrustedUpdatePublicKeys[id]; exists {
			continue
		}
		pub, ok := decodeHexPubKey32(hexPub)
		if !ok {
			continue
		}
		keys[id] = pub
	}
	return keys
}

// TrustedKeyIDs 按字典序返回当前受信任的更新公钥 key_id 列表。
func TrustedKeyIDs() []string {
	keys := TrustedUpdatePublicKeys()
	ids := make([]string, 0, len(keys))
	for id := range keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Current 返回当前二进制的构建身份快照。
func Current() Info {
	return Info{
		Version:              Version,
		Commit:               Commit,
		BuildDate:            BuildDate,
		IsDev:                IsDevBuild(),
		UpdaterSchemaVersion: UpdaterSchemaVersion,
		ReleaseRepo:          ReleaseRepo,
		TrustedKeyIDs:        TrustedKeyIDs(),
	}
}

func isValidKeyID(id string) bool {
	if len(id) == 0 || len(id) > 32 {
		return false
	}
	first := id[0]
	if !(first >= 'a' && first <= 'z' || first >= '0' && first <= '9') {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func decodeHexPubKey32(raw string) ([32]byte, bool) {
	var out [32]byte
	if len(raw) != 64 {
		return out, false
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != 32 {
		return out, false
	}
	copy(out[:], decoded)
	return out, true
}
