package relay

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"sdwan/internal/proto"
)

func key(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

// fakeVerifier 用固定令牌表模拟 control 的离线验签。
type fakeVerifier struct {
	tokens map[string]proto.NodeKey
}

func (v fakeVerifier) Verify(tok []byte, _ time.Time) (proto.NodeKey, uint32, error) {
	if node, ok := v.tokens[string(tok)]; ok {
		return node, 1, nil
	}
	return proto.NodeKey{}, 0, ErrAuthFailed
}

func startRelay(t testing.TB, tokens map[string]proto.NodeKey) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv, err := NewServer(ServerConfig{RegionID: 1}, fakeVerifier{tokens: tokens})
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

func connect(t testing.TB, addr, token string) Client {
	t.Helper()
	c, err := NewClient(ClientConfig{Addr: addr, Token: []byte(token)})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestRelayForwardsBothDirections(t *testing.T) {
	nodeA, nodeB := key(1), key(2)
	addr := startRelay(t, map[string]proto.NodeKey{"ta": nodeA, "tb": nodeB})

	a := connect(t, addr, "ta")
	b := connect(t, addr, "tb")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := a.Send(ctx, nodeB, []byte("ping")); err != nil {
		t.Fatalf("Send: %v", err)
	}
	from, frame, err := b.Recv(ctx)
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if from != nodeA || string(frame) != "ping" {
		t.Fatalf("b 收到 from=%x frame=%q", from[0], frame)
	}

	if err := b.Send(ctx, nodeA, []byte("pong")); err != nil {
		t.Fatalf("Send back: %v", err)
	}
	from, frame, err = a.Recv(ctx)
	if err != nil {
		t.Fatalf("Recv back: %v", err)
	}
	if from != nodeB || string(frame) != "pong" {
		t.Fatalf("a 收到 from=%x frame=%q", from[0], frame)
	}
}

func TestRelayRejectsBadToken(t *testing.T) {
	addr := startRelay(t, map[string]proto.NodeKey{"good": key(3)})

	c, err := NewClient(ClientConfig{Addr: addr, Token: []byte("bad")})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Connect(ctx); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("err = %v, want ErrAuthFailed", err)
	}
}

func TestRelayReportsPeerGone(t *testing.T) {
	nodeA := key(4)
	addr := startRelay(t, map[string]proto.NodeKey{"ta": nodeA})
	a := connect(t, addr, "ta")

	if err := a.Send(context.Background(), key(9), []byte("x")); err != nil {
		t.Fatalf("Send: %v", err)
	}

	// 目标不在线：中继回 PeerGone，客户端内部消化后继续阻塞等待。
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := a.Recv(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
}

func TestRelayPingAndHome(t *testing.T) {
	nodeA := key(5)
	addr := startRelay(t, map[string]proto.NodeKey{"ta": nodeA})
	a := connect(t, addr, "ta")

	hr, ok := a.(HomeReporter)
	if !ok {
		t.Fatal("客户端应实现 HomeReporter")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := hr.SendHome(ctx, 7); err != nil {
		t.Fatalf("SendHome: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := hr.Ping(ctx); err != nil {
			t.Fatalf("Ping: %v", err)
		}
	}
}

func TestNewClientRejectsBadConfig(t *testing.T) {
	if _, err := NewClient(ClientConfig{}); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("空配置 err = %v", err)
	}
	if _, err := NewServer(ServerConfig{}, nil); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("空 verifier err = %v", err)
	}
}
