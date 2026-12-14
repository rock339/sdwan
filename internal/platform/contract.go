// Package platform 抽象平台能力（TUN/packetFlow、路由、DNS 接管、密钥存储）。
// 业务包不写 runtime.GOOS 分支，平台差异全部通过本包接口注入。
package platform

import (
	"context"
	"net/netip"

	"sdwan/internal/proto"
)

// TunConfig 是打开 TUN 设备所需的参数。
type TunConfig struct {
	Name  string
	MTU   int
	Addrs []netip.Prefix
}

// TunDevice 统一 fd 型（Linux/Android/OpenWrt）与 packetFlow 型（iOS/macOS NE）设备。
type TunDevice interface {
	ReadPacket(ctx context.Context, buf []byte) (int, error)
	WritePacket(ctx context.Context, pkt []byte) error
	MTU() int
	Close() error
}

// TunProvider 打开虚拟网卡。
type TunProvider interface {
	Open(ctx context.Context, cfg TunConfig) (TunDevice, error)
}

// Route 是一条待写入系统路由表的条目。
// Iface 非空且未指定 Via 时走 `ip route add <dst> dev <iface>`。
type Route struct {
	Dst    netip.Prefix
	Via    netip.Addr
	Iface  string
	Table  int
	Metric int
}

// AddrManager 是 TUN 地址热更新的可选能力（netmap Self.Addrs 变更时使用）。
type AddrManager interface {
	// SetAddrs 把接口地址调整成给定集合；失败时尽力回滚到调用前状态。
	SetAddrs(ctx context.Context, iface string, addrs []netip.Prefix) error
}

// RouteManager 接管系统路由。
type RouteManager interface {
	Add(ctx context.Context, r Route) error
	Delete(ctx context.Context, r Route) error
	Replace(ctx context.Context, rs []Route) error
	InterfaceAddrs(ctx context.Context, iface string) ([]netip.Prefix, error)
	SetMTU(ctx context.Context, iface string, mtu int) error
}

// DNSManager 接管系统 DNS 设置。
type DNSManager interface {
	Apply(ctx context.Context, iface string, cfg proto.DNSConfig) error
	Restore(ctx context.Context) error
}

// KeyStore 存放机器密钥与节点密钥。
type KeyStore interface {
	Load(ctx context.Context, name string) ([]byte, error)
	Save(ctx context.Context, name string, data []byte) error
	Delete(ctx context.Context, name string) error
}
