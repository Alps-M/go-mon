package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// spaHandler 服务前端单页应用：
//   - 命中静态文件直接返回；hash 资产（/assets/、favicon 等）设置一年 immutable 缓存；
//   - index.html 与 SPA 路由回退设置 no-cache——部署新版后浏览器强制拉取新
//     index.html，进而引用新的 hash 资产，彻底避免"旧页面 + 旧 hash 资产 404"；
//   - /assets/ 下的未命中请求返回 404 而不是回退 index.html（防止旧 hash 资产
//     拿到 HTML 响应导致 JS 解析失败、页面空白），其余路径回退 index.html。
func spaHandler(webFS fs.FS) http.Handler {
	fileServer := http.FileServerFS(webFS)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(webFS, p); err != nil {
			// 带 hash 的构建资产未命中：返回 404（新部署后旧 hash 已不存在，
			// 回退 index.html 会让浏览器把 HTML 当 JS 解析而白屏）。
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
			// 其余路径回退 index.html（前端路由接管），排除疑似文件泄露的 ".." 路径。
			r2 := new(http.Request)
			*r2 = *r
			r2.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			fileServer.ServeHTTP(w, r2)
			return
		}
		if p == "index.html" {
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		} else if strings.HasPrefix(p, "assets/") {
			// hash 文件名内容不可变，可安全长缓存
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fileServer.ServeHTTP(w, r)
	})
}
