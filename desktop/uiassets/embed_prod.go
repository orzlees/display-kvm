//go:build production

// Package uiassets 隔离桌面端前端静态资源，生产构建通过 build tag 内嵌构建产物。
package uiassets

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// FS 返回内嵌的 SPA 静态资源目录，并在启动边界核验 dist/index.html 存在且非空，
// 避免前端未构建或构建产物残缺时仍启动空白窗口。
func FS() (fs.FS, error) {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, fmt.Errorf("open embedded dist assets: %w", err)
	}
	info, err := fs.Stat(sub, "index.html")
	if err != nil {
		return nil, fmt.Errorf("missing embedded dist/index.html (run desktop/build-frontend.sh first): %w", err)
	}
	if info.IsDir() || info.Size() == 0 {
		return nil, fmt.Errorf("invalid embedded dist/index.html: empty or directory")
	}
	return sub, nil
}
