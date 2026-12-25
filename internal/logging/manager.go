package logging

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Option 用于定制 Manager 的运行时依赖（时间源、降级输出与后台清理错误回调）。
type Option func(*managerOptions)

type managerOptions struct {
	now      func() time.Time
	fallback io.Writer
	onError  func(error)
}

// WithClock 注入自定义时间源，统一作用于滚动归档与自动/手动清理。
func WithClock(fn func() time.Time) Option {
	return func(o *managerOptions) {
		if fn != nil {
			o.now = fn
		}
	}
}

// WithFallbackWriter 注入磁盘写入异常时的安全降级输出目标。
func WithFallbackWriter(w io.Writer) Option {
	return func(o *managerOptions) {
		o.fallback = w
	}
}

// WithOnError 注入后台自动清理出错时的观察回调。
func WithOnError(fn func(error)) Option {
	return func(o *managerOptions) {
		o.onError = fn
	}
}

// Manager 管理日志写入器、脱敏处理器、动态等级与后台自动清理器的完整生命周期。
// 同一实例导出的 Logger（及衍生子 Logger）在调用 Reconfigure 后无需重建即可实时生效新等级、目录、大小上限与清理策略。
type Manager struct {
	opMu    sync.Mutex
	stateMu sync.RWMutex

	rawCfg       Config
	effectiveCfg Config
	levelVar     *slog.LevelVar
	writer       *RotatingWriter
	rootHandler  *dynamicRoot
	logger       *slog.Logger
	cleaner      *periodicCleaner

	now     func() time.Time
	onError func(error)
	closed  bool
}

// New 根据配置初始化日志管理器；若开启 AutoClean，会在返回前执行一次启动清理并启动后台周期清理。
func New(cfg Config, opts ...Option) (*Manager, error) {
	norm, err := cfg.Normalized()
	if err != nil {
		return nil, err
	}
	lvl, err := ParseLevel(norm.Level)
	if err != nil {
		return nil, err
	}

	mopts := managerOptions{now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&mopts)
		}
	}

	effective := norm
	effective.Dir = norm.EffectiveDir()

	writer, err := NewRotatingWriter(
		effective.Dir,
		effective.FileBase,
		effective.MaxSizeBytes(),
		WithWriterClock(mopts.now),
		WithWriterFallback(mopts.fallback),
		WithMaxArchives(DefaultMaxArchives),
	)
	if err != nil {
		return nil, err
	}

	levelVar := new(slog.LevelVar)
	levelVar.Set(lvl)

	root := newDynamicRoot(levelVar, buildHandler(writer, levelVar, effective.Format, effective.AddSource))
	logger := slog.New(newDynamicHandler(root, nil))

	m := &Manager{
		rawCfg:       norm,
		effectiveCfg: effective,
		levelVar:     levelVar,
		writer:       writer,
		rootHandler:  root,
		logger:       logger,
		now:          mopts.now,
		onError:      mopts.onError,
	}

	if effective.AutoClean {
		// 启动阶段同步清理一次历史过期或超额归档，保证重启后立即生效且行为可确定性验证。
		if _, cleanErr := cleanDirAtWithLimit(effective.Dir, []string{effective.FileBase}, effective.RetentionDays, DefaultMaxArchives, m.now()); cleanErr != nil {
			m.reportCleanError(cleanErr)
		}
		m.cleaner = startPeriodicCleaner(
			effective.Dir,
			effective.FileBase,
			effective.RetentionDays,
			DefaultMaxArchives,
			effective.CleanupInterval,
			m.now,
			m.reportCleanError,
		)
	}

	return m, nil
}

// Logger 返回受 Manager 托管的结构化日志记录器；所有 Reconfigure 变更均对该 Logger 及其衍生子 Logger 实时生效。
func (m *Manager) Logger() *slog.Logger {
	return m.logger
}

// Level 返回当前实时生效的日志等级。
func (m *Manager) Level() slog.Level {
	return m.levelVar.Level()
}

// Config 返回最近一次生效的规范化配置（Dir 保留原始空字符串语义以便配置持久化）。
func (m *Manager) Config() Config {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.rawCfg
}

// EffectiveConfig 返回解析后的实际运行配置（Dir 为已解析的实际绝对/规范目录）。
func (m *Manager) EffectiveConfig() Config {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.effectiveCfg
}

// ActivePath 返回当前活跃日志文件的完整路径。
func (m *Manager) ActivePath() string {
	return m.writer.ActivePath()
}

