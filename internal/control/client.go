package control

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// 客户端错误。
var (
	ErrMissingMachineKey = errors.New("control: machine private key required")
	ErrInvalidConfig     = errors.New("control: invalid client config")
	ErrNotConnected      = errors.New("control: not connected")
)

const (
	// 重连退避：1s 起，指数到上限。
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
	// dialTimeout 是单次建连超时。
	dialTimeout = 10 * time.Second
)

// client 是 agent 侧的控制通道客户端。
//
// 生命周期：Run 内循环"建连 → AUTH → 收帧"，任何错误都按退避重连；
// 重连时 AUTH 携带当前 netmap 版本，服务端据此决定是否重发全量。
type client struct {
	cfg     ClientConfig
	machine ed25519.PrivateKey
	netID   uint32
	applier netmap.Applier

	mu    sync.Mutex
	conn  *websocket.Conn
	node  proto.NodeKey
	token []byte
	write sync.Mutex

	updates chan netmap.Map
	done    chan struct{}
	once    sync.Once
}

// NewClient 构造客户端。
// 认证需要机器私钥做挑战签名，而 ClientConfig 只带公钥，
// 因此本函数返回 ErrMissingMachineKey；生产请用 NewClientWithSigner。
func NewClient(cfg ClientConfig) (Client, error) {
	return nil, ErrMissingMachineKey
}

// NewClientWithSigner 用机器私钥构造可认证的客户端。
func NewClientWithSigner(cfg ClientConfig, machine ed25519.PrivateKey) (Client, error) {
	if cfg.URL == "" {
		return nil, ErrInvalidConfig
	}
	if len(machine) != ed25519.PrivateKeySize {
		return nil, ErrInvalidConfig
	}
	if cfg.Network == "" {
		return nil, fmt.Errorf("%w: 网络名为空", ErrInvalidConfig)
	}
	// 网络名可以是数字 ID，也可以是名称；后者由服务端按名解析（T2.4）。
	var netID uint64
	if v, err := strconv.ParseUint(cfg.Network, 10, 32); err == nil {
		netID = v
	}
	if cfg.NodeKey == (proto.NodeKey{}) {
		return nil, fmt.Errorf("%w: 节点公钥为空", ErrInvalidConfig)
	}

	return &client{
		cfg:     cfg,
		machine: machine,
		netID:   uint32(netID),
		applier: netmap.NewApplier(),
		node:    cfg.NodeKey,
		updates: make(chan netmap.Map, 1),
		done:    make(chan struct{}),
	}, nil
}

// Run 维持与控制面的长连接，直到 ctx 取消或 Close。
func (c *client) Run(ctx context.Context) error {
	backoff := minBackoff
	for {
		// 收到首个 netmap 视为连接成功，重置退避。
		err := c.runOnce(ctx, func() { backoff = minBackoff })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return nil
		default:
		}

		// 认证被拒通常是密钥/配置问题，直接退避到上限，避免打爆协调器。
		if errors.Is(err, ErrAuthRejected) {
			backoff = maxBackoff
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return nil
		case <-time.After(backoff):
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (c *client) runOnce(ctx context.Context, onConnected func()) error {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	conn, _, err := websocket.Dial(dialCtx, c.cfg.URL, nil)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	conn.SetReadLimit(maxFrameLen + frameHeaderLen)

	c.setConn(conn)
	defer c.clearConn(conn)

	req := newAuthRequest(c.netID, c.cfg.Network, c.machine, c.node, c.applier.Current().Version)
	if err := c.send(ctx, Frame{Type: FrameAuth, Payload: encodeAuth(req)}); err != nil {
		return err
	}

	firstNetmap := true
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		f, err := decodeFrame(data)
		if err != nil {
			return err
		}
		if f.Type == FrameNetmap && firstNetmap {
			firstNetmap = false
			onConnected()
		}
		if err := c.handle(f); err != nil {
			return err
		}
	}
}

func (c *client) handle(f Frame) error {
	switch f.Type {
	case FrameNetmap:
		u, err := decodeUpdate(f.Payload)
		if err != nil {
			return err
		}
		// 版本缺口/重复一律重连，由服务端补全量。
		if err := c.applier.Apply(u); err != nil {
			return err
		}
		c.publish(c.applier.Current())

	case FrameRelayToken:
		var body relayTokenBody
		if err := json.Unmarshal(f.Payload, &body); err != nil {
			return err
		}
		// Expires 为秒级时间戳；等于当前秒仍视为有效，避免短 TTL 时误丢。
		if body.Expires > 0 && time.Now().Unix() > body.Expires {
			return nil // 过期令牌直接丢弃，等待续期
		}
		c.mu.Lock()
		c.token = body.Token
		c.mu.Unlock()

	case FrameGeneral:
		sub, body, err := decodeGeneral(f.Payload)
		if err != nil {
			return err
		}
		if sub == GeneralAuthError {
			return fmt.Errorf("%w: %s", ErrAuthRejected, body.Message)
		}
	}
	return nil
}

// Token 返回当前中继令牌的副本（实现 TokenSource）。
func (c *client) Token() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.token...)
}

