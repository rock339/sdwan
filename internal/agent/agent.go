// Package agent 是唯一装配层：把平台、隧道、路径、控制、ACL、DNS、中继接起来。
// 本包不得被任何其他包导入。
package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"sdwan/internal/acl"
	"sdwan/internal/control"
	"sdwan/internal/dns"
	"sdwan/internal/path"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
	"sdwan/internal/relay"
	"sdwan/internal/tunnel"
)

// agent 错误。
var (
	ErrInvalidConfig = errors.New("agent: invalid config")
	ErrMissingTun    = errors.New("agent: tun provider required")
	ErrNoPeer        = errors.New("agent: 需要静态 peer 或 control 客户端")
	ErrNotReady      = errors.New("agent: tun device not open")
)

// Config 是 agent 运行时配置。
// Peer 为静态单 peer 模式；Deps.Control 非空时改用 netmap 下发的对端。
type Config struct {
	Name string
	MTU  int

	// Listen 是本端 UDP 监听地址（如 "0.0.0.0:41641"）。
	Listen string
	// NodeKey 是节点私钥（X25519）。
	NodeKey proto.NodeKey
	// Addrs 是 TUN 接口地址。
	Addrs []netip.Prefix
	// Peer 是静态单 peer 直连目标（可空）。
	Peer *PeerConfig
	// Relay 是区域中继接入参数（Addr 为空时由 netmap Regions 解析）。
	Relay *RelayConfig
	// DNSHostsFile 非空时把 netmap 的虚拟域名写成 hosts 片段（供 systemd-resolved/dnsmasq）。
	DNSHostsFile string
	// MetricsListen 非空时在该地址暴露 /metrics。
	MetricsListen string
}

// PeerConfig 描述单 peer 直连的对端。
type PeerConfig struct {
	Key  proto.NodeKey
	Addr netip.AddrPort
}

// RelayConfig 是区域中继接入参数。
type RelayConfig struct {
	Addr   string
	Token  []byte
	Region uint32
}

// Deps 是全接口依赖，便于单测替换与 OpenWrt 裁剪。
type Deps struct {
	Tun      platform.TunProvider
	Routes   platform.RouteManager
	Addr     platform.AddrManager
	DNS      platform.DNSManager
	Keys     platform.KeyStore
	Control  control.Client
	Tunnel   tunnel.Manager
	Paths    path.Manager
	ACL      acl.Engine
	Resolver dns.Resolver
	Relay    relay.Client
	// ListenUDP 可选：替换默认的 net.ListenUDP。
	// 移动端用它在 bind 前调用 VpnService.protect，避免隧道流量回环；为空时行为不变。
	ListenUDP func(*net.UDPAddr) (*net.UDPConn, error)
}

// Status 是 agent 的对外状态。
type Status struct {
	NetmapVersion uint64
	Peers         int
	ActivePaths   int
}

// Agent 是节点守护进程的生命周期接口。
type Agent interface {
	Run(ctx context.Context) error
	Status() Status
	Close() error
}

// peerRoute 是一个对端的路由信息（虚拟 IP → 端点）。
type peerRoute struct {
	peer      proto.Peer
	endpoints []netip.AddrPort
}

type agentImpl struct {
	cfg  Config
	deps Deps
	mtu  int

	conn  *net.UDPConn
	tr    *path.UDPTransport
	probe *Prober
	tnl   tunnel.Manager
	paths path.Manager

	ctl      control.Client
	tokenSrc control.TokenSource

	aclEng acl.Engine
	aclOn  atomic.Bool
	answer dns.Resolver

	addrMgr    platform.AddrManager
	routes     platform.RouteManager
	iface      string
	lastAddrs  []netip.Prefix
	lastRoutes []platform.Route

	// 区域选择状态（防抖与观测）。
	curRegion    uint32
	lastRegionAt time.Time
	regionReason string

	mu    sync.RWMutex
	tun   platform.TunDevice
	peers map[proto.NodeKey]*peerRoute
	byIP  map[netip.Addr]proto.NodeKey
	// epIndex 是"源地址 → 对端"的反查表（O(1)），随 netmap 重建；
	// learned 记录本次 netmap 周期内反学到的地址条数，防止被伪造源地址灌爆。
	epIndex map[netip.AddrPort]proto.NodeKey
	learned int
	// reasons 是每个对端最近一次切换原因，供路径上报使用。
	reasons map[proto.NodeKey]string
	pools   map[relayKey]*relayPool
	// version 记录最近一次 netmap 版本，供 Status 使用。
	version uint64

	closed bool
	once   sync.Once
}

