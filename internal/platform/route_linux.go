//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

type linuxRoutes struct{}

// NewRouteManager 返回基于 iproute2 的路由管理实现。
// 使用独立路由表与显式接口，避免污染主表默认路由。
func NewRouteManager() RouteManager { return linuxRoutes{} }

func (linuxRoutes) Add(ctx context.Context, r Route) error {
	_, err := commandRunner(ctx, "ip", routeArgs("add", r)...)
	return err
}

func (linuxRoutes) Delete(ctx context.Context, r Route) error {
	_, err := commandRunner(ctx, "ip", routeArgs("del", r)...)
	return err
}

// Replace 逐条 replace，保证重复下发幂等。
func (linuxRoutes) Replace(ctx context.Context, rs []Route) error {
	for _, r := range rs {
		if _, err := commandRunner(ctx, "ip", routeArgs("replace", r)...); err != nil {
			return err
		}
	}
	return nil
}

// InterfaceAddrs 通过 `ip -o addr show` 读取接口地址。
func (linuxRoutes) InterfaceAddrs(ctx context.Context, iface string) ([]netip.Prefix, error) {
	out, err := commandRunner(ctx, "ip", "-o", "addr", "show", "dev", iface)
	if err != nil {
		return nil, err
	}
	return parseInterfaceAddrs(string(out))
}

func (linuxRoutes) SetMTU(ctx context.Context, iface string, mtu int) error {
	_, err := commandRunner(ctx, "ip", "link", "set", "dev", iface, "mtu", strconv.Itoa(mtu))
	return err
}

// routeArgs 生成 `ip route add|del|replace <dst> via <gw> table <n> metric <m>`。
func routeArgs(action string, r Route) []string {
	args := []string{"route", action, r.Dst.String()}
	if r.Via.IsValid() {
		args = append(args, "via", r.Via.String())
	} else if r.Iface != "" {
		args = append(args, "dev", r.Iface)
	}
	if r.Table > 0 {
		args = append(args, "table", strconv.Itoa(r.Table))
	}
	if r.Metric > 0 {
		args = append(args, "metric", strconv.Itoa(r.Metric))
	}
	return args
}

// parseInterfaceAddrs 解析 `ip -o addr show` 的 inet/inet6 行。
// 例：`2: sdwan0    inet 10.0.0.1/32 scope global sdwan0\ ...`
func parseInterfaceAddrs(out string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		for i := 0; i < len(fields); i++ {
			if fields[i] != "inet" && fields[i] != "inet6" {
				continue
			}
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("platform: 解析地址失败: %q", line)
			}
			p, err := netip.ParsePrefix(fields[i+1])
			if err != nil {
				return nil, fmt.Errorf("platform: 解析地址 %q: %w", fields[i+1], err)
			}
			prefixes = append(prefixes, p)
		}
	}
	return prefixes, nil
}
