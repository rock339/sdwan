// Package compat 适配 candy 旧 WebSocket 协议，仅供存量客户端接入。
package compat

import (
	"context"
	"net"
)

// Adapter 是 legacy 通道的服务端适配器。
type Adapter interface {
	Serve(ctx context.Context, ln net.Listener) error
	Close() error
}

// NewAdapter 构造 legacy 适配器。
func NewAdapter() Adapter { panic("not implemented") }
