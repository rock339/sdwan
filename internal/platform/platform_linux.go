//go:build linux && !android && !openwrt

package platform

// NewTunProvider 返回 Linux 下的 TUN 实现（/dev/net/tun）。
func NewTunProvider() TunProvider { panic("not implemented") }

// NewRouteManager 返回 Linux 下的路由实现。
func NewRouteManager() RouteManager { panic("not implemented") }

// NewDNSManager 返回 Linux 下的 DNS 接管实现。
func NewDNSManager() DNSManager { panic("not implemented") }

// NewKeyStore 返回 Linux 下的密钥存储实现（root 0600 文件，可选 TPM2）。
func NewKeyStore() KeyStore { panic("not implemented") }
