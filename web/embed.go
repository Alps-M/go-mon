// Package web 内嵌前端构建产物（Vue3 + Vite 构建到 web/dist）。
// 由 cmd/hub 引用并挂载到根路径。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var DistFS embed.FS

// Dist 返回以 dist 目录为根的前端文件系统。
func Dist() fs.FS {
	sub, err := fs.Sub(DistFS, "dist")
	if err != nil {
		panic("web: dist subtree missing") // embed 内容由构建保证存在
	}
	return sub
}
