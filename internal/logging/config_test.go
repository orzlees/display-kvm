package logging

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Dir != "" {
		t.Fatalf("DefaultConfig().Dir = %q, want empty string", cfg.Dir)
	}
	wantDir := filepath.Join(os.TempDir(), "displaykvm", "logs")
	if got := cfg.EffectiveDir(); got != wantDir {
		t.Fatalf("EffectiveDir() = %q, want %q", got, wantDir)
	}
	if cfg.Level != LevelWarn {
		t.Fatalf("DefaultConfig().Level = %q, want %q", cfg.Level, LevelWarn)
	}
	if cfg.MaxSizeMB != 10 {
		t.Fatalf("DefaultConfig().MaxSizeMB = %d, want 10", cfg.MaxSizeMB)
	}
	if cfg.MaxSizeBytes() != 10*1024*1024 {
		t.Fatalf("MaxSizeBytes() = %d, want %d", cfg.MaxSizeBytes(), 10*1024*1024)
	}
	if !cfg.AutoClean {
		t.Fatalf("DefaultConfig().AutoClean = false, want true")
	}
	if cfg.RetentionDays != 7 {
		t.Fatalf("DefaultConfig().RetentionDays = %d, want 7", cfg.RetentionDays)
	}
	if cfg.EffectiveFileBase() != DefaultFileBase {
		t.Fatalf("EffectiveFileBase() = %q, want %q", cfg.EffectiveFileBase(), DefaultFileBase)
	}
	if cfg.EffectiveFormat() != FormatText {
		t.Fatalf("EffectiveFormat() = %q, want %q", cfg.EffectiveFormat(), FormatText)
	}
	if cfg.EffectiveCleanupInterval() != time.Hour {
		t.Fatalf("EffectiveCleanupInterval() = %v, want %v", cfg.EffectiveCleanupInterval(), time.Hour)
	}
	if DefaultMaxArchives != 32 {
		t.Fatalf("DefaultMaxArchives = %d, want 32", DefaultMaxArchives)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig().Validate() unexpected error: %v", err)
	}
}

func TestConfigValidation(t *testing.T) {
	validCases := []struct {
		name      string
		mutate    func(*Config)
		wantLevel slog.Level
	}{
		{
			name:      "debug uppercase with spaces",
			mutate:    func(c *Config) { c.Level = " DEBUG " },
			wantLevel: slog.LevelDebug,
		},
		{
			name:      "info",
			mutate:    func(c *Config) { c.Level = "info" },
			wantLevel: slog.LevelInfo,
		},
		{
			name:      "warn",
			mutate:    func(c *Config) { c.Level = "warn" },
			wantLevel: slog.LevelWarn,
		},
		{
			name:      "error",
			mutate:    func(c *Config) { c.Level = "Error" },
			wantLevel: slog.LevelError,
		},
		{
			name:      "min max_size_mb boundary",
			mutate:    func(c *Config) { c.MaxSizeMB = 1 },
			wantLevel: slog.LevelWarn,
		},
		{
			name:      "max max_size_mb boundary",
			mutate:    func(c *Config) { c.MaxSizeMB = 500 },
			wantLevel: slog.LevelWarn,
		},
		{
			name:      "zero retention_days allowed",
			mutate:    func(c *Config) { c.RetentionDays = 0 },
			wantLevel: slog.LevelWarn,
		},
		{
			name:      "custom file base and json format",
			mutate:    func(c *Config) { c.FileBase = "displaykvmd"; c.Format = "JSON" },
			wantLevel: slog.LevelWarn,
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
			gotLvl, err := ParseLevel(cfg.Level)
			if err != nil {
				t.Fatalf("ParseLevel() unexpected error: %v", err)
			}
			if gotLvl != tc.wantLevel {
				t.Fatalf("ParseLevel() = %v, want %v", gotLvl, tc.wantLevel)
			}
		})
	}

	invalidCases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "empty level", mutate: func(c *Config) { c.Level = "" }},
		{name: "unsupported level trace", mutate: func(c *Config) { c.Level = "trace" }},
		{name: "unsupported level fatal", mutate: func(c *Config) { c.Level = "fatal" }},
		{name: "max_size_mb zero", mutate: func(c *Config) { c.MaxSizeMB = 0 }},
		{name: "max_size_mb negative", mutate: func(c *Config) { c.MaxSizeMB = -5 }},
		{name: "max_size_mb over upper bound", mutate: func(c *Config) { c.MaxSizeMB = 501 }},
		{name: "negative retention_days", mutate: func(c *Config) { c.RetentionDays = -1 }},
		{name: "nul byte in dir", mutate: func(c *Config) { c.Dir = "/tmp/bad\x00dir" }},
		{name: "lf in dir", mutate: func(c *Config) { c.Dir = "/tmp/bad\ndir" }},
		{name: "cr in dir", mutate: func(c *Config) { c.Dir = "/tmp/bad\rdir" }},
		{name: "relative dir", mutate: func(c *Config) { c.Dir = "relative/logs" }},
		{name: "dot relative dir", mutate: func(c *Config) { c.Dir = "./logs" }},
		{name: "file_base path traversal", mutate: func(c *Config) { c.FileBase = "../evil" }},
		{name: "file_base slash", mutate: func(c *Config) { c.FileBase = "a/b" }},
		{name: "file_base with dot suffix", mutate: func(c *Config) { c.FileBase = "app.log" }},
		{name: "invalid format", mutate: func(c *Config) { c.Format = "xml" }},
		{name: "negative cleanup interval", mutate: func(c *Config) { c.CleanupInterval = -time.Second }},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() expected error for case %q, got nil", tc.name)
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Validate() err = %v, want errors.Is(ErrInvalidConfig)", err)
			}
		})
	}
}

func TestConfigEffectiveDirAndNormalize(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Dir = "   "
	if got := cfg.EffectiveDir(); got != DefaultDir() {
		t.Fatalf("whitespace Dir EffectiveDir() = %q, want %q", got, DefaultDir())
	}

	custom := filepath.Join(t.TempDir(), "nested", "..", "logs")
	cfg.Dir = " " + custom + " "
	cfg.Level = " INFO "
	cfg.Format = " JSON "
	cfg.FileBase = "desktop"

	norm, err := cfg.Normalized()
	if err != nil {
		t.Fatalf("Normalized() unexpected error: %v", err)
	}
	if norm.Level != LevelInfo {
		t.Fatalf("norm.Level = %q, want %q", norm.Level, LevelInfo)
	}
	if norm.Format != FormatJSON {
		t.Fatalf("norm.Format = %q, want %q", norm.Format, FormatJSON)
	}
	if norm.EffectiveDir() != filepath.Clean(custom) {
		t.Fatalf("norm.EffectiveDir() = %q, want %q", norm.EffectiveDir(), filepath.Clean(custom))
	}
}
