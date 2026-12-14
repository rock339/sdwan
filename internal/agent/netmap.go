package agent

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"time"

	"sdwan/internal/dns"
	"sdwan/internal/metrics"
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
	epIndex := make(map[netip.AddrPort]proto.NodeKey, len(m.Peers))
	for _, p := range m.Peers {
		route := &peerRoute{peer: p}
		for _, ep := range p.Endpoints {
			if ep.Kind == proto.EndpointRelay || !ep.Addr.IsValid() || ep.Port == 0 {
				continue
			}
			ap := netip.AddrPortFrom(ep.Addr, ep.Port)
			route.endpoints = append(route.endpoints, ap)
			epIndex[ap] = p.Key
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
	a.epIndex = epIndex
	a.learned = 0
	a.version = m.Version
	a.mu.Unlock()

	for _, p := range m.Peers {
		_ = a.paths.UpdatePeer(ctx, p)
	}
	for _, key := range removed {
		_ = a.paths.RemovePeer(key)
	}

	// 选路层的结论优先于 netmap 的默认地址：重建候选后把当前生效的直连候选写回发送地址，
	// 否则每次成员变化都会把流量打回 endpoints[0]。
	a.reapplyActiveEndpoints(m.Peers)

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

	// ACL 与 DNS 记录随 netmap 生效。
	a.applyPolicy(m)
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

// peerByEndpoint 按源地址反查对端：O(1) 查表，随 netmap 重建。
func (a *agentImpl) peerByEndpoint(addr netip.AddrPort) (proto.NodeKey, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	key, ok := a.epIndex[addr]
	return key, ok
}

// maxLearnedEndpoints 是单个 netmap 周期内最多反学多少条源地址，
// 防止伪造源地址把索引灌爆（超出后仍可用 key_id 反查，只是少一条快路径）。
const maxLearnedEndpoints = 256

// learnEndpoint 在"一帧已通过认证"后记住对端的新源地址：
//   - 写回发送地址，使回程立刻可达（NAT 重绑定后无需等 netmap 刷新）；
//   - 记入反查索引，后续来自该地址的包走快路径。
//
// 只允许"新增"而不能改写已有归属，避免伪造源地址劫持别的对端。
func (a *agentImpl) learnEndpoint(peer proto.NodeKey, addr netip.AddrPort) {
	if !addr.IsValid() || addr.Port() == 0 {
		return
	}

	a.mu.Lock()
	if _, ok := a.peers[peer]; !ok {
		a.mu.Unlock()
		return
	}
	if _, exists := a.epIndex[addr]; exists {
		a.mu.Unlock()
		return
	}
	if a.learned >= maxLearnedEndpoints {
		a.mu.Unlock()
		return
	}
	a.epIndex[addr] = peer
	a.learned++
	a.mu.Unlock()

	a.tr.SetEndpoint(peer, addr)
}

// reapplyActiveEndpoints 把选路层当前生效的直连候选写回发送地址。
func (a *agentImpl) reapplyActiveEndpoints(peers []proto.Peer) {
	for _, p := range peers {
		active, ok := a.paths.Active(p.Key)
		if !ok || active.Kind != path.KindDirect {
			continue
		}
		if ap, ok := endpointAddrPort(active.Endpoint); ok {
			a.tr.SetEndpoint(p.Key, ap)
		}
	}
}

// endpointAddrPort 把 netmap 候选转成可发送地址；非法/中继候选返回 false。
func endpointAddrPort(ep proto.Endpoint) (netip.AddrPort, bool) {
	if !ep.Addr.IsValid() || ep.Port == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ep.Addr, ep.Port), true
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
		ap := netip.AddrPortFrom(ep.Addr, ep.Port)
		route.endpoints = append(route.endpoints, ap)
		a.epIndex[ap] = p.Key
	}
	a.peers[p.Key] = route
	for _, prefix := range p.Addrs {
		a.byIP[prefix.Addr()] = p.Key
	}
}

