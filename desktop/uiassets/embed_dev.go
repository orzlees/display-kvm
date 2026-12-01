//go:build !production

// Package uiassets 在非生产构建下提供轻量内存静态页，保证无 Node/dist 时纯 Go 测试零失败。
package uiassets

import (
	"io/fs"
	"testing/fstest"
)

const devIndexHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>DisplayKVM (Dev Stub)</title>
</head>
<body>
  <div id="root">DisplayKVM API server running without production frontend bundle.</div>
</body>
</html>
`

// FS 返回仅含最小 index.html 的内存文件系统，使 `go -C desktop test ./...` 不依赖前端构建。
func FS() (fs.FS, error) {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte(devIndexHTML),
			Mode: 0o444,
		},
	}, nil
}
