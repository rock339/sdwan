// Package proto 只放跨包共享的值类型与常量，不包含任何行为。
package proto

import (
	"net/netip"
	"time"
)

// NodeKey 是节点公钥（X25519，32 字节），参与会话握手与中继寻址。
type NodeKey [32]byte

// MachineKey 是机器公钥（Ed25519，32 字节），用于设备级身份与签名认证。
type MachineKey [32]byte

// Family 标识地址族。
type Family uint8

const (
	FamilyV4 Family = 4
	FamilyV6 Family = 6
)

// EndpointKind 标识一个候选地址的来源。
type EndpointKind uint8

const (
	EndpointHost EndpointKind = iota
	EndpointSTUN
	EndpointMapped
	EndpointRelay
	EndpointLearned
)

// NATClass 是探测得出的 NAT/防火墙分类（终稿 §4.8）。
type NATClass uint8

const (
	NATUnknown NATClass = iota
	// NATPublic 表示观测源与本端候选一致，无 NAT。
	NATPublic
	// NATEIM 是端点无关映射（锥形 NAT）。
	NATEIM
	// NATADM 是地址相关映射。
	NATADM
	// NATAPDM 是地址+端口相关映射（对称 NAT）。
	NATAPDM
	// NATOpen 表示 IPv6 可直连。
	NATOpen
	// NATStateful 表示 IPv6 有状态防火墙（部分可达）。
	NATStateful
	// NATBlocked 表示完全不可达。
	NATBlocked
)

// Endpoint 是一个可用于探测的候选地址。
type Endpoint struct {
	Family   Family
	Addr     netip.Addr
	Port     uint16
	Kind     EndpointKind
	Scope    string
	Priority uint16
	Expires  time.Time
	// Class 是探测后写入的 NAT 分类。
	Class NATClass
}

// Peer 是 netmap 中一个对端节点的视图。
type Peer struct {
	Key         NodeKey
	Addrs       []netip.Prefix
	Endpoints   []Endpoint
	RelayRegion uint32
	Online      bool
}

// PortRange 是过滤器使用的端口区间。
type PortRange struct {
	Lo uint16
	Hi uint16
}

// SubnetRoute 是控制面下发的子网路由（非 /32、/128），Next 为下一跳节点。
type SubnetRoute struct {
	Dst  netip.Prefix
	Next NodeKey
}

// FilterRule 是控制面编译后下发的单条过滤规则。
type FilterRule struct {
	Src   netip.Prefix
	Dst   netip.Prefix
	Proto uint8
	Ports []PortRange
}

// DNSRoute 是分域解析配置。
type DNSRoute struct {
	Domain  string
	Servers []netip.Addr
}

// DNSRecord 是虚拟域名解析记录（A/AAAA）。
type DNSRecord struct {
	Name  string
	Addrs []netip.Addr
}

// DNSConfig 是控制面下发的 DNS 配置。
type DNSConfig struct {
	Servers []netip.Addr
	Search  []string
	Routes  []DNSRoute
}
