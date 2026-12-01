package uiassets

import (
	"io/fs"
	"strings"
	"testing"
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
	if !strings.Contains(string(data), "DisplayKVM") {
		t.Fatalf("unexpected dev index.html content: %q", string(data))
	}
}
