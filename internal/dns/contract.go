// Package dns 提供本网络名解析与本地 DNS 服务，不依赖 netmap。
package dns

import (
	"context"
	"net/netip"
)

// Query 是一次解析请求。
type Query struct {
	Name  string
	QType uint16
}

// Answer 是一次解析结果。
type Answer struct {
	Addrs []netip.Addr
	TTL   uint32
}

// Zone 提供"名字 → 地址"的查询能力，由视图层注入。
type Zone interface {
	Lookup(name string) ([]netip.Addr, bool)
}

// Resolver 先查 Zone，再转发上游。
type Resolver interface {
	Resolve(ctx context.Context, q Query) (Answer, error)
}

// Server 是本地 DNS 服务。
type Server interface {
	Serve(ctx context.Context, addr string) error
	Shutdown(ctx context.Context) error
}

// NewResolver 构造解析器。
func NewResolver(z Zone, upstream []netip.Addr) Resolver { panic("not implemented") }

// NewServer 构造本地 DNS 服务。
func NewServer(r Resolver, addr string) Server { panic("not implemented") }
