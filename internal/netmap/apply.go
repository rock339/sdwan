package netmap

import (
	"errors"
	"net/netip"
	"sync"

	"sdwan/internal/proto"
)

// 视图应用错误：调用方据此决定重拉全量或丢弃。
var (
	// ErrVersionGap 表示增量更新的 Base 与当前版本不连续，必须重拉全量。
	ErrVersionGap = errors.New("netmap: update base does not match current version")
	// ErrStaleVersion 表示更新版本不递增（重复或乱序到达）。
	ErrStaleVersion = errors.New("netmap: update version is not newer")
	// ErrInvalidUpdate 表示更新本身不合法（例如全量更新版本为 0）。
	ErrInvalidUpdate = errors.New("netmap: invalid update")
)

// applier 在锁内构建新视图，构建成功后才整体替换，保证原子性。
type applier struct {
	mu      sync.RWMutex
	current Map
}

// NewApplier 构造视图应用器。
func NewApplier() Applier { return &applier{} }

// Apply 应用一次更新。
//
// 语义（与终稿 §8.2 对齐，增量字段以"是否提供"区分）：
//   - Full=true：整体替换，忽略 Base；
//   - Full=false：要求 Base 等于当前版本，且版本严格递增；
//     成员按 Key upsert；Filters/DNS/Regions 非空则整块替换；
//     Self 的 Key 非零则整块替换。
//
// 契约没有"删除成员"字段，因此增量不表达删除，删除通过全量更新收敛。
func (a *applier) Apply(u Update) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if u.Map.Version == 0 {
		return ErrInvalidUpdate
	}

	if u.Full {
		a.current = copyMap(u.Map)
		return nil
	}

	if u.Base != a.current.Version {
		return ErrVersionGap
	}
	if u.Map.Version <= a.current.Version {
		return ErrStaleVersion
	}

	next := copyMap(a.current)
	next.Version = u.Map.Version

	if u.Map.Self.Key != (proto.NodeKey{}) {
		self := u.Map.Self
		self.Addrs = append([]netip.Prefix(nil), u.Map.Self.Addrs...)
		self.Tags = append([]string(nil), u.Map.Self.Tags...)
		next.Self = self
	}
	if u.Map.Filters != nil {
		next.Filters = copyFilters(u.Map.Filters)
	}
	if u.Map.DNS.Servers != nil || u.Map.DNS.Search != nil || u.Map.DNS.Routes != nil {
		next.DNS = copyDNS(u.Map.DNS)
	}
	if u.Map.Regions != nil {
		next.Regions = copyRegions(u.Map.Regions)
	}
	if u.Map.Routes != nil {
		next.Routes = append([]proto.SubnetRoute(nil), u.Map.Routes...)
	}
	if u.Map.DNSRecords != nil {
		next.DNSRecords = copyDNSRecords(u.Map.DNSRecords)
	}
	next.Peers = upsertPeers(next.Peers, u.Map.Peers)
	if len(u.Removed) > 0 {
		next.Peers = removePeers(next.Peers, u.Removed)
	}

	a.current = next
	return nil
}

// Current 返回当前视图的深拷贝，调用方修改不会影响内部状态。
func (a *applier) Current() Map {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return copyMap(a.current)
}

// upsertPeers 按节点公钥合并成员：已存在则整体替换，否则追加。
func upsertPeers(dst, updates []proto.Peer) []proto.Peer {
	if updates == nil {
		return dst
	}
	out := dst
	for _, p := range updates {
		replaced := false
		for i := range out {
			if out[i].Key == p.Key {
				out[i] = copyPeer(p)
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, copyPeer(p))
		}
	}
	return out
}

// removePeers 从成员表中删除指定公钥。
func removePeers(dst []proto.Peer, removed []proto.NodeKey) []proto.Peer {
	if len(removed) == 0 {
		return dst
	}
	drop := make(map[proto.NodeKey]struct{}, len(removed))
	for _, k := range removed {
		drop[k] = struct{}{}
	}

	out := dst[:0]
	for _, p := range dst {
		if _, ok := drop[p.Key]; ok {
			continue
		}
		out = append(out, p)
	}
	return out
}

func copyMap(in Map) Map {
	self := in.Self
	self.Addrs = append([]netip.Prefix(nil), in.Self.Addrs...)
	self.Tags = append([]string(nil), in.Self.Tags...)

	out := Map{
		Version: in.Version,
		Self:    self,
		DNS:     copyDNS(in.DNS),
	}
	out.Peers = make([]proto.Peer, 0, len(in.Peers))
	for _, p := range in.Peers {
		out.Peers = append(out.Peers, copyPeer(p))
	}
	out.Filters = copyFilters(in.Filters)
	out.Regions = copyRegions(in.Regions)
	out.Routes = append([]proto.SubnetRoute(nil), in.Routes...)
	out.DNSRecords = copyDNSRecords(in.DNSRecords)
	return out
}

func copyPeer(in proto.Peer) proto.Peer {
	out := in
	out.Addrs = append([]netip.Prefix(nil), in.Addrs...)
	out.Endpoints = append([]proto.Endpoint(nil), in.Endpoints...)
	return out
}

func copyFilters(in []proto.FilterRule) []proto.FilterRule {
	if in == nil {
		return nil
	}
	out := make([]proto.FilterRule, len(in))
	for i, r := range in {
		out[i] = r
		out[i].Ports = append([]proto.PortRange(nil), r.Ports...)
	}
	return out
}

func copyDNS(in proto.DNSConfig) proto.DNSConfig {
	out := proto.DNSConfig{
		Servers: append([]netip.Addr(nil), in.Servers...),
		Search:  append([]string(nil), in.Search...),
	}
	if in.Routes != nil {
		out.Routes = make([]proto.DNSRoute, len(in.Routes))
		for i, r := range in.Routes {
			out.Routes[i] = r
			out.Routes[i].Servers = append([]netip.Addr(nil), r.Servers...)
		}
	}
	return out
}

func copyDNSRecords(in []proto.DNSRecord) []proto.DNSRecord {
	if in == nil {
		return nil
	}
	out := make([]proto.DNSRecord, len(in))
	for i, r := range in {
		out[i] = r
		out[i].Addrs = append([]netip.Addr(nil), r.Addrs...)
	}
	return out
}

func copyRegions(in []Region) []Region {
	if in == nil {
		return nil
	}
	out := make([]Region, len(in))
	for i, r := range in {
		out[i] = r
		out[i].Hosts = append([]string(nil), r.Hosts...)
	}
	return out
}
