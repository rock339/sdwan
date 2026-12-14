// Package control 包含控制面客户端（agent 侧订阅）与协调器服务端（control 侧）。
package control

import (
	"context"
	"net"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
	"sdwan/internal/store"
	"sdwan/internal/token"
)

// Auth 是认证材料；口令仅用于 legacy 通道。
type Auth struct {
	Password   string
	PreauthKey string
}

// ClientConfig 是控制面客户端配置。
type ClientConfig struct {
	URL        string
	Network    string
	Auth       Auth
	MachineKey proto.MachineKey
	NodeKey    proto.NodeKey
}

// Client 是 agent 侧的控制通道客户端。
type Client interface {
	Run(ctx context.Context) error
	Netmap() <-chan netmap.Map
	ReportEndpoints(ctx context.Context, eps []proto.Endpoint) error
	ReportHomeRelay(ctx context.Context, region uint32) error
	RotateNodeKey(ctx context.Context, key proto.NodeKey) error
	Close() error
}

// PolicySource 向协调器提供编译后的规则与版本。
type PolicySource interface {
	Rules(netID uint32) ([]proto.FilterRule, uint64)
}

// ServerDeps 是协调器的外部依赖。
type ServerDeps struct {
	Store  store.Store
	Policy PolicySource
	Signer token.Signer
}

// Server 是协调器服务端。
type Server interface {
	Serve(ctx context.Context, ln net.Listener) error
	Close() error
}

// NewClient 构造控制面客户端。
func NewClient(cfg ClientConfig) (Client, error) { panic("not implemented") }

// NewServer 构造协调器服务端。
func NewServer(deps ServerDeps) (Server, error) { panic("not implemented") }
