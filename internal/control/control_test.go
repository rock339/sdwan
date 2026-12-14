package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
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
	mu           sync.Mutex
	networks     map[uint32]store.Network
	devices      map[proto.NodeKey]store.Device
	revoked      map[proto.NodeKey]bool
	routes       []store.Route
	relayRegions []store.RelayRegion
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		networks: map[uint32]store.Network{
			1: {ID: 1, Name: "net1", DHCPv4: "10.0.0.0/24", DHCPv6: "fd00::/64"},
		},
		devices: make(map[proto.NodeKey]store.Device),
		revoked: make(map[proto.NodeKey]bool),
	}
}

func (f *fakeStore) Network(_ context.Context, id uint32) (store.Network, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.networks[id]
	if !ok {
		return store.Network{}, errors.New("network not found")
	}
	return n, nil
}

func (f *fakeStore) NetworkByName(_ context.Context, name string) (store.Network, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.networks {
		if n.Name == name {
			return n, nil
		}
	}
	return store.Network{}, errors.New("network not found")
}

func (f *fakeStore) UpsertNetwork(_ context.Context, n store.Network) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks[n.ID] = n
	return nil
}

func (f *fakeStore) DeviceByKey(_ context.Context, _ uint32, key proto.NodeKey) (store.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.devices[key]
	if !ok {
		return store.Device{}, errors.New("device not found")
	}
	return d, nil
}

func (f *fakeStore) Devices(_ context.Context, _ uint32) ([]store.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.Device, 0, len(f.devices))
	for _, d := range f.devices {
		out = append(out, d)
	}
	return out, nil
}

func (f *fakeStore) UpsertDevice(_ context.Context, d store.Device) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devices[d.Key] = d
	return nil
}

func (f *fakeStore) RelayRegions(context.Context) ([]store.RelayRegion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.RelayRegion(nil), f.relayRegions...), nil
}

func (f *fakeStore) UpsertRelayRegion(_ context.Context, r store.RelayRegion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.relayRegions {
		if f.relayRegions[i].ID == r.ID {
			f.relayRegions[i] = r
			return nil
		}
	}
	f.relayRegions = append(f.relayRegions, r)
	return nil
}

func (f *fakeStore) Routes(_ context.Context, _ uint32) ([]store.Route, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Route(nil), f.routes...), nil
}

func (f *fakeStore) Revoke(_ context.Context, _ uint32, key proto.NodeKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.devices[key]; !ok {
		return errors.New("device not found")
	}
	f.revoked[key] = true
	return nil
}

func (f *fakeStore) Revoked(_ context.Context, _ uint32) ([]proto.NodeKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]proto.NodeKey, 0, len(f.revoked))
	for k := range f.revoked {
		out = append(out, k)
	}
	return out, nil
}

func (f *fakeStore) Close() error { return nil }

type testEnv struct {
	url      string
	verifier token.Verifier
	store    *fakeStore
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
	srv, err := NewServer(ServerDeps{
		Store:  fs,
		Signer: token.NewSigner(priv),
		Relays: []netmap.Region{{ID: 1, Name: "home", Hosts: []string{"127.0.0.1:8443"}}},
	})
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
		store:    fs,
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
	c, node, _ := e.newClientFull(t, seed, "1")
	return c, node
}

