package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"testing"
	"time"

	"sdwan/internal/control"
	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// fakeControl 是 control.Client 的测试替身：可手动推送 netmap 与令牌。
type fakeControl struct {
	ch chan netmap.Map

	mu    sync.Mutex
	token []byte
}

func newFakeControl() *fakeControl {
	return &fakeControl{ch: make(chan netmap.Map, 4)}
}

func (f *fakeControl) Run(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakeControl) Netmap() <-chan netmap.Map { return f.ch }

func (f *fakeControl) ReportEndpoints(context.Context, []proto.Endpoint) error { return nil }
func (f *fakeControl) ReportHomeRelay(context.Context, uint32) error           { return nil }
func (f *fakeControl) RotateNodeKey(context.Context, proto.NodeKey) error      { return nil }
func (f *fakeControl) Close() error                                            { return nil }

func (f *fakeControl) Token() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.token...)
}

func (f *fakeControl) push(m netmap.Map) { f.ch <- m }

var _ control.Client = (*fakeControl)(nil)
var _ control.TokenSource = (*fakeControl)(nil)

// ipv4Packet 构造一个最小 IPv4/UDP 包，目的地址用于验证虚拟 IP 路由。
func ipv4Packet(t *testing.T, src, dst string, payload []byte) []byte {
	t.Helper()
	pkt := make([]byte, 20+len(payload))
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 64
	pkt[9] = 17
	copy(pkt[12:16], netip.MustParseAddr(src).AsSlice())
	copy(pkt[16:20], netip.MustParseAddr(dst).AsSlice())
	copy(pkt[20:], payload)
	return pkt
}

// TestNetmapDrivesPeerRouting 验证 agent 从 netmap 取对端，并按内层目的虚拟 IP 路由。
func TestNetmapDrivesPeerRouting(t *testing.T) {
	privA, pubA := keypairFor(t, 161)
	privB, pubB := keypairFor(t, 171)

	tunA, tunB := newFakeTun(1240), newFakeTun(1240)

	bAgent, err := New(Config{
		Name:    "netmapb0",
		Listen:  "127.0.0.1:0",
		NodeKey: privB,
		Peer:    &PeerConfig{Key: pubA, Addr: netip.MustParseAddrPort("127.0.0.1:9")},
	}, Deps{Tun: fakeTunProvider{dev: tunB}})
	if err != nil {
		t.Fatalf("New(B): %v", err)
	}
	b := bAgent.(*agentImpl)

	ctl := newFakeControl()
	aAgent, err := New(Config{
		Name:    "netmapa0",
		Listen:  "127.0.0.1:0",
		NodeKey: privA,
	}, Deps{Tun: fakeTunProvider{dev: tunA}, Control: ctl})
	if err != nil {
		t.Fatalf("New(A): %v", err)
	}
	a := aAgent.(*agentImpl)
	b.SetPeerAddr(a.LocalAddr())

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

	bAddr := b.LocalAddr()
	ctl.push(netmap.Map{
		Version: 1,
		Self:    netmap.Self{Key: pubA, Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")}},
		Peers: []proto.Peer{{
			Key:    pubB,
			Addrs:  []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
			Online: true,
			Endpoints: []proto.Endpoint{{
				Family: proto.FamilyV4,
				Addr:   bAddr.Addr(),
				Port:   bAddr.Port(),
				Kind:   proto.EndpointHost,
			}},
		}},
	})

	// 等 netmap 应用到对端表。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.Status().Peers == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := a.Status().Peers; got != 1 {
		t.Fatalf("对端数 = %d, want 1", got)
	}

	pkt := ipv4Packet(t, "10.0.0.1", "10.0.0.2", []byte("netmap-payload"))
	sendTun(t, tunA, pkt)
	if got := recvTun(t, tunB); !bytes.Equal(got, pkt) {
		t.Fatalf("B 收到的包不一致: %d 字节", len(got))
	}
}

func TestUnroutablePacketDropped(t *testing.T) {
	privA, _ := keypairFor(t, 181)
	tunA := newFakeTun(1240)

	ctl := newFakeControl()
	aAgent, err := New(Config{Listen: "127.0.0.1:0", NodeKey: privA}, Deps{Tun: fakeTunProvider{dev: tunA}, Control: ctl})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := aAgent.(*agentImpl)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = a.Run(ctx) }()
	t.Cleanup(func() { _ = a.Close() })

	// 未知目的地址：包应被丢弃，不 panic、不阻塞。
	pkt := ipv4Packet(t, "10.0.0.1", "10.9.9.9", []byte("x"))
	select {
	case tunA.in <- pkt:
	case <-time.After(time.Second):
		t.Fatal("写入 TUN 超时")
	}
	time.Sleep(50 * time.Millisecond)
	if got := a.Status().Peers; got != 0 {
		t.Fatalf("对端数 = %d, want 0", got)
	}
}
