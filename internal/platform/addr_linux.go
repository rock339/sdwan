//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"net/netip"
)

type linuxAddrs struct{}

// NewAddrManager 返回基于 iproute2 的地址热更新实现。
func NewAddrManager() AddrManager { return linuxAddrs{} }

// SetAddrs 把接口地址对齐到目标集合：先加后删，任一步失败则回滚到调用前状态。
func (linuxAddrs) SetAddrs(ctx context.Context, iface string, want []netip.Prefix) error {
	current, err := readInterfaceAddrs(ctx, iface)
	if err != nil {
		return err
	}

	wantSet := make(map[netip.Prefix]struct{}, len(want))
	for _, p := range want {
		if p.IsValid() {
			wantSet[p] = struct{}{}
		}
	}
	curSet := make(map[netip.Prefix]struct{}, len(current))
	for _, p := range current {
		curSet[p] = struct{}{}
	}

	var toAdd, toDel []netip.Prefix
	for p := range wantSet {
		if _, ok := curSet[p]; !ok {
			toAdd = append(toAdd, p)
		}
	}
	for p := range curSet {
		if _, ok := wantSet[p]; !ok {
			toDel = append(toDel, p)
		}
	}

	added := make([]netip.Prefix, 0, len(toAdd))
	for _, p := range toAdd {
		if _, err := commandRunner(ctx, "ip", "addr", "add", p.String(), "dev", iface); err != nil {
			rollbackAddrs(ctx, iface, added, nil)
			return err
		}
		added = append(added, p)
	}

	deleted := make([]netip.Prefix, 0, len(toDel))
	for _, p := range toDel {
		if _, err := commandRunner(ctx, "ip", "addr", "del", p.String(), "dev", iface); err != nil {
			rollbackAddrs(ctx, iface, added, deleted)
			return err
		}
		deleted = append(deleted, p)
	}
	return nil
}

// rollbackAddrs 尽力恢复：删掉本次新增，加回本次删除。
func rollbackAddrs(ctx context.Context, iface string, added, deleted []netip.Prefix) {
	for _, p := range added {
		_, _ = commandRunner(ctx, "ip", "addr", "del", p.String(), "dev", iface)
	}
	for _, p := range deleted {
		_, _ = commandRunner(ctx, "ip", "addr", "add", p.String(), "dev", iface)
	}
}

// readInterfaceAddrs 读取接口当前地址。
func readInterfaceAddrs(ctx context.Context, iface string) ([]netip.Prefix, error) {
	out, err := commandRunner(ctx, "ip", "-o", "addr", "show", "dev", iface)
	if err != nil {
		return nil, err
	}
	return parseInterfaceAddrs(string(out))
}
