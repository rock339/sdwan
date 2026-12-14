package agent

import (
	"context"
	"net/netip"

	"sdwan/internal/netmap"
	"sdwan/internal/platform"
)

// reconcileSelf 把 netmap 的 Self.Addrs 与对端网段热应用到 TUN 与路由表。
// 失败时平台层已回滚；这里保持上一次成功状态不变，等待下次更新重试。
func (a *agentImpl) reconcileSelf(ctx context.Context, m netmap.Map) {
	if a.iface == "" {
		return
	}
	if a.addrMgr != nil {
		_ = a.reconcileAddrs(ctx, m.Self.Addrs)
	}
	if a.routes != nil {
		_ = a.reconcileRoutes(ctx, routesForMap(m, a.iface))
	}
}

// reconcileAddrs 以"先加后删"的方式对齐地址；成功后记录新状态。
func (a *agentImpl) reconcileAddrs(ctx context.Context, want []netip.Prefix) error {
	if prefixSetEqual(a.lastAddrs, want) {
		return nil
	}
	if err := a.addrMgr.SetAddrs(ctx, a.iface, want); err != nil {
		return err
	}
	a.lastAddrs = append([]netip.Prefix(nil), want...)
	return nil
}

// reconcileRoutes 让路由表对齐到 want：删多余、加缺失；失败回滚到调用前状态。
func (a *agentImpl) reconcileRoutes(ctx context.Context, want []platform.Route) error {
	prev := a.lastRoutes

	for _, r := range prev {
		if routeIn(want, r) {
			continue
		}
		if err := a.routes.Delete(ctx, r); err != nil {
			a.restoreRoutes(ctx, want, prev)
			return err
		}
	}
	if len(want) > 0 {
		if err := a.routes.Replace(ctx, want); err != nil {
			a.restoreRoutes(ctx, want, prev)
			return err
		}
	}

	a.lastRoutes = append([]platform.Route(nil), want...)
	return nil
}

// restoreRoutes 尽力回滚：删掉本次新增，加回本次删除的路由。
func (a *agentImpl) restoreRoutes(ctx context.Context, attempted, prev []platform.Route) {
	for _, r := range attempted {
		if !routeIn(prev, r) {
			_ = a.routes.Delete(ctx, r)
		}
	}
	for _, r := range prev {
		if !routeIn(attempted, r) {
			_ = a.routes.Add(ctx, r)
		}
	}
}

// routesForMap 汇总节点地址（/32、/128）与 netmap 下发的子网路由，统一走 TUN。
func routesForMap(m netmap.Map, iface string) []platform.Route {
	seen := make(map[netip.Prefix]struct{})
	var routes []platform.Route

	add := func(prefix netip.Prefix) {
		if !prefix.IsValid() {
			return
		}
		if _, ok := seen[prefix]; ok {
			return
		}
		seen[prefix] = struct{}{}
		routes = append(routes, platform.Route{Dst: prefix, Iface: iface})
	}

	for _, p := range m.Peers {
		for _, prefix := range p.Addrs {
			add(prefix)
		}
	}
	for _, r := range m.Routes {
		add(r.Dst)
	}
	return routes
}

func routeIn(list []platform.Route, r platform.Route) bool {
	for _, item := range list {
		if item.Dst == r.Dst && item.Via == r.Via && item.Iface == r.Iface && item.Table == r.Table {
			return true
		}
	}
	return false
}

func prefixSetEqual(a, b []netip.Prefix) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[netip.Prefix]struct{}, len(a))
	for _, p := range a {
		seen[p] = struct{}{}
	}
	for _, p := range b {
		if _, ok := seen[p]; !ok {
			return false
		}
	}
	return true
}
