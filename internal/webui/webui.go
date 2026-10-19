// Package webui 通过 go:embed 把管理界面打进二进制，实现完全离线单文件部署。
package webui

import (
	"embed"
	"io/fs"
)

//go:embed static
var embedded embed.FS

// FS 返回静态资源文件系统（根目录即 index.html 所在层）。
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "static")
	if err != nil {
		return nil
	}
	return sub
}
