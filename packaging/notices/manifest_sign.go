package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/update"
)

func runSignManifest(args []string) error {
	fs := flag.NewFlagSet("sign-manifest", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "待签名的 release-manifest.json 路径")
	sigOut := fs.String("sig-out", "", "签名输出路径（release-manifest.json.sig）")
	keyID := fs.String("key-id", "", "签名密钥 ID（^[a-z0-9][a-z0-9._-]{0,31}$）")
	keyEnv := fs.String("key-env", "", "读取 Ed25519 私钥的环境变量名")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("sign-manifest 不接受位置参数")
	}
	if *manifestPath == "" || *sigOut == "" || *keyID == "" || *keyEnv == "" {
		return errors.New("sign-manifest 必须提供 --manifest、--sig-out、--key-id 与 --key-env")
	}
	if !update.IsValidKeyID(*keyID) {
		return fmt.Errorf("无效 --key-id: %q", *keyID)
	}
	rawKeyStr := strings.TrimSpace(os.Getenv(*keyEnv))
	if rawKeyStr == "" {
		return fmt.Errorf("环境变量 %s 未设置或为空", *keyEnv)
	}
	privKey, err := parseEd25519PrivateKey(rawKeyStr)
	if err != nil {
		return err
	}
	defer clear(privKey)

	rawManifest, err := readBoundedRegular(*manifestPath, update.MaxManifestBytes)
	if err != nil {
		return fmt.Errorf("读取 manifest 失败: %w", err)
	}
	if _, err := update.ParseManifest(rawManifest); err != nil {
		return fmt.Errorf("manifest 校验失败: %w", err)
	}

	payload := make([]byte, 0, len(update.ManifestDomainPrefix)+len(rawManifest))
	payload = append(payload, update.ManifestDomainPrefix...)
	payload = append(payload, rawManifest...)
	sigBytes := ed25519.Sign(privKey, payload)

	sigDoc := update.ReleaseManifestSignature{
		SchemaVersion: buildinfo.UpdaterSchemaVersion,
		KeyID:         *keyID,
		Algorithm:     "ed25519",
		Signature:     base64.StdEncoding.EncodeToString(sigBytes),
	}
	sigJSON, err := json.MarshalIndent(sigDoc, "", "  ")
	if err != nil {
		return err
	}
	sigJSON = append(sigJSON, '\n')

	pubKey := privKey.Public().(ed25519.PublicKey)
	var pubArr [32]byte
	copy(pubArr[:], pubKey)
	if _, _, err := update.VerifyManifestSignature(rawManifest, sigJSON, map[string][32]byte{*keyID: pubArr}); err != nil {
		return fmt.Errorf("签名自验失败: %w", err)
	}
	if err := atomicWriteFile(*sigOut, sigJSON); err != nil {
		return fmt.Errorf("写入签名文件失败: %w", err)
	}
	// 仅输出公开的派生公钥十六进制供 CI 立即调用 verify-manifest 独立自验，绝不输出私钥。
	fmt.Printf("pubkey_hex=%s\n", hex.EncodeToString(pubArr[:]))
	return nil
}

func runVerifyManifest(args []string) error {
	fs := flag.NewFlagSet("verify-manifest", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "release-manifest.json 路径")
	sigPath := fs.String("sig", "", "release-manifest.json.sig 路径")
	pubHex := fs.String("pubkey-hex", "", "64 位十六进制 Ed25519 公钥")
	expectedKeyID := fs.String("key-id", "", "可选：强制校验签名文件中的 key_id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("verify-manifest 不接受位置参数")
	}
	if *manifestPath == "" || *sigPath == "" || *pubHex == "" {
		return errors.New("verify-manifest 必须提供 --manifest、--sig 与 --pubkey-hex")
	}
	if *expectedKeyID != "" && !update.IsValidKeyID(*expectedKeyID) {
		return fmt.Errorf("无效 --key-id: %q", *expectedKeyID)
	}
	pubArr, err := parseEd25519PublicKeyHex(*pubHex)
	if err != nil {
		return err
	}
	rawManifest, err := readBoundedRegular(*manifestPath, update.MaxManifestBytes)
	if err != nil {
		return fmt.Errorf("读取 manifest 失败: %w", err)
	}
	rawSig, err := readBoundedRegular(*sigPath, update.MaxSignatureBytes)
	if err != nil {
		return fmt.Errorf("读取签名文件失败: %w", err)
	}
	sigDoc, _, err := update.ParseManifestSignature(rawSig)
	if err != nil {
		return err
	}
	if *expectedKeyID != "" && sigDoc.KeyID != *expectedKeyID {
		return fmt.Errorf("签名 key_id (%s) 与期望 (%s) 不一致", sigDoc.KeyID, *expectedKeyID)
	}
	if _, _, err := update.VerifyManifestSignature(rawManifest, rawSig, map[string][32]byte{sigDoc.KeyID: pubArr}); err != nil {
		return err
	}
	return nil
}

// parseEd25519PrivateKey 支持 32 字节 seed 或 64 字节私钥的 hex 与 standard base64 编码。
func parseEd25519PrivateKey(raw string) (ed25519.PrivateKey, error) {
	var decoded []byte
	var err error
	if (len(raw) == 64 || len(raw) == 128) && isHexChars(raw) {
		decoded, err = hex.DecodeString(raw)
	} else {
		decoded, err = base64.StdEncoding.Strict().DecodeString(raw)
	}
	if err != nil {
		return nil, errors.New("无法解析 Ed25519 私钥（需为 32B seed 或 64B 私钥的 hex 或 standard base64）")
	}
	defer clear(decoded)

	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(decoded[:ed25519.SeedSize])
		if !bytes.Equal(derived[ed25519.SeedSize:], decoded[ed25519.SeedSize:]) {
			clear(derived)
			return nil, errors.New("Ed25519 64 字节私钥公钥段与种子不匹配")
		}
		return derived, nil
	default:
		return nil, fmt.Errorf("Ed25519 私钥解码长度无效: %d 字节", len(decoded))
	}
}

func parseEd25519PublicKeyHex(raw string) ([32]byte, error) {
	var out [32]byte
	s := strings.TrimSpace(raw)
	if len(s) != 64 || !isHexChars(s) {
		return out, errors.New("--pubkey-hex 必须为 64 位十六进制 Ed25519 公钥")
	}
	decoded, err := hex.DecodeString(s)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return out, errors.New("解码 --pubkey-hex 失败")
	}
	copy(out[:], decoded)
	return out, nil
}

func readBoundedRegular(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("输入路径必须为普通文件且不允许为符号链接")
	}
	if info.Size() == 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("文件大小超出允许范围 (%d 字节)", info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("读取文件失败或超出上限 (%d 字节)", maxBytes)
	}
	return data, nil
}

func atomicWriteFile(dest string, data []byte) error {
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	dir := filepath.Dir(absDest)
	if dirInfo, err := os.Lstat(dir); err != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return errors.New("输出目录必须为真实目录且不得为符号链接")
	}
	targetMode := os.FileMode(0o644)
	if info, err := os.Lstat(absDest); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("输出路径为符号链接或非常规文件")
		}
		targetMode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".displaykvm-sig-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, ok := tmp.Name(), false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := errors.Join(tmp.Chmod(targetMode), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, absDest); err != nil {
		return err
	}
	ok = true
	return nil
}

func isHexChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
