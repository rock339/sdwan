package acl

import (
	"net/netip"
	"testing"

	"sdwan/internal/proto"
)

func ipv4Packet(src, dst string, protoNum uint8, dport uint16) []byte {
	pkt := make([]byte, 24)
	pkt[0] = 0x45
	pkt[9] = protoNum
	copy(pkt[12:16], netip.MustParseAddr(src).AsSlice())
	copy(pkt[16:20], netip.MustParseAddr(dst).AsSlice())
	pkt[22] = byte(dport >> 8)
	pkt[23] = byte(dport)
	return pkt
}

func rule(src, dst string, protoNum uint8, lo, hi uint16) proto.FilterRule {
	r := proto.FilterRule{
		Src:   netip.MustParsePrefix(src),
		Dst:   netip.MustParsePrefix(dst),
		Proto: protoNum,
	}
	if lo > 0 {
		r.Ports = []proto.PortRange{{Lo: lo, Hi: hi}}
	}
	return r
}

func TestDefaultDeny(t *testing.T) {
	e := NewEngine()
	if e.Allow(Egress, ipv4Packet("10.0.0.1", "10.0.0.2", 17, 53)) {
		t.Fatal("未配置规则时应默认拒绝")
	}
	if got := e.Stats().Denied; got != 1 {
		t.Fatalf("denied = %d", got)
	}
}

func TestAllowMatchingRule(t *testing.T) {
	e := NewEngine()
	_ = e.Update([]proto.FilterRule{rule("10.0.0.0/24", "10.0.1.0/24", 6, 80, 80)}, 1)

	if !e.Allow(Egress, ipv4Packet("10.0.0.1", "10.0.1.2", 6, 80)) {
		t.Fatal("命中规则应允许")
	}
	if e.Allow(Egress, ipv4Packet("10.0.0.1", "10.0.1.2", 6, 443)) {
		t.Fatal("端口不符应拒绝")
	}
	if e.Allow(Egress, ipv4Packet("10.0.0.1", "10.0.1.2", 17, 80)) {
		t.Fatal("协议不符应拒绝")
	}
	if e.Allow(Egress, ipv4Packet("10.0.9.1", "10.0.1.2", 6, 80)) {
		t.Fatal("源前缀不符应拒绝")
	}
}

func TestBadPacketDenied(t *testing.T) {
	e := NewEngine()
	_ = e.Update([]proto.FilterRule{rule("0.0.0.0/0", "0.0.0.0/0", 0, 0, 0)}, 1)
	if e.Allow(Ingress, []byte{0x45}) {
		t.Fatal("畸形包应拒绝")
	}
}

func TestStats(t *testing.T) {
	e := NewEngine()
	_ = e.Update([]proto.FilterRule{rule("10.0.0.0/24", "10.0.1.0/24", 0, 0, 0)}, 1)
	e.Allow(Egress, ipv4Packet("10.0.0.1", "10.0.1.2", 6, 80))
	e.Allow(Egress, ipv4Packet("192.0.2.1", "10.0.1.2", 6, 80))

	st := e.Stats()
	if st.Allowed != 1 || st.Denied != 1 {
		t.Fatalf("stats = %+v", st)
	}
}
