package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/buildinfo"
)

func makeSignedManifestFixture(t *testing.T, keyID string, mutate func(*ReleaseManifest)) ([]byte, []byte, map[string][32]byte, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var pubArr [32]byte
	copy(pubArr[:], pub)
	m := ReleaseManifest{
		SchemaVersion:     1,
		Repo:              buildinfo.ReleaseRepo,
		Version:           "v26.02.01",
		Commit:            strings.Repeat("a", 40),
		PublishedAt:       "2026-02-01T10:00:00Z",
		MinUpdaterVersion: "v26.01.01",
		Assets: []ManifestAsset{
			{
				Name:   "displaykvm-v26.02.01-darwin-arm64.tar.gz",
				Size:   4096,
				SHA256: strings.Repeat("1", 64),
			},
		},
	}
	if mutate != nil {
		mutate(&m)
	}
	rawM, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	rawM = append(rawM, '\n')
	payload := append([]byte(ManifestDomainPrefix), rawM...)
	sigBytes := ed25519.Sign(priv, payload)
	sigDoc := ReleaseManifestSignature{
		SchemaVersion: 1,
		KeyID:         keyID,
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sigBytes),
	}
	rawSig, err := json.MarshalIndent(sigDoc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return rawM, rawSig, map[string][32]byte{keyID: pubArr}, priv
}

func TestVerifyManifestSignature_DomainSeparationAndStrictJSON(t *testing.T) {
	rawM, rawSig, keys, priv := makeSignedManifestFixture(t, "prod-2026-01", nil)

	// 1) 正常验签通过
	m, sig, err := VerifyManifestSignature(rawM, rawSig, keys)
	if err != nil || m == nil || sig == nil || sig.KeyID != "prod-2026-01" {
		t.Fatalf("合法签验失败: m=%v sig=%v err=%v", m, sig, err)
	}

	// 2) 未配置公钥返回 ErrTrustedKeysUnconfigured
	if _, _, err := VerifyManifestSignature(rawM, rawSig, nil); !errors.Is(err, ErrTrustedKeysUnconfigured) {
		t.Fatalf("空公钥表应返回 ErrTrustedKeysUnconfigured，实际: %v", err)
	}

	// 3) 缺少域分离前缀的签名（直接对 rawM 签名）必须被拒绝
	noDomainSig := ed25519.Sign(priv, rawM)
	badSigDoc, _ := json.Marshal(ReleaseManifestSignature{
		SchemaVersion: 1, KeyID: "prod-2026-01", Algorithm: "ed25519",
		Signature: base64.StdEncoding.EncodeToString(noDomainSig),
	})
	if _, _, err := VerifyManifestSignature(rawM, badSigDoc, keys); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("缺少域前缀的签名必须被拒绝，实际: %v", err)
	}

	// 4) 篡改清单任意 1 字节必须失败
	tampered := append([]byte(nil), rawM...)
	tampered[len(tampered)-2] ^= 0x01
	if _, _, err := VerifyManifestSignature(tampered, rawSig, keys); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("篡改清单必须失败，实际: %v", err)
	}

	// 5) 未知 key_id 拒绝
	if _, _, err := VerifyManifestSignature(rawM, rawSig, map[string][32]byte{"other-key": keys["prod-2026-01"]}); !errors.Is(err, ErrUnknownSigningKey) {
		t.Fatalf("未知 key_id 应返回 ErrUnknownSigningKey，实际: %v", err)
	}

	// 6) 签名含未知字段/尾随 token/非法 base64 空白/非 64B 均拒绝
	for name, bad := range map[string][]byte{
		"unknown_field":  []byte(`{"schema_version":1,"key_id":"prod-2026-01","algorithm":"ed25519","signature":"AAAA","extra":1}`),
		"trailing_token": append(append([]byte(nil), rawSig...), []byte("{}")...),
		"bad_alg":        []byte(`{"schema_version":1,"key_id":"prod-2026-01","algorithm":"rsa","signature":"` + base64.StdEncoding.EncodeToString(make([]byte, 64)) + `"}`),
		"whitespace_b64": []byte(`{"schema_version":1,"key_id":"prod-2026-01","algorithm":"ed25519","signature":"` + base64.StdEncoding.EncodeToString(make([]byte, 64)) + `\n"}`),
		"oversize_sig":   []byte(strings.Repeat(" ", MaxSignatureBytes+1)),
	} {
		if _, _, err := VerifyManifestSignature(rawM, bad, keys); !errors.Is(err, ErrSignatureInvalid) {
			t.Errorf("用例 %s 应返回 ErrSignatureInvalid，实际: %v", name, err)
		}
	}

	// 7) 合法签名但清单含非法字段（重复资产名、路径穿越、非 UTC 时区、大写 hex、超限体积）均拒绝
	badManifests := []struct {
		name string
		raw  []byte
	}{
		{"dup_keys", []byte(`{"schema_version":1,"schema_version":1}`)},
		{"unknown_field", []byte(`{"schema_version":1,"repo":"orzlees/display-kvm","version":"v1.0.0","commit":"` + strings.Repeat("a", 40) + `","published_at":"2026-02-01T00:00:00Z","min_updater_version":"0.0.0","assets":[{"name":"a.tar.gz","size":1,"sha256":"` + strings.Repeat("1", 64) + `"}],"extra":true}`)},
		{"non_utc", []byte(`{"schema_version":1,"repo":"orzlees/display-kvm","version":"v1.0.0","commit":"` + strings.Repeat("a", 40) + `","published_at":"2026-02-01T08:00:00+08:00","min_updater_version":"0.0.0","assets":[{"name":"a.tar.gz","size":1,"sha256":"` + strings.Repeat("1", 64) + `"}]}`)},
		{"path_traversal", []byte(`{"schema_version":1,"repo":"orzlees/display-kvm","version":"v1.0.0","commit":"` + strings.Repeat("a", 40) + `","published_at":"2026-02-01T00:00:00Z","min_updater_version":"0.0.0","assets":[{"name":"../a.tar.gz","size":1,"sha256":"` + strings.Repeat("1", 64) + `"}]}`)},
		{"dup_asset", []byte(`{"schema_version":1,"repo":"orzlees/display-kvm","version":"v1.0.0","commit":"` + strings.Repeat("a", 40) + `","published_at":"2026-02-01T00:00:00Z","min_updater_version":"0.0.0","assets":[{"name":"a.tar.gz","size":1,"sha256":"` + strings.Repeat("1", 64) + `"},{"name":"a.tar.gz","size":2,"sha256":"` + strings.Repeat("2", 64) + `"}]}`)},
		{"upper_commit", []byte(`{"schema_version":1,"repo":"orzlees/display-kvm","version":"v1.0.0","commit":"` + strings.Repeat("A", 40) + `","published_at":"2026-02-01T00:00:00Z","min_updater_version":"0.0.0","assets":[{"name":"a.tar.gz","size":1,"sha256":"` + strings.Repeat("1", 64) + `"}]}`)},
	}
	for _, tc := range badManifests {
		sigBytes := ed25519.Sign(priv, append([]byte(ManifestDomainPrefix), tc.raw...))
		sDoc, _ := json.Marshal(ReleaseManifestSignature{
			SchemaVersion: 1, KeyID: "prod-2026-01", Algorithm: "ed25519",
			Signature: base64.StdEncoding.EncodeToString(sigBytes),
		})
		if _, _, err := VerifyManifestSignature(tc.raw, sDoc, keys); !errors.Is(err, ErrManifestInvalid) {
			t.Errorf("清单异常用例 %s 应返回 ErrManifestInvalid，实际: %v", tc.name, err)
		}
	}
}

