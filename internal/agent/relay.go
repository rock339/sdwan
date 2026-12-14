package agent

import (
	"bytes"
	"context"
	"sync/atomic"
	"time"

	"sdwan/internal/path"
	"sdwan/internal/proto"
	"sdwan/internal/relay"
)

// 中继保活与重连参数（终稿 §1.4：PING 15s）。
var (
	relayPingInterval   = 15 * time.Second
	relayReconnectDelay = time.Second
)

// relayKey 区分区域中继与"某对端的对等中继"。
type relayKey struct {
	kind path.Kind
	peer proto.NodeKey
}

// relayLink 是到单个中继节点的连接及其健康状态。
type relayLink struct {
	addr   string
	token  []byte
	client relay.Client
	hr     relay.HomeReporter
	up     atomic.Bool
	// rtt 保存最近一次 PING 的往返时延（纳秒）。
	rtt atomic.Int64
}

// relayPool 是一个（区域或对等）中继候选集合，按 RTT 选优并自动故障切换。
type relayPool struct {
	key   relayKey
	links map[string]*relayLink
}

func (a *agentImpl) startConfiguredRelay(ctx context.Context) {
	if a.cfg.Relay == nil || a.cfg.Relay.Addr == "" {
		return
	}
	a.ensureRelay(ctx, relayKey{kind: path.KindRegionRelay}, []string{a.cfg.Relay.Addr})
}

// relayToken 优先取 control 下发的令牌（轮换后自动生效），否则用静态令牌。
func (a *agentImpl) relayToken() []byte {
	if a.tokenSrc != nil {
		if tok := a.tokenSrc.Token(); len(tok) > 0 {
			return tok
		}
	}
	if a.cfg.Relay != nil {
		return a.cfg.Relay.Token
	}
	return nil
}

// ensureRelay 让候选池收敛到给定地址集合；令牌变化会重建全部连接。
func (a *agentImpl) ensureRelay(ctx context.Context, key relayKey, addrs []string) {
	tok := a.relayToken()
	if len(tok) == 0 || len(addrs) == 0 {
		return
	}

	wanted := make(map[string]struct{}, len(addrs))
	for _, addr := range addrs {
		if addr != "" {
			wanted[addr] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return
	}

	var started []*relayLink

	a.mu.Lock()
	pool := a.pools[key]
	if pool == nil {
		pool = &relayPool{key: key, links: make(map[string]*relayLink)}
		a.pools[key] = pool
	}
	for addr, link := range pool.links {
		_, keep := wanted[addr]
		if keep && bytes.Equal(link.token, tok) {
			continue
		}
		delete(pool.links, addr)
		go func(l *relayLink) { _ = l.client.Close() }(link)
	}
	for addr := range wanted {
		if _, ok := pool.links[addr]; ok {
			continue
		}
		rc, err := relay.NewClient(relay.ClientConfig{Addr: addr, Token: tok})
		if err != nil {
			continue
		}
		link := &relayLink{addr: addr, token: append([]byte(nil), tok...), client: rc}
		link.hr, _ = rc.(relay.HomeReporter)
		pool.links[addr] = link
		started = append(started, link)
	}
	a.mu.Unlock()

	for _, link := range started {
		go a.runRelay(ctx, key, link)
	}
	a.reselect(key)
}

// runRelay 维持单条中继连接：连接、保活、收帧、断线重连。
func (a *agentImpl) runRelay(ctx context.Context, key relayKey, link *relayLink) {
	for {
		if err := link.client.Connect(ctx); err != nil {
			link.up.Store(false)
			a.reselect(key)
			if !a.sleep(ctx, relayReconnectDelay) {
				return
			}
			continue
		}

		link.up.Store(true)
		a.reselect(key)
		if link.hr != nil && a.cfg.Relay != nil {
			_ = link.hr.SendHome(ctx, a.cfg.Relay.Region)
		}

		errCh := make(chan error, 2)
		go func() { errCh <- a.relayRecvLoop(ctx, link) }()
		go func() { errCh <- a.relayPingLoop(ctx, key, link) }()

		select {
		case <-ctx.Done():
			_ = link.client.Close()
			return
		case <-errCh:
			_ = link.client.Close()
			link.up.Store(false)
			a.reselect(key)
			if !a.sleep(ctx, relayReconnectDelay) {
				return
			}
		}
	}
}

// relayRecvLoop 处理经中继到达的隧道帧。
func (a *agentImpl) relayRecvLoop(ctx context.Context, link *relayLink) error {
	for {
		from, frame, err := link.client.Recv(ctx)
		if err != nil {
			return err
		}
		reply, err := a.tnl.Handle(ctx, from, frame)
		if err != nil {
			continue
		}
		if reply != nil {
			_ = link.client.Send(ctx, from, reply)
		}
	}
}

// relayPingLoop 采样 RTT 并保活，结果参与池内选优与故障切换。
func (a *agentImpl) relayPingLoop(ctx context.Context, key relayKey, link *relayLink) error {
	if link.hr == nil {
		<-ctx.Done()
		return ctx.Err()
	}

	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			start := time.Now()
			if err := link.hr.Ping(ctx); err != nil {
				return err
			}
			link.rtt.Store(int64(time.Since(start)))
			a.reselect(key)
		}
	}
}

