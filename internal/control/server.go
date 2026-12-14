package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// 协调器错误。
var (
	ErrMissingStore   = errors.New("control: store required")
	ErrUnknownNetwork = errors.New("control: unknown network")
	ErrPoolExhausted  = errors.New("control: address pool exhausted")
	ErrNodeRevoked    = errors.New("control: node revoked")
)

// relayTokenTTL 单独成变量，便于测试缩短有效期验证轮换。
var relayTokenTTL = relayTokenTTLDefault

const (
	// relayTokenTTLDefault 是中继令牌有效期（终稿 §1.4：15 分钟）。
	relayTokenTTLDefault = 15 * time.Minute
	// authNonceTTL 是 AUTH nonce 去重窗口。
	authNonceTTL = 10 * time.Minute
	// writeTimeout 是单帧写超时。
	writeTimeout = 5 * time.Second
)

type server struct {
	deps ServerDeps

	mu     sync.Mutex
	nets   map[uint32]*netState
	nonces map[[16]byte]time.Time
	http   *http.Server
	closed bool
}

// netState 是一个网络的在线状态（成员表与视图版本）。
// 说明：成员表当前只存在于进程内；多副本需要扩展 store 提供列举能力（T7.3）。
type netState struct {
	id      uint32
	version uint64
	members map[proto.NodeKey]*member
}

type member struct {
	key     proto.NodeKey
	machine proto.MachineKey
	addrs   []netip.Prefix
	eps     []proto.Endpoint
	region  uint32
	// relayAdvert 表示该节点声明可作对等中继。
	relayAdvert bool
	conns       map[*peerConn]struct{}
}

// peerConn 是一条控制通道连接。
type peerConn struct {
	ws      *websocket.Conn
	netID   uint32
	key     proto.NodeKey
	machine proto.MachineKey
	mu      sync.Mutex

	// baseline 是最近一次成功下发的视图，用于计算增量。
	baseline    netmap.Map
	hasBaseline bool
}

// NewServer 构造协调器。Store 必填，Policy 与 Signer 可为空。
func NewServer(deps ServerDeps) (Server, error) {
	if deps.Store == nil {
		return nil, ErrMissingStore
	}
	return &server{
		deps:   deps,
		nets:   make(map[uint32]*netState),
		nonces: make(map[[16]byte]time.Time),
	}, nil
}

// Serve 在给定监听上提供 WebSocket 控制通道。
func (s *server) Serve(ctx context.Context, ln net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handle)

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.http = srv
	s.mu.Unlock()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	go s.revocationSweep(ctx)
	go s.tokenRotation(ctx)

	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close 关闭监听与全部连接。
func (s *server) Close() error {
	s.mu.Lock()
	s.closed = true
	srv := s.http
	var conns []*peerConn
	for _, ns := range s.nets {
		for _, m := range ns.members {
			for pc := range m.conns {
				conns = append(conns, pc)
			}
		}
	}
	s.mu.Unlock()

	for _, pc := range conns {
		_ = pc.ws.Close(websocket.StatusGoingAway, "server closing")
	}
	if srv != nil {
		_ = srv.Close()
	}
	return nil
}

func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()
	ws.SetReadLimit(maxFrameLen + frameHeaderLen)

	ctx := r.Context()
	pc, dev, err := s.authenticate(ctx, ws)
	if err != nil {
		body, _ := encodeGeneral(GeneralAuthError, generalBody{Code: 1, Message: err.Error()})
		_ = pc.send(ctx, Frame{Type: FrameGeneral, Payload: body})
		_ = ws.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}
	defer s.detach(pc)

	if err := s.attach(ctx, pc, dev); err != nil {
		return
	}
	s.bumpAndBroadcast(pc.netID)

	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		f, err := decodeFrame(data)
		if err != nil {
			return
		}
		if err := s.handleFrame(ctx, pc, f); err != nil {
			return
		}
	}
}

