package tunnel

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"sdwan/internal/proto"
)

// testLink 把两个管理器直连起来，模拟 UDP 收发。
type testLink struct {
	selfKey proto.NodeKey
	peerKey proto.NodeKey
	self    *manager
	peer    *manager

	mu   sync.Mutex
	sent [][]byte
}

func (l *testLink) Send(_ context.Context, _ proto.NodeKey, frame []byte) error {
	l.mu.Lock()
	l.sent = append(l.sent, append([]byte(nil), frame...))
	l.mu.Unlock()

	reply, err := l.peer.Handle(context.Background(), l.selfKey, frame)
	if err != nil {
		return err
	}
	if reply != nil {
		go func() { _, _ = l.self.Handle(context.Background(), l.peerKey, reply) }()
	}
	return nil
}

func (l *testLink) frames() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sent)
}

type managerPair struct {
	a, b    *manager
	linkA   *testLink
	keyA    proto.NodeKey
	keyB    proto.NodeKey
	dataAtB chan []byte
	dataAtA chan []byte
}

func newManagerPair(t *testing.T) *managerPair {
	t.Helper()

	privA, privB := testKey(21), testKey(37)
	keyA, keyB := mustPub(t, privA), mustPub(t, privB)

	p := &managerPair{
		linkA:   &testLink{selfKey: keyA, peerKey: keyB},
		keyA:    keyA,
		keyB:    keyB,
		dataAtB: make(chan []byte, 4),
		dataAtA: make(chan []byte, 4),
	}
	linkB := &testLink{selfKey: keyB, peerKey: keyA}

	p.a = newManager(NewHandshaker(privA), p.linkA, func(from proto.NodeKey, payload []byte) error {
		if from != keyB {
			t.Errorf("a 收到来自 %x 的数据", from[:4])
		}
		p.dataAtA <- append([]byte(nil), payload...)
		return nil
	})
	p.b = newManager(NewHandshaker(privB), linkB, func(from proto.NodeKey, payload []byte) error {
		if from != keyA {
			t.Errorf("b 收到来自 %x 的数据", from[:4])
		}
		p.dataAtB <- append([]byte(nil), payload...)
		return nil
	})
	p.linkA.self, p.linkA.peer = p.a, p.b
	linkB.self, linkB.peer = p.b, p.a

	t.Cleanup(func() {
		_ = p.a.Close()
		_ = p.b.Close()
	})
	return p
}

func TestManagerEnsureEstablishesSession(t *testing.T) {
	p := newManagerPair(t)
	ctx := context.Background()

	s, err := p.a.Ensure(ctx, p.keyB)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if s.KeyID() == 0 {
		t.Fatal("key id 不应为 0")
	}
	if _, ok := p.b.Session(p.keyA); !ok {
		t.Fatal("响应方应登记会话")
	}
	if p.linkA.frames() == 0 {
		t.Fatal("Ensure 应通过 Transport 发出 HS_INIT")
	}

	// 再次 Ensure 命中缓存，不应重复握手。
	before := p.linkA.frames()
	again, err := p.a.Ensure(ctx, p.keyB)
	if err != nil {
		t.Fatalf("Ensure again: %v", err)
	}
	if again.KeyID() != s.KeyID() || p.linkA.frames() != before {
		t.Fatal("第二次 Ensure 不应重新握手")
	}
}

func TestManagerDeliversDataBothDirections(t *testing.T) {
	p := newManagerPair(t)
	ctx := context.Background()

	sA, err := p.a.Ensure(ctx, p.keyB)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	sB, ok := p.b.Session(p.keyA)
	if !ok {
		t.Fatal("响应方缺少会话")
	}

	wire, err := sA.Seal(p.keyB, []byte("ping"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := p.linkA.Send(ctx, p.keyB, wire); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case got := <-p.dataAtB:
		if string(got) != "ping" {
			t.Fatalf("b 收到 %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("b 未在 2s 内收到数据")
	}

	back, err := sB.Seal(p.keyA, []byte("pong"))
	if err != nil {
		t.Fatalf("Seal back: %v", err)
	}
	if _, err := p.a.Handle(ctx, p.keyB, back); err != nil {
		t.Fatalf("a.Handle: %v", err)
	}
	select {
	case got := <-p.dataAtA:
		if string(got) != "pong" {
			t.Fatalf("a 收到 %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a 未在 2s 内收到数据")
	}
}

func TestManagerRejectsUnknownSession(t *testing.T) {
	p := newManagerPair(t)
	wire, err := MarshalFrame(Frame{Type: FrameData, KeyID: 4242, Payload: []byte("x")})
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	if _, err := p.b.Handle(context.Background(), p.keyA, wire); !errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want ErrNoSession", err)
	}
}

func TestManagerWithoutTransport(t *testing.T) {
	m := NewManagerWithTransport(NewHandshaker(testKey(41)), nil, nil)
	if _, err := m.Ensure(context.Background(), mustPub(t, testKey(43))); !errors.Is(err, ErrNoTransport) {
		t.Fatalf("err = %v, want ErrNoTransport", err)
	}
	if err := m.Rekey(context.Background(), proto.NodeKey{}); !errors.Is(err, ErrNoTransport) {
		t.Fatalf("Rekey err = %v, want ErrNoTransport", err)
	}
}

// dropLink 丢弃所有发送，用于验证握手超时/取消路径。
type dropLink struct{}

func (dropLink) Send(context.Context, proto.NodeKey, []byte) error { return nil }

func TestManagerEnsureHonorsContext(t *testing.T) {
	m := NewManagerWithTransport(NewHandshaker(testKey(47)), dropLink{}, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	if _, err := m.Ensure(ctx, mustPub(t, testKey(53))); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
}

func TestManagerRekeyRotatesKeyID(t *testing.T) {
	p := newManagerPair(t)
	ctx := context.Background()

	s, err := p.a.Ensure(ctx, p.keyB)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	oldKeyID := s.KeyID()

	if err := p.a.Rekey(ctx, p.keyB); err != nil {
		t.Fatalf("Rekey: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := p.a.Session(p.keyB); ok && cur.KeyID() != oldKeyID {
			// 旧 key_id 在宽限期内仍可解密。
			if old := p.a.sessionFor(p.keyB, oldKeyID); old == nil {
				t.Fatal("旧会话应保留在宽限期内")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("重密钥后 key_id 未更新")
}