func TestParseSHA256Sidecar(t *testing.T) {
	digest := strings.Repeat("a", 64)
	good := []byte(digest + "  displaykvm-v26.02.01-darwin-arm64.tar.gz\n")
	got, err := ParseSHA256Sidecar(good, "displaykvm-v26.02.01-darwin-arm64.tar.gz")
	if err != nil || got != digest {
		t.Fatalf("合法 sidecar 解析失败: got=%q err=%v", got, err)
	}
	bad := [][]byte{
		[]byte(digest + " displaykvm-v26.02.01-darwin-arm64.tar.gz\n"),      // 单空格
		[]byte(digest + "  displaykvm-v26.02.01-darwin-arm64.tar.gz"),       // 缺换行
		[]byte(digest + "  displaykvm-v26.02.01-darwin-arm64.tar.gz\r\n"),   // CRLF
		[]byte(strings.ToUpper(digest) + "  displaykvm-v26.02.01-darwin-arm64.tar.gz\n"),
		[]byte(digest + "  other.tar.gz\n"),
		[]byte(digest + "  displaykvm-v26.02.01-darwin-arm64.tar.gz\nextra\n"),
	}
	for i, raw := range bad {
		if _, err := ParseSHA256Sidecar(raw, "displaykvm-v26.02.01-darwin-arm64.tar.gz"); err == nil {
			t.Errorf("非法 sidecar[%d] 应当拒绝: %q", i, string(raw))
		}
	}
}

