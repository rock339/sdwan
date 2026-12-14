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

// relayLink 是一条中继连接及其健康状态。
type relayLink struct {
	addr   string
	token  []byte
	client relay.Client
	hr     relay.HomeReporter
	up     atomic.Bool
}

// startConfiguredRelay 在静态模式（无 control）下按配置接入区域中继。
func (a *agentImpl) startConfiguredRelay(ctx context.Context) {
	if a.cfg.Relay == nil {
		return
	}
	a.ensureRelay(ctx, relayKey{kind: path.KindRegionRelay}, a.cfg.Relay.Addr)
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

// ensureRelay 确保到给定地址的中继连接存在；地址或令牌变化则重建。
func (a *agentImpl) ensureRelay(ctx context.Context, key relayKey, addr string) {
	if addr == "" {
		return
	}
	tok := a.relayToken()
	if len(tok) == 0 {
		return
	}

	a.mu.Lock()
	old := a.links[key]
	if old != nil && old.addr == addr && bytes.Equal(old.token, tok) {
		a.mu.Unlock()
		return
	}
	delete(a.links, key)
	a.mu.Unlock()

	if old != nil {
		_ = old.client.Close()
	}

	rc, err := relay.NewClient(relay.ClientConfig{Addr: addr, Token: tok})
	if err != nil {
		return
	}
	link := &relayLink{addr: addr, token: append([]byte(nil), tok...), client: rc}
	link.hr, _ = rc.(relay.HomeReporter)

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		_ = rc.Close()
		return
	}
	a.links[key] = link
	a.mu.Unlock()

	go a.runRelay(ctx, key, link)
}

// runRelay 维持单条中继连接：连接、保活、收帧、断线重连。
func (a *agentImpl) runRelay(ctx context.Context, key relayKey, link *relayLink) {
	for {
		if err := link.client.Connect(ctx); err != nil {
			a.reportRelay(key, false, 0)
			if !a.sleep(ctx, relayReconnectDelay) {
				return
			}
			continue
		}

		link.up.Store(true)
		a.reportRelay(key, true, 0)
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
			a.reportRelay(key, false, 0)
			if !a.sleep(ctx, relayReconnectDelay) {
				return
			}
		}
	}
}

// relayRecvLoop 处理经中继到达的隧道帧：会话层解密后写入 TUN，握手回包原路返回。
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

// relayPingLoop 采样 RTT 并保活，结果直接喂给选路层。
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
			a.reportRelay(key, true, time.Since(start))
		}
	}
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
	a.mu.RLock()
	defer a.mu.RUnlock()

	if active, ok := a.paths.Active(peer); ok {
		switch active.Kind {
		case path.KindPeerRelay:
			return a.links[relayKey{kind: path.KindPeerRelay, peer: peer}]
		case path.KindRegionRelay:
			return a.links[relayKey{kind: path.KindRegionRelay}]
		}
		return nil
	}

	if home := a.links[relayKey{kind: path.KindRegionRelay}]; home != nil && home.up.Load() {
		return home
	}
	return nil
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
	for _, link := range a.links {
		if link.up.Load() {
			return true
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
