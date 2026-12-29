package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/model"
)

const (
	// ManifestDomainPrefix 防止跨协议/跨文件 Ed25519 签名重放的域分离前缀。
	ManifestDomainPrefix = "displaykvm-release-manifest-v1\n"
	MaxManifestBytes     = 256 * 1024
	MaxSignatureBytes    = 4 * 1024
	MaxSidecarBytes      = 4 * 1024
)

var (
	ErrTrustedKeysUnconfigured = errors.New("未配置更新信任公钥")
	ErrUnknownSigningKey       = errors.New("签名使用的 key_id 不在信任列表")
	ErrSignatureInvalid        = errors.New("更新清单 Ed25519 签名无效")
	ErrManifestInvalid         = errors.New("更新清单内容或结构无效")
)

type ManifestAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type ReleaseManifest struct {
	SchemaVersion     int             `json:"schema_version"`
	Repo              string          `json:"repo"`
	Version           string          `json:"version"`
	Commit            string          `json:"commit"`
	PublishedAt       string          `json:"published_at"`
	MinUpdaterVersion string          `json:"min_updater_version"`
	Assets            []ManifestAsset `json:"assets"`
}

type ReleaseManifestSignature struct {
	SchemaVersion int    `json:"schema_version"`
	KeyID         string `json:"key_id"`
	Algorithm     string `json:"algorithm"`
	Signature     string `json:"signature"`
}

type EligibilityOutcome string
type EligibilityReason string

const (
	OutcomeEligible               EligibilityOutcome = "eligible"
	OutcomeAvailableManualOnly    EligibilityOutcome = "available_manual_only"
	OutcomeRejected               EligibilityOutcome = "rejected"
	OutcomeUpToDate               EligibilityOutcome = "up_to_date"
	ReasonNone                    EligibilityReason  = ""
	ReasonTrustedKeysUnconfigured EligibilityReason  = "trusted_keys_unconfigured"
	ReasonDevBuildManualOnly      EligibilityReason  = "dev_build_manual_only"
	ReasonSignatureUnavailable    EligibilityReason  = "signature_unavailable"
	ReasonUpdaterVersionTooOld    EligibilityReason  = "updater_version_too_old"
	ReasonSignatureInvalid        EligibilityReason  = "signature_invalid"
	ReasonManifestMismatch        EligibilityReason  = "manifest_mismatch"
	ReasonChecksumMismatch        EligibilityReason  = "checksum_mismatch"
	ReasonDowngradeRejected       EligibilityReason  = "downgrade_rejected"
)

type EligibilityInput struct {
	CurrentVersion, ReleaseTag, ExpectedAssetName, ExpectedRepo string
	IsDevBuild                                                  bool
	TrustedKeys                                                 map[string][32]byte
	RawManifest, RawSignature, RawAssetSidecar                  []byte
	ActualAssetSize                                             int64
	ActualAssetSHA256                                           string
}

type EligibilityResult struct {
	Outcome   EligibilityOutcome
	Reason    EligibilityReason
	Message   string
	Manifest  *ReleaseManifest
	Signature *ReleaseManifestSignature
	Asset     *ManifestAsset
}

// ParseManifest 严格解码并校验 release-manifest.json 的字节上限、字段与取值范围。
func ParseManifest(rawManifest []byte) (*ReleaseManifest, error) {
	if len(rawManifest) == 0 || len(rawManifest) > MaxManifestBytes {
		return nil, fmt.Errorf("%w: 清单大小超限 (%d 字节)", ErrManifestInvalid, len(rawManifest))
	}
	var m ReleaseManifest
	if err := model.DecodeJSON(rawManifest, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifestInvalid, err)
	}
	if err := validateManifestFields(&m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifestInvalid, err)
	}
	return &m, nil
}

// ParseManifestSignature 严格解码并校验 release-manifest.json.sig，返回结构体与 64 字节签名。
func ParseManifestSignature(rawSig []byte) (*ReleaseManifestSignature, []byte, error) {
	if len(rawSig) == 0 || len(rawSig) > MaxSignatureBytes {
		return nil, nil, fmt.Errorf("%w: 签名文件大小超限 (%d 字节)", ErrSignatureInvalid, len(rawSig))
	}
	var sig ReleaseManifestSignature
	if err := model.DecodeJSON(rawSig, &sig); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	if sig.SchemaVersion != buildinfo.UpdaterSchemaVersion || !IsValidKeyID(sig.KeyID) || sig.Algorithm != "ed25519" ||
		sig.Signature == "" || strings.ContainsAny(sig.Signature, " \t\r\n") {
		return nil, nil, fmt.Errorf("%w: 签名元数据或 Base64 格式无效", ErrSignatureInvalid)
	}
	sigBytes, err := base64.StdEncoding.Strict().DecodeString(sig.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return nil, nil, fmt.Errorf("%w: 签名必须为严格 64 字节 Standard Base64", ErrSignatureInvalid)
	}
	return &sig, sigBytes, nil
}

