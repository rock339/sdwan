package control

import (
	"reflect"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// deltaUpdate 计算两次视图之间的增量；块级变化（Self/过滤器/DNS/区域/子网路由）
// 无法用增量表达时退回全量。
func deltaUpdate(prev, next netmap.Map) (netmap.Update, bool) {
	if !reflect.DeepEqual(prev.Self, next.Self) || !reflect.DeepEqual(prev.Filters, next.Filters) ||
		!reflect.DeepEqual(prev.DNS, next.DNS) || !reflect.DeepEqual(prev.Regions, next.Regions) ||
		!reflect.DeepEqual(prev.Routes, next.Routes) || !reflect.DeepEqual(prev.DNSRecords, next.DNSRecords) {
		return netmap.Update{Full: true, Map: next}, true
	}

	oldPeers := make(map[proto.NodeKey]proto.Peer, len(prev.Peers))
	for _, p := range prev.Peers {
		oldPeers[p.Key] = p
	}

	var changed []proto.Peer
	for _, p := range next.Peers {
		if old, ok := oldPeers[p.Key]; ok && reflect.DeepEqual(old, p) {
			continue
		}
		changed = append(changed, p)
	}

	newPeers := make(map[proto.NodeKey]struct{}, len(next.Peers))
	for _, p := range next.Peers {
		newPeers[p.Key] = struct{}{}
	}
	var removed []proto.NodeKey
	for key := range oldPeers {
		if _, ok := newPeers[key]; !ok {
			removed = append(removed, key)
		}
	}

	return netmap.Update{
		Base:    prev.Version,
		Map:     netmap.Map{Version: next.Version, Peers: changed},
		Removed: removed,
	}, false
}
