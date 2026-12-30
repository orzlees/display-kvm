package update

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// VerifyExtractedSHA256SUMS 校验解压目录内 SHA256SUMS 与实际磁盘普通文件的 100% 双向覆盖及逐文件 SHA-256。
func VerifyExtractedSHA256SUMS(extractRoot string) error {
	return verifySHA256SUMSFile(extractRoot, filepath.Join(extractRoot, "SHA256SUMS"), nil)
}

func verifySHA256SUMSFile(rootDir, sumsPath string, exclude map[string]bool) error {
	expected, err := parseSHA256SUMSFile(sumsPath)
	if err != nil {
		return err
	}
	skip := make(map[string]bool, len(exclude)+1)
	skip["SHA256SUMS"] = true
	for k, v := range exclude {
		if v {
			skip[k] = true
		}
	}
	return verifyExpectedSumsTree(rootDir, expected, skip)
}

// verifyExpectedSumsTree 校验 rootDir 内所有磁盘条目与 expected 映射的 100% 双向覆盖：
// 拒绝根目录或子条目符号链接、非普通文件、未登记文件、未登记空目录、哈希篡改或登记文件缺失，skipFiles 中列出的清单文件自身除外。
func verifyExpectedSumsTree(rootDir string, expected map[string]string, skipFiles map[string]bool) error {
	rootInfo, err := os.Lstat(rootDir)
	if err != nil {
		return fmt.Errorf("读取载荷根目录失败: %w", err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("载荷目录包含非法符号链接: %s", rootDir)
	}
	if !rootInfo.IsDir() {
		return fmt.Errorf("载荷根目录不是有效目录: %s", rootDir)
	}
	allowedDirs := collectAllowedDirs(expected, skipFiles)
	seen := make(map[string]struct{}, len(expected))
	buf := make([]byte, streamCopyBufSize)
	hasher := sha256.New()
	err = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("载荷目录包含非法符号链接: %s", p)
		}
		if p == rootDir {
			return nil
		}
		rel, err := filepath.Rel(rootDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			if _, ok := allowedDirs[relSlash]; !ok {
				return fmt.Errorf("存在未登记在 SHA256SUMS 中的多余目录: %s", relSlash)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("载荷目录包含非普通文件: %s", p)
		}
		if skipFiles[relSlash] {
			return nil
		}
		want, ok := expected[relSlash]
		if !ok {
			return fmt.Errorf("存在未登记在 SHA256SUMS 中的多余文件: %s", relSlash)
		}
		got, err := hashFileWithBuf(p, hasher, buf)
		if err != nil {
			return fmt.Errorf("计算文件 SHA-256 失败 (%s): %w", relSlash, err)
		}
		if got != want {
			return fmt.Errorf("文件 SHA-256 校验失败 (%s): got=%s want=%s", relSlash, got, want)
		}
		seen[relSlash] = struct{}{}
		return nil
	})
	if err != nil {
		return err
	}
	if len(seen) != len(expected) {
		for rel := range expected {
			if _, ok := seen[rel]; !ok {
				return fmt.Errorf("SHA256SUMS 登记文件缺失: %s", rel)
			}
		}
	}
	return nil
}

func collectAllowedDirs(expected map[string]string, skipFiles map[string]bool) map[string]struct{} {
	allowed := make(map[string]struct{})
	addParents := func(rel string) {
		for dir := path.Dir(rel); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
			if _, ok := allowed[dir]; ok {
				break
			}
			allowed[dir] = struct{}{}
		}
	}
	for rel := range expected {
		addParents(rel)
	}
	for rel, ok := range skipFiles {
		if ok {
			addParents(rel)
		}
	}
	return allowed
}

func parseSHA256SUMSFile(sumsPath string) (map[string]string, error) {
	info, err := os.Lstat(sumsPath)
	if err != nil {
		return nil, fmt.Errorf("读取 SHA256SUMS 失败: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() == 0 || info.Size() > maxSHA256SUMSBytes {
		return nil, errors.New("SHA256SUMS 文件类型或大小无效")
	}
	f, err := os.Open(sumsPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make(map[string]string, 32)
	reader := bufio.NewReaderSize(f, streamCopyBufSize)
	for {
		line, err := reader.ReadString('\n')
		if errors.Is(err, io.EOF) && line == "" {
			break
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("读取 SHA256SUMS 行失败: %w", err)
		}
		if !strings.HasSuffix(line, "\n") || strings.ContainsRune(line, '\r') {
			return nil, errors.New("SHA256SUMS 必须严格以 LF 结尾且不含 CR")
		}
		body := line[:len(line)-1]
		if len(body) < 67 || body[64] != ' ' || body[65] != ' ' || !isLowerHex(body[:64], 64) {
			return nil, fmt.Errorf("SHA256SUMS 行格式无效: %q", body)
		}
		rel := body[66:]
		if rel == "SHA256SUMS" || validateSafeRelPath(rel) != nil {
			return nil, fmt.Errorf("SHA256SUMS 包含非法路径: %q", rel)
		}
		if _, dup := out[rel]; dup {
			return nil, fmt.Errorf("SHA256SUMS 包含重复路径: %q", rel)
		}
		out[rel] = body[:64]
	}
	if len(out) == 0 {
		return nil, errors.New("SHA256SUMS 不能为空")
	}
	return out, nil
}

func validateSafeRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") ||
		strings.ContainsRune(rel, '\\') || strings.ContainsRune(rel, ':') ||
		hasControlOrNul(rel) || path.Clean(rel) != rel {
		return fmt.Errorf("相对路径格式无效: %q", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("相对路径含非法段: %q", rel)
		}
	}
	return nil
}

func hasControlOrNul(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func hashFileWithBuf(p string, h interface {
	Reset()
	io.Writer
	Sum([]byte) []byte
}, buf []byte) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h.Reset()
	if _, err := io.CopyBuffer(h, f, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFileSHA256(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.CopyBuffer(h, f, make([]byte, streamCopyBufSize))
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func removeDirContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var allErr error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			allErr = errors.Join(allErr, err)
		}
	}
	return allErr
}