// New 组装 agent：打开 UDP socket、构造探测/隧道/路径组件。
// TUN 设备在 Run 中打开（需要 ctx）。
func New(cfg Config, deps Deps) (Agent, error) {
	if cfg.Listen == "" {
		return nil, fmt.Errorf("%w: listen 为空", ErrInvalidConfig)
	}
	if cfg.NodeKey == (proto.NodeKey{}) {
		return nil, fmt.Errorf("%w: 节点私钥为空", ErrInvalidConfig)
	}
	if cfg.Peer == nil && deps.Control == nil {
		return nil, ErrNoPeer
	}
	if cfg.Peer != nil {
		if cfg.Peer.Key == (proto.NodeKey{}) {
			return nil, ErrNoPeer
		}
		if !cfg.Peer.Addr.IsValid() || cfg.Peer.Addr.Port() == 0 {
			return nil, fmt.Errorf("%w: 对端地址非法", ErrInvalidConfig)
		}
	}
	if deps.Tun == nil {
		return nil, ErrMissingTun
	}
	if cfg.MTU <= 0 {
		cfg.MTU = platform.OptimumMTU
	}

	listenAddr, err := net.ResolveUDPAddr("udp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	listenUDP := deps.ListenUDP
	if listenUDP == nil {
		listenUDP = func(addr *net.UDPAddr) (*net.UDPConn, error) {
			return net.ListenUDP("udp", addr)
		}
	}
	conn, err := listenUDP(listenAddr)
	if err != nil {
		return nil, err
	}

	tr := path.NewUDPTransport(conn)

	probe, err := NewProber(conn, cfg.NodeKey)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	a := &agentImpl{
		cfg:     cfg,
		deps:    deps,
		mtu:     cfg.MTU,
		conn:    conn,
		tr:      tr,
		probe:   probe,
		tnl:     deps.Tunnel,
		paths:   deps.Paths,
		ctl:     deps.Control,
		peers:   make(map[proto.NodeKey]*peerRoute),
		byIP:    make(map[netip.Addr]proto.NodeKey),
		epIndex: make(map[netip.AddrPort]proto.NodeKey),
		reasons: make(map[proto.NodeKey]string),
		pools:   make(map[relayKey]*relayPool),
	}
	if deps.Routes != nil {
		a.routes = deps.Routes
	}
	// 地址热更新：优先用显式注入的实现，其次兼容"路由管理器同时实现 AddrManager"的老接法。
	if deps.Addr != nil {
		a.addrMgr = deps.Addr
	} else if am, ok := deps.Routes.(platform.AddrManager); ok {
		a.addrMgr = am
	}
	if ts, ok := deps.Control.(control.TokenSource); ok {
		a.tokenSrc = ts
	}
	if cfg.Peer != nil {
		tr.SetEndpoint(cfg.Peer.Key, cfg.Peer.Addr)

		region := uint32(0)
		if cfg.Relay != nil {
			region = cfg.Relay.Region
		}
		family := proto.FamilyV4
		if cfg.Peer.Addr.Addr().Is6() {
			family = proto.FamilyV6
		}
		a.upsertPeer(proto.Peer{
			Key:         cfg.Peer.Key,
			RelayRegion: region,
			Online:      true,
			Endpoints: []proto.Endpoint{{
				Family: family,
				Addr:   cfg.Peer.Addr.Addr(),
				Port:   cfg.Peer.Addr.Port(),
				Kind:   proto.EndpointHost,
			}},
		})
	}
	if deps.ACL != nil {
		a.aclEng = deps.ACL
		a.aclOn.Store(true)
	} else {
		a.aclEng = acl.NewEngine()
	}
	if deps.Resolver != nil {
		a.answer = deps.Resolver
	}
	if a.tnl == nil {
		a.tnl = tunnel.NewManagerWithTransport(tunnel.NewHandshaker(cfg.NodeKey), a.switchTransport(), a.deliver)
	}
	if a.paths == nil {
		a.paths = path.NewManager(probe, path.NewSelector(), tr)
	}
	return a, nil
}

// Run 打开 TUN 并启动收发包循环，直到 ctx 取消或出现致命错误。
func (a *agentImpl) Run(ctx context.Context) error {
	tun, err := a.deps.Tun.Open(ctx, platform.TunConfig{Name: a.cfg.Name, MTU: a.mtu, Addrs: a.cfg.Addrs})
	if err != nil {
		return err
	}

	a.mu.Lock()
	a.tun = tun
	if named, ok := tun.(interface{ Name() string }); ok {
		a.iface = named.Name()
	}
	if a.iface == "" {
		a.iface = a.cfg.Name
	}
	a.mu.Unlock()

	defer func() { _ = a.Close() }()

	a.mu.RLock()
	peers := make([]proto.Peer, 0, len(a.peers))
	for _, route := range a.peers {
		peers = append(peers, route.peer)
	}
	a.mu.RUnlock()
	for _, p := range peers {
		if err := a.paths.UpdatePeer(ctx, p); err != nil {
			return err
		}
	}

	errCh := make(chan error, 4)
	var wg sync.WaitGroup

	start := func(fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx); err != nil {
				select {
				case errCh <- err:
				default:
				}
			}
		}()
	}

	start(a.tunLoop)
	start(a.udpLoop)
	start(a.paths.Run)
	start(a.pathEvents)
	if a.cfg.MetricsListen != "" {
		start(a.serveMetrics)
	}
	if a.ctl != nil {
		start(a.controlLoop)
		start(a.pathReporter)
	} else {
		a.startConfiguredRelay(ctx)
	}

	var runErr error
	select {
	case <-ctx.Done():
		runErr = ctx.Err()
	case runErr = <-errCh:
	}

	_ = a.Close()
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return runErr
}

// Status 返回当前状态。
func (a *agentImpl) Status() Status {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st := Status{Peers: len(a.peers), NetmapVersion: a.version}
	for key := range a.peers {
		if _, ok := a.paths.Active(key); ok {
			st.ActivePaths++
		}
	}
	return st
}

// Close 关闭 socket、TUN、中继连接与会话，可重复调用。
func (a *agentImpl) Close() error {
	a.once.Do(func() {
		a.mu.Lock()
		a.closed = true
		tun := a.tun
		links := make([]*relayLink, 0, len(a.pools))
		for _, pool := range a.pools {
			for _, link := range pool.links {
				links = append(links, link)
			}
		}
		a.pools = make(map[relayKey]*relayPool)
		a.mu.Unlock()

		if tun != nil {
			_ = tun.Close()
		}
		for _, link := range links {
			_ = link.client.Close()
		}
		_ = a.probe.Close()
		_ = a.tnl.Close()
		_ = a.conn.Close()
	})
	return nil
}
