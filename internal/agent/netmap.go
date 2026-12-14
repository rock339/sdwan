package agent

import (
	"context"
	"net/netip"
	"time"

	"sdwan/internal/netmap"
	"sdwan/internal/path"
	"sdwan/internal/proto"
)

// controlLoop 运行控制面客户端并把 netmap 应用到对端表与选路层。
func (a *agentImpl) controlLoop(ctx context.Context) error {
	go func() { _ = a.ctl.Run(ctx) }()
	go a.watchTokens(ctx)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m, ok := <-a.ctl.Netmap():
			if !ok {
				return nil
			}
			a.applyNetmap(ctx, m)
		}
	}
}

// applyNetmap 原子替换对端表，然后同步选路层与中继连接。
func (a *agentImpl) applyNetmap(ctx context.Context, m netmap.Map) {
	a.mu.Lock()
	peers := make(map[proto.NodeKey]*peerRoute, len(m.Peers))
	byIP := make(map[netip.Addr]proto.NodeKey, len(m.Peers))
	for _, p := range m.Peers {
		route := &peerRoute{peer: p}
		for _, ep := range p.Endpoints {
			if ep.Kind == proto.EndpointRelay || !ep.Addr.IsValid() || ep.Port == 0 {
				continue
			}
			route.endpoints = append(route.endpoints, netip.AddrPortFrom(ep.Addr, ep.Port))
		}
		if len(route.endpoints) > 0 {
			a.tr.SetEndpoint(p.Key, route.endpoints[0])
		}
		for _, prefix := range p.Addrs {
			byIP[prefix.Addr()] = p.Key
		}
		peers[p.Key] = route
	}
	removed := make([]proto.NodeKey, 0, len(a.peers))
	for key := range a.peers {
		if _, ok := peers[key]; !ok {
			removed = append(removed, key)
		}
	}
	a.peers = peers
	a.byIP = byIP
	a.version = m.Version
	a.mu.Unlock()

	for _, p := range m.Peers {
		_ = a.paths.UpdatePeer(ctx, p)
	}
	for _, key := range removed {
		_ = a.paths.RemovePeer(key)
	}

	// 区域中继：按 netmap 的 Regions 候选做 RTT 选优与故障切换。
	a.ensureRelay(ctx, relayKey{kind: path.KindRegionRelay}, a.homeRelayHosts(m))

	// 对等中继：仅对广告了中继端点的成员建立连接。
	for _, p := range m.Peers {
		if hosts := relayHosts(p); len(hosts) > 0 {
			a.ensureRelay(ctx, relayKey{kind: path.KindPeerRelay, peer: p.Key}, hosts)
		}
	}

	// 地址与路由随 netmap 热更新（失败由平台层回滚，保留旧状态）。
	a.reconcileSelf(ctx, m)
}

// watchTokens 轮询令牌变化；轮换后重建中继连接。
func (a *agentImpl) watchTokens(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if len(a.relayToken()) == 0 {
				continue
			}
			type item struct {
				key   relayKey
				hosts []relayHost
			}
			var items []item

			a.mu.RLock()
			for key, pool := range a.pools {
				hosts := make([]relayHost, 0, len(pool.links))
				for _, link := range pool.links {
					hosts = append(hosts, relayHost{addr: link.addr, region: link.region})
				}
				items = append(items, item{key: key, hosts: hosts})
			}
			a.mu.RUnlock()

			for _, it := range items {
				a.ensureRelay(ctx, it.key, it.hosts)
			}
		}
	}
}

// syncPaths 把当前对端表灌进选路层（静态模式与启动时机使用）。
func (a *agentImpl) syncPaths(ctx context.Context) error {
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
	return nil
}

// homeRelayHosts 返回全部区域的中继候选（带区域标签）：
// 归属区域优先由选优逻辑处理，其余区域作为降级候选。
func (a *agentImpl) homeRelayHosts(m netmap.Map) []relayHost {
	if a.cfg.Relay != nil && a.cfg.Relay.Addr != "" {
		return []relayHost{{addr: a.cfg.Relay.Addr, region: a.cfg.Relay.Region}}
	}
	var hosts []relayHost
	for _, r := range m.Regions {
		for _, h := range r.Hosts {
			hosts = append(hosts, relayHost{addr: h, region: r.ID})
		}
	}
	return hosts
}

// relayHosts 返回成员广告的全部对等中继地址。
func relayHosts(p proto.Peer) []relayHost {
	var hosts []relayHost
	for _, ep := range p.Endpoints {
		if ep.Kind == proto.EndpointRelay && ep.Addr.IsValid() {
			hosts = append(hosts, relayHost{addr: netip.AddrPortFrom(ep.Addr, ep.Port).String()})
		}
	}
	return hosts
}

func (a *agentImpl) peerByIP(addr netip.Addr) (proto.NodeKey, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	key, ok := a.byIP[addr]
	return key, ok
}

func (a *agentImpl) peerByEndpoint(addr netip.AddrPort) (proto.NodeKey, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for key, route := range a.peers {
		for _, ep := range route.endpoints {
			if ep == addr {
				return key, true
			}
		}
	}
	return proto.NodeKey{}, false
}

func (a *agentImpl) peerKeys() []proto.NodeKey {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]proto.NodeKey, 0, len(a.peers))
	for key := range a.peers {
		out = append(out, key)
	}
	return out
}

// upsertPeer 登记静态单 peer；netmap 模式由 applyNetmap 整体替换。
func (a *agentImpl) upsertPeer(p proto.Peer) {
	a.mu.Lock()
	defer a.mu.Unlock()

	route := &peerRoute{peer: p}
	for _, ep := range p.Endpoints {
		if ep.Kind == proto.EndpointRelay || !ep.Addr.IsValid() || ep.Port == 0 {
			continue
		}
		route.endpoints = append(route.endpoints, netip.AddrPortFrom(ep.Addr, ep.Port))
	}
	a.peers[p.Key] = route
	for _, prefix := range p.Addrs {
		a.byIP[prefix.Addr()] = p.Key
	}
}
