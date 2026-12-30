package web

import "embed"

// DistFS 嵌入来自 web/dist 的已构建 Vite 前端静态资源。
//
//go:embed all:dist
var DistFS embed.FS
