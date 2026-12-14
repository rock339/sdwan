package agent

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
	"sdwan/internal/relay"
)

type relayTokenVerifier struct {
	tokens map[string]proto.NodeKey
}

func (v relayTokenVerifier) Verify(tok []byte, _ time.Time) (proto.NodeKey, uint32, error) {
	if node, ok := v.tokens[string(tok)]; ok {
		return node, 1, nil
	}
	return proto.NodeKey{}, 0, relay.ErrAuthFailed
}

func startRelayServer(t *testing.T, tokens map[string]proto.NodeKey) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv, err := relay.NewServer(relay.ServerConfig{RegionID: 1}, relayTokenVerifier{tokens: tokens})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Serve(ctx, ln) }()

	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		_ = ln.Close()
	})
	return ln.Addr().String()
}

// TestRelayFallbackLink 验证直连不可达时，握手与数据全部经中继完成（T3.4）。
func TestRelayFallbackLink(t *testing.T) {
	oldPing := relayPingInterval
	relayPingInterval = 50 * time.Millisecond
	t.Cleanup(func() { relayPingInterval = oldPing })

	privA, pubA := keypairFor(t, 141)
	privB, pubB := keypairFor(t, 151)

	relayAddr := startRelayServer(t, map[string]proto.NodeKey{"ta": pubA, "tb": pubB})
	dead := netip.MustParseAddrPort("127.0.0.1:9")

	tunA, tunB := newFakeTun(1240), newFakeTun(1240)

	bAgent, err := New(Config{
		Name:    "relayb0",
		Listen:  "127.0.0.1:0",
		NodeKey: privB,
		Peer:    &PeerConfig{Key: pubA, Addr: dead},
		Relay:   &RelayConfig{Addr: relayAddr, Token: []byte("tb"), Region: 1},
	}, Deps{Tun: fakeTunProvider{dev: tunB}})
	if err != nil {
		t.Fatalf("New(B): %v", err)
	}
	b := bAgent.(*agentImpl)

	aAgent, err := New(Config{
		Name:    "relaya0",
		Listen:  "127.0.0.1:0",
		NodeKey: privA,
		Peer:    &PeerConfig{Key: pubB, Addr: dead},
		Relay:   &RelayConfig{Addr: relayAddr, Token: []byte("ta"), Region: 1},
	}, Deps{Tun: fakeTunProvider{dev: tunA}})
	if err != nil {
		t.Fatalf("New(A): %v", err)
	}
	a := aAgent.(*agentImpl)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { defer func() { done <- struct{}{} }(); _ = a.Run(ctx) }()
	go func() { defer func() { done <- struct{}{} }(); _ = b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = a.Close()
		_ = b.Close()
		for i := 0; i < 2; i++ {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
		}
	})

	// 等中继健康上报把区域中继推成 ACTIVE。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a.Status().ActivePaths == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a.Status().ActivePaths != 1 {
		a.mu.RLock()
		var key proto.NodeKey
		for k := range a.peers {
			key = k
		}
		a.mu.RUnlock()
		t.Fatalf("区域中继未被激活: aUp=%v bUp=%v aActive=%v paths=%+v", a.relayUp(), b.relayUp(), a.Status(), a.paths.Paths(key))
	}
	if !b.relayUp() {
		t.Fatalf("B 中继未连通: aUp=%v bUp=%v", a.relayUp(), b.relayUp())
	}

	sendTun(t, tunA, []byte("via-relay"))
	if got := recvTun(t, tunB); string(got) != "via-relay" {
		t.Fatalf("B 收到 %q", got)
	}

	// 反向同样经中继。
	sendTun(t, tunB, []byte("pong-relay"))
	if got := recvTun(t, tunA); string(got) != "pong-relay" {
		t.Fatalf("A 收到 %q", got)
	}
}

func TestPickBestRelay(t *testing.T) {
	mk := func(up bool, rtt time.Duration) *relayLink {
		l := &relayLink{}
		l.up.Store(up)
		l.rtt.Store(int64(rtt))
		return l
	}

	a, b, dead := mk(true, 30*time.Millisecond), mk(true, 10*time.Millisecond), mk(false, time.Millisecond)
	if got := pickBestRelay(map[string]*relayLink{"a": a, "b": b, "dead": dead}); got != b {
		t.Fatal("应选 RTT 最低的可用中继")
	}
	if got := pickBestRelay(map[string]*relayLink{"dead": dead}); got != nil {
		t.Fatal("全部不可用时应返回 nil")
	}

	// 未测得 RTT 的可用链接作为兜底。
	unknown := mk(true, 0)
	if got := pickBestRelay(map[string]*relayLink{"unknown": unknown}); got != unknown {
		t.Fatal("仅有可用但未测 RTT 的链接时应选中它")
	}
}

