package path

import (
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/proto"
)

func ep(family proto.Family, s string, port uint16) proto.Endpoint {
	return proto.Endpoint{Family: family, Addr: netip.MustParseAddr(s), Port: port}
}

func TestBaseScore(t *testing.T) {
	cases := []struct {
		kind   Kind
		family proto.Family
		want   int
	}{
		{KindDirect, proto.FamilyV6, 100},
		{KindDirect, proto.FamilyV4, 80},
		{KindPeerRelay, proto.FamilyV4, 50},
		{KindRegionRelay, proto.FamilyV4, 10},
	}
	for _, tc := range cases {
		if got := BaseScore(tc.kind, tc.family); got != tc.want {
			t.Fatalf("BaseScore(%v, v%d) = %d, want %d", tc.kind, tc.family, got, tc.want)
		}
	}
}

func TestEffectiveScorePenalties(t *testing.T) {
	p := Path{Kind: KindDirect, Endpoint: ep(proto.FamilyV6, "fd00::1", 1), RTT: 50 * time.Millisecond, Loss: 0.05}
	if got := EffectiveScore(p); got != 90 { // 100 - 5(RTT) - 5(丢包)
		t.Fatalf("EffectiveScore = %d, want 90", got)
	}

	home := Path{Kind: KindRegionRelay, Endpoint: ep(proto.FamilyV4, "203.0.113.1", 1)}
	home.Endpoint.Scope = HomeScope
	if got := EffectiveScore(home); got != 30 {
		t.Fatalf("归属中继分 = %d, want 30", got)
	}

	other := Path{Kind: KindRegionRelay, Endpoint: ep(proto.FamilyV4, "203.0.113.2", 1)}
	if got := EffectiveScore(other); got != 10 {
		t.Fatalf("其他区域中继分 = %d, want 10", got)
	}

	// 惩罚不得把分数压到负数。
	worst := Path{Kind: KindDirect, Endpoint: ep(proto.FamilyV4, "10.0.0.1", 1), RTT: time.Second, Loss: 1}
	if got := EffectiveScore(worst); got != 0 {
		t.Fatalf("最差分 = %d, want 0", got)
	}
}

func TestSelectorSkipsUnusable(t *testing.T) {
	s := NewSelector()
	paths := []Path{
		{Kind: KindDirect, State: StateIdle, Endpoint: ep(proto.FamilyV6, "fd00::1", 1)},
		{Kind: KindDirect, State: StateProbing, Endpoint: ep(proto.FamilyV6, "fd00::2", 1)},
		{Kind: KindDirect, State: StateFailed, Endpoint: ep(proto.FamilyV6, "fd00::3", 1)},
	}
	if _, ok := s.Select(paths); ok {
		t.Fatal("不可用路径不应被选中")
	}
}

func TestSelectorPrefersHigherScore(t *testing.T) {
	s := NewSelector()
	v6 := Path{Kind: KindDirect, State: StateValid, Endpoint: ep(proto.FamilyV6, "fd00::1", 1), RTT: 20 * time.Millisecond}
	v4 := Path{Kind: KindDirect, State: StateValid, Endpoint: ep(proto.FamilyV4, "10.0.0.1", 1), RTT: 10 * time.Millisecond}

	got, ok := s.Select([]Path{v4, v6})
	if !ok || got.Endpoint.Addr != v6.Endpoint.Addr {
		t.Fatalf("应选 v6 直连，得到 %+v", got)
	}
}

func TestSelectorTieBreaksByRTT(t *testing.T) {
	s := NewSelector()
	slow := Path{Kind: KindDirect, State: StateValid, Endpoint: ep(proto.FamilyV4, "10.0.0.1", 1), RTT: 20 * time.Millisecond}
	fast := Path{Kind: KindDirect, State: StateValid, Endpoint: ep(proto.FamilyV4, "10.0.0.2", 1), RTT: 5 * time.Millisecond}

	got, ok := s.Select([]Path{slow, fast})
	if !ok || got.Endpoint.Addr != fast.Endpoint.Addr {
		t.Fatalf("同分应选 RTT 更低者，得到 %+v", got)
	}
}
