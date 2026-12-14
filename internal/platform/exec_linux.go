//go:build linux && !android && !openwrt

package platform

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// commandFunc 执行一条系统命令并返回 stdout，便于测试替换。
type commandFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

var commandRunner commandFunc = defaultRunner

func defaultRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("platform: %s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// configureTun 给已创建的 TUN 配置地址、MTU 并拉起接口。
// 只依赖 iproute2；失败即返回错误，由调用方关闭设备。
func configureTun(ctx context.Context, name string, addrs []string, mtu int) error {
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		if _, err := commandRunner(ctx, "ip", "addr", "add", addr, "dev", name); err != nil {
			return err
		}
	}
	if mtu > 0 {
		if _, err := commandRunner(ctx, "ip", "link", "set", "dev", name, "mtu", itoa(mtu)); err != nil {
			return err
		}
	}
	_, err := commandRunner(ctx, "ip", "link", "set", "dev", name, "up")
	return err
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