// authenticate 完成 AUTH 校验并返回连接与设备记录。
// 返回的 peerConn 即便认证失败也可用于回写错误帧。
func (s *server) authenticate(ctx context.Context, ws *websocket.Conn) (*peerConn, store.Device, error) {
	pc := &peerConn{ws: ws}

	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	typ, data, err := ws.Read(readCtx)
	if err != nil {
		return pc, store.Device{}, err
	}
	if typ != websocket.MessageBinary {
		return pc, store.Device{}, ErrBadAuthPayload
	}
	f, err := decodeFrame(data)
	if err != nil {
		return pc, store.Device{}, err
	}
	if f.Type != FrameAuth {
		return pc, store.Device{}, ErrAuthRejected
	}

	req, err := decodeAuth(f.Payload)
	if err != nil {
		return pc, store.Device{}, err
	}
	if req.Version != AuthVersion {
		return pc, store.Device{}, ErrUnsupportedAuth
	}
	if err := checkSkew(req.Timestamp); err != nil {
		return pc, store.Device{}, err
	}
	if err := req.verify(); err != nil {
		return pc, store.Device{}, err
	}
	if s.nonceSeen(req.Nonce) {
		return pc, store.Device{}, ErrReplayedAuth
	}

	pc.key = req.Node
	pc.machine = req.Machine

	netRec, err := s.resolveNetwork(ctx, req)
	if err != nil {
		return pc, store.Device{}, err
	}
	pc.netID = netRec.ID

	if s.isRevoked(ctx, netRec.ID, req.Node) {
		return pc, store.Device{}, ErrNodeRevoked
	}

	dev, err := s.ensureDevice(ctx, netRec, req.Node, req.Machine)
	if err != nil {
		return pc, store.Device{}, err
	}

	// 令牌随认证结果下发，relay 侧可离线验签。
	if s.deps.Signer != nil {
		tok, signErr := s.deps.Signer.Sign(req.Node, netRec.ID, time.Now().Add(relayTokenTTL))
		if signErr != nil {
			return pc, store.Device{}, signErr
		}
		body, _ := json.Marshal(relayTokenBody{Token: tok, Expires: time.Now().Add(relayTokenTTL).Unix()})
		_ = pc.send(ctx, Frame{Type: FrameRelayToken, Payload: body})
	}

	return pc, dev, nil
}

// ensureDevice 查找或创建成员设备；新设备从网络地址池分配地址。
func (s *server) ensureDevice(ctx context.Context, netRec store.Network, key proto.NodeKey, machine proto.MachineKey) (store.Device, error) {
	// 先回填成员，保证重启后地址分配避开已持久化的地址。
	s.ensureNet(ctx, netRec.ID)

	dev, err := s.deps.Store.DeviceByKey(ctx, netRec.ID, key)
	if err == nil {
		dev.Online = true
		dev.MachineKey = machine
		if upsertErr := s.deps.Store.UpsertDevice(ctx, dev); upsertErr != nil {
			return store.Device{}, upsertErr
		}
		return dev, nil
	}

	dev = store.Device{NetID: netRec.ID, Key: key, MachineKey: machine, Online: true}

	if netRec.DHCPv4 != "" {
		addr, allocErr := s.allocate(netRec.ID, netRec.DHCPv4)
		if allocErr != nil {
			return store.Device{}, allocErr
		}
		dev.Addr4 = addr.String()
	}
	if netRec.DHCPv6 != "" {
		addr, allocErr := s.allocate(netRec.ID, netRec.DHCPv6)
		if allocErr != nil {
			return store.Device{}, allocErr
		}
		dev.Addr6 = addr.String()
	}
	if err := s.deps.Store.UpsertDevice(ctx, dev); err != nil {
		return store.Device{}, err
	}
	return dev, nil
}

