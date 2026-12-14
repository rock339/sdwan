package agent

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/netmap"
	"sdwan/internal/path"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// fakeAddrManager 记录 SetAddrs 调用，验证 netmap 的 Self.Addrs 真的被下发。
type fakeAddrManager struct {
	calls chan []netip.Prefix
}

func newFakeAddrManager() *fakeAddrManager {
	return &fakeAddrManager{calls: make(chan []netip.Prefix, 8)}
}

func (f *fakeAddrManager) SetAddrs(_ context.Context, _ string, addrs []netip.Prefix) error {
	select {
	case f.calls <- append([]netip.Prefix(nil), addrs...):
	default:
	}
	return nil
}

// TestApplyNetmapConfiguresAddrs 是 B1 的回归测试：
// netmap 下发的 Self.Addrs 必须真的进入 AddrManager，而不是被静默跳过。
func TestApplyNetmapConfiguresAddrs(t *testing.T) {
	privA, pubA := keypairFor(t, 21)
	_, pubB := keypairFor(t, 41)

	addrMgr := newFakeAddrManager()
	a, err := New(Config{
		Name: "sdwan0", Listen: "127.0.0.1:0", NodeKey: privA,
		Peer: &PeerConfig{Key: pubB, Addr: netip.MustParseAddrPort("127.0.0.1:9")},
	}, Deps{Tun: fakeTunProvider{dev: newFakeTun(1240)}, Addr: addrMgr})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	impl := a.(*agentImpl)
	if impl.addrMgr == nil {
		t.Fatal("Deps.Addr 未接线：addrMgr 为空（B1 回归）")
	}
	impl.iface = "sdwan0" // 不启动 Run，直接注入接口名

	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32"), netip.MustParsePrefix("fd00::1/128")}
	impl.applyNetmap(context.Background(), netmap.Map{
		Version: 1,
		Self:    netmap.Self{Key: pubA, Addrs: want},
	})

	select {
	case got := <-addrMgr.calls:
		if len(got) != len(want) {
			t.Fatalf("下发地址数 = %d, want %d (%v)", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("地址[%d] = %v, want %v", i, got[i], want[i])
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("netmap 应用后没有调用 SetAddrs（B1 回归）")
	}
}

// stubPaths 是只实现"当前生效路径"的选路器替身。
type stubPaths struct {
	active path.Path
	ok     bool
	events chan path.Event
}

func (s *stubPaths) UpdatePeer(context.Context, proto.Peer) error { return nil }
func (s *stubPaths) RemovePeer(proto.NodeKey) error               { return nil }
func (s *stubPaths) Paths(proto.NodeKey) []path.Path              { return nil }
func (s *stubPaths) Active(proto.NodeKey) (path.Path, bool)       { return s.active, s.ok }
func (s *stubPaths) Subscribe() <-chan path.Event                 { return s.events }
func (s *stubPaths) Run(ctx context.Context) error                { <-ctx.Done(); return ctx.Err() }

// TestSendFrameUsesSelectedDirectPath 是 B2 的回归测试：
// 选路层选中的直连候选必须成为真实发送地址（不能永远发 endpoints[0]）。
func TestSendFrameUsesSelectedDirectPath(t *testing.T) {
	privA, pubA := keypairFor(t, 51)
	_, pubB := keypairFor(t, 71)

	connA := listenUDP(t)
	connB := listenUDP(t)
	t.Cleanup(func() { _ = connA.Close(); _ = connB.Close() })

	// 选路结论：走 connB（而不是 netmap 默认的 127.0.0.1:9）。
	target := localAddr(connB)
	paths := &stubPaths{events: make(chan path.Event, 4)}
	paths.active = path.Path{
		Peer: pubB, Kind: path.KindDirect, State: path.StateActive,
		Endpoint: proto.Endpoint{Family: proto.FamilyV4, Addr: target.Addr(), Port: target.Port()},
	}
	paths.ok = true

	a, err := New(Config{
		Listen: "127.0.0.1:0", NodeKey: privA,
		Peer: &PeerConfig{Key: pubB, Addr: netip.MustParseAddrPort("127.0.0.1:9")},
	}, Deps{Tun: fakeTunProvider{dev: newFakeTun(1240)}, Paths: paths})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	impl := a.(*agentImpl)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = impl.pathEvents(ctx) }()

	// 事件驱动：路径激活后把候选地址写回发送路径。
	paths.events <- path.Event{Peer: pubB, To: paths.active, Reason: "test"}
	waitEndpoint(t, impl, pubB, target)

	// netmap 刷新也不能把选路结论冲掉。
	impl.applyNetmap(ctx, netmap.Map{
		Version: 2,
		Self:    netmap.Self{Key: pubA},
		Peers: []proto.Peer{{Key: pubB, Endpoints: []proto.Endpoint{{
			Family: proto.FamilyV4, Addr: target.Addr(), Port: target.Port(),
		}}}},
	})
	if ep, _ := impl.tr.Endpoint(pubB); ep != target {
		t.Fatalf("netmap 刷新后发送地址被重置为 %v（B2 回归）", ep)
	}

	// 真正发一帧，确认落在被选中的 connB 上。
	if err := impl.sendFrame(ctx, pubB, []byte("hello")); err != nil {
		t.Fatalf("sendFrame: %v", err)
	}
	buf := make([]byte, 64)
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := connB.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatalf("connB 未收到帧（仍发往默认地址）: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("收到 %q", buf[:n])
	}
}

// TestPeerByEndpointIndexed 固定"反查表是 O(1) map"的口径，防止退回线性扫描。
func TestPeerByEndpointIndexed(t *testing.T) {
	privA, _ := keypairFor(t, 11)
	a, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privA,
		Peer: &PeerConfig{Key: mustKey(t, 31), Addr: netip.MustParseAddrPort("127.0.0.1:9")}},
		Deps{Tun: fakeTunProvider{dev: newFakeTun(1240)}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	impl := a.(*agentImpl)

	var peers []proto.Peer
	for i := 0; i < 200; i++ {
		var k proto.NodeKey
		k[0], k[1] = byte(i), byte(i>>8)
		peers = append(peers, proto.Peer{
			Key: k,
			Endpoints: []proto.Endpoint{{
				Family: proto.FamilyV4,
				Addr:   netip.AddrFrom4([4]byte{10, 9, byte(i / 250), byte(i%250 + 1)}),
				Port:   41641,
			}},
		})
	}
	impl.applyNetmap(context.Background(), netmap.Map{Version: 3, Peers: peers})

	for _, p := range peers {
		ep := p.Endpoints[0]
		got, ok := impl.peerByEndpoint(netip.AddrPortFrom(ep.Addr, ep.Port))
		if !ok || got != p.Key {
			t.Fatalf("反查失败: addr=%v got=%x want=%x", ep.Addr, got[:4], p.Key[:4])
		}
	}
	if len(impl.epIndex) != len(peers) {
		t.Fatalf("epIndex 条目 = %d, want %d", len(impl.epIndex), len(peers))
	}
}

// TestAttributeFallsBackToKeyID 覆盖 B3 的核心：源地址未知时用 key_id 归属。
func TestAttributeFallsBackToKeyID(t *testing.T) {
	privA, pubA := keypairFor(t, 81)
	privB, pubB := keypairFor(t, 101)

	connA, connB := listenUDP(t), listenUDP(t)
	t.Cleanup(func() { _ = connA.Close(); _ = connB.Close() })
	trA, trB := path.NewUDPTransport(connA), path.NewUDPTransport(connB)
	trA.SetEndpoint(pubB, localAddr(connB))
	trB.SetEndpoint(pubA, localAddr(connA))

	mA := tunnel.NewManagerWithTransport(tunnel.NewHandshaker(privA), trA, func(proto.NodeKey, []byte) error { return nil })
	mB := tunnel.NewManagerWithTransport(tunnel.NewHandshaker(privB), trB, func(proto.NodeKey, []byte) error { return nil })
	t.Cleanup(func() { _ = mA.Close(); _ = mB.Close() })

	go pump(connA, mA, trA, pubB)
	go pump(connB, mB, trB, pubA)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := mA.Ensure(ctx, pubB)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	a := &agentImpl{
		cfg:     Config{Listen: "127.0.0.1:0", NodeKey: privA},
		conn:    connA,
		tr:      trA,
		tnl:     mA,
		peers:   map[proto.NodeKey]*peerRoute{},
		byIP:    map[netip.Addr]proto.NodeKey{},
		epIndex: map[netip.AddrPort]proto.NodeKey{},
		reasons: map[proto.NodeKey]string{},
	}
	// 候选表里只有本地已知地址，故意不含"重绑定后"的新源地址。
	a.upsertPeer(proto.Peer{Key: pubB, Endpoints: []proto.Endpoint{{
		Family: proto.FamilyV4, Addr: localAddr(connB).Addr(), Port: localAddr(connB).Port(),
	}}})

	rebound := netip.MustParseAddrPort("127.0.0.1:54321")
	if _, ok := a.peerByEndpoint(rebound); ok {
		t.Fatal("测试前提错误：重绑定地址不应在索引里")
	}

	frame, err := tunnel.MarshalFrame(tunnel.Frame{Type: tunnel.FrameData, KeyID: sess.KeyID(), Counter: 1})
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	peer, ok := a.attribute(frame, tunnel.FrameData, rebound)
	if !ok || peer != pubB {
		t.Fatalf("key_id 反查失败：ok=%v（B3 回归）", ok)
	}

	// 探测帧没有 key_id：唯一同 IP 候选时也应能归属。
	probeFrame, err := tunnel.MarshalFrame(tunnel.Frame{Type: tunnel.FrameProbe, Counter: 7})
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	if peer, ok := a.attribute(probeFrame, tunnel.FrameProbe, rebound); !ok || peer != pubB {
		t.Fatalf("探测帧按源 IP 归属失败：ok=%v", ok)
	}
}

// TestLearnEndpointRecoversRebinding 端到端覆盖 B3（netmap 模式）：
// 对端从新源端口发来已认证的帧后，回程必须跟着切到新地址，且不丢包。
func TestLearnEndpointRecoversRebinding(t *testing.T) {
	privA, pubA := keypairFor(t, 121)
	privB, pubB := keypairFor(t, 141)

	feedA := newFakeTun(1240)
	sinkB := newFakeTun(1240)
	ctlA, ctlB := newFakeControl(), newFakeControl()

	aAgent, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privA},
		Deps{Tun: fakeTunProvider{dev: feedA}, Control: ctlA})
	if err != nil {
		t.Fatalf("New(A): %v", err)
	}
	aImpl := aAgent.(*agentImpl)
	t.Cleanup(func() { _ = aAgent.Close() })

	bAgent, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privB},
		Deps{Tun: fakeTunProvider{dev: sinkB}, Control: ctlB})
	if err != nil {
		t.Fatalf("New(B): %v", err)
	}
	bImpl := bAgent.(*agentImpl)
	t.Cleanup(func() { _ = bAgent.Close() })

	// netmap 模式：双方只知道对方的"初始"地址。
	aAddr, bAddr := aImpl.LocalAddr(), bImpl.LocalAddr()
	ctlA.push(netmap.Map{
		Version: 1,
		Self:    netmap.Self{Key: pubA, Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}},
		Peers: []proto.Peer{{
			Key:       pubB,
			Addrs:     []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
			Endpoints: []proto.Endpoint{{Family: proto.FamilyV4, Addr: bAddr.Addr(), Port: bAddr.Port()}},
			Online:    true,
		}},
	})
	ctlB.push(netmap.Map{
		Version: 1,
		Self:    netmap.Self{Key: pubB, Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}},
		Peers: []proto.Peer{{
			Key:       pubA,
			Addrs:     []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")},
			Endpoints: []proto.Endpoint{{Family: proto.FamilyV4, Addr: aAddr.Addr(), Port: aAddr.Port()}},
			Online:    true,
		}},
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = aAgent.Run(ctx) }()
	go func() { _ = bImpl.Run(ctx) }()

	// 等两侧把 netmap 应用完（否则首包会因为"还查不到对端"被丢掉，与本用例无关）。
	waitNetmap(t, aImpl, 1)
	waitNetmap(t, bImpl, 1)

	// 基线：A → B 的数据可达，说明会话已建立。
	feedA.feed(ipv4Packet(t, "10.0.0.1", "10.0.0.2", []byte("base")))
	recvTun(t, sinkB)
	sinkB.drain()

	sess, ok := bImpl.tnl.Session(pubA)
	if !ok {
		t.Fatal("B 侧没有与 A 的会话")
	}

	// 模拟 NAT 重绑定：B 的流量从全新源端口涌来（A 的候选表里没有这个地址）。
	rebound, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP(rebound): %v", err)
	}
	defer func() { _ = rebound.Close() }()
	reboundAddr := localAddr(rebound)

	wire, err := sess.Seal(pubA, ipv4Packet(t, "10.0.0.2", "10.0.0.1", []byte("rebound")))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := rebound.WriteToUDPAddrPort(wire, aAddr); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}

	// 1) 关键：来自未知源地址的已认证帧不能被丢掉，必须送达 TUN。
	got := recvTun(t, feedA)
	if len(got) == 0 {
		t.Fatal("重绑定后的首包被丢弃（B3 回归）")
	}

	// 2) 认证通过后 A 必须把回程地址切到新端口。
	waitEndpoint(t, aImpl, pubB, reboundAddr)

	// 3) 反向再来一包，确认 A 的出站已经走新地址。
	feedA.feed(ipv4Packet(t, "10.0.0.1", "10.0.0.2", []byte("after")))
	buf := make([]byte, 1500)
	_ = rebound.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := rebound.ReadFromUDPAddrPort(buf); err != nil {
		t.Fatalf("回程仍发往旧地址：%v（B3 回归）", err)
	}
}

