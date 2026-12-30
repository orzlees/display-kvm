package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

	// 4) 符号链接或重解析点 manifest / 输出路径均拒绝（拆分为独立子测试，避免相互跳过）
	t.Run("rejects_symlink_manifest", func(t *testing.T) {
		subDir := t.TempDir()
		localManifest := writeSampleManifest(t, subDir)
		localSig := filepath.Join(subDir, "out.sig")
		symManifest := filepath.Join(subDir, "sym-manifest.json")
		targetArg := symManifest
		if err := os.Symlink(localManifest, symManifest); err != nil {
			if !isWindowsSymlinkPrivilegeErr(err) {
				t.Fatalf("创建 manifest 符号链接失败: %v", err)
			}
			// Windows 无符号链接特权（ERROR_PRIVILEGE_NOT_HELD=1314）：回退免特权 NTFS 目录联结，验证 os.Lstat 拒绝重解析点。
			juncPath, ok := createWindowsJunctionFallback(t, filepath.Join(subDir, "junc-manifest"), filepath.Join(subDir, "junc-manifest-target"))
			if !ok {
				t.Fatalf("未触发 Windows 目录联结回退: %v", err)
			}
			targetArg = juncPath
		}
		if err := runSignManifest([]string{"--manifest", targetArg, "--sig-out", localSig, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
			t.Fatal("符号链接或重解析点 manifest 应当拒绝")
		}
	})

	t.Run("rejects_symlink_output", func(t *testing.T) {
		subDir := t.TempDir()
		localManifest := writeSampleManifest(t, subDir)
		symOut := filepath.Join(subDir, "sym-out.sig")
		if err := os.Symlink(filepath.Join(subDir, "real-out.sig"), symOut); err != nil {
			if !isWindowsSymlinkPrivilegeErr(err) {
				t.Fatalf("创建输出符号链接失败: %v", err)
			}
			// Windows 无符号链接特权（ERROR_PRIVILEGE_NOT_HELD=1314）：回退免特权 NTFS 目录联结，
			// 同时验证联结作为输出父目录与直接输出路径均被拒绝。
			juncDir, ok := createWindowsJunctionFallback(t, filepath.Join(subDir, "junc-out-dir"), filepath.Join(subDir, "real-out-dir"))
			if !ok {
				t.Fatalf("未触发 Windows 目录联结回退: %v", err)
			}
			if err := runSignManifest([]string{"--manifest", localManifest, "--sig-out", filepath.Join(juncDir, "out.sig"), "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
				t.Fatal("输出父目录为目录联结重解析点应当拒绝")
			}
			if err := runSignManifest([]string{"--manifest", localManifest, "--sig-out", juncDir, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
				t.Fatal("输出路径为目录联结重解析点应当拒绝")
			}
			return
		}
		if err := runSignManifest([]string{"--manifest", localManifest, "--sig-out", symOut, "--key-id", "prod-2026-01", "--key-env", "GOOD_SIGN_KEY"}); err == nil {
			t.Fatal("符号链接输出路径应当拒绝")
		}
	})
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
		if runtime.GOOS != "windows" {
			if got := info.Mode().Perm(); got != mode {
				t.Fatalf("期望保留目标权限 %#o，实际 %#o", mode, got)
			}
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
