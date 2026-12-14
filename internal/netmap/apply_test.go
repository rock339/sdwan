package netmap

import (
	"errors"
	"net/netip"
	"testing"

	"sdwan/internal/proto"
)

func key(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

func prefix(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func peerWith(b byte, addr string) proto.Peer {
	return proto.Peer{Key: key(b), Addrs: []netip.Prefix{prefix(addr)}}
}

func TestApplyFull(t *testing.T) {
	a := NewApplier()
	if got := a.Current().Version; got != 0 {
		t.Fatalf("初始版本 = %d, want 0", got)
	}

	err := a.Apply(Update{Full: true, Map: Map{
		Version: 3,
		Self:    Self{Key: key(1), DNSName: "self"},
		Peers:   []proto.Peer{peerWith(2, "10.0.0.2/32"), peerWith(3, "10.0.0.3/32")},
	}})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	got := a.Current()
	if got.Version != 3 || len(got.Peers) != 2 || got.Self.DNSName != "self" {
		t.Fatalf("current = %+v", got)
	}
}

func TestApplyIncrementalUpsert(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{
		Version: 1,
		Peers:   []proto.Peer{peerWith(2, "10.0.0.2/32"), peerWith(3, "10.0.0.3/32")},
	}}); err != nil {
		t.Fatalf("full: %v", err)
	}

	// 更新 2 号成员、新增 4 号成员，3 号保持不变。
	if err := a.Apply(Update{Base: 1, Map: Map{
		Version: 2,
		Peers:   []proto.Peer{peerWith(2, "10.0.0.22/32"), peerWith(4, "10.0.0.4/32")},
	}}); err != nil {
		t.Fatalf("delta: %v", err)
	}

	got := a.Current()
	if got.Version != 2 || len(got.Peers) != 3 {
		t.Fatalf("版本/成员数 = %d/%d", got.Version, len(got.Peers))
	}
	byKey := map[byte]string{}
	for _, p := range got.Peers {
		if len(p.Addrs) != 1 {
			t.Fatalf("成员 %x 地址数 = %d", p.Key[0], len(p.Addrs))
		}
		byKey[p.Key[0]] = p.Addrs[0].String()
	}
	if byKey[2] != "10.0.0.22/32" || byKey[3] != "10.0.0.3/32" || byKey[4] != "10.0.0.4/32" {
		t.Fatalf("成员 = %v", byKey)
	}
}

func TestApplyRejectsVersionGap(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{Version: 5}}); err != nil {
		t.Fatalf("full: %v", err)
	}
	err := a.Apply(Update{Base: 4, Map: Map{Version: 6}})
	if !errors.Is(err, ErrVersionGap) {
		t.Fatalf("err = %v, want ErrVersionGap", err)
	}
	if a.Current().Version != 5 {
		t.Fatal("失败的更新不得改变视图")
	}
}

func TestApplyRejectsStaleVersion(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{Version: 5}}); err != nil {
		t.Fatalf("full: %v", err)
	}
	if err := a.Apply(Update{Base: 5, Map: Map{Version: 5}}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("重复版本 err = %v, want ErrStaleVersion", err)
	}
	if err := a.Apply(Update{Base: 5, Map: Map{Version: 4}}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("回退版本 err = %v, want ErrStaleVersion", err)
	}
}

func TestApplyRejectsZeroVersion(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{Version: 0}}); !errors.Is(err, ErrInvalidUpdate) {
		t.Fatalf("err = %v, want ErrInvalidUpdate", err)
	}
}

func TestApplyReplacesBlocks(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{
		Version: 1,
		Filters: []proto.FilterRule{{Src: prefix("10.0.0.0/24"), Proto: 6}},
		DNS:     proto.DNSConfig{Servers: []netip.Addr{netip.MustParseAddr("1.1.1.1")}},
		Regions: []Region{{ID: 1, Name: "cn", Hosts: []string{"a:443"}}},
	}}); err != nil {
		t.Fatalf("full: %v", err)
	}

	if err := a.Apply(Update{Base: 1, Map: Map{
		Version: 2,
		Filters: []proto.FilterRule{{Src: prefix("10.1.0.0/24"), Proto: 17}},
		Regions: []Region{{ID: 2, Name: "us", Hosts: []string{"b:443", "c:443"}}},
	}}); err != nil {
		t.Fatalf("delta: %v", err)
	}

	got := a.Current()
	if len(got.Filters) != 1 || got.Filters[0].Proto != 17 {
		t.Fatalf("filters = %+v", got.Filters)
	}
	if len(got.Regions) != 1 || got.Regions[0].ID != 2 || len(got.Regions[0].Hosts) != 2 {
		t.Fatalf("regions = %+v", got.Regions)
	}
	// 未提供的 DNS 块保持不变。
	if len(got.DNS.Servers) != 1 || got.DNS.Servers[0].String() != "1.1.1.1" {
		t.Fatalf("dns = %+v", got.DNS)
	}
}

