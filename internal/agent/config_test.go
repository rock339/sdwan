package agent

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"sdwan/internal/netmap"
	"sdwan/internal/platform"
	"sdwan/internal/proto"
)

// fakeNetConfig 同时实现 RouteManager 与 AddrManager，可注入失败。
type fakeNetConfig struct {
	mu     sync.Mutex
	failOn string // "addrs" / "routes" / ""

	addrs   []netip.Prefix
	routes  []platform.Route
	deleted []platform.Route
	added   []platform.Route
}

func (f *fakeNetConfig) SetAddrs(_ context.Context, _ string, addrs []netip.Prefix) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOn == "addrs" {
		return errors.New("fake: addrs failure")
	}
	f.addrs = append([]netip.Prefix(nil), addrs...)
	return nil
}

func (f *fakeNetConfig) Add(_ context.Context, r platform.Route) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, r)
	return nil
}

func (f *fakeNetConfig) Delete(_ context.Context, r platform.Route) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOn == "routes" {
		return errors.New("fake: routes failure")
	}
	f.deleted = append(f.deleted, r)
	return nil
}

func (f *fakeNetConfig) Replace(_ context.Context, rs []platform.Route) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOn == "routes" {
		return errors.New("fake: routes failure")
	}
	f.routes = append([]platform.Route(nil), rs...)
	return nil
}

func (f *fakeNetConfig) InterfaceAddrs(context.Context, string) ([]netip.Prefix, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]netip.Prefix(nil), f.addrs...), nil
}

func (f *fakeNetConfig) SetMTU(context.Context, string, int) error { return nil }

func (f *fakeNetConfig) snapshot() ([]netip.Prefix, []platform.Route) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]netip.Prefix(nil), f.addrs...), append([]platform.Route(nil), f.routes...)
}

func newConfigTestAgent(t *testing.T, cfgDev *fakeNetConfig) (*agentImpl, *fakeControl) {
	t.Helper()

	priv, _ := keypairFor(t, 191)
	ctl := newFakeControl()
	aAgent, err := New(Config{
		Name:    "sdwan0",
		Listen:  "127.0.0.1:0",
		NodeKey: priv,
	}, Deps{Tun: fakeTunProvider{dev: newFakeTun(1240)}, Control: ctl, Routes: cfgDev})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := aAgent.(*agentImpl)
	t.Cleanup(func() { _ = a.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = a.Run(ctx) }()
	t.Cleanup(cancel)

	// 等 TUN 打开并记录接口名。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.RLock()
		ready := a.tun != nil
		a.mu.RUnlock()
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return a, ctl
}

func TestNetmapHotAppliesAddrsAndRoutes(t *testing.T) {
	cfgDev := &fakeNetConfig{}
	a, ctl := newConfigTestAgent(t, cfgDev)

	_, pubB := keypairFor(t, 193)
	ctl.push(netmap.Map{
		Version: 1,
		Self: netmap.Self{
			Key:   a.cfg.NodeKey,
			Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")},
		},
		Peers: []proto.Peer{{
			Key:   pubB,
			Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
		}},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		addrs, routes := cfgDev.snapshot()
		if len(addrs) == 1 && len(routes) == 1 {
			if addrs[0].String() != "10.0.0.1/32" {
				t.Fatalf("地址 = %v", addrs)
			}
			if routes[0].Dst.String() != "10.0.0.2/32" || routes[0].Iface != "sdwan0" {
				t.Fatalf("路由 = %+v", routes[0])
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	addrs, routes := cfgDev.snapshot()
	t.Fatalf("地址/路由未热应用: %v / %+v", addrs, routes)
}

func TestAddrApplyFailureKeepsOldState(t *testing.T) {
	cfgDev := &fakeNetConfig{}
	a, ctl := newConfigTestAgent(t, cfgDev)

	ctl.push(netmap.Map{Version: 1, Self: netmap.Self{
		Key:   a.cfg.NodeKey,
		Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")},
	}})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.RLock()
		ok := len(a.lastAddrs) == 1
		a.mu.RUnlock()
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	cfgDev.mu.Lock()
	cfgDev.failOn = "addrs"
	cfgDev.mu.Unlock()

	ctl.push(netmap.Map{Version: 2, Self: netmap.Self{
		Key:   a.cfg.NodeKey,
		Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.9/32")},
	}})
	time.Sleep(100 * time.Millisecond)

	a.mu.RLock()
	got := append([]netip.Prefix(nil), a.lastAddrs...)
	a.mu.RUnlock()
	if len(got) != 1 || got[0].String() != "10.0.0.1/32" {
		t.Fatalf("失败后应保留旧地址，实际 %v", got)
	}
}

func TestRouteApplyFailureRollsBack(t *testing.T) {
	cfgDev := &fakeNetConfig{}
	a, ctl := newConfigTestAgent(t, cfgDev)

	_, pubB := keypairFor(t, 195)
	ctl.push(netmap.Map{Version: 1, Peers: []proto.Peer{{
		Key:   pubB,
		Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
	}}})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.RLock()
		ok := len(a.lastRoutes) == 1
		a.mu.RUnlock()
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	cfgDev.mu.Lock()
	cfgDev.failOn = "routes"
	cfgDev.mu.Unlock()

	_, pubC := keypairFor(t, 197)
	ctl.push(netmap.Map{Version: 2, Peers: []proto.Peer{{
		Key:   pubC,
		Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.3/32")},
	}}})
	time.Sleep(100 * time.Millisecond)

	a.mu.RLock()
	got := append([]platform.Route(nil), a.lastRoutes...)
	a.mu.RUnlock()
	if len(got) != 1 || got[0].Dst.String() != "10.0.0.2/32" {
		t.Fatalf("失败后应保留旧路由，实际 %+v", got)
	}

	// 回滚动作：删除新路由、加回旧路由。
	cfgDev.mu.Lock()
	added, deleted := cfgDev.added, cfgDev.deleted
	cfgDev.mu.Unlock()

	restored := false
	for _, r := range added {
		if r.Dst.String() == "10.0.0.2/32" {
			restored = true
		}
	}
	if !restored {
		t.Fatalf("未加回旧路由: added=%+v deleted=%+v", added, deleted)
	}
}

func TestSubnetRoutesApplied(t *testing.T) {
	cfgDev := &fakeNetConfig{}
	_, ctl := newConfigTestAgent(t, cfgDev)

	ctl.push(netmap.Map{
		Version: 1,
		Routes: []proto.SubnetRoute{{
			Dst: netip.MustParsePrefix("192.168.9.0/24"),
		}},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, routes := cfgDev.snapshot()
		for _, r := range routes {
			if r.Dst.String() == "192.168.9.0/24" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, routes := cfgDev.snapshot()
	t.Fatalf("子网路由未下发: %+v", routes)
}
