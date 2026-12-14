//go:build darwin && !ios

package platform

// NewTunProvider 返回 macOS 下的 TUN 实现（非商店 utun / 商店 Network Extension）。
func NewTunProvider() TunProvider { panic("not implemented") }

// NewRouteManager 返回 macOS 下的路由实现。
func NewRouteManager() RouteManager { panic("not implemented") }

// NewDNSManager 返回 macOS 下的 DNS 接管实现。
func NewDNSManager() DNSManager { panic("not implemented") }

// NewKeyStore 返回 macOS 下的密钥存储实现（Keychain，App 与扩展共享）。
func NewKeyStore() KeyStore { panic("not implemented") }
