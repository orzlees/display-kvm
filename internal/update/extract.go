package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	MaxArchiveBytes      = 256 * 1024 * 1024
	MaxExtractTotalBytes = 512 * 1024 * 1024
	MaxExtractEntries    = 10000
	maxSHA256SUMSBytes   = 8 * 1024 * 1024
	streamCopyBufSize    = 32 * 1024
)

// ExtractedFile 记录安全流式解压落盘后的普通文件相对路径（已剥离顶层 <stem>/）、字节数与执行位。
type ExtractedFile struct {
	RelPath    string
	Size       int64
	Executable bool
}

type extractTracker struct {
	destDir    string
	stem       string
	entries    int
	totalBytes int64
	seen       map[string]uint8 // 1=dir, 2=file（按小写规范键防止大小写冲突与文件/目录前缀冲突）
	buf        []byte
	files      []ExtractedFile
}

// ExtractArchiveSafe 流式防炸弹解压 .tar.gz 或 .zip 到 destDir，剥离固定单顶层 <stem>/ 目录。
// 严格拒绝绝对路径、..、反斜杠、控制字符、软/硬链接、设备/FIFO/重解析点、重复路径、前缀冲突及体积/条目超限；
// 任一步失败均立即清理 destDir 内已解压内容。
func ExtractArchiveSafe(archivePath, destDir string) ([]ExtractedFile, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, fmt.Errorf("准备解压目录失败: %w", err)
	}
	tracker := &extractTracker{
		destDir: filepath.Clean(destDir),
		seen:    make(map[string]uint8, 64),
		buf:     make([]byte, streamCopyBufSize),
	}
	var err error
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		err = extractTarGzSafe(archivePath, tracker)
	case strings.HasSuffix(lower, ".zip"):
		err = extractZipSafe(archivePath, tracker)
	default:
		err = fmt.Errorf("不支持的归档格式: %s", filepath.Base(archivePath))
	}
	if err != nil {
		_ = removeDirContents(tracker.destDir)
		return nil, err
	}
	if tracker.stem == "" || len(tracker.files) == 0 {
		_ = removeDirContents(tracker.destDir)
		return nil, errors.New("归档为空或缺少有效顶层目录载荷")
	}
	return tracker.files, nil
}

func extractTarGzSafe(archivePath string, tr *extractTracker) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 归档失败: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解析 gzip 流失败: %w", err)
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		hdr, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取 tar 条目失败: %w", err)
		}
		if err := tr.countEntry(); err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			rel, err := tr.stripAndValidatePath(hdr.Name, true)
			if err != nil {
				return err
			}
			if rel != "" {
				if err := tr.registerAndMakeDir(rel); err != nil {
					return err
				}
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 {
				return fmt.Errorf("tar 文件条目大小无效: %q", hdr.Name)
			}
			rel, err := tr.stripAndValidatePath(hdr.Name, false)
			if err != nil {
				return err
			}
			if err := tr.extractRegularFile(rel, reader, hdr.Mode&0o111 != 0, hdr.Size); err != nil {
				return err
			}
		default:
			return fmt.Errorf("拒绝不支持的 tar 条目类型 (%q, type=%d)", hdr.Name, hdr.Typeflag)
		}
	}
}

func extractZipSafe(archivePath string, tr *extractTracker) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 归档失败: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > MaxExtractEntries {
		return fmt.Errorf("zip 归档条目数超过上限 (%d > %d)", len(zr.File), MaxExtractEntries)
	}
	for _, zf := range zr.File {
		if err := tr.countEntry(); err != nil {
			return err
		}
		mode := zf.Mode()
		if mode&(os.ModeSymlink|os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeIrregular) != 0 {
			return fmt.Errorf("拒绝特殊类型 zip 条目: %q (mode=%v)", zf.Name, mode)
		}
		isDir := zf.FileInfo().IsDir() || strings.HasSuffix(zf.Name, "/")
		rel, err := tr.stripAndValidatePath(zf.Name, isDir)
		if err != nil {
			return err
		}
		if isDir {
			if rel != "" {
				if err := tr.registerAndMakeDir(rel); err != nil {
					return err
				}
			}
			continue
		}
		if zf.UncompressedSize64 > uint64(MaxExtractTotalBytes) {
			return fmt.Errorf("归档声明解压体积超过上限 (%d 字节)", MaxExtractTotalBytes)
		}
		rc, err := zf.Open()
		if err != nil {
			return fmt.Errorf("打开 zip 条目失败 (%q): %w", zf.Name, err)
		}
		extractErr := tr.extractRegularFile(rel, rc, mode&0o111 != 0, int64(zf.UncompressedSize64))
		closeErr := rc.Close()
		if extractErr != nil {
			return extractErr
		}
		if closeErr != nil {
			return fmt.Errorf("关闭 zip 条目失败 (%q): %w", zf.Name, closeErr)
		}
	}
	return nil
}

