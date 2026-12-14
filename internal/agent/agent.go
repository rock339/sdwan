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
	ErrNoPeer        = errors.New("agent: single peer direct mode requires a peer")
	ErrNotReady      = errors.New("agent: tun device not open")
)

// Config 是 agent 运行时配置。
// Listen/NodeKey/Peer/Addrs 为最小可运行直连链路所必需（新增字段，兼容原有用法）。
type Config struct {
	Name string
	MTU  int

	// Listen 是本端 UDP 监听地址（如 "0.0.0.0:41641"）。
	Listen string
	// NodeKey 是节点私钥（X25519）。
	NodeKey proto.NodeKey
	// Addrs 是 TUN 接口地址。
	Addrs []netip.Prefix
	// Peer 是单 peer 直连目标。
	Peer *PeerConfig
	// Relay 是可选区域中继；配置后参与选路并作为直连失败时的兜底通道。
	Relay *RelayConfig
}

// RelayConfig 是区域中继接入参数。
type RelayConfig struct {
	Addr   string
	Token  []byte
	Region uint32
}

// PeerConfig 描述单 peer 直连的对端。
type PeerConfig struct {
	Key  proto.NodeKey
	Addr netip.AddrPort
}

// Deps 是全接口依赖，便于单测替换与 OpenWrt 裁剪。
type Deps struct {
	Tun      platform.TunProvider
	Routes   platform.RouteManager
	DNS      platform.DNSManager
	Keys     platform.KeyStore
	Control  control.Client
	Tunnel   tunnel.Manager
	Paths    path.Manager
	ACL      acl.Engine
	Resolver dns.Resolver
	Relay    relay.Client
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

type agentImpl struct {
	cfg  Config
	deps Deps
	mtu  int

	conn    *net.UDPConn
	tr      *path.UDPTransport
	probe   *Prober
	tunnel  tunnel.Manager
	paths   path.Manager
	relay   relay.Client
	relayHR relay.HomeReporter
	relayUp atomic.Bool

	mu     sync.RWMutex
	tun    platform.TunDevice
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
	if cfg.Peer == nil || cfg.Peer.Key == (proto.NodeKey{}) {
		return nil, ErrNoPeer
	}
	if !cfg.Peer.Addr.IsValid() || cfg.Peer.Addr.Port() == 0 {
		return nil, fmt.Errorf("%w: 对端地址非法", ErrInvalidConfig)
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
	conn, err := net.ListenUDP("udp", listenAddr)
	if err != nil {
		return nil, err
	}

	tr := path.NewUDPTransport(conn)
	tr.SetEndpoint(cfg.Peer.Key, cfg.Peer.Addr)

	probe, err := NewProber(conn, cfg.NodeKey)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	a := &agentImpl{
		cfg:    cfg,
		deps:   deps,
		mtu:    cfg.MTU,
		conn:   conn,
		tr:     tr,
		probe:  probe,
		tunnel: deps.Tunnel,
		paths:  deps.Paths,
	}
	if cfg.Relay != nil {
		rc, err := relay.NewClient(relay.ClientConfig{Addr: cfg.Relay.Addr, Token: cfg.Relay.Token})
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		a.relay = rc
		a.relayHR, _ = rc.(relay.HomeReporter)
	}
	if a.tunnel == nil {
		a.tunnel = tunnel.NewManagerWithTransport(tunnel.NewHandshaker(cfg.NodeKey), a.switchTransport(), a.deliver)
	}
	if a.paths == nil {
		a.paths = path.NewManager(probe, path.NewSelector(), tr)
	}
	return a, nil
}

// SetPeerAddr 更新对端 UDP 地址（NAT 映射变化或测试互通时使用）。
func (a *agentImpl) SetPeerAddr(addr netip.AddrPort) {
	a.mu.Lock()
	a.cfg.Peer.Addr = addr
	a.mu.Unlock()
	a.tr.SetEndpoint(a.cfg.Peer.Key, addr)
}

// LocalAddr 返回本端 UDP 实际监听地址（Listen 为 :0 时用于互通）。
func (a *agentImpl) LocalAddr() netip.AddrPort {
	return a.conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// Run 打开 TUN 并启动收发包循环，直到 ctx 取消或出现致命错误。
func (a *agentImpl) Run(ctx context.Context) error {
	tun, err := a.deps.Tun.Open(ctx, platform.TunConfig{Name: a.cfg.Name, MTU: a.mtu, Addrs: a.cfg.Addrs})
	if err != nil {
		return err
	}

	a.mu.Lock()
	a.tun = tun
	a.mu.Unlock()

	defer func() { _ = a.Close() }()

	if err := a.paths.UpdatePeer(ctx, a.peerInfo()); err != nil {
		return err
	}

	errCh := make(chan error, 3)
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
	if a.relay != nil {
		start(a.relayLoop)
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
	st := Status{Peers: 1}
	if _, ok := a.paths.Active(a.cfg.Peer.Key); ok {
		st.ActivePaths = 1
	}
	return st
}

// Close 关闭 socket、TUN 与会话，可重复调用。
func (a *agentImpl) Close() error {
	a.once.Do(func() {
		a.mu.Lock()
		a.closed = true
		tun := a.tun
		a.mu.Unlock()

		if tun != nil {
			_ = tun.Close()
		}
		_ = a.probe.Close()
		_ = a.tunnel.Close()
		_ = a.conn.Close()
	})
	return nil
}