// Netmap 返回最新视图的订阅通道（容量 1，始终保留最新一份）。
func (c *client) Netmap() <-chan netmap.Map { return c.updates }

// ReportEndpoints 上报本节点候选地址。
func (c *client) ReportEndpoints(ctx context.Context, eps []proto.Endpoint) error {
	if len(eps) > 64 {
		eps = eps[:64]
	}
	body, err := json.Marshal(eps)
	if err != nil {
		return err
	}
	return c.send(ctx, Frame{Type: FrameUDP4Conn, Payload: body})
}

// AdvertiseRelay 向协调器声明本节点可作对等中继（实现 RelayAdvertiser）。
func (c *client) AdvertiseRelay(ctx context.Context, region uint32) error {
	body, err := encodeGeneral(GeneralRelayAdvert, generalBody{Region: region})
	if err != nil {
		return err
	}
	return c.send(ctx, Frame{Type: FrameGeneral, Payload: body})
}

// ReportPath 上报当前生效路径（类型、RTT、最近切换原因）。
func (c *client) ReportPath(ctx context.Context, kind uint8, rtt time.Duration, reason string) error {
	body, err := encodeGeneral(GeneralPathReport, generalBody{
		Kind: kind, RTTms: uint32(rtt / time.Millisecond), Reason: reason,
	})
	if err != nil {
		return err
	}
	return c.send(ctx, Frame{Type: FrameGeneral, Payload: body})
}

// ReportHomeRelay 声明归属中继区域。
func (c *client) ReportHomeRelay(ctx context.Context, region uint32) error {
	body, err := encodeGeneral(GeneralHomeRelay, generalBody{Region: region})
	if err != nil {
		return err
	}
	return c.send(ctx, Frame{Type: FrameGeneral, Payload: body})
}

// RotateNodeKey 用机器密钥签名并提交新的节点公钥。
func (c *client) RotateNodeKey(ctx context.Context, key proto.NodeKey) error {
	if key == (proto.NodeKey{}) {
		return ErrInvalidConfig
	}
	rot := keyRotation{Node: key, Timestamp: time.Now().Unix()}
	rot.Signature = ed25519.Sign(c.machine, rot.signedBytes())

	body, err := json.Marshal(rot)
	if err != nil {
		return err
	}
	if err := c.send(ctx, Frame{Type: FrameKey, Payload: body}); err != nil {
		return err
	}
	c.mu.Lock()
	c.node = key
	c.mu.Unlock()
	return nil
}

// Close 关闭连接与后台循环。
func (c *client) Close() error {
	c.once.Do(func() {
		close(c.done)
		if conn := c.getConn(); conn != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "client closing")
		}
	})
	return nil
}

func (c *client) send(ctx context.Context, f Frame) error {
	conn := c.getConn()
	if conn == nil {
		return ErrNotConnected
	}
	data, err := encodeFrame(f)
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	return conn.Write(ctx, websocket.MessageBinary, data)
}

func (c *client) setConn(conn *websocket.Conn) {
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
}

func (c *client) clearConn(conn *websocket.Conn) {
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.mu.Unlock()
}

func (c *client) getConn() *websocket.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn
}

// publish 非阻塞地投递最新视图，慢消费者只保留最新一份。
func (c *client) publish(m netmap.Map) {
	select {
	case c.updates <- m:
		return
	default:
	}
	select {
	case <-c.updates:
	default:
	}
	select {
	case c.updates <- m:
	default:
	}
}