// VerifyManifestSignature 先校验域分离 Ed25519 原始字节签名，再严格解码校验清单内容。
func VerifyManifestSignature(rawManifest, rawSig []byte, trustedKeys map[string][32]byte) (*ReleaseManifest, *ReleaseManifestSignature, error) {
	if len(trustedKeys) == 0 {
		return nil, nil, ErrTrustedKeysUnconfigured
	}
	if len(rawManifest) == 0 || len(rawManifest) > MaxManifestBytes {
		return nil, nil, fmt.Errorf("%w: 清单大小超限 (%d 字节)", ErrManifestInvalid, len(rawManifest))
	}
	sig, sigBytes, err := ParseManifestSignature(rawSig)
	if err != nil {
		return nil, nil, err
	}
	pub, ok := trustedKeys[sig.KeyID]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrUnknownSigningKey, sig.KeyID)
	}
	payload := append(append(make([]byte, 0, len(ManifestDomainPrefix)+len(rawManifest)), ManifestDomainPrefix...), rawManifest...)
	if !ed25519.Verify(ed25519.PublicKey(pub[:]), payload, sigBytes) {
		return nil, nil, ErrSignatureInvalid
	}
	manifest, err := ParseManifest(rawManifest)
	return manifest, sig, err
}

// ParseSHA256Sidecar 严格校验 `<64小写hex>  <exact_name>\n` 格式。
func ParseSHA256Sidecar(raw []byte, expectedName string) (string, error) {
	suffix, text := "  "+expectedName+"\n", string(raw)
	if len(raw) == 0 || len(raw) > MaxSidecarBytes || !isValidAssetName(expectedName) || !strings.HasSuffix(text, suffix) {
		return "", errors.New("sha256 sidecar 大小、格式或文件名不匹配")
	}
	digest := text[:len(text)-len(suffix)]
	if !isLowerHex(digest, 64) {
		return "", errors.New("sha256 sidecar 摘要格式无效")
	}
	return digest, nil
}

// EvaluateReleaseEligibility 执行全部 8 项更新门禁，区分 Fail-Closed 降级码与硬校验失败码。
func EvaluateReleaseEligibility(in EligibilityInput) EligibilityResult {
	switch {
	case len(in.TrustedKeys) == 0:
		return EligibilityResult{Outcome: OutcomeAvailableManualOnly, Reason: ReasonTrustedKeysUnconfigured, Message: "未配置更新信任公钥"}
	case in.IsDevBuild:
		return EligibilityResult{Outcome: OutcomeAvailableManualOnly, Reason: ReasonDevBuildManualOnly, Message: "开发态构建禁用自动更新"}
	case len(in.RawManifest) == 0 || len(in.RawSignature) == 0:
		return EligibilityResult{Outcome: OutcomeAvailableManualOnly, Reason: ReasonSignatureUnavailable, Message: "发布缺少完整签名清单"}
	}
	manifest, sig, err := VerifyManifestSignature(in.RawManifest, in.RawSignature, in.TrustedKeys)
	if err != nil {
		reason := ReasonSignatureInvalid
		if errors.Is(err, ErrManifestInvalid) {
			reason = ReasonManifestMismatch
		}
		return EligibilityResult{Outcome: OutcomeRejected, Reason: reason, Message: err.Error()}
	}
	expectedRepo := in.ExpectedRepo
	if expectedRepo == "" {
		expectedRepo = buildinfo.ReleaseRepo
	}
	mVer, errM := ParseVersion(manifest.Version)
	tVer, errT := ParseVersion(in.ReleaseTag)
	cVer, errC := ParseVersion(in.CurrentVersion)
	minVer, errMin := ParseVersion(manifest.MinUpdaterVersion)
	if manifest.Repo != expectedRepo || errM != nil || errT != nil || mVer.Compare(tVer) != 0 || errC != nil || errMin != nil {
		return EligibilityResult{Outcome: OutcomeRejected, Reason: ReasonManifestMismatch, Message: "清单仓库、标签或版本元数据不匹配"}
	}
	if cmpRes := mVer.Compare(cVer); cmpRes < 0 {
		return EligibilityResult{Outcome: OutcomeRejected, Reason: ReasonDowngradeRejected, Message: fmt.Sprintf("拒绝降级：%s < %s", manifest.Version, in.CurrentVersion)}
	} else if cmpRes == 0 {
		return EligibilityResult{Outcome: OutcomeUpToDate, Reason: ReasonNone, Message: "当前已是最新版本", Manifest: manifest, Signature: sig}
	}
	if cVer.Compare(minVer) < 0 {
		return EligibilityResult{Outcome: OutcomeAvailableManualOnly, Reason: ReasonUpdaterVersionTooOld, Message: fmt.Sprintf("当前版本 %s 低于最低自更新版本 %s", in.CurrentVersion, manifest.MinUpdaterVersion), Manifest: manifest, Signature: sig}
	}
	return matchAndVerifyAsset(manifest, sig, in)
}