// allocate 在给定前缀内挑选第一个未使用的地址（跳过网络地址与 v4 广播地址）。
func (s *server) allocate(netID uint32, cidr string) (netip.Addr, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: %v", ErrPoolExhausted, err)
	}
	prefix = prefix.Masked()

	used := make(map[netip.Addr]struct{})
	s.mu.Lock()
	if ns := s.nets[netID]; ns != nil {
		for _, m := range ns.members {
			for _, p := range m.addrs {
				used[p.Addr()] = struct{}{}
			}
		}
	}
	s.mu.Unlock()

	addr := prefix.Addr()
	for i := 0; i < 1<<16; i++ {
		addr = addr.Next()
		if !prefix.Contains(addr) {
			break
		}
		if isBroadcast(prefix, addr) {
			continue
		}
		if _, ok := used[addr]; ok {
			continue
		}
		return addr, nil
	}
	return netip.Addr{}, ErrPoolExhausted
}

// attach 把连接挂到成员表，并给该连接发一份当前视图。
func (s *server) attach(ctx context.Context, pc *peerConn, dev store.Device) error {
	addrs := addrsOf(dev)
	ns := s.ensureNet(ctx, pc.netID)

	s.mu.Lock()
	m := ns.members[pc.key]
	if m == nil {
		m = &member{key: pc.key, conns: make(map[*peerConn]struct{})}
		ns.members[pc.key] = m
	}
	m.addrs = addrs
	m.conns[pc] = struct{}{}
	m.machine = pc.machine
	ns.version++
	s.mu.Unlock()
	return nil
}

// detach 断开连接；成员仍有其他连接时保持在线。
func (s *server) detach(pc *peerConn) {
	s.mu.Lock()
	ns := s.nets[pc.netID]
	if ns != nil {
		if m := ns.members[pc.key]; m != nil {
			delete(m.conns, pc)
		}
		ns.version++
	}
	s.mu.Unlock()

	s.bumpAndBroadcast(pc.netID)
}

func (s *server) handleFrame(_ context.Context, pc *peerConn, f Frame) error {
	switch f.Type {
	case FrameUDP4Conn:
		var eps []proto.Endpoint
		if err := json.Unmarshal(f.Payload, &eps); err != nil {
			return err
		}
		if len(eps) > 32 {
			eps = eps[:32]
		}
		s.withMember(pc, func(m *member) { m.eps = eps })
		s.bumpAndBroadcast(pc.netID)

	case FrameGeneral:
		sub, body, err := decodeGeneral(f.Payload)
		if err != nil {
			return err
		}
		switch sub {
		case GeneralHomeRelay:
			region := body.Region
			s.withMember(pc, func(m *member) { m.region = region })
			s.bumpAndBroadcast(pc.netID)
		case GeneralPathReport:
			sink, ok := s.deps.Policy.(interface {
				SetPath(uint32, proto.NodeKey, PathStatus)
			})
			if ok {
				sink.SetPath(pc.netID, pc.key, PathStatus{
					Kind: body.Kind, RTTms: body.RTTms, Reason: body.Reason, At: time.Now().Unix(),
				})
			}
		case GeneralRelayAdvert:
			region := body.Region
			s.withMember(pc, func(m *member) {
				m.relayAdvert = true
				if region != 0 {
					m.region = region
				}
			})
			s.bumpAndBroadcast(pc.netID)
		}

	case FrameKey:
		return s.rotateNodeKey(pc, f.Payload)
	}
	return nil
}

// rotateNodeKey 校验机器密钥签名后把成员迁到新节点公钥。
func (s *server) rotateNodeKey(pc *peerConn, payload []byte) error {
	var rot keyRotation
	if err := json.Unmarshal(payload, &rot); err != nil {
		return err
	}
	if rot.Node == (proto.NodeKey{}) {
		return ErrAuthRejected
	}
	if err := checkSkew(rot.Timestamp); err != nil {
		return err
	}

	s.mu.Lock()
	ns := s.nets[pc.netID]
	var machine proto.MachineKey
	if ns != nil {
		if m := ns.members[pc.key]; m != nil {
			machine = m.machine
		}
	}
	s.mu.Unlock()
	if ns == nil {
		return ErrUnknownNetwork
	}
	if !ed25519.Verify(ed25519.PublicKey(machine[:]), rot.signedBytes(), rot.Signature) {
		return ErrInvalidSignature
	}

	s.mu.Lock()
	old := ns.members[pc.key]
	delete(ns.members, pc.key)
	rotated := &member{key: rot.Node, machine: machine, conns: make(map[*peerConn]struct{})}
	if old != nil {
		rotated.addrs = old.addrs
		rotated.eps = old.eps
		rotated.region = old.region
		for c := range old.conns {
			rotated.conns[c] = struct{}{}
		}
	}
	rotated.conns[pc] = struct{}{}
	ns.members[rot.Node] = rotated
	ns.version++
	s.mu.Unlock()

	pc.key = rot.Node
	s.bumpAndBroadcast(pc.netID)
	return nil
}

