package agent

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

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
