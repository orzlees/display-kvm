package uiassets

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDevFSContainsIndexHTML(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("FS() error: %v", err)
	}
	data, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "DisplayKVM") {
		t.Fatalf("unexpected index.html content: %q", content)
	}
	// 仅在开发兜底页（!production）下核验暗黑 color-scheme 与浅深背景样式，
	// 避免误约束生产前端 dist/index.html（其通过脚本动态设置 colorScheme）。
	if strings.Contains(content, "DisplayKVM (Dev Stub)") {
		if !strings.Contains(content, `<meta name="color-scheme" content="light dark">`) {
			t.Fatalf("dev index.html missing color-scheme meta: %q", content)
		}
		if !strings.Contains(content, "prefers-color-scheme: dark") {
			t.Fatalf("dev index.html missing dark color-scheme style: %q", content)
		}
	}
}

func TestValidateEmbeddedDist(t *testing.T) {
	t.Run("missing index.html", func(t *testing.T) {
		_, err := validateEmbeddedDist(fstest.MapFS{})
		if err == nil || !strings.Contains(err.Error(), "missing embedded dist/index.html (run desktop/build-frontend.sh first):") {
			t.Fatalf("expected missing index.html error, got: %v", err)
		}
	})

	t.Run("empty index.html", func(t *testing.T) {
		_, err := validateEmbeddedDist(fstest.MapFS{
			"index.html": &fstest.MapFile{Data: nil, Mode: 0o444},
		})
		if err == nil || !strings.Contains(err.Error(), "invalid embedded dist/index.html: empty or directory") {
			t.Fatalf("expected empty index.html error, got: %v", err)
		}
	})

	t.Run("directory index.html", func(t *testing.T) {
		_, err := validateEmbeddedDist(fstest.MapFS{
			"index.html": &fstest.MapFile{Mode: fs.ModeDir | 0o555},
		})
		if err == nil || !strings.Contains(err.Error(), "invalid embedded dist/index.html: empty or directory") {
			t.Fatalf("expected directory index.html error, got: %v", err)
		}
	})

	t.Run("valid non-empty index.html", func(t *testing.T) {
		input := fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>ok</title>"), Mode: 0o444},
		}
		got, err := validateEmbeddedDist(input)
		if err != nil {
			t.Fatalf("unexpected error for valid dist: %v", err)
		}
		if got == nil {
			t.Fatal("expected non-nil validated fs.FS")
		}
		if _, err := fs.ReadFile(got, "index.html"); err != nil {
			t.Fatalf("failed reading validated index.html: %v", err)
		}
	})
}
