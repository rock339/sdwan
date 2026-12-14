package agent

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/platform"
	"sdwan/internal/proto"
)

// fakeTun 是内存 TUN：in 模拟"内层网络发来的包"，out 记录 agent 写出的包。
type fakeTun struct {
	in     chan []byte
	out    chan []byte
	closed chan struct{}
	once   sync.Once
	mtu    int
}

func newFakeTun(mtu int) *fakeTun {
	return &fakeTun{
		in:     make(chan []byte),
		out:    make(chan []byte, 1),
		closed: make(chan struct{}),
		mtu:    mtu,
	}
}

func (f *fakeTun) ReadPacket(ctx context.Context, buf []byte) (int, error) {
	select {
	case pkt := <-f.in:
		return copy(buf, pkt), nil
	case <-f.closed:
		return 0, io.EOF
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (f *fakeTun) WritePacket(_ context.Context, pkt []byte) error {
	select {
	case f.out <- append([]byte(nil), pkt...):
		return nil
	case <-f.closed:
		return io.EOF
	}
}

func (f *fakeTun) MTU() int { return f.mtu }

func (f *fakeTun) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

type fakeTunProvider struct{ dev platform.TunDevice }

func (p fakeTunProvider) Open(context.Context, platform.TunConfig) (platform.TunDevice, error) {
	return p.dev, nil
}

// sinkTun 只计数不收包，用于吞吐基准，避免测试侧成为瓶颈。
type sinkTun struct {
	mtu    int
	count  atomic.Int64
	closed chan struct{}
	once   sync.Once
}

func newSinkTun(mtu int) *sinkTun {
	return &sinkTun{mtu: mtu, closed: make(chan struct{})}
}

func (s *sinkTun) ReadPacket(ctx context.Context, _ []byte) (int, error) {
	select {
	case <-s.closed:
		return 0, io.EOF
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (s *sinkTun) WritePacket(_ context.Context, _ []byte) error {
	s.count.Add(1)
	return nil
}

func (s *sinkTun) MTU() int { return s.mtu }

func (s *sinkTun) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

// feedTun 允许测试主动注入内层包。
type feedTun struct {
	mtu    int
	ch     chan []byte
	closed chan struct{}
	once   sync.Once
}

func newFeedTun(mtu int) *feedTun {
	return &feedTun{mtu: mtu, ch: make(chan []byte), closed: make(chan struct{})}
}

func (f *feedTun) feed(pkt []byte) {
	select {
	case f.ch <- pkt:
	case <-time.After(10 * time.Second):
	}
}

func (f *feedTun) ReadPacket(ctx context.Context, buf []byte) (int, error) {
	select {
	case pkt := <-f.ch:
		return copy(buf, pkt), nil
	case <-f.closed:
		return 0, io.EOF
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (f *feedTun) WritePacket(_ context.Context, _ []byte) error { return nil }

func (f *feedTun) MTU() int { return f.mtu }

func (f *feedTun) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func keypairFor(tb testing.TB, seed byte) (priv, pub proto.NodeKey) {
	tb.Helper()
	for i := range priv {
		priv[i] = seed + byte(i)
	}
	raw, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		tb.Fatalf("derive pub: %v", err)
	}
	copy(pub[:], raw)
	return priv, pub
}

// startPair 启动一对互指的 agent（单 peer 直连）。
func startPair(tb testing.TB, tunA, tunB platform.TunDevice) (a, b *agentImpl) {
	tb.Helper()

	privA, pubA := keypairFor(tb, 201)
	privB, pubB := keypairFor(tb, 203)

	bAgent, err := New(Config{
		Name:    "sdwanb0",
		Listen:  "127.0.0.1:0",
		NodeKey: privB,
		Peer:    &PeerConfig{Key: pubA, Addr: netip.MustParseAddrPort("127.0.0.1:9")},
	}, Deps{Tun: fakeTunProvider{dev: tunB}})
	if err != nil {
		tb.Fatalf("New(B): %v", err)
	}
	b = bAgent.(*agentImpl)

	aAgent, err := New(Config{
		Name:    "sdwana0",
		Listen:  "127.0.0.1:0",
		NodeKey: privA,
		Peer:    &PeerConfig{Key: pubB, Addr: b.LocalAddr()},
	}, Deps{Tun: fakeTunProvider{dev: tunA}})
	if err != nil {
		tb.Fatalf("New(A): %v", err)
	}
	a = aAgent.(*agentImpl)
	b.SetPeerAddr(a.LocalAddr())

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = a.Run(ctx) }()
	go func() { _ = b.Run(ctx) }()

	tb.Cleanup(func() {
		cancel()
		_ = a.Close()
		_ = b.Close()
	})
	return a, b
}

func TestDirectLinkBidirectional(t *testing.T) {
	tunA, tunB := newFakeTun(1240), newFakeTun(1240)
	startPair(t, tunA, tunB)

	for _, size := range []int{64, 1200} {
		ab := bytes.Repeat([]byte{0xab}, size)
		sendTun(t, tunA, ab)
		if got := recvTun(t, tunB); !bytes.Equal(got, ab) {
			t.Fatalf("B 收到 %d 字节，内容不一致", len(got))
		}

		ba := bytes.Repeat([]byte{0xcd}, size)
		sendTun(t, tunB, ba)
		if got := recvTun(t, tunA); !bytes.Equal(got, ba) {
			t.Fatalf("A 收到 %d 字节，内容不一致", len(got))
		}
	}
}

func TestDirectLinkStatus(t *testing.T) {
	tunA, tunB := newFakeTun(1240), newFakeTun(1240)
	a, _ := startPair(t, tunA, tunB)

	sendTun(t, tunA, []byte("ping"))
	recvTun(t, tunB)

	if got := a.Status().Peers; got != 1 {
		t.Fatalf("Peers = %d", got)
	}

	// 选路层需要 3 次成功探测才会把直连标记为 ACTIVE。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.Status().ActivePaths == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("直连路径未被激活")
}

func TestNewRejectsBadConfig(t *testing.T) {
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Fatal("空配置应报错")
	}
	if _, err := New(Config{Listen: "bad address", NodeKey: proto.NodeKey{1},
		Peer: &PeerConfig{Key: proto.NodeKey{2}, Addr: netip.MustParseAddrPort("127.0.0.1:1")}}, Deps{}); err == nil {
		t.Fatal("非法监听地址应报错")
	}
	if _, err := New(Config{Listen: "127.0.0.1:0", NodeKey: proto.NodeKey{1}}, Deps{}); err != ErrNoPeer {
		t.Fatalf("缺少 peer err = %v", err)
	}
}

func sendTun(t *testing.T, tun *fakeTun, pkt []byte) {
	t.Helper()
	select {
	case tun.in <- pkt:
	case <-time.After(5 * time.Second):
		t.Fatal("写入 TUN 超时")
	}
}

func recvTun(t *testing.T, tun *fakeTun) []byte {
	t.Helper()
	select {
	case got := <-tun.out:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("等待对端 TUN 收包超时")
		return nil
	}
}

// BenchmarkDirectPipeline 测单 peer 直连端到端吞吐：
// TUN → 加密 → loopback UDP → 解密 → 对端 TUN。
func BenchmarkDirectPipeline(b *testing.B) {
	const pktSize = 1200

	feed := newFeedTun(1240)
	sink := newSinkTun(1240)

	privA, pubA := keypairFor(b, 211)
	privB, pubB := keypairFor(b, 213)

	bAgent, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privB,
		Peer: &PeerConfig{Key: pubA, Addr: netip.MustParseAddrPort("127.0.0.1:9")}},
		Deps{Tun: fakeTunProvider{dev: sink}})
	if err != nil {
		b.Fatalf("New(B): %v", err)
	}
	bImpl := bAgent.(*agentImpl)

	aAgent, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privA,
		Peer: &PeerConfig{Key: pubB, Addr: bImpl.LocalAddr()}},
		Deps{Tun: fakeTunProvider{dev: feed}})
	if err != nil {
		b.Fatalf("New(A): %v", err)
	}
	a := aAgent.(*agentImpl)
	bImpl.SetPeerAddr(a.LocalAddr())
	a.tuneSocket(b)
	bImpl.tuneSocket(b)

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = a.Run(ctx) }()
	go func() { _ = bImpl.Run(ctx) }()
	b.Cleanup(func() {
		cancel()
		_ = a.Close()
		_ = bImpl.Close()
	})

	payload := make([]byte, pktSize)

	// 预热：等握手完成并确认链路可用。
	feed.feed(payload)
	waitCount(b, &sink.count, 1, 5*time.Second)
	sink.count.Store(0)

	// 控制"在途包"数量：避免发送快于接收导致内核 UDP 缓冲丢包，
	// 同时保持管道饱和（窗口内始终有多包在飞）。
	const window = 128
	sent := 0
	b.SetBytes(pktSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for sent-int(sink.count.Load()) >= window {
			runtime.Gosched()
		}
		feed.feed(payload)
		sent++
	}
	waitCount(b, &sink.count, int64(b.N), 60*time.Second)
	b.StopTimer()
}

// tuneSocket 扩大 UDP 缓冲，减少基准中的内核丢包。
func (a *agentImpl) tuneSocket(tb testing.TB) {
	tb.Helper()
	if err := a.conn.SetReadBuffer(4 << 20); err != nil {
		tb.Logf("SetReadBuffer: %v", err)
	}
	if err := a.conn.SetWriteBuffer(4 << 20); err != nil {
		tb.Logf("SetWriteBuffer: %v", err)
	}
}

func waitCount(tb testing.TB, c *atomic.Int64, want int64, timeout time.Duration) {
	tb.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.Load() >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	tb.Fatalf("等待收包超时: got %d, want %d", c.Load(), want)
}