// TestMultiRelayFailover 验证同区多中继：首个不可达时自动切到可用节点。
func TestMultiRelayFailover(t *testing.T) {
	oldPing := relayPingInterval
	relayPingInterval = 50 * time.Millisecond
	t.Cleanup(func() { relayPingInterval = oldPing })

	privA, pubA := keypairFor(t, 111)
	privB, pubB := keypairFor(t, 121)

	relayAddr := startRelayServer(t, map[string]proto.NodeKey{"ta": pubA, "tb": pubB})
	dead := netip.MustParseAddrPort("127.0.0.1:9")

	tunA, tunB := newFakeTun(1240), newFakeTun(1240)

	bAgent, err := New(Config{
		Name:    "mrb0",
		Listen:  "127.0.0.1:0",
		NodeKey: privB,
		Peer:    &PeerConfig{Key: pubA, Addr: dead},
		Relay:   &RelayConfig{Addr: relayAddr, Token: []byte("tb"), Region: 1},
	}, Deps{Tun: fakeTunProvider{dev: tunB}})
	if err != nil {
		t.Fatalf("New(B): %v", err)
	}
	b := bAgent.(*agentImpl)

	ctl := newFakeControl()
	aAgent, err := New(Config{
		Name:    "mra0",
		Listen:  "127.0.0.1:0",
		NodeKey: privA,
		Relay:   &RelayConfig{Token: []byte("ta"), Region: 1},
	}, Deps{Tun: fakeTunProvider{dev: tunA}, Control: ctl})
	if err != nil {
		t.Fatalf("New(A): %v", err)
	}
	a := aAgent.(*agentImpl)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() { defer func() { done <- struct{}{} }(); _ = a.Run(ctx) }()
	go func() { defer func() { done <- struct{}{} }(); _ = b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = a.Close()
		_ = b.Close()
		for i := 0; i < 2; i++ {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
		}
	})

	ctl.push(netmap.Map{
		Version: 1,
		Self:    netmap.Self{Key: pubA, Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}},
		Peers: []proto.Peer{{
			Key:         pubB,
			Addrs:       []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
			RelayRegion: 1,
			Online:      true,
		}},
		Regions: []netmap.Region{{ID: 1, Name: "home", Hosts: []string{dead.String(), relayAddr}}},
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a.Status().ActivePaths == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a.Status().ActivePaths != 1 {
		t.Fatal("多中继下未激活可用中继")
	}

	pkt := ipv4Packet(t, "10.0.0.1", "10.0.0.2", []byte("multi-relay"))
	sendTun(t, tunA, pkt)
	if got := recvTun(t, tunB); string(got) != string(pkt) {
		t.Fatalf("B 收到的包不一致: %d 字节", len(got))
	}
}

func TestRegionSelection(t *testing.T) {
	mk := func(region uint32, up bool, rtt time.Duration) *relayLink {
		l := &relayLink{region: region}
		l.up.Store(up)
		l.rtt.Store(int64(rtt))
		return l
	}

	home := mk(1, true, 20*time.Millisecond)
	near := mk(2, true, 5*time.Millisecond)
	links := map[string]*relayLink{"home": home, "near": near}

	if best, reason, changed := pickRegionRelay(links, 1, 0, time.Time{}, time.Now()); best != home || !changed || reason == "" {
		t.Fatalf("归属可用时应选归属: %v %q %v", best, reason, changed)
	}

	// 归属全部不可用 → 切到 RTT 最低的区域。
	home.up.Store(false)
	last := time.Now().Add(-2 * time.Minute)
	best, reason, changed := pickRegionRelay(links, 1, 2, last, time.Now())
	if best != near || changed || reason != "" {
		t.Fatalf("冷却期后当前区域仍可用应保持不动: %v %q %v", best, reason, changed)
	}

	// 当前区域是另一个不可用区域：直接切最近。
	best, reason, changed = pickRegionRelay(links, 1, 3, time.Now(), time.Now())
	if best != near || !changed || reason != "home region unavailable, nearest region" {
		t.Fatalf("归属不可用应切最近区域: %v %q %v", best, reason, changed)
	}

	// 抖动抑制：刚切换过、当前区域仍有可用节点时不再切。
	best, _, changed = pickRegionRelay(links, 1, 2, time.Now(), time.Now())
	if best != near || changed {
		t.Fatalf("冷却期内不应再次切换: %v %v", best, changed)
	}

	near.up.Store(false)
	if best, _, _ := pickRegionRelay(links, 1, 2, time.Time{}, time.Now()); best != nil {
		t.Fatal("全部不可用应返回 nil")
	}
}
