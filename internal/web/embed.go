//go:build embed_frontend

package web

import "embed"

//go:embed static/dist
var staticFiles embed.FS