func (tr *extractTracker) countEntry() error {
	tr.entries++
	if tr.entries > MaxExtractEntries {
		return fmt.Errorf("归档条目数超过上限 (%d)", MaxExtractEntries)
	}
	return nil
}

func (tr *extractTracker) stripAndValidatePath(raw string, isDir bool) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\\') || hasControlOrNul(raw) || strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("归档条目路径含非法字符、反斜杠或绝对路径: %q", raw)
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" {
		return "", fmt.Errorf("归档条目路径无效: %q", raw)
	}
	segs := strings.Split(trimmed, "/")
	for i, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || (i == 0 && strings.ContainsRune(seg, ':')) {
			return "", fmt.Errorf("归档条目含越界、盘符或空路径段: %q", raw)
		}
	}
	if len(segs) == 1 && !isDir {
		return "", fmt.Errorf("归档顶层普通文件缺少统一根目录: %q", raw)
	}
	if tr.stem == "" {
		tr.stem = segs[0]
	} else if segs[0] != tr.stem {
		return "", fmt.Errorf("归档存在多个顶层目录 (%q != %q)", segs[0], tr.stem)
	}
	if len(segs) == 1 {
		return "", nil
	}
	rel := path.Join(segs[1:]...)
	return rel, validateSafeRelPath(rel)
}

func (tr *extractTracker) registerAncestors(rel string) error {
	for idx := strings.IndexByte(rel, '/'); idx >= 0; {
		anc := rel[:idx]
		key := strings.ToLower(anc)
		if tr.seen[key] == 2 {
			return fmt.Errorf("归档存在文件与目录前缀冲突: %q", anc)
		}
		tr.seen[key] = 1
		next := strings.IndexByte(rel[idx+1:], '/')
		if next < 0 {
			break
		}
		idx += 1 + next
	}
	return nil
}

func (tr *extractTracker) registerAndMakeDir(rel string) error {
	if err := tr.registerAncestors(rel); err != nil {
		return err
	}
	key := strings.ToLower(rel)
	if tr.seen[key] == 2 {
		return fmt.Errorf("归档目录与已有文件冲突: %q", rel)
	}
	tr.seen[key] = 1
	full := filepath.Join(tr.destDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(full, 0o755); err != nil {
		return fmt.Errorf("创建解压子目录失败 (%q): %w", rel, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(full, 0o755); err != nil {
			return fmt.Errorf("设置解压目录权限失败 (%q): %w", rel, err)
		}
	}
	return nil
}

func (tr *extractTracker) extractRegularFile(rel string, src io.Reader, executable bool, declaredSize int64) error {
	if err := tr.registerAncestors(rel); err != nil {
		return err
	}
	key := strings.ToLower(rel)
	if tr.seen[key] != 0 {
		return fmt.Errorf("归档存在重复或冲突路径: %q", rel)
	}
	remaining := MaxExtractTotalBytes - tr.totalBytes
	if declaredSize > remaining {
		return fmt.Errorf("归档声明解压体积超过上限 (%d 字节)", MaxExtractTotalBytes)
	}
	tr.seen[key] = 2

	full := filepath.Join(tr.destDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("创建目标父目录失败 (%q): %w", rel, err)
	}
	perm := fs.FileMode(0o644)
	if executable {
		perm = 0o755
	}
	out, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("创建解压文件失败 (%q): %w", rel, err)
	}
	written, copyErr := io.CopyBuffer(out, io.LimitReader(src, remaining+1), tr.buf)
	if copyErr != nil || written > remaining {
		_ = out.Close()
		if copyErr != nil {
			return fmt.Errorf("流式解压文件失败 (%q): %w", rel, copyErr)
		}
		return fmt.Errorf("归档实际解压体积超过上限 (%d 字节)", MaxExtractTotalBytes)
	}
	if err := errors.Join(out.Sync(), out.Close()); err != nil {
		return fmt.Errorf("同步或关闭解压文件失败 (%q): %w", rel, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(full, perm); err != nil {
			return fmt.Errorf("设置解压文件权限失败 (%q): %w", rel, err)
		}
	}
	tr.totalBytes += written
	tr.files = append(tr.files, ExtractedFile{RelPath: rel, Size: written, Executable: executable})
	return nil
}
