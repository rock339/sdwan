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
}

// Update 是全量或增量视图更新。
type Update struct {
	Base uint64
	Full bool
	Map  Map
}

// Applier 应用视图更新；失败时保留旧视图。
type Applier interface {
	Apply(u Update) error
	Current() Map
}

// NewApplier 构造视图应用器。
func NewApplier() Applier { panic("not implemented") }