func makeEligibilityBaseInput(t *testing.T) (EligibilityInput, []byte) {
	t.Helper()
	rawM, rawSig, keys, _ := makeSignedManifestFixture(t, "prod-2026-01", nil)
	assetName := "displaykvm-v26.02.01-darwin-arm64.tar.gz"
	return EligibilityInput{
		CurrentVersion:    "v26.01.05",
		IsDevBuild:        false,
		ReleaseTag:        "v26.2.1",
		ExpectedAssetName: assetName,
		TrustedKeys:       keys,
		RawManifest:       rawM,
		RawSignature:      rawSig,
		RawAssetSidecar:   []byte(strings.Repeat("1", 64) + "  " + assetName + "\n"),
		ActualAssetSize:   4096,
		ActualAssetSHA256: strings.Repeat("1", 64),
	}, rawM
}

func TestEvaluateReleaseEligibility_EligibleAndFailClosed(t *testing.T) {
	base, _ := makeEligibilityBaseInput(t)
	if res := EvaluateReleaseEligibility(base); res.Outcome != OutcomeEligible || res.Reason != ReasonNone || res.Asset == nil {
		t.Fatalf("合法发布应通过全门禁，实际: %+v", res)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*EligibilityInput)
		want   EligibilityReason
	}{
		{"trusted_keys_unconfigured", func(in *EligibilityInput) { in.TrustedKeys = nil }, ReasonTrustedKeysUnconfigured},
		{"dev_build_manual_only", func(in *EligibilityInput) { in.IsDevBuild = true; in.CurrentVersion = "(devel)" }, ReasonDevBuildManualOnly},
		{"signature_unavailable", func(in *EligibilityInput) { in.RawSignature = nil }, ReasonSignatureUnavailable},
		{"updater_version_too_old", func(in *EligibilityInput) { in.CurrentVersion = "v25.12.31" }, ReasonUpdaterVersionTooOld},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.mutate(&in)
			got := EvaluateReleaseEligibility(in)
			if got.Outcome != OutcomeAvailableManualOnly || got.Reason != tc.want {
				t.Fatalf("got %+v, want manual_only/%s", got, tc.want)
			}
		})
	}
}

func TestEvaluateReleaseEligibility_HardRejectionsAndUpToDate(t *testing.T) {
	base, rawM := makeEligibilityBaseInput(t)
	mEvil, sEvil, kEvil, _ := makeSignedManifestFixture(t, "prod-2026-01", func(m *ReleaseManifest) { m.Repo = "evil/fork" })

	same := base
	same.CurrentVersion = "v26.2.1"
	if got := EvaluateReleaseEligibility(same); got.Outcome != OutcomeUpToDate || got.Reason != ReasonNone {
		t.Fatalf("同版本应返回 up_to_date，实际 %+v", got)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*EligibilityInput)
		want   EligibilityReason
	}{
		{"signature_invalid", func(in *EligibilityInput) { in.RawManifest = append(append([]byte(nil), rawM...), '\n') }, ReasonSignatureInvalid},
		{"manifest_mismatch_repo", func(in *EligibilityInput) { in.TrustedKeys, in.RawManifest, in.RawSignature = kEvil, mEvil, sEvil }, ReasonManifestMismatch},
		{"manifest_mismatch_tag", func(in *EligibilityInput) { in.ReleaseTag = "v26.02.02" }, ReasonManifestMismatch},
		{"manifest_mismatch_missing_asset", func(in *EligibilityInput) { in.ExpectedAssetName = "displaykvm-v26.02.01-linux-amd64.tar.gz" }, ReasonManifestMismatch},
		{"downgrade_rejected", func(in *EligibilityInput) { in.CurrentVersion = "v26.03.01" }, ReasonDowngradeRejected},
		{"checksum_mismatch_sidecar", func(in *EligibilityInput) { in.RawAssetSidecar = []byte(strings.Repeat("2", 64) + "  " + in.ExpectedAssetName + "\n") }, ReasonChecksumMismatch},
		{"checksum_mismatch_size", func(in *EligibilityInput) { in.ActualAssetSize = 4097 }, ReasonChecksumMismatch},
		{"checksum_mismatch_negative_size", func(in *EligibilityInput) { in.ActualAssetSize = -1 }, ReasonChecksumMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.mutate(&in)
			got := EvaluateReleaseEligibility(in)
			if got.Outcome != OutcomeRejected || got.Reason != tc.want {
				t.Fatalf("got %+v, want rejected/%s", got, tc.want)
			}
		})
	}
}
