package path

import (
	"net/netip"
	"testing"

	"sdwan/internal/proto"
)

func TestClassifyNAT(t *testing.T) {
	eim := []proto.Endpoint{
		{Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.1"), Port: 5000},
		{Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.1"), Port: 5000},
	}
	if got := ClassifyNAT(proto.FamilyV4, eim); got != proto.NATEIM {
		t.Fatalf("EIM 判定 = %v", got)
	}

	apdm := []proto.Endpoint{
		{Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.1"), Port: 5000},
		{Family: proto.FamilyV4, Addr: netip.MustParseAddr("203.0.113.1"), Port: 5001},
	}
	if got := ClassifyNAT(proto.FamilyV4, apdm); got != proto.NATAPDM {
		t.Fatalf("APDM 判定 = %v", got)
	}

	if got := ClassifyNAT(proto.FamilyV4, nil); got != proto.NATBlocked {
		t.Fatalf("无观测 = %v", got)
	}
	if got := ClassifyNAT(proto.FamilyV6, eim); got != proto.NATOpen {
		t.Fatalf("v6 可达 = %v", got)
	}
	if got := ClassifyNAT(proto.FamilyV6, nil); got != proto.NATBlocked {
		t.Fatalf("v6 不可达 = %v", got)
	}
}

func TestAPDMPenaltyLowersScore(t *testing.T) {
	plain := Path{Kind: KindDirect, Endpoint: ep(proto.FamilyV4, "10.0.0.1", 1), RTT: 10_000_000}
	apdm := plain
	apdm.Endpoint.Class = proto.NATAPDM

	if EffectiveScore(apdm) >= EffectiveScore(plain) {
		t.Fatalf("APDM 应降权: %d vs %d", EffectiveScore(apdm), EffectiveScore(plain))
	}
}
