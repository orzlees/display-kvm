//go:build !production

// Package uiassets 在非生产构建下提供轻量内存静态页，保证无 Node/dist 时纯 Go 测试零失败。
package uiassets

import (
	"fmt"
	"io/fs"
	"testing/fstest"
)

const devIndexHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="color-scheme" content="light dark">
  <title>DisplayKVM (Dev Stub)</title>
  <style>
    body { margin: 2rem; font-family: system-ui, sans-serif; background: #fff; color: #111; }
    @media (prefers-color-scheme: dark) {
      body { background: #141414; color: #f2f2f2; }
    }
  </style>
</head>
<body>
  <div id="root">DisplayKVM API server running without production frontend bundle.</div>
</body>
</html>
`

// validateEmbeddedDist 核验内嵌静态目录中的 index.html 为非空普通文件，
// 避免前端未构建或构建产物残缺时仍启动空白窗口。
// 注：与 embed_prod.go 中同名函数保持逐字一致（不新增无标签文件以严守最小文件范围）。
func validateEmbeddedDist(sub fs.FS) (fs.FS, error) {
	info, err := fs.Stat(sub, "index.html")
	if err != nil {
		return nil, fmt.Errorf("missing embedded dist/index.html (run desktop/build-frontend.sh first): %w", err)
	}
	if info.IsDir() || info.Size() == 0 {
		return nil, fmt.Errorf("invalid embedded dist/index.html: empty or directory")
	}
	return sub, nil
}

// FS 返回仅含最小 index.html 的内存文件系统，使 `go -C desktop test ./...` 不依赖前端构建。
func FS() (fs.FS, error) {
	return validateEmbeddedDist(fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte(devIndexHTML),
			Mode: 0o444,
		},
	})
}
