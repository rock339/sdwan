//go:build android

package platform

// NewTunProvider 返回 Android 下的 TUN 实现（VpnService detachFd）。
func NewTunProvider() TunProvider { panic("not implemented") }

// NewRouteManager 返回 Android 下的路由实现。
func NewRouteManager() RouteManager { panic("not implemented") }

// NewDNSManager 返回 Android 下的 DNS 接管实现。
func NewDNSManager() DNSManager { panic("not implemented") }

// NewKeyStore 返回 Android 下的密钥存储实现（Keystore 包裹的 AES-GCM 文件）。
func NewKeyStore() KeyStore { panic("not implemented") }