// Reconfigure 并发安全地热更新日志配置（目录、等级、单文件上限、清理策略、输出格式等）。
// 若新配置中未显式指定 FileBase、Format 或 CleanupInterval，则继承当前实例已有设置，方便共享配置文件直接热重载。
func (m *Manager) Reconfigure(cfg Config) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.RLock()
	if m.closed {
		m.stateMu.RUnlock()
		return ErrClosed
	}
	prevRaw := m.rawCfg
	prevEff := m.effectiveCfg
	m.stateMu.RUnlock()

	merged := cfg
	if strings.TrimSpace(merged.FileBase) == "" {
		merged.FileBase = prevRaw.FileBase
	}
	if strings.TrimSpace(merged.Format) == "" {
		merged.Format = prevRaw.Format
	}
	if merged.CleanupInterval == 0 {
		merged.CleanupInterval = prevRaw.CleanupInterval
	}

	norm, err := merged.Normalized()
	if err != nil {
		return err
	}
	lvl, err := ParseLevel(norm.Level)
	if err != nil {
		return err
	}

	effective := norm
	effective.Dir = norm.EffectiveDir()

	// 先切换底层滚动写入器：
	// - 若新目标打开失败，writer 仍停留在旧目录，直接返回错误以原子保留原等级、元数据与清理器；
	// - 若新目标已接管仅旧句柄 Close() 报错，须继续同步更新等级、清理器与元数据，避免状态与底层 writer 失步，并在收尾返回该关闭错误。
	var closeErr *oldHandleCloseError
	if err := m.writer.Reconfigure(effective.Dir, effective.FileBase, effective.MaxSizeBytes()); err != nil {
		if !errors.As(err, &closeErr) {
			return err
		}
	}

	m.levelVar.Set(lvl)
	if effective.Format != prevEff.Format || effective.AddSource != prevEff.AddSource {
		m.rootHandler.Swap(buildHandler(m.writer, m.levelVar, effective.Format, effective.AddSource))
	}

	cleanerChanged := effective.AutoClean != prevEff.AutoClean ||
		effective.Dir != prevEff.Dir ||
		effective.FileBase != prevEff.FileBase ||
		effective.RetentionDays != prevEff.RetentionDays ||
		effective.CleanupInterval != prevEff.CleanupInterval

	if cleanerChanged {
		if m.cleaner != nil {
			m.cleaner.Stop()
			m.cleaner = nil
		}
		if effective.AutoClean {
			shouldCleanImmediately := !prevEff.AutoClean ||
				effective.Dir != prevEff.Dir ||
				effective.FileBase != prevEff.FileBase ||
				effective.RetentionDays != prevEff.RetentionDays
			if shouldCleanImmediately {
				if _, cleanErr := cleanDirAtWithLimit(effective.Dir, []string{effective.FileBase}, effective.RetentionDays, DefaultMaxArchives, m.now()); cleanErr != nil {
					m.reportCleanError(cleanErr)
				}
			}
			m.cleaner = startPeriodicCleaner(
				effective.Dir,
				effective.FileBase,
				effective.RetentionDays,
				DefaultMaxArchives,
				effective.CleanupInterval,
				m.now,
				m.reportCleanError,
			)
		}
	}

	m.stateMu.Lock()
	m.rawCfg = norm
	m.effectiveCfg = effective
	m.stateMu.Unlock()
	if closeErr != nil {
		return closeErr
	}
	return nil
}

// CleanNow 立即按当前生效目录、文件基名、保留天数与默认归档上限执行一次安全清理，并返回清理统计。
func (m *Manager) CleanNow() (CleanResult, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.RLock()
	if m.closed {
		m.stateMu.RUnlock()
		return CleanResult{}, ErrClosed
	}
	dir := m.effectiveCfg.Dir
	fileBase := m.effectiveCfg.FileBase
	retentionDays := m.effectiveCfg.RetentionDays
	m.stateMu.RUnlock()

	return cleanDirAtWithLimit(dir, []string{fileBase}, retentionDays, DefaultMaxArchives, m.now())
}

// Sync 将当前活跃日志文件的底层缓冲区刷盘。
func (m *Manager) Sync() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.RLock()
	closed := m.closed
	m.stateMu.RUnlock()
	if closed {
		return ErrClosed
	}
	return m.writer.Sync()
}

