package control

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"sdwan/internal/proto"
	"sdwan/internal/store"
	"sdwan/internal/store/sqlite"
)

// benchServer 构造一个只含成员的 server（不建立任何 WebSocket 连接），
// 用于量化"netmap 视图构建"这一段随成员数增长的耗时。
func benchServer(tb testing.TB, members int) (*server, *netState) {
	tb.Helper()
	st, err := sqlite.Open("sqlite://" + filepath.Join(tb.TempDir(), "b.db"))
	if err != nil {
		tb.Fatalf("open store: %v", err)
	}
	tb.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if err := st.UpsertNetwork(ctx, store.Network{ID: 1, Name: "default", DHCPv4: "10.0.0.0/16"}); err != nil {
		tb.Fatalf("network: %v", err)
	}
	if err := st.UpsertRelayRegion(ctx, store.RelayRegion{ID: 1, Name: "home", Hosts: []string{"relay.example:443"}}); err != nil {
		tb.Fatalf("region: %v", err)
	}

	s := &server{
		deps:   ServerDeps{Store: st, Policy: NewPolicyStore()},
		nets:   map[uint32]*netState{},
		nonces: map[[16]byte]time.Time{},
	}
	ns := &netState{id: 1, members: map[proto.NodeKey]*member{}}
	for i := 0; i < members; i++ {
		var k proto.NodeKey
		k[0], k[1] = byte(i), byte(i>>8)
		ns.members[k] = &member{
			key:   k,
			addrs: []netip.Prefix{netip.MustParsePrefix(fmt.Sprintf("10.0.%d.%d/32", i/250, i%250+1))},
			eps: []proto.Endpoint{{
				Family: proto.FamilyV4,
				Addr:   netip.MustParseAddr("192.0.2.1"),
				Port:   uint16(40000 + i%1000),
			}},
			conns: map[*peerConn]struct{}{},
		}
	}
	s.nets[1] = ns
	return s, ns
}

// BenchmarkNetmapViews 量化"给全部成员各构建一份视图"的成本。
// 修复前每个视图都要遍历全部成员、各做 2 次 SQL 与一次排序（O(N²)+I/O）；
// 修复后网络级数据只取一次，成员视图共享只读切片。
func BenchmarkNetmapViews(b *testing.B) {
	for _, n := range []int{10, 50, 200} {
		b.Run(fmt.Sprintf("members=%d", n), func(b *testing.B) {
			s, ns := benchServer(b, n)
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.buildAllViewsForBench(ctx, ns)
			}
		})
	}
}

// buildAllViewsForBench 复刻 bumpAndBroadcast 的"预取 + 快照 + 每成员视图"三步。
func (s *server) buildAllViewsForBench(ctx context.Context, ns *netState) {
	regions, rawRoutes := s.prefetch(ctx, ns.id)
	snap := s.snapshotLocked(ns, regions, rawRoutes)
	for key, mem := range ns.members {
		_ = snap.viewFor(key, mem.addrs, mem.region != 0)
	}
}
