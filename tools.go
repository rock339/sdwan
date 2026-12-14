//go:build tools

// Package tools 固定移动端绑定工具链的版本（gomobile/gobind），不参与任何二进制构建。
// 使用方式见 clients/README.md：go install golang.org/x/mobile/cmd/gomobile。
package tools

import (
	_ "golang.org/x/mobile/bind"
)
