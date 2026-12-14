package agent

import (
	"context"
	"fmt"
	"net/netip"
	"testing"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// BenchmarkPeerByEndpoint 固定"源地址 → 对端"反查的成本口径：
// 修复前是线性扫描（200 对端约 740ns/包），修复后应为常数级 map 查找。
func BenchmarkPeerByEndpoint(b *testing.B) {
	for _, n := range []int{1, 10, 50, 200} {
		b.Run(fmt.Sprintf("peers=%d", n), func(b *testing.B) {
			privA, _ := keypairFor(b, 11)
			a, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privA,
				Peer: &PeerConfig{Key: mustKeyFor(b, 31), Addr: netip.MustParseAddrPort("127.0.0.1:9")}},
				Deps{Tun: fakeTunProvider{dev: newFakeTun(1240)}})
			if err != nil {
				b.Fatalf("New: %v", err)
			}
			defer func() { _ = a.Close() }()
			impl := a.(*agentImpl)

			peers := make([]proto.Peer, 0, n)
			var last netip.AddrPort
			for i := 0; i < n; i++ {
				var k proto.NodeKey
				k[0], k[1] = byte(i), byte(i>>8)
				ep := proto.Endpoint{
					Family: proto.FamilyV4,
					Addr:   netip.AddrFrom4([4]byte{10, 8, byte(i / 250), byte(i%250 + 1)}),
					Port:   41641,
				}
				peers = append(peers, proto.Peer{Key: k, Endpoints: []proto.Endpoint{ep}})
				last = netip.AddrPortFrom(ep.Addr, ep.Port)
			}
			impl.applyNetmap(context.Background(), netmap.Map{Version: 1, Peers: peers})

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, ok := impl.peerByEndpoint(last); !ok {
					b.Fatal("miss")
				}
			}
		})
	}
}
