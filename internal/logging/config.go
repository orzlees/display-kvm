package logging

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// 支持的日志等级（规范小写）。
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"

	// 支持的结构化日志输出格式。
	FormatText = "text"
	FormatJSON = "json"

	// 默认日志策略参数。
	DefaultLevel           = LevelWarn
	DefaultMaxSizeMB       = 10
	MinMaxSizeMB           = 1
	MaxMaxSizeMB           = 500
	DefaultAutoClean       = true
	DefaultRetentionDays   = 7
	MinRetentionDays       = 0
	DefaultFileBase        = "displaykvm"
	DefaultFormat          = FormatText
	DefaultCleanupInterval = time.Hour
	// DefaultMaxArchives 为 Manager 默认保留的历史轮转归档文件数量上限。
	DefaultMaxArchives = 32
)

// ErrClosed 表示日志组件已经关闭，拒绝后续写入、重配或清理操作。
var ErrClosed = errors.New("logging: manager or writer is closed")

// ErrInvalidConfig 表示日志配置字段值、路径格式或参数范围非法。
var ErrInvalidConfig = errors.New("logging: invalid configuration")

// ErrUnsafePath 表示目标日志目录或文件不符合安全约束（如符号链接、重解析点、FIFO、弱权限、异主或硬链接）。
var ErrUnsafePath = errors.New("logging: unsafe log path")

// 文件基名严格限制为字母/数字开头且仅含字母、数字、下划线与连字符。
// 禁止包含点号与路径分隔符，避免路径穿越并与 `<base>-YYYYMMDD-HHMMSS.NNN.log` 归档正则产生歧义。
var validFileBasePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Config 定义滚动日志组件的配置契约。
type Config struct {
	// Dir 为日志输出目录；为空字符串时 EffectiveDir() 自动解析为 <os.TempDir()>/displaykvm/logs。
	Dir string `json:"dir"`
	// Level 为日志等级（debug/info/warn/error），默认 warn。
	Level string `json:"level"`
	// MaxSizeMB 为单个活跃日志文件的分割阈值（单位 MB），范围 [1, 500]，默认 10。
	MaxSizeMB int `json:"max_size_mb"`
	// AutoClean 控制是否启用启动清理与周期定时清理，默认 true。
	AutoClean bool `json:"auto_clean"`
	// RetentionDays 为过期归档保留天数（>= 0），默认 7。
	// 当取值为 0 时，表示清理操作不保留历史归档（活跃 <base>.log 仍受白名单保护不被删除）。
	RetentionDays int `json:"retention_days"`
	// FileBase 为日志文件基名（不含 .log 后缀，如 displaykvmd、desktop）；为空时默认 displaykvm。
	FileBase string `json:"file_base,omitempty"`
	// Format 为结构化输出格式（text 或 json）；为空时默认 text。
	Format string `json:"format,omitempty"`
	// CleanupInterval 为后台定时清理周期；<=0 时由运行时采用 DefaultCleanupInterval（1 小时）。
	CleanupInterval time.Duration `json:"-"`
	// AddSource 控制是否在日志记录中附加源码位置。
	AddSource bool `json:"-"`
}

// DefaultConfig 返回符合系统默认策略的日志配置。
// Dir 保持为空字符串以便跨平台在运行时动态解析当前 OS 的临时目录，由 EffectiveDir() 统一落位。
func DefaultConfig() Config {
	return Config{
		Dir:           "",
		Level:         DefaultLevel,
		MaxSizeMB:     DefaultMaxSizeMB,
		AutoClean:     DefaultAutoClean,
		RetentionDays: DefaultRetentionDays,
	}
}

// DefaultDir 返回当前操作系统下的默认隔离日志目录：<os.TempDir()>/displaykvm/logs。
func DefaultDir() string {
	return filepath.Join(os.TempDir(), "displaykvm", "logs")
}

// resolveLogDir 统一裁剪目录字符串、处理默认值回退、拒绝控制字符与相对路径并返回规范化绝对路径。
func resolveLogDir(dir string) (string, error) {
	if strings.ContainsAny(dir, "\x00\r\n") {
		return "", fmt.Errorf("%w: dir must not contain NUL or newline characters", ErrInvalidConfig)
	}
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return DefaultDir(), nil
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("%w: dir %q must be an absolute path", ErrInvalidConfig, trimmed)
	}
	return filepath.Clean(trimmed), nil
}

