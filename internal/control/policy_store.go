package control

import (
	"sync"

	"sdwan/internal/proto"
)

// PolicyStore 是运行期可热更的 ACL 与 DNS 记录（控制台 REST 写入，netmap 下发）。
type PolicyStore struct {
	mu  sync.RWMutex
	acl map[uint32][]proto.FilterRule
	dns map[uint32][]proto.DNSRecord
	ver map[uint32]uint64
}

// NewPolicyStore 构造空的策略仓库。
func NewPolicyStore() *PolicyStore {
	return &PolicyStore{
		acl: make(map[uint32][]proto.FilterRule),
		dns: make(map[uint32][]proto.DNSRecord),
		ver: make(map[uint32]uint64),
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