// netSnapshot 是一次广播所需的网络级视图。
// peers/regions/routes/filters 在所有成员视图之间**共享只读**，
// 因此"给 N 个成员各生成一份视图"从 O(N²) 降为 O(N)（只有 Self 是每成员独有的）。
type netSnapshot struct {
	version uint64
	peers   []proto.Peer
	regions []netmap.Region
	routes  []proto.SubnetRoute
	filters []proto.FilterRule
}

// viewFor 基于快照生成某个成员的视图；不复制 Peers/Regions/Routes（只读共享）。
func (snap *netSnapshot) viewFor(key proto.NodeKey, addrs []netip.Prefix, relayEnabled bool) netmap.Map {
	m := netmap.Map{Version: snap.version}
	m.Self = netmap.Self{
		Key:          key,
		Addrs:        append([]netip.Prefix(nil), addrs...),
		RelayEnabled: relayEnabled,
	}
	m.Peers = snap.peers
	m.Filters = snap.filters
	m.Regions = snap.regions
	m.Routes = snap.routes
	return m
}

// prefetch 出锁读取网络级数据（SQLite 只有一条连接，持锁查询会阻塞所有连接）。
func (s *server) prefetch(ctx context.Context, netID uint32) ([]netmap.Region, []store.Route) {
	var regions []netmap.Region
	if rows, err := s.deps.Store.RelayRegions(ctx); err == nil && len(rows) > 0 {
		for _, r := range rows {
			regions = append(regions, netmap.Region{ID: r.ID, Name: r.Name, Hosts: r.Hosts})
		}
	} else if len(s.deps.Relays) > 0 {
		regions = append(regions, s.deps.Relays...)
	}

	routes, err := s.deps.Store.Routes(ctx, netID)
	if err != nil {
		routes = nil
	}
	return regions, routes
}

// snapshotLocked 生成成员视图快照；调用方必须持有 s.mu。
// 只在锁内做纯内存计算（成员遍历 + 一次排序 + 路由解析），不做 I/O。
func (s *server) snapshotLocked(ns *netState, regions []netmap.Region, rawRoutes []store.Route) *netSnapshot {
	snap := &netSnapshot{version: ns.version, regions: regions}

	snap.peers = make([]proto.Peer, 0, len(ns.members))
	for key, mem := range ns.members {
		eps := append([]proto.Endpoint(nil), mem.eps...)
		if mem.relayAdvert && len(eps) > 0 {
			// 广告对等中继：以首个可达地址的 TLS/443 作为中继端点。
			eps = append(eps, proto.Endpoint{
				Family: eps[0].Family,
				Addr:   eps[0].Addr,
				Port:   443,
				Kind:   proto.EndpointRelay,
			})
		}
		snap.peers = append(snap.peers, proto.Peer{
			Key:         key,
			Addrs:       mem.addrs,
			Endpoints:   eps,
			RelayRegion: mem.region,
			Online:      len(mem.conns) > 0,
		})
	}
	sort.Slice(snap.peers, func(i, j int) bool {
		return bytes.Compare(snap.peers[i].Key[:], snap.peers[j].Key[:]) < 0
	})

	if s.deps.Policy != nil {
		snap.filters, _ = s.deps.Policy.Rules(ns.id)
	}

	// 子网路由：下一跳按虚拟 IP 映射回节点公钥（每次广播解析一次，而不是每成员一次）。
	if len(rawRoutes) > 0 {
		byAddr := make(map[netip.Addr]proto.NodeKey, len(ns.members))
		for key, mem := range ns.members {
			for _, p := range mem.addrs {
				byAddr[p.Addr()] = key
			}
		}
		snap.routes = make([]proto.SubnetRoute, 0, len(rawRoutes))
		for _, r := range rawRoutes {
			prefix, err := netip.ParsePrefix(r.Dst)
			if err != nil {
				continue
			}
			route := proto.SubnetRoute{Dst: prefix}
			if via, err := netip.ParseAddr(r.Via); err == nil {
				route.Next = byAddr[via]
			}
			snap.routes = append(snap.routes, route)
		}
	}
	return snap
}

