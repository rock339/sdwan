package control

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/curve25519"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
	"sdwan/internal/store"
	"sdwan/internal/token"
)

// fakeStore 是 Store 的测试替身：只按节点公钥存设备，忽略多网络隔离。
type fakeStore struct {
	networks map[uint32]store.Network
	devices  map[proto.NodeKey]store.Device
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		networks: map[uint32]store.Network{
			1: {ID: 1, Name: "net1", DHCPv4: "10.0.0.0/24", DHCPv6: "fd00::/64"},
		},
		devices: make(map[proto.NodeKey]store.Device),
	}
}

func (f *fakeStore) Network(_ context.Context, id uint32) (store.Network, error) {
	n, ok := f.networks[id]
	if !ok {
		return store.Network{}, errors.New("network not found")
	}
	return n, nil
}

func (f *fakeStore) DeviceByKey(_ context.Context, _ uint32, key proto.NodeKey) (store.Device, error) {
	d, ok := f.devices[key]
	if !ok {
		return store.Device{}, errors.New("device not found")
	}
	return d, nil
}

func (f *fakeStore) UpsertDevice(_ context.Context, d store.Device) error {
	f.devices[d.Key] = d
	return nil
}

func (f *fakeStore) Routes(context.Context, uint32) ([]store.Route, error) { return nil, nil }

func (f *fakeStore) Close() error { return nil }

type testEnv struct {
	url      string
	verifier token.Verifier
	ctx      context.Context
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	fs := newFakeStore()
	srv, err := NewServer(ServerDeps{Store: fs, Signer: token.NewSigner(priv)})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(ctx, ln) }()

	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		_ = ln.Close()
	})

	return &testEnv{
		url:      "ws://" + ln.Addr().String(),
		verifier: token.NewVerifier(pub),
		ctx:      ctx,
	}
}

func nodeKeypair(t *testing.T, seed byte) (priv, pub proto.NodeKey) {
	t.Helper()
	for i := range priv {
		priv[i] = seed + byte(i)
	}
	raw, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		t.Fatalf("derive pub: %v", err)
	}
	copy(pub[:], raw)
	return priv, pub
}

// newClient 启动一个已认证的客户端，返回其具体类型以便断言内部状态。
func (e *testEnv) newClient(t *testing.T, seed byte) (*client, proto.NodeKey) {
	t.Helper()

	machinePub, machinePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, nodePub := nodeKeypair(t, seed)

	c, err := NewClientWithSigner(ClientConfig{
		URL:        e.url,
		Network:    "1",
		MachineKey: proto.MachineKey(machinePub),
		NodeKey:    nodePub,
	}, machinePriv)
	if err != nil {
		t.Fatalf("NewClientWithSigner: %v", err)
	}

	impl := c.(*client)
	ctx, cancel := context.WithCancel(e.ctx)
	go func() { _ = impl.Run(ctx) }()
	t.Cleanup(func() {
		_ = impl.Close()
		cancel()
	})
	return impl, nodePub
}

func waitNetmap(t *testing.T, c *client, timeout time.Duration, cond func(netmap.Map) bool) netmap.Map {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m := <-c.Netmap():
			if cond == nil || cond(m) {
				return m
			}
		case <-deadline:
			t.Fatal("等待 netmap 超时")
		}
	}
}

func peerOf(m netmap.Map, key proto.NodeKey) (proto.Peer, bool) {
	for _, p := range m.Peers {
		if p.Key == key {
			return p, true
		}
	}
	return proto.Peer{}, false
}

func TestClientReceivesNetmap(t *testing.T) {
	e := newTestEnv(t)
	c, node := e.newClient(t, 11)

	m := waitNetmap(t, c, 3*time.Second, nil)
	if m.Self.Key != node {
		t.Fatalf("Self.Key = %x, want %x", m.Self.Key[0], node[0])
	}
	if len(m.Self.Addrs) == 0 {
		t.Fatal("Self.Addrs 为空，地址池未分配")
	}
	if m.Self.Addrs[0].String() != "10.0.0.1/32" {
		t.Fatalf("Self.Addrs[0] = %s", m.Self.Addrs[0])
	}
	if m.Version == 0 {
		t.Fatal("版本不应为 0")
	}
}

func TestRelayTokenIssued(t *testing.T) {
	e := newTestEnv(t)
	c, node := e.newClient(t, 13)
	waitNetmap(t, c, 3*time.Second, nil)

	c.mu.Lock()
	tok := append([]byte(nil), c.token...)
	c.mu.Unlock()

	if len(tok) == 0 {
		t.Fatal("未收到中继令牌")
	}
	got, netID, err := e.verifier.Verify(tok, time.Now())
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got != node || netID != 1 {
		t.Fatalf("令牌内容 = %x/%d", got[0], netID)
	}
}

func TestPeersSeeEachOther(t *testing.T) {
	e := newTestEnv(t)
	c1, node1 := e.newClient(t, 21)
	waitNetmap(t, c1, 3*time.Second, nil)

	c2, node2 := e.newClient(t, 23)
	waitNetmap(t, c2, 3*time.Second, func(m netmap.Map) bool {
		_, ok := peerOf(m, node1)
		return ok
	})

	m := waitNetmap(t, c1, 3*time.Second, func(m netmap.Map) bool {
		_, ok := peerOf(m, node2)
		return ok
	})
	p, _ := peerOf(m, node2)
	if !p.Online {
		t.Fatal("新节点应显示为在线")
	}
	if len(p.Addrs) == 0 {
		t.Fatal("对端地址为空")
	}
}

