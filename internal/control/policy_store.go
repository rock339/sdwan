package control

import (
	"sync"

	"sdwan/internal/proto"
)

// PathStatus 是 agent 上报的当前生效路径状态。
type PathStatus struct {
	Kind   uint8  `json:"kind"`
	RTTms  uint32 `json:"rttMs"`
	Reason string `json:"reason"`
	At     int64  `json:"at"`
}

// PolicyStore 是运行期可热更的 ACL 与 DNS 记录（控制台 REST 写入，netmap 下发）。
type PolicyStore struct {
	mu   sync.RWMutex
	acl  map[uint32][]proto.FilterRule
	dns  map[uint32][]proto.DNSRecord
	ver  map[uint32]uint64
	path map[uint32]map[proto.NodeKey]PathStatus
}

// NewPolicyStore 构造空的策略仓库。
func NewPolicyStore() *PolicyStore {
	return &PolicyStore{
		acl:  make(map[uint32][]proto.FilterRule),
		dns:  make(map[uint32][]proto.DNSRecord),
		ver:  make(map[uint32]uint64),
		path: make(map[uint32]map[proto.NodeKey]PathStatus),
	}
}

// SetACL 覆盖某网络的 ACL 规则并递增版本。
func (p *PolicyStore) SetACL(netID uint32, rules []proto.FilterRule) {
	p.mu.Lock()
	p.acl[netID] = append([]proto.FilterRule(nil), rules...)
	p.ver[netID]++
	p.mu.Unlock()
}

// SetDNS 覆盖某网络的虚拟域名记录并递增版本。
func (p *PolicyStore) SetDNS(netID uint32, records []proto.DNSRecord) {
	p.mu.Lock()
	p.dns[netID] = append([]proto.DNSRecord(nil), records...)
	p.ver[netID]++
	p.mu.Unlock()
}

// Rules 实现 PolicySource。
func (p *PolicyStore) Rules(netID uint32) ([]proto.FilterRule, uint64) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]proto.FilterRule(nil), p.acl[netID]...), p.ver[netID]
}

// DNSRecords 供 netmap 构建读取。
func (p *PolicyStore) DNSRecords(netID uint32) []proto.DNSRecord {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]proto.DNSRecord(nil), p.dns[netID]...)
}

// SetPath 记录某节点上报的路径状态。
func (p *PolicyStore) SetPath(netID uint32, node proto.NodeKey, st PathStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path[netID] == nil {
		p.path[netID] = make(map[proto.NodeKey]PathStatus)
	}
	p.path[netID][node] = st
}

// PathStatus 读取某节点的路径状态；未上报时返回零值。
func (p *PolicyStore) PathStatus(netID uint32, node proto.NodeKey) PathStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.path[netID][node]
}

// PathKinds 返回某网络按路径类型统计的节点数。
func (p *PolicyStore) PathKinds(netID uint32) map[uint8]int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[uint8]int)
	for _, st := range p.path[netID] {
		out[st.Kind]++
	}
	return out
}