// Close 优雅停止后台定时清理协程、刷盘并关闭底层活跃文件句柄，支持幂等调用。
func (m *Manager) Close() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.stateMu.Lock()
	if m.closed {
		m.stateMu.Unlock()
		return nil
	}
	m.closed = true
	m.stateMu.Unlock()

	if m.cleaner != nil {
		m.cleaner.Stop()
		m.cleaner = nil
	}
	// 已持有 opMu，直接调用底层 writer.Sync() 而非 m.Sync()，避免同锁重入死锁。
	syncErr := m.writer.Sync()
	closeErr := m.writer.Close()
	return errors.Join(syncErr, closeErr)
}

func (m *Manager) reportCleanError(err error) {
	if err == nil {
		return
	}
	if m.onError != nil {
		m.onError(err)
		return
	}
	// 后台 periodicCleaner 也会触发本回调，必须仅以 stateMu.RLock() 读取 closed，
	// 严禁在此获取 m.opMu，避免与持有 opMu 等待 cleaner.Stop() 的 Close() 死锁或触发数据竞态。
	m.stateMu.RLock()
	closed := m.closed
	m.stateMu.RUnlock()
	if !closed {
		m.logger.Warn("log archive cleanup failed", "error", err)
	}
}

func buildHandler(w io.Writer, levelVar *slog.LevelVar, format string, addSource bool) slog.Handler {
	opts := &slog.HandlerOptions{
		Level:     levelVar,
		AddSource: addSource,
	}
	var base slog.Handler
	if format == FormatJSON {
		base = slog.NewJSONHandler(w, opts)
	} else {
		base = slog.NewTextHandler(w, opts)
	}
	return NewRedactHandler(base)
}

type handlerSnapshot struct {
	version uint64
	handler slog.Handler
}

type dynamicRoot struct {
	level   *slog.LevelVar
	current atomic.Pointer[handlerSnapshot]
}

func newDynamicRoot(level *slog.LevelVar, h slog.Handler) *dynamicRoot {
	r := &dynamicRoot{level: level}
	r.current.Store(&handlerSnapshot{version: 1, handler: h})
	return r
}

func (r *dynamicRoot) Swap(h slog.Handler) {
	prev := r.current.Load()
	r.current.Store(&handlerSnapshot{version: prev.version + 1, handler: h})
}

type handlerOp struct {
	attrs []slog.Attr
	group string
}

// dynamicHandler 在底层格式处理器热替换时自动同步所有已派生子 Logger，且常规热切换等级/目录时零重建开销。
type dynamicHandler struct {
	root *dynamicRoot
	ops  []handlerOp

	mu         sync.RWMutex
	cachedVer  uint64
	cachedImpl slog.Handler
}

func newDynamicHandler(root *dynamicRoot, ops []handlerOp) *dynamicHandler {
	return &dynamicHandler{
		root: root,
		ops:  ops,
	}
}

func (h *dynamicHandler) resolve() slog.Handler {
	snap := h.root.current.Load()
	if len(h.ops) == 0 {
		return snap.handler
	}

	h.mu.RLock()
	if h.cachedVer == snap.version && h.cachedImpl != nil {
		impl := h.cachedImpl
		h.mu.RUnlock()
		return impl
	}
	h.mu.RUnlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	// 双重检查：并发重建时复用最新版本号。
	snap = h.root.current.Load()
	if h.cachedVer == snap.version && h.cachedImpl != nil {
		return h.cachedImpl
	}
	built := snap.handler
	for _, op := range h.ops {
		if op.group != "" {
			built = built.WithGroup(op.group)
		} else if len(op.attrs) > 0 {
			built = built.WithAttrs(op.attrs)
		}
	}
	h.cachedVer = snap.version
	h.cachedImpl = built
	return built
}

func (h *dynamicHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.root.level != nil {
		return level >= h.root.level.Level()
	}
	return h.resolve().Enabled(ctx, level)
}

func (h *dynamicHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.resolve().Handle(ctx, r)
}

func (h *dynamicHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	copiedAttrs := make([]slog.Attr, len(attrs))
	copy(copiedAttrs, attrs)
	nextOps := make([]handlerOp, len(h.ops)+1)
	copy(nextOps, h.ops)
	nextOps[len(h.ops)] = handlerOp{attrs: copiedAttrs}
	return newDynamicHandler(h.root, nextOps)
}

func (h *dynamicHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	nextOps := make([]handlerOp, len(h.ops)+1)
	copy(nextOps, h.ops)
	nextOps[len(h.ops)] = handlerOp{group: name}
	return newDynamicHandler(h.root, nextOps)
}
