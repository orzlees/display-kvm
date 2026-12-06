package logging

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const archiveTimestampLayout = "20060102-150405.000"

// oldHandleCloseError 表示目录热切换时新日志文件已成功接管，仅旧文件句柄 Close() 返回错误。
// 调用方（如 Manager.Reconfigure）据此区分“新目标打开失败（需保持旧状态）”与“已切换仅旧句柄关闭异常（需同步更新元数据与清理器）”。
type oldHandleCloseError struct {
	err error
}

func (e *oldHandleCloseError) Error() string {
	return fmt.Sprintf("logging: switched log target but failed to close previous file handle: %v", e.err)
}

func (e *oldHandleCloseError) Unwrap() error {
	return e.err
}

// RotatingWriter 是并发安全、按单文件字节数自动滚动归档的 io.WriteCloser。
// 活跃日志写入 <dir>/<fileBase>.log，超出阈值后原子更名为 <dir>/<fileBase>-YYYYMMDD-HHMMSS.NNN.log。
type RotatingWriter struct {
	mu             sync.Mutex
	dir            string
	fileBase       string
	maxBytes       int64
	now            func() time.Time
	fallback       io.Writer
	file           *os.File
	size           int64
	lastRotateTime time.Time
	closed         bool
}

// RotatingWriterOption 用于配置 RotatingWriter 的可选行为。
type RotatingWriterOption func(*RotatingWriter)

// WithWriterClock 注入自定义时间源（主要用于单元测试控制归档时间戳）。
func WithWriterClock(fn func() time.Time) RotatingWriterOption {
	return func(w *RotatingWriter) {
		if fn != nil {
			w.now = fn
		}
	}
}

// WithWriterFallback 指定磁盘打开、轮转或写入失败时的安全降级输出目标（如 os.Stderr）。
func WithWriterFallback(fallback io.Writer) RotatingWriterOption {
	return func(w *RotatingWriter) {
		w.fallback = fallback
	}
}

// NewRotatingWriter 创建并初始化滚动日志写入器，立即确保目录权限（0700）并打开活跃日志文件（0600）。
func NewRotatingWriter(dir, fileBase string, maxBytes int64, opts ...RotatingWriterOption) (*RotatingWriter, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = DefaultDir()
	}
	dir = filepath.Clean(dir)

	fileBase = strings.TrimSpace(fileBase)
	if fileBase == "" {
		fileBase = DefaultFileBase
	}
	if err := validateFileBase(fileBase); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("logging: maxBytes %d must be > 0", maxBytes)
	}

	w := &RotatingWriter{
		dir:      dir,
		fileBase: fileBase,
		maxBytes: maxBytes,
		now:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}

	if err := w.openLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

// ActivePath 返回当前活跃日志文件的完整路径。
func (w *RotatingWriter) ActivePath() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return filepath.Join(w.dir, w.fileBase+".log")
}

// Write 并发安全地将单条日志写入活跃文件；若写入后将超过 maxBytes 且当前文件非空，则先滚动归档再写入。
// 遇到打开或写入故障时释放损坏句柄并安全降级到 fallback（若配置），避免进程崩溃或泄漏 fd。
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, ErrClosed
	}

	if w.file == nil {
		if err := w.openLocked(); err != nil {
			w.writeFallback(p)
			return 0, err
		}
	}

	// 仅在当前活跃文件已有内容（w.size > 0）时触发滚动，避免单条日志自身大于 maxBytes 时产生 0 字节空归档。
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			// 滚动失败时先尝试继续写入或重建句柄，防止日志静默丢失或残留损坏句柄。
			if w.file == nil {
				if reopenErr := w.openLocked(); reopenErr != nil {
					w.writeFallback(p)
					return 0, errors.Join(err, reopenErr)
				}
			}
			n, writeErr := w.file.Write(p)
			w.size += int64(n)
			if writeErr != nil {
				w.closeFileLocked()
				w.writeFallback(p)
				return n, errors.Join(err, writeErr)
			}
			return n, nil
		}
	}

	n, err := w.file.Write(p)
	w.size += int64(n)
	if err != nil {
		// 写入失败后主动关闭当前 fd，下次写入可自动重开并在磁盘恢复后自愈。
		w.closeFileLocked()
		w.writeFallback(p)
		return n, err
	}
	return n, nil
}