func matchAndVerifyAsset(manifest *ReleaseManifest, sig *ReleaseManifestSignature, in EligibilityInput) EligibilityResult {
	var matched *ManifestAsset
	for i := range manifest.Assets {
		if isValidAssetName(in.ExpectedAssetName) && manifest.Assets[i].Name == in.ExpectedAssetName {
			copyAsset := manifest.Assets[i]
			matched = &copyAsset
			break
		}
	}
	if matched == nil {
		return EligibilityResult{Outcome: OutcomeRejected, Reason: ReasonManifestMismatch, Message: fmt.Sprintf("清单未包含目标资产 %q", in.ExpectedAssetName)}
	}
	if len(in.RawAssetSidecar) > 0 {
		if digest, err := ParseSHA256Sidecar(in.RawAssetSidecar, matched.Name); err != nil || digest != matched.SHA256 {
			return EligibilityResult{Outcome: OutcomeRejected, Reason: ReasonChecksumMismatch, Message: "资产 .sha256 sidecar 与签名清单不一致"}
		}
	}
	if (in.ActualAssetSize != 0 && in.ActualAssetSize != matched.Size) || (in.ActualAssetSHA256 != "" && in.ActualAssetSHA256 != matched.SHA256) {
		return EligibilityResult{Outcome: OutcomeRejected, Reason: ReasonChecksumMismatch, Message: "资产大小或 SHA-256 与签名清单不一致"}
	}
	return EligibilityResult{Outcome: OutcomeEligible, Reason: ReasonNone, Manifest: manifest, Signature: sig, Asset: matched}
}

func validateManifestFields(m *ReleaseManifest) error {
	_, errV := ParseVersion(m.Version)
	_, errMin := ParseVersion(m.MinUpdaterVersion)
	pubTime, errPub := time.Parse(time.RFC3339, m.PublishedAt)
	if m.SchemaVersion != buildinfo.UpdaterSchemaVersion || !isValidRepoSlug(m.Repo) || !isLowerHex(m.Commit, 40) || errV != nil || errMin != nil || errPub != nil {
		return errors.New("清单头字段、版本号或发布时间无效")
	}
	if _, offset := pubTime.Zone(); offset != 0 || len(m.Assets) == 0 {
		return errors.New("published_at 必须为 UTC 且 assets 不能为空")
	}
	seen := make(map[string]struct{}, len(m.Assets))
	for _, a := range m.Assets {
		if !isValidAssetName(a.Name) || a.Size <= 0 || !isLowerHex(a.SHA256, 64) {
			return fmt.Errorf("资产条目 %q 无效", a.Name)
		}
		if _, dup := seen[a.Name]; dup {
			return fmt.Errorf("存在重复资产名: %q", a.Name)
		}
		seen[a.Name] = struct{}{}
	}
	return nil
}

// IsValidKeyID 校验签名密钥 ID 是否符合 `^[a-z0-9][a-z0-9._-]{0,31}$`。
func IsValidKeyID(id string) bool {
	return len(id) > 0 && len(id) <= 32 && ((id[0] >= 'a' && id[0] <= 'z') || (id[0] >= '0' && id[0] <= '9')) && isTokenChars(id[1:], false)
}

func isLowerHex(s string, exactLen int) bool {
	for i := 0; len(s) == exactLen && i < len(s); i++ {
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return false
		}
	}
	return len(s) == exactLen
}

func isValidAssetName(name string) bool {
	return name != "" && name != "." && name != ".." && strings.TrimSpace(name) == name && !strings.ContainsAny(name, `/\`) && !hasSpaceOrControl(name)
}

func isValidRepoSlug(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/") && isTokenChars(owner, true) && isTokenChars(name, true)
}

func isTokenChars(s string, allowUpper bool) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || c == '.' || c == '_' || c == '-' || (allowUpper && c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}