// EffectiveDir 返回解析后的实际日志目录；当 Dir 为空或仅空白时回落到 DefaultDir()。
func (c Config) EffectiveDir() string {
	trimmed := strings.TrimSpace(c.Dir)
	if trimmed == "" {
		return DefaultDir()
	}
	return filepath.Clean(trimmed)
}

// EffectiveFileBase 返回生效的日志文件基名。
func (c Config) EffectiveFileBase() string {
	trimmed := strings.TrimSpace(c.FileBase)
	if trimmed == "" {
		return DefaultFileBase
	}
	return trimmed
}

// EffectiveFormat 返回生效的日志输出格式（规范小写）。
func (c Config) EffectiveFormat() string {
	trimmed := strings.ToLower(strings.TrimSpace(c.Format))
	if trimmed == "" {
		return DefaultFormat
	}
	return trimmed
}

// EffectiveCleanupInterval 返回生效的后台定时清理周期。
func (c Config) EffectiveCleanupInterval() time.Duration {
	if c.CleanupInterval <= 0 {
		return DefaultCleanupInterval
	}
	return c.CleanupInterval
}

// MaxSizeBytes 返回单文件滚动阈值的字节数。
func (c Config) MaxSizeBytes() int64 {
	return int64(c.MaxSizeMB) * 1024 * 1024
}

// ParseLevel 解析日志等级字符串并返回对应的 slog.Level。
func ParseLevel(level string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case LevelDebug:
		return slog.LevelDebug, nil
	case LevelInfo:
		return slog.LevelInfo, nil
	case LevelWarn:
		return slog.LevelWarn, nil
	case LevelError:
		return slog.LevelError, nil
	default:
		return slog.LevelWarn, fmt.Errorf("%w: invalid level %q (must be one of debug, info, warn, error)", ErrInvalidConfig, level)
	}
}

// NormalizeLevel 校验并规范化日志等级为小写形式。
func NormalizeLevel(level string) (string, error) {
	if _, err := ParseLevel(level); err != nil {
		return "", err
	}
	return strings.ToLower(strings.TrimSpace(level)), nil
}

// Validate 对日志配置执行严格范围与安全性校验。
func (c Config) Validate() error {
	if _, err := resolveLogDir(c.Dir); err != nil {
		return err
	}
	if _, err := ParseLevel(c.Level); err != nil {
		return err
	}
	if c.MaxSizeMB < MinMaxSizeMB || c.MaxSizeMB > MaxMaxSizeMB {
		return fmt.Errorf("%w: max_size_mb %d out of range [%d, %d]", ErrInvalidConfig, c.MaxSizeMB, MinMaxSizeMB, MaxMaxSizeMB)
	}
	if c.RetentionDays < MinRetentionDays {
		return fmt.Errorf("%w: retention_days %d must be >= %d", ErrInvalidConfig, c.RetentionDays, MinRetentionDays)
	}
	if err := validateFileBase(c.EffectiveFileBase()); err != nil {
		return err
	}
	switch c.EffectiveFormat() {
	case FormatText, FormatJSON:
	default:
		return fmt.Errorf("%w: invalid format %q (must be text or json)", ErrInvalidConfig, c.Format)
	}
	if c.CleanupInterval < 0 {
		return fmt.Errorf("%w: cleanup_interval %s must be >= 0", ErrInvalidConfig, c.CleanupInterval)
	}
	return nil
}

// Normalized 校验配置并返回规范化副本（Dir 仍保留原始语义：空代表使用默认临时目录）。
func (c Config) Normalized() (Config, error) {
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	normLevel, _ := NormalizeLevel(c.Level)
	return Config{
		Dir:             strings.TrimSpace(c.Dir),
		Level:           normLevel,
		MaxSizeMB:       c.MaxSizeMB,
		AutoClean:       c.AutoClean,
		RetentionDays:   c.RetentionDays,
		FileBase:        c.EffectiveFileBase(),
		Format:          c.EffectiveFormat(),
		CleanupInterval: c.EffectiveCleanupInterval(),
		AddSource:       c.AddSource,
	}, nil
}

func validateFileBase(base string) error {
	if !validFileBasePattern.MatchString(base) {
		return fmt.Errorf("%w: invalid file_base %q (must match %s)", ErrInvalidConfig, base, validFileBasePattern.String())
	}
	return nil
}