// Reconfigure 支持无重启热切换日志目录、文件基名与单文件字节上限。
// 切换目录或基名时先打开新文件再关闭旧句柄，确保目标目录不可写时原子保留原写入状态而不丢句柄。
func (w *RotatingWriter) Reconfigure(dir, fileBase string, maxBytes int64) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = DefaultDir()
	}
	dir = filepath.Clean(dir)

	fileBase = strings.TrimSpace(fileBase)
	if fileBase == "" {
		fileBase = DefaultFileBase
	}
	if err := validateFileBase(fileBase); err != nil {
		return err
	}
	if maxBytes <= 0 {
		return fmt.Errorf("logging: maxBytes %d must be > 0", maxBytes)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return ErrClosed
	}

	if dir == w.dir && fileBase == w.fileBase {
		w.maxBytes = maxBytes
		return nil
	}

	if err := ensureLogDir(dir); err != nil {
		return err
	}
	newPath := filepath.Join(dir, fileBase+".log")
	newFile, newSize, err := openAppendPrivateFile(newPath)
	if err != nil {
		return err
	}

	// 新目标打开成功后再立即关闭旧文件句柄，避免切换瞬间产生 fd 泄漏或跨目录句柄残留。
	oldCloseErr := w.closeFileLocked()
	w.dir = dir
	w.fileBase = fileBase
	w.maxBytes = maxBytes
	w.file = newFile
	w.size = newSize
	w.lastRotateTime = time.Time{}
	if oldCloseErr != nil {
		return &oldHandleCloseError{err: oldCloseErr}
	}
	return nil
}

// Sync 将底层缓冲区刷盘。
func (w *RotatingWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed || w.file == nil {
		return nil
	}
	return w.file.Sync()
}

// Close 幂等关闭底层文件句柄。
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	return w.closeFileLocked()
}

func (w *RotatingWriter) openLocked() error {
	if err := ensureLogDir(w.dir); err != nil {
		return err
	}
	activePath := filepath.Join(w.dir, w.fileBase+".log")
	f, size, err := openAppendPrivateFile(activePath)
	if err != nil {
		return err
	}
	w.file = f
	w.size = size
	return nil
}

func (w *RotatingWriter) rotateLocked() error {
	// Windows 不允许对仍被打开的文件执行 Rename，因此在归档前必须先关闭活跃句柄。
	if err := w.closeFileLocked(); err != nil {
		return err
	}

	activePath := filepath.Join(w.dir, w.fileBase+".log")
	archivePath, err := w.nextArchivePathLocked()
	if err != nil {
		return err
	}

	if err := os.Rename(activePath, archivePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return w.openLocked()
}

// nextArchivePathLocked 生成严格单调且不覆盖已有归档的归档文件名。
// 高并发或小阈值场景下同一毫秒可能连续触发多次轮转，若不递增毫秒会导致 os.Rename 静默覆盖旧归档并丢日志。
func (w *RotatingWriter) nextArchivePathLocked() (string, error) {
	ts := w.now().Truncate(time.Millisecond)
	if !w.lastRotateTime.IsZero() && !ts.After(w.lastRotateTime) {
		ts = w.lastRotateTime.Add(time.Millisecond)
	}

	const maxAttempts = 10000
	for i := 0; i < maxAttempts; i++ {
		candidate := filepath.Join(w.dir, fmt.Sprintf("%s-%s.log", w.fileBase, ts.Format(archiveTimestampLayout)))
		_, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			w.lastRotateTime = ts
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		ts = ts.Add(time.Millisecond)
	}
	return "", fmt.Errorf("logging: failed to allocate unique archive filename in %q", w.dir)
}

func (w *RotatingWriter) closeFileLocked() error {
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	w.size = 0
	return err
}

func (w *RotatingWriter) writeFallback(p []byte) {
	if w.fallback != nil && len(p) > 0 {
		_, _ = w.fallback.Write(p)
	}
}

// ensureLogDir 确保日志目录存在且末端目录本身非符号链接，新建目录使用用户私有权限 0700。
// 仅对末端日志目录执行 Lstat 检查，避免误拒 macOS /var -> /private/var 等合法系统祖先符号链接。
func ensureLogDir(dir string) error {
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("logging: log directory %q must not be a symlink", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("logging: log directory %q is not a directory", dir)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("logging: log directory %q is invalid after creation", dir)
	}
	return nil
}
