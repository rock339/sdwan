// Package sdwanmobile 是移动端（Android/iOS）与 Go 引擎之间的桥接层。
//
// 设计约束：
//   - 协议、选路、隧道、ACL、netmap 全部复用 internal/agent，本包只做"外壳装配"：
//     把系统提供的 TUN（Android fd / iOS packetFlow）适配成 platform.TunProvider，
//     把 VpnService.protect / NE 的 socket 语义适配成 UDP 监听器。
//   - 所有导出符号都使用 gomobile bind 支持的类型（string/[]byte/int/bool/error/interface），
//     参数与返回值序列化为 JSON，避免 gomobile 不支持 map/泛型。
//   - 密钥不落 Go 侧磁盘：由 Android Keystore / iOS Keychain 保存后以 base64 传入，
//     与 cmd/agent 的"文件密钥"路径互不影响。
package sdwanmobile

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/netmap"
	"sdwan/internal/proto"
)

// 桥接层错误。
var (
	ErrInvalidConfig = errors.New("sdwanmobile: invalid config")
	ErrAlreadyRun    = errors.New("sdwanmobile: already running")
	ErrNotRunning    = errors.New("sdwanmobile: not running")
	ErrNoTun         = errors.New("sdwanmobile: tun not provided")
)

// Config 由 Kotlin/Swift 以 JSON 传入。
type Config struct {
	// ControlURL 形如 wss://control.example 或 ws://10.0.2.2:8443。
	ControlURL string `json:"controlUrl"`
	// Network 是网络名或数字 ID。
	Network string `json:"network"`
	// MachineKey 是 base64(Ed25519 私钥 64B)，用于控制面挑战签名。
	MachineKey string `json:"machineKey"`
	// NodeKey 是 base64(X25519 私钥 32B)，用于 Noise 握手与中继寻址。
	NodeKey string `json:"nodeKey"`
	// Listen 是本端 UDP 监听地址；空则 "0.0.0.0:41641"。
	Listen string `json:"listen"`
	// MTU 是内层 MTU；0 则使用平台最优值（1240）。
	MTU int `json:"mtu"`
	// TunFD 是 Android VpnService.detachFd() 得到的 fd；0 表示未提供。
	TunFD int `json:"tunFd"`
	// TunName 是接口名（仅用于日志/状态展示）。
	TunName string `json:"tunName"`
}

func (c *Config) validate() error {
	if c.ControlURL == "" {
		return fmt.Errorf("%w: controlUrl 为空", ErrInvalidConfig)
	}
	if c.Network == "" {
		return fmt.Errorf("%w: network 为空", ErrInvalidConfig)
	}
	if c.Listen == "" {
		c.Listen = "0.0.0.0:41641"
	}
	if c.MTU <= 0 {
		c.MTU = 1240
	}
	return nil
}

// keys 把 base64 字符串解析成引擎需要的私钥/公钥对。
func (c Config) keys() (ed25519.PrivateKey, proto.NodeKey, proto.NodeKey, error) {
	var zero proto.NodeKey

	rawMachine, err := base64.StdEncoding.DecodeString(c.MachineKey)
	if err != nil || len(rawMachine) != ed25519.PrivateKeySize {
		return nil, zero, zero, fmt.Errorf("%w: machineKey 需为 base64(64B Ed25519)", ErrInvalidConfig)
	}
	machine := ed25519.PrivateKey(append([]byte(nil), rawMachine...))

	rawNode, err := base64.StdEncoding.DecodeString(c.NodeKey)
	if err != nil || len(rawNode) != 32 {
		return nil, zero, zero, fmt.Errorf("%w: nodeKey 需为 base64(32B X25519)", ErrInvalidConfig)
	}
	var nodePriv proto.NodeKey
	copy(nodePriv[:], rawNode)

	pub, err := curve25519.X25519(nodePriv[:], curve25519.Basepoint)
	if err != nil {
		return nil, zero, zero, fmt.Errorf("%w: nodeKey 非法: %v", ErrInvalidConfig, err)
	}
	var nodePub proto.NodeKey
	copy(nodePub[:], pub)

	return machine, nodePriv, nodePub, nil
}

// NetInfo 是 Prepare 的结果，供系统侧配置 VPN 接口（地址/路由/DNS）。
// Android 用它构造 VpnService.Builder，iOS 用它构造 NEPacketTunnelNetworkSettings。
type NetInfo struct {
	Version    uint64     `json:"version"`
	SelfAddrs  []string   `json:"selfAddrs"` // CIDR 文本（/32 或 /128）
	Routes     []string   `json:"routes"`    // 需要送进隧道的网段
	DNSServers []string   `json:"dnsServers"`
	Peers      []PeerInfo `json:"peers"`
}

// PeerInfo 是节点列表页使用的对端视图。
type PeerInfo struct {
	Key       string   `json:"key"` // base64，界面只展示前 8 字节
	Addrs     []string `json:"addrs"`
	Online    bool     `json:"online"`
	Endpoints int      `json:"endpoints"`
}

// netInfoFromMap 汇总"要进隧道的地址与路由"。
// 与 internal/agent 的 routesForMap 保持同一口径：对端 /32、/128 + 控制面下发的子网路由。
func netInfoFromMap(m netmap.Map) NetInfo {
	info := NetInfo{Version: m.Version}
	for _, p := range m.Self.Addrs {
		info.SelfAddrs = append(info.SelfAddrs, p.String())
	}
	seen := make(map[netip.Prefix]struct{})
	addRoute := func(p netip.Prefix) {
		if !p.IsValid() {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		info.Routes = append(info.Routes, p.String())
	}
	for _, peer := range m.Peers {
		for _, p := range peer.Addrs {
			addRoute(p)
		}
		pi := PeerInfo{Key: base64.StdEncoding.EncodeToString(peer.Key[:]), Online: peer.Online}
		for _, p := range peer.Addrs {
			pi.Addrs = append(pi.Addrs, p.String())
		}
		for _, ep := range peer.Endpoints {
			if ep.Addr.IsValid() && ep.Port != 0 {
				pi.Endpoints++
			}
		}
		info.Peers = append(info.Peers, pi)
	}
	for _, r := range m.Routes {
		addRoute(r.Dst)
	}
	for _, s := range m.DNS.Servers {
		info.DNSServers = append(info.DNSServers, s.String())
	}
	return info
}

// runtimeStatus 是连接状态页的数据源，JSON 序列化后回调给 Kotlin/Swift。
type runtimeStatus struct {
	State         string   `json:"state"` // stopped/connecting/connected/error
	NetmapVersion uint64   `json:"netmapVersion"`
	Peers         int      `json:"peers"`
	ActivePaths   int      `json:"activePaths"`
	SelfAddrs     []string `json:"selfAddrs"`
	Error         string   `json:"error,omitempty"`
}

func statusJSON(s runtimeStatus) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `{"state":"error","error":"status marshal failed"}`
	}
	return string(b)
}
