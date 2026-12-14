// Package agent 是唯一装配层：把平台、隧道、路径、控制、ACL、DNS、中继接起来。
// 本包不得被任何其他包导入。
package agent

import (
	"context"

	"sdwan/internal/acl"
	"sdwan/internal/control"
	"sdwan/internal/dns"
	"sdwan/internal/path"
	"sdwan/internal/platform"
	"sdwan/internal/relay"
	"sdwan/internal/tunnel"
)

// Config 是 agent 运行时配置。
type Config struct {
	Name string
	MTU  int
}

// Deps 是全接口依赖，便于单测替换与 OpenWrt 裁剪。
type Deps struct {
	Tun      platform.TunProvider
	Routes   platform.RouteManager
	DNS      platform.DNSManager
	Keys     platform.KeyStore
	Control  control.Client
	Tunnel   tunnel.Manager
	Paths    path.Manager
	ACL      acl.Engine
	Resolver dns.Resolver
	Relay    relay.Client
}

// Status 是 agent 的对外状态。
type Status struct {
	NetmapVersion uint64
	Peers         int
	ActivePaths   int
}

// Agent 是节点守护进程的生命周期接口。
type Agent interface {
	Run(ctx context.Context) error
	Status() Status
	Close() error
}

// New 组装 agent。
func New(cfg Config, deps Deps) (Agent, error) { panic("not implemented") }