// bumpAndBroadcast 递增版本并向该网络的所有连接推送视图：
// 锁内只做内存计算并记录"给谁发什么"，编码与写 socket 全部放到锁外。
func (s *server) bumpAndBroadcast(netID uint32) {
	ctx := context.Background()

	// 出锁预取：SQLite 单连接，持锁查询会把所有连接串行化。
	regions, rawRoutes := s.prefetch(ctx, netID)

	type delivery struct {
		pc     *peerConn
		update netmap.Update
	}

	s.mu.Lock()
	ns := s.nets[netID]
	if ns == nil {
		s.mu.Unlock()
		return
	}
	ns.version++
	snap := s.snapshotLocked(ns, regions, rawRoutes)

	var out []delivery
	for key, mem := range ns.members {
		next := snap.viewFor(key, mem.addrs, mem.region != 0)
		for pc := range mem.conns {
			u := netmap.Update{Full: true, Map: next}
			if pc.hasBaseline && pc.baseline.Version+1 == ns.version {
				// 第二个返回值表示"是否退回全量"，返回值本身总是可直接发送的更新。
				u, _ = deltaUpdate(pc.baseline, next)
			}
			pc.baseline, pc.hasBaseline = next, true
			out = append(out, delivery{pc: pc, update: u})
		}
	}
	s.mu.Unlock()

	for _, d := range out {
		body, err := encodeUpdate(d.update)
		if err != nil {
			continue
		}
		go func(pc *peerConn, raw []byte) {
			_ = pc.send(context.Background(), Frame{Type: FrameNetmap, Payload: raw})
		}(d.pc, body)
	}
}

func (s *server) withMember(pc *peerConn, fn func(*member)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns := s.nets[pc.netID]
	if ns == nil {
		return
	}
	if m := ns.members[pc.key]; m != nil {
		fn(m)
	}
}

func (s *server) nonceSeen(n [16]byte) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, at := range s.nonces {
		if now.Sub(at) > authNonceTTL {
			delete(s.nonces, k)
		}
	}
	if _, ok := s.nonces[n]; ok {
		return true
	}
	s.nonces[n] = now
	return false
}

// send 写一帧，串行化同一连接的并发写。
func (p *peerConn) send(ctx context.Context, f Frame) error {
	data, err := encodeFrame(f)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return p.ws.Write(wctx, websocket.MessageBinary, data)
}

func checkSkew(ts int64) error {
	d := time.Since(time.Unix(ts, 0))
	if d < 0 {
		d = -d
	}
	if d > AuthClockSkew {
		return ErrStaleAuth
	}
	return nil
}

// isBroadcast 判断 IPv4 前缀内的广播地址。
func isBroadcast(prefix netip.Prefix, addr netip.Addr) bool {
	if !addr.Is4() || prefix.Bits() > 30 {
		return false
	}
	b := addr.As4()
	p := prefix.Masked().Addr().As4()

	var out [4]byte
	for i := 0; i < 4; i++ {
		bits := prefix.Bits() - i*8
		switch {
		case bits >= 8:
			out[i] = p[i]
		case bits <= 0:
			out[i] = 0xff
		default:
			out[i] = p[i] | (0xff >> bits)
		}
	}
	return b == out
}
