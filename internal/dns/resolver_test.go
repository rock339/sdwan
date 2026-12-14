package dns

import (
	"bytes"
	"context"
	"net/netip"
	"testing"

	"sdwan/internal/proto"
)

func TestZoneLookupNormalizesName(t *testing.T) {
	z := NewZone([]proto.DNSRecord{{
		Name:  "NAS.SDWan.",
		Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.2")},
	}})

	addrs, ok := z.Lookup("nas.sdwan")
	if !ok || len(addrs) != 1 || addrs[0].String() != "10.0.0.2" {
		t.Fatalf("lookup = %v, %v", addrs, ok)
	}
	if _, ok := z.Lookup("missing.sdwan"); ok {
		t.Fatal("未配置名称不应命中")
	}
}

func TestResolver(t *testing.T) {
	z := NewZone([]proto.DNSRecord{{
		Name:  "nas.sdwan",
		Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.2")},
	}})
	r := NewResolver(z, nil)

	ans, err := r.Resolve(context.Background(), Query{Name: "nas.sdwan", QType: 1})
	if err != nil || len(ans.Addrs) != 1 || ans.TTL == 0 {
		t.Fatalf("resolve = %+v, %v", ans, err)
	}
	if _, err := r.Resolve(context.Background(), Query{Name: "nope"}); err != ErrNotFound {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestWriteHosts(t *testing.T) {
	var buf bytes.Buffer
	err := WriteHosts(&buf, []proto.DNSRecord{
		{Name: "b.sdwan", Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.3")}},
		{Name: "a.sdwan", Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("fd00::2")}},
	})
	if err != nil {
		t.Fatalf("WriteHosts: %v", err)
	}
	want := "10.0.0.2 fd00::2\ta.sdwan\n10.0.0.3\tb.sdwan\n"
	if buf.String() != want {
		t.Fatalf("output = %q, want %q", buf.String(), want)
	}
}
