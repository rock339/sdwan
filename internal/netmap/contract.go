// Package netmap 负责网络视图与增量应用（版本单调、原子切换）。
// 本包不依赖控制面实现，视图由 control 下发。
package netmap

import (
	"net/netip"

	"sdwan/internal/proto"
)

// Self 是本节点在视图中的身份。
type Self struct {
	Key          proto.NodeKey
	Addrs        []netip.Prefix
	DNSName      string
	Tags         []string
	RelayEnabled bool
}

// Region 是一个中继区域。
type Region struct {
	ID    uint32
	Name  string
	Hosts []string
}

// Map 是完整的网络视图。
type Map struct {
	Version uint64
	Self    Self
	Peers   []proto.Peer
	Filters []proto.FilterRule
	DNS     proto.DNSConfig
	Regions []Region
	// Routes 是子网路由（非 /32、/128），整块替换。
	Routes []proto.SubnetRoute
	// DNSRecords 是虚拟域名记录，整块替换。
	DNSRecords []proto.DNSRecord
}

// Update 是全量或增量视图更新。
// Removed 仅在增量更新中生效，用于表达"删除成员"（T2.3 吊销）。
type Update struct {
	Base    uint64
	Full    bool
	Map     Map
	Removed []proto.NodeKey
}

// Applier 应用视图更新；失败时保留旧视图。
type Applier interface {
	Apply(u Update) error
	Current() Map
}
