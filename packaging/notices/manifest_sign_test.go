package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/update"
)

func writeSampleManifest(t *testing.T, dir string) string {
	t.Helper()
	m := update.ReleaseManifest{
		SchemaVersion:     1,
		Repo:              buildinfo.ReleaseRepo,
		Version:           "v26.02.01",
		Commit:            strings.Repeat("a", 40),
		PublishedAt:       "2026-02-01T12:00:00Z",
		MinUpdaterVersion: "0.0.0",
		Assets: []update.ManifestAsset{
			{
				Name:   "displaykvm-v26.02.01-darwin-arm64.tar.gz",
				Size:   12345,
				SHA256: strings.Repeat("b", 64),
			},
		},
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "release-manifest.json")
	if err := os.WriteFile(p, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSignAndVerifyManifest_AllKeyEncodingsAndTamper(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	seed := priv.Seed()

	encodings := map[string]string{
		"seed_hex":    hex.EncodeToString(seed),
		"priv64_hex":  hex.EncodeToString(priv),
		"seed_b64":    base64.StdEncoding.EncodeToString(seed),
		"priv64_b64":  base64.StdEncoding.EncodeToString(priv),
	}

	for name, encodedKey := range encodings {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			manifestPath := writeSampleManifest(t, dir)
			sigPath := filepath.Join(dir, "release-manifest.json.sig")
			t.Setenv("TEST_SIGN_KEY", encodedKey)

			if err := runSignManifest([]string{
				"--manifest", manifestPath,
				"--sig-out", sigPath,
				"--key-id", "prod-2026-01",
				"--key-env", "TEST_SIGN_KEY",
			}); err != nil {
				t.Fatalf("sign-manifest(%s) 失败: %v", name, err)
			}

			// 正常验签（带与不带 --key-id）
			if err := runVerifyManifest([]string{
				"--manifest", manifestPath,
				"--sig", sigPath,
				"--pubkey-hex", pubHex,
				"--key-id", "prod-2026-01",
			}); err != nil {
				t.Fatalf("verify-manifest(%s) 失败: %v", name, err)
			}

			// 错误 --key-id 拒绝
			if err := runVerifyManifest([]string{
				"--manifest", manifestPath,
				"--sig", sigPath,
				"--pubkey-hex", pubHex,
				"--key-id", "prod-2026-99",
			}); err == nil {
				t.Fatal("key_id 不匹配应当失败")
			}

			// 篡改 manifest 必须失败
			orig, _ := os.ReadFile(manifestPath)
			tamperedPath := filepath.Join(dir, "tampered.json")
			_ = os.WriteFile(tamperedPath, append(orig, ' '), 0o644)
			if err := runVerifyManifest([]string{
				"--manifest", tamperedPath,
				"--sig", sigPath,
				"--pubkey-hex", pubHex,
			}); err == nil {
				t.Fatal("篡改 manifest 应当验签失败")
			}

			// 错误公钥拒绝
			otherPub, _, _ := ed25519.GenerateKey(nil)
			if err := runVerifyManifest([]string{
				"--manifest", manifestPath,
				"--sig", sigPath,
				"--pubkey-hex", hex.EncodeToString(otherPub),
			}); err == nil {
				t.Fatal("错误公钥应当验签失败")
			}
		})
	}
}

func TestSignManifest_RejectsBadKeyBadManifestAndSymlink(t *testing.T) {
	dir := t.TempDir()
	manifestPath := writeSampleManifest(t, dir)
	sigPath := filepath.Join(dir, "out.sig")

	// 1) 空环境变量拒绝
	t.Setenv("EMPTY_SIGN_KEY", "")
	if err := runSignManifest([]string{"--manifest", manifestPath, "--sig-out", sigPath, "--key-id", "prod-2026-01", "--key-env", "EMPTY_SIGN_KEY"}); err == nil {
		t.Fatal("空私钥环境变量应当拒绝")
	}

	// 2) 公钥半段与种子不匹配的 64B 私钥拒绝
	_, priv, _ := ed25519.GenerateKey(nil)
	badPriv := append([]byte(nil), priv...)
	badPriv[len(badPriv)-1] ^= 0xff
	t.Setenv("BAD_SIGN_KEY", hex.EncodeToString(badPriv))
	if err := runSignManifest([]string{"--manifest", manifestPath, "--sig-out", sigPath, "--key-id", "prod-2026-01", "--key-env", "BAD_SIGN_KEY"}); err == nil {
		t.Fatal("损坏的 64B 私钥应当拒绝")
	}

	// 3) 非法 manifest JSON 拒绝签名
	badManifest := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badManifest, []byte(`{"schema_version":1}`), 0o644)
	t.Setenv("GOOD_SIGN_KEY", hex.EncodeToString(priv.Seed()))
	if err := runSignManifest([]string{"--manifest", badManifest, "--sig-out", sigPath, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
		t.Fatal("非法 manifest 应当拒绝签名")
	}

	// 4) 符号链接 manifest 或输出路径拒绝
	symManifest := filepath.Join(dir, "sym-manifest.json")
	if err := os.Symlink(manifestPath, symManifest); err != nil {
		t.Fatal(err)
	}
	if err := runSignManifest([]string{"--manifest", symManifest, "--sig-out", sigPath, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
		t.Fatal("符号链接 manifest 应当拒绝")
	}
	symOut := filepath.Join(dir, "sym-out.sig")
	if err := os.Symlink(filepath.Join(dir, "real-out.sig"), symOut); err != nil {
		t.Fatal(err)
	}
	if err := runSignManifest([]string{"--manifest", manifestPath, "--sig-out", symOut, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
		t.Fatal("符号链接输出路径应当拒绝")
	}
}

func TestAtomicWriteFile_PreservesExistingModeAndLeavesNoTempFiles(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MODE_SIGN_KEY", hex.EncodeToString(priv.Seed()))

	for _, mode := range []os.FileMode{0o600, 0o755} {
		dir := t.TempDir()
		manifestPath := writeSampleManifest(t, dir)
		sigPath := filepath.Join(dir, "release-manifest.json.sig")
		if err := os.WriteFile(sigPath, []byte("old"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(sigPath, mode); err != nil {
			t.Fatal(err)
		}
		if err := runSignManifest([]string{
			"--manifest", manifestPath,
			"--sig-out", sigPath,
			"--key-id", "prod-2026-01",
			"--key-env", "MODE_SIGN_KEY",
		}); err != nil {
			t.Fatalf("覆写 %#o 签名文件失败: %v", mode, err)
		}
		info, err := os.Lstat(sigPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Fatalf("期望保留目标权限 %#o，实际 %#o", mode, got)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".tmp") {
				t.Fatalf("发现未清理临时文件: %s", e.Name())
			}
		}
	}
}
