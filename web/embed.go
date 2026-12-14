// Package web 把控制台静态资源编译进二进制，保证 control 单文件即可运行。
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.js style.css vendor
var assets embed.FS

// FS 返回控制台资源根目录。
func FS() fs.FS { return assets }
