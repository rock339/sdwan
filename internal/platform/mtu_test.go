package platform

import (
	"testing"

	"sdwan/internal/proto"
)

func TestOuterMTU(t *testing.T) {
	cases := []struct {
		inner, outer int
	}{
		{OptimumMTU, 1280},
		{MaxInnerMTU, 1440},
	}
	for _, tc := range cases {
		if got := OuterMTU(tc.inner); got != tc.outer {
			t.Fatalf("OuterMTU(%d) = %d, want %d", tc.inner, got, tc.outer)
		}
	}
}

func TestMSS(t *testing.T) {
	cases := []struct {
		mtu    int
		family proto.Family
		want   int
	}{
		{OptimumMTU, proto.FamilyV4, 1200},
		{OptimumMTU, proto.FamilyV6, 1180},
		{MaxInnerMTU, proto.FamilyV4, 1360},
		{MaxInnerMTU, proto.FamilyV6, 1340},
		{40, proto.FamilyV4, 0},
		{30, proto.FamilyV6, 0},
	}
	for _, tc := range cases {
		if got := MSS(tc.mtu, tc.family); got != tc.want {
			t.Fatalf("MSS(%d, v%d) = %d, want %d", tc.mtu, tc.family, got, tc.want)
		}
	}
}
