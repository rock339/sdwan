package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/path"
	"sdwan/internal/proto"
	"sdwan/internal/tunnel"
)

// 探测错误。
var (
	ErrProbeBadCandidate = errors.New("agent: invalid probe candidate")
	ErrProbeClosed       = errors.New("agent: prober closed")
	ErrProbeKey          = errors.New("agent: probe key derivation failed")
)

// probeTimeout 是单次探测等待回复的上限（终稿 §4.4：探测预算按候选计）。
var probeTimeout = 500 * time.Millisecond

// Prober 是 path.Prober 的 UDP 实现：
// 发送 PROBE、在校验 PROBE_REPLY 后返回 RTT 与观测源地址。
//
// 它不读 socket：收包循环由 agent 负责，读到的探测帧交给 Handle，
// Handle 返回的帧由调用方写回 fromAddr。
type Prober struct {
	conn   *net.UDPConn
	priv   proto.NodeKey
	pub    proto.NodeKey
	closed bool

	mu      sync.Mutex
	pending map[[16]byte]chan tunnel.ProbeReply
}

// NewProber 用节点私钥与共享 UDP socket 构造探测器。
func NewProber(conn *net.UDPConn, nodePriv proto.NodeKey) (*Prober, error) {
	raw, err := curve25519.X25519(nodePriv[:], curve25519.Basepoint)
	if err != nil {
		return nil, ErrProbeKey
	}
	p := &Prober{
		conn:    conn,
		priv:    nodePriv,
		pending: make(map[[16]byte]chan tunnel.ProbeReply),
	}
	copy(p.pub[:], raw)
	return p, nil
}

// Probe 实现 path.Prober：向候选发 PROBE 并等待 PROBE_REPLY。
// 超时返回 Result{OK:false}（计入丢包），硬错误才返回 error。
func (p *Prober) Probe(ctx context.Context, c path.Candidate) (path.Result, error) {
	ep := c.Endpoint
	if !ep.Addr.IsValid() || ep.Port == 0 {
		return path.Result{}, ErrProbeBadCandidate
	}

	key, err := tunnel.ProbeKey(p.priv, c.Peer)
	if err != nil {
		return path.Result{}, ErrProbeKey
	}

	var txid [16]byte
	if _, err := rand.Read(txid[:]); err != nil {
		return path.Result{}, err
	}

	wire, err := tunnel.SealProbe(key, p.pub, c.Peer, txid, time.Now().Unix())
	if err != nil {
		return path.Result{}, err
	}

	wait := make(chan tunnel.ProbeReply, 1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return path.Result{}, ErrProbeClosed
	}
	p.pending[txid] = wait
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.pending, txid)
		p.mu.Unlock()
	}()

	start := time.Now()
	if _, err := p.conn.WriteToUDPAddrPort(wire, netip.AddrPortFrom(ep.Addr, ep.Port)); err != nil {
		return path.Result{}, err
	}

	timer := time.NewTimer(probeTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return path.Result{}, ctx.Err()
	case <-timer.C:
		return path.Result{OK: false}, nil
	case reply := <-wait:
		return path.Result{OK: true, RTT: time.Since(start), Observed: reply.Observed}, nil
	}
}

// Handle 处理一帧探测报文：
//   - PROBE：校验后返回 PROBE_REPLY（携带观测到的源地址），由调用方写回 fromAddr；
//   - PROBE_REPLY：按 txid 唤醒对应 Probe 调用。
//
// 非探测帧返回 (nil, nil)，调用方转交其他层。
func (p *Prober) Handle(_ context.Context, from proto.NodeKey, wire []byte, fromAddr netip.AddrPort) ([]byte, error) {
	f, err := tunnel.ParseHeader(wire)
	if err != nil {
		return nil, err
	}
	if f.Type != tunnel.FrameProbe && f.Type != tunnel.FrameProbeReply {
		return nil, nil
	}

	key, err := tunnel.ProbeKey(p.priv, from)
	if err != nil {
		return nil, ErrProbeKey
	}

	switch f.Type {
	case tunnel.FrameProbe:
		msg, err := tunnel.OpenProbe(key, p.pub, from, wire)
		if err != nil {
			return nil, err
		}
		observed := proto.Endpoint{
			Family: proto.FamilyV6,
			Addr:   fromAddr.Addr(),
			Port:   fromAddr.Port(),
			Kind:   proto.EndpointLearned,
		}
		if fromAddr.Addr().Is4() {
			observed.Family = proto.FamilyV4
		}
		return tunnel.SealProbeReply(key, p.pub, from, msg.TxID, observed, time.Now().Unix())

	case tunnel.FrameProbeReply:
		msg, err := tunnel.OpenProbeReply(key, p.pub, from, wire)
		if err != nil {
			return nil, err
		}
		p.mu.Lock()
		wait := p.pending[msg.TxID]
		p.mu.Unlock()
		if wait != nil {
			select {
			case wait <- msg:
			default:
			}
		}
	}
	return nil, nil
}

// Close 关闭探测器并唤醒所有等待者。
func (p *Prober) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	return nil
}