// newClientFull 额外返回机器私钥与网络名，便于构造原始 AUTH 帧。
func (e *testEnv) newClientFull(t *testing.T, seed byte, network string) (*client, proto.NodeKey, ed25519.PrivateKey) {
	t.Helper()

	machinePub, machinePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, nodePub := nodeKeypair(t, seed)

	c, err := NewClientWithSigner(ClientConfig{
		URL:        e.url,
		Network:    network,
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
	return impl, nodePub, machinePriv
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
	if _, err := NewClientWithSigner(ClientConfig{URL: "ws://x", Network: ""}, priv); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("空网络名 err = %v", err)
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

func TestNetworkByName(t *testing.T) {
	e := newTestEnv(t)
	c, node, _ := e.newClientFull(t, 81, "net1")

	m := waitNetmap(t, c, 3*time.Second, nil)
	if m.Self.Key != node {
		t.Fatalf("Self.Key 不匹配")
	}
	if len(m.Self.Addrs) == 0 || m.Self.Addrs[0].String() != "10.0.0.1/32" {
		t.Fatalf("按名解析后未分配地址: %+v", m.Self.Addrs)
	}
}

func TestUnknownNetworkRejected(t *testing.T) {
	e := newTestEnv(t)
	c, _, _ := e.newClientFull(t, 83, "missing-net")

	select {
	case m := <-c.Netmap():
		t.Fatalf("未知网络不应下发视图: %+v", m)
	case <-time.After(400 * time.Millisecond):
	}
}

func TestRegistrySeededFromStore(t *testing.T) {
	e := newTestEnv(t)
	_, ghost := nodeKeypair(t, 71)
	if err := e.store.UpsertDevice(context.Background(), store.Device{
		NetID: 1, Key: ghost, Addr4: "10.0.0.99",
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}

	c, node := e.newClient(t, 73)
	m := waitNetmap(t, c, 3*time.Second, func(m netmap.Map) bool {
		_, ok := peerOf(m, ghost)
		return ok
	})

	p, _ := peerOf(m, ghost)
	if p.Online {
		t.Fatal("未连接的预置成员应为离线")
	}
	if len(p.Addrs) != 1 || p.Addrs[0].String() != "10.0.0.99/32" {
		t.Fatalf("预置成员地址 = %+v", p.Addrs)
	}
	// 新成员不得复用已持久化的地址。
	if m.Self.Addrs[0].String() == "10.0.0.99/32" || m.Self.Key != node {
		t.Fatalf("地址分配冲突: %+v", m.Self)
	}
}

func TestRevocationRemovesPeer(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	c1, _ := e.newClient(t, 91)
	waitNetmap(t, c1, 3*time.Second, nil)

	c2, node2 := e.newClient(t, 93)
	waitNetmap(t, c2, 3*time.Second, nil)
	waitNetmap(t, c1, 3*time.Second, func(m netmap.Map) bool {
		_, ok := peerOf(m, node2)
		return ok
	})

	if err := e.store.Revoke(ctx, 1, node2); err != nil {
		t.Fatalf("Revoke: %v", err)
	}

	// 吊销应在数秒内经 netmap 增量删除生效。
	waitNetmap(t, c1, 4*time.Second, func(m netmap.Map) bool {
		_, ok := peerOf(m, node2)
		return !ok
	})
}

func TestRevokedNodeCannotReauth(t *testing.T) {
	e := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	c, node, machinePriv := e.newClientFull(t, 95, "1")
	waitNetmap(t, c, 3*time.Second, nil)

	if err := e.store.Revoke(context.Background(), 1, node); err != nil {
		t.Fatalf("Revoke: %v", err)
	}

	// 用相同身份新建连接：认证必须被拒（令牌停发）。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, _, err := websocket.Dial(ctx, e.url, nil)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		req := newAuthRequest(1, "1", machinePriv, node, 0)
		raw, err := encodeFrame(Frame{Type: FrameAuth, Payload: encodeAuth(req)})
		if err != nil {
			t.Fatalf("encodeFrame: %v", err)
		}
		if err := conn.Write(ctx, websocket.MessageBinary, raw); err != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "")
			continue
		}
		_, data, err := conn.Read(ctx)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if err != nil {
			continue
		}
		f, err := decodeFrame(data)
		if err != nil {
			t.Fatalf("decodeFrame: %v", err)
		}
		if f.Type == FrameGeneral {
			sub, _, err := decodeGeneral(f.Payload)
			if err == nil && sub == GeneralAuthError {
				return // 认证被拒，符合预期
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("被吊销节点仍能认证")
}

func TestNetmapIncludesRelayRegions(t *testing.T) {
	e := newTestEnv(t)
	c, _ := e.newClient(t, 121)

	m := waitNetmap(t, c, 3*time.Second, func(m netmap.Map) bool { return len(m.Regions) == 1 })
	if m.Regions[0].Hosts[0] != "127.0.0.1:8443" {
		t.Fatalf("relay hosts = %v", m.Regions[0].Hosts)
	}
}

func TestPeerRelayAdvertisedInNetmap(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	c1, _ := e.newClient(t, 123)
	waitNetmap(t, c1, 3*time.Second, nil)

	c2, node2 := e.newClient(t, 125)
	waitNetmap(t, c2, 3*time.Second, nil)

	if err := c2.ReportEndpoints(ctx, []proto.Endpoint{{
		Family: proto.FamilyV4,
		Addr:   netip.MustParseAddr("203.0.113.7"),
		Port:   41641,
		Kind:   proto.EndpointSTUN,
	}}); err != nil {
		t.Fatalf("ReportEndpoints: %v", err)
	}
	if err := c2.AdvertiseRelay(ctx, 1); err != nil {
		t.Fatalf("AdvertiseRelay: %v", err)
	}

	m := waitNetmap(t, c1, 4*time.Second, func(m netmap.Map) bool {
		p, ok := peerOf(m, node2)
		if !ok {
			return false
		}
		for _, ep := range p.Endpoints {
			if ep.Kind == proto.EndpointRelay {
				return true
			}
		}
		return false
	})
	p, _ := peerOf(m, node2)
	if p.RelayRegion != 1 {
		t.Fatalf("RelayRegion = %d", p.RelayRegion)
	}
}

func TestRelayTokenRotation(t *testing.T) {
	old := relayTokenTTL
	relayTokenTTL = 200 * time.Millisecond
	t.Cleanup(func() { relayTokenTTL = old })

	e := newTestEnv(t)
	c, _ := e.newClient(t, 127)
	waitNetmap(t, c, 3*time.Second, nil)

	first := c.Token()
	if len(first) == 0 {
		t.Fatal("未收到初始令牌")
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if tok := c.Token(); len(tok) > 0 && !bytes.Equal(tok, first) {
			return // 已轮换
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("令牌未轮换")
}

func TestNetmapIncludesSubnetRoutes(t *testing.T) {
	e := newTestEnv(t)
	e.store.mu.Lock()
	e.store.routes = []store.Route{{NetID: 1, Dst: "192.168.9.0/24", Priority: 10}}
	e.store.mu.Unlock()

	c, _ := e.newClient(t, 131)
	m := waitNetmap(t, c, 3*time.Second, func(m netmap.Map) bool { return len(m.Routes) == 1 })
	if m.Routes[0].Dst.String() != "192.168.9.0/24" {
		t.Fatalf("子网路由 = %+v", m.Routes)
	}
}

func TestPersistedRelayRegionsPreferred(t *testing.T) {
	e := newTestEnv(t)
	e.store.mu.Lock()
	e.store.relayRegions = []store.RelayRegion{{ID: 9, Name: "db", Hosts: []string{"relay.db:443"}}}
	e.store.mu.Unlock()

	c, _ := e.newClient(t, 141)
	m := waitNetmap(t, c, 3*time.Second, func(m netmap.Map) bool {
		return len(m.Regions) == 1 && m.Regions[0].ID == 9
	})
	if m.Regions[0].Hosts[0] != "relay.db:443" {
		t.Fatalf("应使用持久化区域表: %+v", m.Regions[0])
	}
}

func TestDeltaUpdate(t *testing.T) {
	base := netmap.Map{
		Version: 3,
		Self:    netmap.Self{Key: deltaKey(1)},
		Peers:   []proto.Peer{{Key: deltaKey(2), Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}}},
	}

	next := base
	next.Version = 4
	next.Peers = []proto.Peer{
		{Key: deltaKey(2), Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")}},
		{Key: deltaKey(3), Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.3/32")}},
	}
	u, full := deltaUpdate(base, next)
	if full || u.Full || u.Base != 3 || u.Map.Version != 4 {
		t.Fatalf("应产出增量: full=%v u=%+v", full, u)
	}
	if len(u.Map.Peers) != 1 || u.Map.Peers[0].Key != deltaKey(3) || len(u.Removed) != 0 {
		t.Fatalf("增量内容错误: %+v", u)
	}

	// 删除成员 → Removed。
	shrunk := base
	shrunk.Version = 4
	shrunk.Peers = nil
	u, full = deltaUpdate(base, shrunk)
	if full || len(u.Removed) != 1 || u.Removed[0] != deltaKey(2) {
		t.Fatalf("删除应进入 Removed: %+v", u)
	}

	// 块级变化 → 全量。
	blocks := base
	blocks.Version = 4
	blocks.Regions = []netmap.Region{{ID: 1}}
	if _, full = deltaUpdate(base, blocks); !full {
		t.Fatal("区域变化应退回全量")
	}
}

func deltaKey(b byte) proto.NodeKey {
	var k proto.NodeKey
	k[0] = b
	return k
}

func TestAdminRelayRegions(t *testing.T) {
	fs := newFakeStore()
	srv := httptest.NewServer(NewAdminHandler(fs, NewPolicyStore(), "", ""))
	defer srv.Close()

	body := strings.NewReader(`{"id":5,"name":"cn","hosts":["a:443","b:443"]}`)
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/relay-regions", body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}

	getResp, err := http.Get(srv.URL + "/relay-regions")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = getResp.Body.Close() }()
	var regions []store.RelayRegion
	if err := json.NewDecoder(getResp.Body).Decode(&regions); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(regions) != 1 || regions[0].ID != 5 || len(regions[0].Hosts) != 2 {
		t.Fatalf("regions = %+v", regions)
	}
}

func TestAdminACLAndDNS(t *testing.T) {
	fs := newFakeStore()
	policy := NewPolicyStore()
	srv := httptest.NewServer(NewAdminHandler(fs, policy, "", ""))
	defer srv.Close()

	put := func(path, body string) int {
		req, err := http.NewRequest(http.MethodPut, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT %s: %v", path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := put("/acl", `{"netId":1,"rules":[{"Src":"10.0.0.0/24","Dst":"10.0.1.0/24","Proto":6,"Ports":[{"Lo":80,"Hi":80}]}]}`); code != http.StatusNoContent {
		t.Fatalf("PUT /acl status = %d", code)
	}
	rules, version := policy.Rules(1)
	if len(rules) != 1 || version != 1 || rules[0].Proto != 6 {
		t.Fatalf("rules = %+v version=%d", rules, version)
	}

	if code := put("/dns", `{"netId":1,"records":[{"Name":"nas.sdwan","Addrs":["10.0.0.2"]}]}`); code != http.StatusNoContent {
		t.Fatalf("PUT /dns status = %d", code)
	}
	records := policy.DNSRecords(1)
	if len(records) != 1 || records[0].Name != "nas.sdwan" {
		t.Fatalf("records = %+v", records)
	}
}

func TestAdminDevices(t *testing.T) {
	fs := newFakeStore()
	if err := fs.UpsertDevice(context.Background(), store.Device{
		NetID: 1, Key: deltaKey(9), Addr4: "10.0.0.9", Online: true,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	srv := httptest.NewServer(NewAdminHandler(fs, NewPolicyStore(), "", ""))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/devices?net=1")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out []struct {
		Key    string   `json:"key"`
		Addrs  []string `json:"addrs"`
		Online bool     `json:"online"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 1 || !out[0].Online || len(out[0].Addrs) != 1 || out[0].Addrs[0] != "10.0.0.9" {
		t.Fatalf("devices = %+v", out)
	}
}

func TestAdminTokenAuth(t *testing.T) {
	fs := newFakeStore()
	srv := httptest.NewServer(NewAdminHandler(fs, NewPolicyStore(), "", "s3cret"))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/devices")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌 status = %d", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/devices", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	authed, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authed GET: %v", err)
	}
	_ = authed.Body.Close()
	if authed.StatusCode != http.StatusOK {
		t.Fatalf("带令牌 status = %d", authed.StatusCode)
	}
}

func TestAdminDevicesPathStatus(t *testing.T) {
	fs := newFakeStore()
	policy := NewPolicyStore()
	key := deltaKey(7)
	if err := fs.UpsertDevice(context.Background(), store.Device{NetID: 1, Key: key, Addr4: "10.0.0.7", Online: true}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	policy.SetPath(1, key, PathStatus{Kind: 2, RTTms: 42, Reason: "home region unavailable"})

	srv := httptest.NewServer(NewAdminHandler(fs, policy, "", ""))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/devices?net=1")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var out []struct {
		PathKind   uint8  `json:"pathKind"`
		PathRTTms  uint32 `json:"pathRttMs"`
		PathReason string `json:"pathReason"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 1 || out[0].PathKind != 2 || out[0].PathRTTms != 42 || out[0].PathReason == "" {
		t.Fatalf("path = %+v", out)
	}
}

func TestAdminMetrics(t *testing.T) {
	fs := newFakeStore()
	if err := fs.UpsertDevice(context.Background(), store.Device{NetID: 1, Key: deltaKey(3), Addr4: "10.0.0.3", Online: true}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	policy := NewPolicyStore()
	policy.SetACL(1, []proto.FilterRule{{Src: netip.MustParsePrefix("10.0.0.0/24")}})
	policy.SetPath(1, deltaKey(3), PathStatus{Kind: 1, RTTms: 9})

	srv := httptest.NewServer(NewAdminHandler(fs, policy, "", ""))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := make([]byte, 4096)
	n, _ := resp.Body.Read(body)
	text := string(body[:n])
	for _, want := range []string{"sdwan_devices_total 1", "sdwan_devices_online 1", "sdwan_acl_rules 1", "sdwan_paths_kind_1 1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("缺少 %q:\n%s", want, text)
		}
	}
}