// pathEvents 是选路事件的唯一消费者：
//   - 直连路径激活时，把该候选地址接到发送路径（否则选路结论永远不生效）；
//   - 记录切换原因，供路径上报读取。
func (a *agentImpl) pathEvents(ctx context.Context) error {
	events := a.paths.Subscribe()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-events:
			if ev.To.Kind == path.KindDirect {
				if ap, ok := endpointAddrPort(ev.To.Endpoint); ok {
					a.tr.SetEndpoint(ev.Peer, ap)
				}
			}
			a.mu.Lock()
			if a.reasons == nil {
				a.reasons = make(map[proto.NodeKey]string)
			}
			a.reasons[ev.Peer] = ev.Reason
			a.mu.Unlock()
		}
	}
}

// reasonFor 返回对端最近一次切换原因。
func (a *agentImpl) reasonFor(peer proto.NodeKey) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.reasons[peer]
}

// applyPolicy 把 netmap 的 ACL 规则与 DNS 记录应用到本地执行面。
func (a *agentImpl) applyPolicy(m netmap.Map) {
	if a.aclEng != nil {
		_ = a.aclEng.Update(m.Filters, m.Version)
		a.aclOn.Store(len(m.Filters) > 0)
	}
	if len(m.DNSRecords) == 0 {
		return
	}

	a.mu.Lock()
	a.answer = dns.NewResolver(dns.NewZone(m.DNSRecords), nil)
	a.mu.Unlock()

	if a.cfg.DNSHostsFile == "" {
		return
	}
	var buf bytes.Buffer
	if dns.WriteHosts(&buf, m.DNSRecords) == nil {
		tmp := a.cfg.DNSHostsFile + ".tmp"
		if os.WriteFile(tmp, buf.Bytes(), 0o644) == nil {
			_ = os.Rename(tmp, a.cfg.DNSHostsFile)
		}
	}
}

// ResolveDNS 用 netmap 下发的虚拟域做解析（供 CLI/测试与本地 DNS 服务复用）。
func (a *agentImpl) ResolveDNS(ctx context.Context, q dns.Query) (dns.Answer, error) {
	a.mu.RLock()
	r := a.answer
	a.mu.RUnlock()
	if r == nil {
		return dns.Answer{}, dns.ErrNotFound
	}
	return r.Resolve(ctx, q)
}

// pathReporter 周期性上报每个对端的生效路径（类型、RTT、最近切换原因）。
// 切换原因由 pathEvents 统一记录，这里只读，避免和它抢同一个事件通道。
func (a *agentImpl) pathReporter(ctx context.Context) error {
	reporter, ok := a.ctl.(interface {
		ReportPath(context.Context, uint8, time.Duration, string) error
	})
	if !ok {
		return nil
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			for _, peer := range a.peerKeys() {
				if p, ok := a.paths.Active(peer); ok {
					_ = reporter.ReportPath(ctx, uint8(p.Kind), p.RTT, a.reasonFor(peer))
				}
			}
		}
	}
}

// serveMetrics 在 -metrics-listen 上暴露 /metrics。
func (a *agentImpl) serveMetrics(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		metrics.Write(w, a.metricSamples())
	})
	srv := &http.Server{Addr: a.cfg.MetricsListen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

// metricSamples 汇总对端数、生效路径、会话数与 ACL 命中。
func (a *agentImpl) metricSamples() map[string]float64 {
	a.mu.RLock()
	peers := len(a.peers)
	a.mu.RUnlock()

	active := 0
	for _, peer := range a.peerKeys() {
		if _, ok := a.paths.Active(peer); ok {
			active++
		}
	}
	samples := map[string]float64{
		"sdwan_peers":           float64(peers),
		"sdwan_paths_active":    float64(active),
		"sdwan_tunnel_sessions": float64(a.sessionCount()),
	}
	if a.aclEng != nil {
		st := a.aclEng.Stats()
		samples["sdwan_acl_allowed_total"] = float64(st.Allowed)
		samples["sdwan_acl_denied_total"] = float64(st.Denied)
	}
	return samples
}

func (a *agentImpl) sessionCount() int {
	if s, ok := a.tnl.(interface{ Sessions() int }); ok {
		return s.Sessions()
	}
	return 0
}
