//go:build openwrt

package platform

// NewTunProvider 返回 OpenWrt 下的 TUN 实现（sdwan0，纯用户态）。
func NewTunProvider() TunProvider { panic("not implemented") }

// NewRouteManager 返回 OpenWrt 下的路由实现（独立路由表 + ip rule）。
func NewRouteManager() RouteManager { panic("not implemented") }

// NewDNSManager 返回 OpenWrt 下的 DNS 接管实现（dnsmasq 分域转发）。
func NewDNSManager() DNSManager { panic("not implemented") }

// NewKeyStore 返回 OpenWrt 下的密钥存储实现。
func NewKeyStore() KeyStore { panic("not implemented") }