func TestApplyUpdatesSelf(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{
		Version: 1,
		Self:    Self{Key: key(7), Addrs: []netip.Prefix{prefix("10.0.0.7/32")}},
	}}); err != nil {
		t.Fatalf("full: %v", err)
	}
	if err := a.Apply(Update{Base: 1, Map: Map{
		Version: 2,
		Self:    Self{Key: key(7), Addrs: []netip.Prefix{prefix("10.0.0.7/32"), prefix("fd00::7/128")}},
	}}); err != nil {
		t.Fatalf("delta: %v", err)
	}
	if got := len(a.Current().Self.Addrs); got != 2 {
		t.Fatalf("self 地址数 = %d", got)
	}
}

func TestCurrentReturnsDeepCopy(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{
		Version: 1,
		Peers:   []proto.Peer{peerWith(2, "10.0.0.2/32")},
		Filters: []proto.FilterRule{{Src: prefix("10.0.0.0/24"), Ports: []proto.PortRange{{Lo: 1, Hi: 2}}}},
		DNS:     proto.DNSConfig{Servers: []netip.Addr{netip.MustParseAddr("1.1.1.1")}},
	}}); err != nil {
		t.Fatalf("full: %v", err)
	}

	got := a.Current()
	got.Peers[0].Addrs[0] = prefix("192.0.2.1/32")
	got.Peers[0].Key = key(99)
	got.Filters[0].Ports[0].Lo = 1234
	got.DNS.Servers[0] = netip.MustParseAddr("9.9.9.9")

	fresh := a.Current()
	if fresh.Peers[0].Addrs[0].String() != "10.0.0.2/32" || fresh.Peers[0].Key != key(2) {
		t.Fatalf("内部成员被外部修改: %+v", fresh.Peers[0])
	}
	if fresh.Filters[0].Ports[0].Lo != 1 {
		t.Fatalf("内部过滤器被外部修改: %+v", fresh.Filters[0])
	}
	if fresh.DNS.Servers[0].String() != "1.1.1.1" {
		t.Fatalf("内部 DNS 被外部修改: %+v", fresh.DNS)
	}
}

func TestApplyIncrementalRemove(t *testing.T) {
	a := NewApplier()
	if err := a.Apply(Update{Full: true, Map: Map{
		Version: 1,
		Peers:   []proto.Peer{peerWith(2, "10.0.0.2/32"), peerWith(3, "10.0.0.3/32"), peerWith(4, "10.0.0.4/32")},
	}}); err != nil {
		t.Fatalf("full: %v", err)
	}

	// 吊销 3 号：增量只带 Removed，不带 Peers。
	if err := a.Apply(Update{Base: 1, Map: Map{Version: 2}, Removed: []proto.NodeKey{key(3)}}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	got := a.Current()
	if got.Version != 2 || len(got.Peers) != 2 {
		t.Fatalf("版本/成员数 = %d/%d", got.Version, len(got.Peers))
	}
	for _, p := range got.Peers {
		if p.Key == key(3) {
			t.Fatal("被吊销成员仍存在")
		}
	}

	// 删除不存在的成员不应报错。
	if err := a.Apply(Update{Base: 2, Map: Map{Version: 3}, Removed: []proto.NodeKey{key(9)}}); err != nil {
		t.Fatalf("remove missing: %v", err)
	}
	if len(a.Current().Peers) != 2 {
		t.Fatal("成员数不应变化")
	}
}

func TestApplySubnetRoutesReplace(t *testing.T) {
	a := NewApplier()
	route := proto.SubnetRoute{Dst: prefix("192.168.9.0/24")}
	if err := a.Apply(Update{Full: true, Map: Map{Version: 1, Routes: []proto.SubnetRoute{route}}}); err != nil {
		t.Fatalf("full: %v", err)
	}
	if got := a.Current().Routes; len(got) != 1 || got[0].Dst.String() != "192.168.9.0/24" {
		t.Fatalf("routes = %+v", got)
	}

	newRoute := proto.SubnetRoute{Dst: prefix("172.16.0.0/16")}
	if err := a.Apply(Update{Base: 1, Map: Map{Version: 2, Routes: []proto.SubnetRoute{newRoute}}}); err != nil {
		t.Fatalf("delta: %v", err)
	}
	if got := a.Current().Routes; len(got) != 1 || got[0].Dst.String() != "172.16.0.0/16" {
		t.Fatalf("routes 应整块替换: %+v", got)
	}
}