// waitNetmap 等待 agent 应用过至少一个 netmap（对端数为 want）。
func waitNetmap(t *testing.T, a *agentImpl, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.RLock()
		n, v := len(a.peers), a.version
		a.mu.RUnlock()
		if n == want && v != 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("netmap 未应用：peers=%d want=%d", len(a.peerKeys()), want)
}

func waitEndpoint(t *testing.T, a *agentImpl, peer proto.NodeKey, want netip.AddrPort) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ep, ok := a.tr.Endpoint(peer); ok && ep == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	got, _ := a.tr.Endpoint(peer)
	t.Fatalf("回程地址未切换到 %v，实际 %v", want, got)
}

func mustKey(t *testing.T, seed byte) proto.NodeKey {
	t.Helper()
	return mustKeyFor(t, seed)
}

func mustKeyFor(tb testing.TB, seed byte) proto.NodeKey {
	tb.Helper()
	_, pub := keypairFor(tb, seed)
	return pub
}

func (f *fakeTun) drain() {
	for {
		select {
		case <-f.out:
		default:
			return
		}
	}
}

// feed 把一帧当成"内层网络发来的包"喂给 agent（与 feedTun.feed 同义）。
func (f *fakeTun) feed(pkt []byte) {
	select {
	case f.in <- pkt:
	case <-time.After(5 * time.Second):
		panic("fakeTun.feed: 超时")
	}
}

var _ platform.AddrManager = (*fakeAddrManager)(nil)
