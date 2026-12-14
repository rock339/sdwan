//go:build !android && !ios

package main

import "flag"

// Config 是 agent 进程的启动配置。
type Config struct {
	Listen        string
	ControlURL    string
	Network       string
	MachineKey    string
	NodeKey       string
	Tun           string
	MTU           int
	RelayRegion   uint
	DNSHosts      string
	MetricsListen string
	LogLevel      string
}

func loadConfig(args []string) (Config, error) {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	cfg := Config{}
	fs.StringVar(&cfg.Listen, "listen", "0.0.0.0:41641", "本端 UDP 监听地址")
	fs.StringVar(&cfg.ControlURL, "control", "ws://127.0.0.1:8443", "控制面 WebSocket 地址")
	fs.StringVar(&cfg.Network, "network", "1", "网络名或数字 ID")
	fs.StringVar(&cfg.MachineKey, "machine-key", "machine.key", "机器私钥文件（Ed25519，不存在则生成）")
	fs.StringVar(&cfg.NodeKey, "node-key", "node.key", "节点私钥文件（X25519，不存在则生成）")
	fs.StringVar(&cfg.Tun, "tun", "sdwan0", "TUN 接口名")
	fs.IntVar(&cfg.MTU, "mtu", 1240, "内层 MTU")
	fs.UintVar(&cfg.RelayRegion, "relay-region", 1, "归属中继区域编号")
	fs.StringVar(&cfg.DNSHosts, "dns-hosts", "", "把虚拟域名写成 hosts 片段（供 systemd-resolved/dnsmasq 加载）")
	fs.StringVar(&cfg.MetricsListen, "metrics-listen", "", "Prometheus /metrics 监听地址（空表示关闭）")
	fs.StringVar(&cfg.LogLevel, "log-level", "info", "日志级别：debug/info/warn/error")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
