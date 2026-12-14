package sdwanmobile

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	"sdwan/internal/agent"
	"sdwan/internal/control"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
)

// Protector 由 Android VpnService 实现：把 Go 创建的 socket 从 VPN 路由中排除。
// 未设置时回退到普通 UDP 监听（iOS 由 NE 自身语义保证不回环）。
type Protector interface {
	Protect(fd int) bool
}

// Logger 把桥接层日志回传宿主（logcat / os_log）。
type Logger interface {
	Log(msg string)
}

// StatusListener 在状态变化时收到 JSON（见 Status）。
type StatusListener interface {
	OnStatus(json string)
}

// PacketFlow 由 iOS NEPacketTunnelProvider 实现：readPackets/writePackets 的同步封装。
// ReadPacket 应在扩展停止时返回错误以解除阻塞。
type PacketFlow interface {
	ReadPacket() ([]byte, error)
	WritePacket(pkt []byte) error
}

const (
	stateStopped    = "stopped"
	stateConnecting = "connecting"
	stateConnected  = "connected"
	stateError      = "error"

	// prepareTimeout 是一次 Prepare（取首个 netmap）的上限。
	prepareTimeout = 25 * time.Second
)

var (
	bridgeMu   sync.Mutex
	cur        *session
	protector  Protector
	logger     Logger
	statusSink StatusListener
)

// session 是一次运行中的引擎实例。
type session struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	state  string
	errMsg string
	ag     agent.Agent
	tun    platform.TunDevice
	info   NetInfo

	lastStatus string
}

func (s *session) setState(state, errMsg string) {
	s.mu.Lock()
	s.state = state
	s.errMsg = errMsg
	s.mu.Unlock()
}

// SetProtector 注册 socket 保护回调（Android 必须在 Start 前调用）。
func SetProtector(p Protector) {
	bridgeMu.Lock()
	protector = p
	bridgeMu.Unlock()
}

// SetLogger 注册日志回调。
func SetLogger(l Logger) {
	bridgeMu.Lock()
	logger = l
	bridgeMu.Unlock()
}

// SetStatusListener 注册状态回调；注册后立即回放最近一次状态。
func SetStatusListener(l StatusListener) {
	bridgeMu.Lock()
	statusSink = l
	curSession := cur
	bridgeMu.Unlock()
	if l == nil {
		return
	}
	if curSession != nil {
		l.OnStatus(curSession.statusJSON())
	}
}

func logf(format string, args ...any) {
	bridgeMu.Lock()
	l := logger
	bridgeMu.Unlock()
	if l != nil {
		l.Log(fmt.Sprintf(format, args...))
	}
}

// Prepare 用控制面客户端取一次 netmap，返回配置 VPN 接口所需的地址/路由/DNS。
// 节点密钥不变时控制面按 NodeKey 复用已分配地址，因此 Prepare 与 Start 的地址一致。
func Prepare(cfgJSON string) (string, error) {
	var cfg Config
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := cfg.validate(); err != nil {
		return "", err
	}

	machine, _, nodePub, err := cfg.keys()
	if err != nil {
		return "", err
	}

	client, err := control.NewClientWithSigner(control.ClientConfig{
		URL:        cfg.ControlURL,
		Network:    cfg.Network,
		MachineKey: proto.MachineKey(machine.Public().(ed25519.PublicKey)),
		NodeKey:    nodePub,
	}, machine)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), prepareTimeout)
	defer cancel()
	go func() { _ = client.Run(ctx) }()
	defer func() { _ = client.Close() }()

	select {
	case m, ok := <-client.Netmap():
		if !ok {
			return "", fmt.Errorf("sdwanmobile: 控制面连接已关闭")
		}
		info := netInfoFromMap(m)
		logf("prepare: netmap v%d peers=%d addrs=%v", info.Version, len(info.Peers), info.SelfAddrs)
		b, err := json.Marshal(info)
		if err != nil {
			return "", err
		}
		return string(b), nil
	case <-ctx.Done():
		return "", fmt.Errorf("sdwanmobile: 获取 netmap 超时: %w", ctx.Err())
	}
}

// Start 打开引擎（Android：cfg.TunFD 必须是 VpnService.detachFd() 的结果）。
func Start(cfgJSON string) error {
	var cfg Config
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.TunFD <= 0 {
		return ErrNoTun
	}
	dev := newFdTun(cfg.TunFD, cfg.TunName, cfg.MTU)
	return start(cfg, tunProvider{dev: dev}, dev)
}

// StartPacketFlow 打开引擎（iOS：packetFlow 由 NEPacketTunnelProvider 提供）。
func StartPacketFlow(cfgJSON string, flow PacketFlow) error {
	if flow == nil {
		return ErrNoTun
	}
	var cfg Config
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	name := cfg.TunName
	if name == "" {
		name = "utun"
	}
	dev := &flowTun{flow: flow, mtu: cfg.MTU, name: name}
	return start(cfg, flowProvider{dev: dev}, dev)
}

