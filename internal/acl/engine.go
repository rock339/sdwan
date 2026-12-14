package acl

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"

	"sdwan/internal/proto"
)

// ErrBadPacket 表示包无法解析，按拒绝处理。
var ErrBadPacket = errBadPacket{}

type errBadPacket struct{}

func (errBadPacket) Error() string { return "acl: malformed packet" }

type engine struct {
	mu      sync.RWMutex
	rules   []proto.FilterRule
	version uint64

	allowed atomic.Uint64
	denied  atomic.Uint64
}

// NewEngine 构造过滤器；未命中任何规则时拒绝（默认拒绝）。
func NewEngine() Engine { return &engine{} }

func (e *engine) Update(rules []proto.FilterRule, version uint64) error {
	e.mu.Lock()
	e.rules = append([]proto.FilterRule(nil), rules...)
	e.version = version
	e.mu.Unlock()
	return nil
}

// Allow 对单个包做点检查：源/目的前缀、协议、目的端口任一不匹配即继续找下一条；
// 全部规则都不匹配则拒绝。
func (e *engine) Allow(_ Direction, pkt []byte) bool {
	p, ok := parsePacket(pkt)
	if !ok {
		e.denied.Add(1)
		return false
	}

	e.mu.RLock()
	rules := e.rules
	e.mu.RUnlock()

	for _, r := range rules {
		if r.Src.IsValid() && !r.Src.Contains(p.src) {
			continue
		}
		if r.Dst.IsValid() && !r.Dst.Contains(p.dst) {
			continue
		}
		if r.Proto != 0 && r.Proto != p.proto {
			continue
		}
		if len(r.Ports) > 0 && !portAllowed(r.Ports, p.dstPort) {
			continue
		}
		e.allowed.Add(1)
		return true
	}

	e.denied.Add(1)
	return false
}

func (e *engine) Stats() Stats {
	return Stats{Allowed: e.allowed.Load(), Denied: e.denied.Load()}
}

type packet struct {
	src, dst netip.Addr
	proto    uint8
	dstPort  uint16
}

// parsePacket 解析 IPv4/IPv6 头；不处理扩展头与分片（分片包按拒绝处理）。
func parsePacket(pkt []byte) (packet, bool) {
	var p packet
	if len(pkt) < 20 {
		return p, false
	}
	switch pkt[0] >> 4 {
	case 4:
		ihl := int(pkt[0]&0x0f) * 4
		if ihl < 20 || len(pkt) < ihl {
			return p, false
		}
		p.proto = pkt[9]
		var src, dst [4]byte
		copy(src[:], pkt[12:16])
		copy(dst[:], pkt[16:20])
		p.src, p.dst = netip.AddrFrom4(src), netip.AddrFrom4(dst)
		if p.proto == 6 || p.proto == 17 {
			if len(pkt) < ihl+4 {
				return p, false
			}
			p.dstPort = binary.BigEndian.Uint16(pkt[ihl+2 : ihl+4])
		}
		return p, true
	case 6:
		if len(pkt) < 40 {
			return p, false
		}
		p.proto = pkt[6]
		var src, dst [16]byte
		copy(src[:], pkt[8:24])
		copy(dst[:], pkt[24:40])
		p.src, p.dst = netip.AddrFrom16(src), netip.AddrFrom16(dst)
		if p.proto == 6 || p.proto == 17 {
			if len(pkt) < 44 {
				return p, false
			}
			p.dstPort = binary.BigEndian.Uint16(pkt[42:44])
		}
		return p, true
	}
	return p, false
}

func portAllowed(ranges []proto.PortRange, port uint16) bool {
	if port == 0 {
		return false
	}
	for _, r := range ranges {
		if port >= r.Lo && port <= r.Hi {
			return true
		}
	}
	return false
}
