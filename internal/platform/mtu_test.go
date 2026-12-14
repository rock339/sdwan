package platform

import "testing"

func TestMTUConstants(t *testing.T) {
	if OptimumMTU+OuterOverhead > MinPathMTU {
		t.Fatalf("OptimumMTU(%d)+OuterOverhead(%d) 超过 IPv6 最小 MTU %d", OptimumMTU, OuterOverhead, MinPathMTU)
	}
	if MaxInnerMTU <= OptimumMTU {
		t.Fatalf("MaxInnerMTU(%d) 应大于 OptimumMTU(%d)", MaxInnerMTU, OptimumMTU)
	}
}