func start(cfg Config, tun platform.TunProvider, dev platform.TunDevice) error {
	bridgeMu.Lock()
	if cur != nil {
		bridgeMu.Unlock()
		return ErrAlreadyRun
	}
	p := protector
	bridgeMu.Unlock()

	machine, nodePriv, nodePub, err := cfg.keys()
	if err != nil {
		return err
	}

	client, err := control.NewClientWithSigner(control.ClientConfig{
		URL:        cfg.ControlURL,
		Network:    cfg.Network,
		MachineKey: proto.MachineKey(machine.Public().(ed25519.PublicKey)),
		NodeKey:    nodePub,
	}, machine)
	if err != nil {
		return err
	}

	routes := &mobileRoutes{}
	bridgeMu.Lock()
	log := logger
	bridgeMu.Unlock()
	if log != nil {
		routes.setLog(log.Log)
	}

	ctx, cancel := context.WithCancel(context.Background())
	a, err := agent.New(agent.Config{
		Name:    ifaceName(dev, cfg),
		MTU:     cfg.MTU,
		Listen:  cfg.Listen,
		NodeKey: nodePriv,
	}, agent.Deps{
		Tun:     tun,
		Routes:  routes,
		DNS:     mobileDNS{},
		Control: client,
		ListenUDP: func(addr *net.UDPAddr) (*net.UDPConn, error) {
			if p == nil {
				return net.ListenUDP("udp", addr)
			}
			return protectedListenUDP(p, addr)
		},
	})
	if err != nil {
		cancel()
		_ = client.Close()
		return err
	}

	s := &session{
		cancel: cancel,
		done:   make(chan struct{}),
		state:  stateConnecting,
		ag:     a,
		tun:    dev,
	}
	bridgeMu.Lock()
	cur = s
	bridgeMu.Unlock()

	go func() {
		defer close(s.done)
		err := a.Run(ctx)
		s.setState(stateStopped, "")
		if err != nil && ctx.Err() == nil {
			s.setState(stateError, err.Error())
			logf("engine stopped: %v", err)
		}
		_ = a.Close()
		bridgeMu.Lock()
		if cur == s {
			cur = nil
		}
		bridgeMu.Unlock()
		s.publish(true)
	}()

	go s.poll()
	s.publish(true)
	logf("engine started: tun=%s mtu=%d listen=%s", ifaceName(dev, cfg), cfg.MTU, cfg.Listen)
	return nil
}

// poll 每秒刷新一次状态，用于 UI 的连接状态页。
func (s *session) poll() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.publish(false)
		}
	}
}

func (s *session) statusJSON() string {
	s.mu.Lock()
	state := s.state
	errMsg := s.errMsg
	s.mu.Unlock()

	st := runtimeStatus{State: state, Error: errMsg}
	if s.ag != nil {
		ag := s.ag.Status()
		st.NetmapVersion = ag.NetmapVersion
		st.Peers = ag.Peers
		st.ActivePaths = ag.ActivePaths
		if state == stateConnecting && ag.NetmapVersion > 0 {
			st.State = stateConnected
			s.setState(stateConnected, "")
		}
	}
	s.mu.Lock()
	st.SelfAddrs = append(st.SelfAddrs, s.info.SelfAddrs...)
	s.mu.Unlock()
	return statusJSON(st)
}

// publish 把状态推给宿主；未变化时不重复回调。
func (s *session) publish(force bool) {
	body := s.statusJSON()
	s.mu.Lock()
	if !force && body == s.lastStatus {
		s.mu.Unlock()
		return
	}
	s.lastStatus = body
	s.mu.Unlock()

	bridgeMu.Lock()
	l := statusSink
	bridgeMu.Unlock()
	if l != nil {
		l.OnStatus(body)
	}
}

// Status 返回当前状态 JSON（未运行时是 stopped）。
func Status() string {
	bridgeMu.Lock()
	s := cur
	bridgeMu.Unlock()
	if s == nil {
		return statusJSON(runtimeStatus{State: stateStopped})
	}
	return s.statusJSON()
}

// Stop 停止引擎并释放 TUN；可重复调用。
func Stop() error {
	bridgeMu.Lock()
	s := cur
	bridgeMu.Unlock()
	if s == nil {
		return nil
	}

	s.setState(stateStopped, "")
	s.cancel()
	if s.ag != nil {
		_ = s.ag.Close()
	}
	_ = s.tun.Close()

	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		logf("engine stop timeout")
	}

	bridgeMu.Lock()
	if cur == s {
		cur = nil
	}
	bridgeMu.Unlock()
	s.publish(true)
	return nil
}

// protectedListenUDP 在 bind 前调用 VpnService.protect(fd)，防止控制/relay/探测流量回环进隧道。
func protectedListenUDP(p Protector, addr *net.UDPAddr) (*net.UDPConn, error) {
	var protectErr error
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			cerr := c.Control(func(fd uintptr) {
				if !p.Protect(int(fd)) {
					protectErr = fmt.Errorf("sdwanmobile: VpnService.protect(%d) 失败", fd)
				}
			})
			if cerr != nil {
				return cerr
			}
			return protectErr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp", addr.String())
	if err != nil {
		return nil, err
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("sdwanmobile: 监听返回 %T，期望 *net.UDPConn", pc)
	}
	return conn, nil
}

// ifaceName 返回 TUN 接口名（TunDevice 接口本身不含 Name）。
func ifaceName(dev platform.TunDevice, cfg Config) string {
	if named, ok := dev.(interface{ Name() string }); ok && named.Name() != "" {
		return named.Name()
	}
	if cfg.TunName != "" {
		return cfg.TunName
	}
	return "tun0"
}