func TestReportEndpoints(t *testing.T) {
	e := newTestEnv(t)
	c1, node1 := e.newClient(t, 31)
	waitNetmap(t, c1, 3*time.Second, nil)

	c2, _ := e.newClient(t, 33)
	waitNetmap(t, c2, 3*time.Second, nil)

	eps := []proto.Endpoint{{
		Family: proto.FamilyV4,
		Addr:   netip.MustParseAddr("203.0.113.9"),
		Port:   41641,
		Kind:   proto.EndpointSTUN,
	}}
	if err := c1.ReportEndpoints(context.Background(), eps); err != nil {
		t.Fatalf("ReportEndpoints: %v", err)
	}

	m := waitNetmap(t, c2, 3*time.Second, func(m netmap.Map) bool {
		p, ok := peerOf(m, node1)
		return ok && len(p.Endpoints) == 1
	})
	p, _ := peerOf(m, node1)
	if p.Endpoints[0].Port != 41641 {
		t.Fatalf("端口 = %d", p.Endpoints[0].Port)
	}
}

func TestRotateNodeKey(t *testing.T) {
	e := newTestEnv(t)
	c, oldNode := e.newClient(t, 41)
	waitNetmap(t, c, 3*time.Second, nil)

	_, newNode := nodeKeypair(t, 43)
	if err := c.RotateNodeKey(context.Background(), newNode); err != nil {
		t.Fatalf("RotateNodeKey: %v", err)
	}

	m := waitNetmap(t, c, 3*time.Second, func(m netmap.Map) bool {
		return m.Self.Key == newNode
	})
	if m.Self.Key != newNode {
		t.Fatalf("Self.Key 未更新")
	}
	if _, ok := peerOf(m, oldNode); ok {
		t.Fatal("旧节点公钥不应再出现在成员表")
	}
}

func TestNewClientRequiresSigner(t *testing.T) {
	if _, err := NewClient(ClientConfig{URL: "ws://127.0.0.1:1", Network: "1"}); !errors.Is(err, ErrMissingMachineKey) {
		t.Fatalf("err = %v, want ErrMissingMachineKey", err)
	}
}

func TestNewClientRejectsBadConfig(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := NewClientWithSigner(ClientConfig{URL: "", Network: "1"}, priv); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("空 URL err = %v", err)
	}
	if _, err := NewClientWithSigner(ClientConfig{URL: "ws://x", Network: "net1"}, priv); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("非数字网络 err = %v", err)
	}
}

func TestServerRejectsBadSignature(t *testing.T) {
	e := newTestEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, e.url, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// 用 A 的公钥冒充身份，却用 B 的私钥签名。
	machinePub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, nodePub := nodeKeypair(t, 51)

	req := authRequest{
		Version:   AuthVersion,
		NetID:     1,
		Timestamp: time.Now().Unix(),
		Node:      nodePub,
	}
	copy(req.Machine[:], machinePub)
	if _, err := rand.Read(req.Nonce[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	req.Signature = ed25519.Sign(otherPriv, req.signedBytes())

	raw, err := encodeFrame(Frame{Type: FrameAuth, Payload: encodeAuth(req)})
	if err != nil {
		t.Fatalf("encodeFrame: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("Write: %v", err)
	}

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	f, err := decodeFrame(data)
	if err != nil {
		t.Fatalf("decodeFrame: %v", err)
	}
	if f.Type != FrameGeneral {
		t.Fatalf("frame = %v, want GENERAL", f.Type)
	}
	sub, _, err := decodeGeneral(f.Payload)
	if err != nil {
		t.Fatalf("decodeGeneral: %v", err)
	}
	if sub != GeneralAuthError {
		t.Fatalf("subtype = %d, want GeneralAuthError", sub)
	}
}

func TestServerRejectsReplayedNonce(t *testing.T) {
	e := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	machinePub, machinePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, nodePub := nodeKeypair(t, 53)

	req := authRequest{Version: AuthVersion, NetID: 1, Timestamp: time.Now().Unix(), Node: nodePub}
	copy(req.Machine[:], machinePub)
	if _, err := rand.Read(req.Nonce[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	req.sign(machinePriv)
	raw, err := encodeFrame(Frame{Type: FrameAuth, Payload: encodeAuth(req)})
	if err != nil {
		t.Fatalf("encodeFrame: %v", err)
	}

	// 第一次认证成功：能读到 NETMAP 或 RELAY_TOKEN。
	first, _, err := websocket.Dial(ctx, e.url, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = first.Close(websocket.StatusNormalClosure, "") }()
	if err := first.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, _, err := first.Read(ctx); err != nil {
		t.Fatalf("首次认证读帧失败: %v", err)
	}

	// 重放同一 nonce：必须被拒。
	second, _, err := websocket.Dial(ctx, e.url, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = second.Close(websocket.StatusNormalClosure, "") }()
	if err := second.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatalf("Write: %v", err)
	}
	_, data, err := second.Read(ctx)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	f, err := decodeFrame(data)
	if err != nil {
		t.Fatalf("decodeFrame: %v", err)
	}
	sub, _, err := decodeGeneral(f.Payload)
	if err != nil || f.Type != FrameGeneral || sub != GeneralAuthError {
		t.Fatalf("重放应返回通用错误帧，得到 type=%v err=%v", f.Type, err)
	}
}
