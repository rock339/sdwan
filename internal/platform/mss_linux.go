//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"strconv"

	"sdwan/internal/proto"
)

// ApplyMSSClamp 在 mangle 表为接口钳制 TCP MSS：
// IPv4 取 MTU-40，IPv6 取 MTU-60，避免内层分片。
//
// 幂等：先 `-C` 检查，已存在则不重复插入。需要 iptables/ip6tables 与 NET_ADMIN，
// 因此不默认启用，由部署脚本或 OpenWrt 集成按需调用。
func ApplyMSSClamp(ctx context.Context, iface string, mtu int) error {
	if err := applyMSS(ctx, "iptables", iface, MSS(mtu, proto.FamilyV4)); err != nil {
		return err
	}
	return applyMSS(ctx, "ip6tables", iface, MSS(mtu, proto.FamilyV6))
}

func applyMSS(ctx context.Context, bin, iface string, mss int) error {
	if mss <= 0 || iface == "" {
		return nil
	}
	rule := []string{
		"-t", "mangle", "FORWARD",
		"-o", iface,
		"-p", "tcp",
		"--tcp-flags", "SYN,RST", "SYN",
		"-j", "TCPMSS", "--set-mss", strconv.Itoa(mss),
	}
	if _, err := commandRunner(ctx, bin, append([]string{"-C"}, rule...)...); err == nil {
		return nil // 已存在
	}
	_, err := commandRunner(ctx, bin, append([]string{"-A"}, rule...)...)
	return err
}
