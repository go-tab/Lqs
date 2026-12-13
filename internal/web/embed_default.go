//go:build !embed_frontend

package web

import "embed"

// staticFiles 为空：未用 embed_frontend 标签构建时不内嵌前端产物。
// serveStatic 会检测到并返回提示，告知运行 make web-build 后重新构建。
var staticFiles embed.FS
