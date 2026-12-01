// Package web 内嵌浏览器测试页 / Safari 兜底网页版，由 VPS 服务直接托管。
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var static embed.FS

// FS 返回 static 目录的内容。
func FS() fs.FS {
	sub, _ := fs.Sub(static, "static")
	return sub
}