// reselect 选出池内最优中继并把健康状态上报给选路层。
func (a *agentImpl) reselect(key relayKey) {
	best := a.bestLink(key)
	if best == nil {
		a.reportRelay(key, false, 0)
		return
	}
	a.reportRelay(key, true, time.Duration(best.rtt.Load()))
}

// bestLink 返回池内可用且 RTT 最低的中继；未测得 RTT 的连接作为兜底。
func (a *agentImpl) bestLink(key relayKey) *relayLink {
	a.mu.RLock()
	defer a.mu.RUnlock()

	pool := a.pools[key]
	if pool == nil {
		return nil
	}
	return pickBestRelay(pool.links)
}

// pickBestRelay 按"可用优先、RTT 最低"选择中继。
func pickBestRelay(links map[string]*relayLink) *relayLink {
	var best *relayLink
	var bestRTT int64

	for _, link := range links {
		if !link.up.Load() {
			continue
		}
		rtt := link.rtt.Load()
		switch {
		case best == nil:
			best, bestRTT = link, rtt
		case rtt > 0 && (bestRTT == 0 || rtt < bestRTT):
			best, bestRTT = link, rtt
		}
	}
	return best
}

// reportRelay 把中继健康同步给选路层（可选能力）。
func (a *agentImpl) reportRelay(key relayKey, ok bool, rtt time.Duration) {
	reporter, isReporter := a.paths.(path.RelayReporter)
	if !isReporter {
		return
	}
	if key.kind == path.KindRegionRelay {
		for _, peer := range a.peerKeys() {
			reporter.SetRelayHealth(peer, key.kind, ok, rtt)
		}
		return
	}
	reporter.SetRelayHealth(key.peer, key.kind, ok, rtt)
}

// sendFrame 按当前生效路径选择发送通道。
func (a *agentImpl) sendFrame(ctx context.Context, peer proto.NodeKey, frame []byte) error {
	if link := a.activeRelay(peer); link != nil {
		return link.client.Send(ctx, peer, frame)
	}
	return a.tr.Send(ctx, peer, frame)
}

// activeRelay 返回当前应使用的中继连接：直连不生效时用中继（先通再优化）。
func (a *agentImpl) activeRelay(peer proto.NodeKey) *relayLink {
	if active, ok := a.paths.Active(peer); ok {
		switch active.Kind {
		case path.KindPeerRelay:
			return a.bestLink(relayKey{kind: path.KindPeerRelay, peer: peer})
		case path.KindRegionRelay:
			return a.bestLink(relayKey{kind: path.KindRegionRelay})
		}
		return nil
	}
	return a.bestLink(relayKey{kind: path.KindRegionRelay})
}

// switchTransport 把发送逻辑适配成 tunnel.Transport。
type switchTransport struct{ a *agentImpl }

func (t switchTransport) Send(ctx context.Context, peer proto.NodeKey, frame []byte) error {
	return t.a.sendFrame(ctx, peer, frame)
}

func (a *agentImpl) switchTransport() switchTransport { return switchTransport{a: a} }

// relayUp 报告是否有任意中继连接可用。
func (a *agentImpl) relayUp() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, pool := range a.pools {
		for _, link := range pool.links {
			if link.up.Load() {
				return true
			}
		}
	}
	return false
}

func (a *agentImpl) sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
