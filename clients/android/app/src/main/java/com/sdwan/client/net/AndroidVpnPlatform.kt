package com.sdwan.client.net

import android.net.VpnService
import com.sdwan.client.core.NetConfig
import kotlinx.coroutines.flow.MutableStateFlow

/** 服务与 UI 共享的隧道状态。 */
object TunnelStateBus {
    val state = MutableStateFlow<TunnelState>(TunnelState.Idle)
}

/**
 * VpnService.Builder 的薄封装：地址、路由、DNS、MTU 全部在 establish 前一次性下发。
 *
 * 关键点：
 * - `addDisallowedApplication(自身包名)` 让控制面/中继/TCP 连接不走隧道，
 *   与 protect() 一起构成防回环双保险（Android 无法在运行期改路由）；
 * - `detachFd()` 后 fd 所有权交给 Go，Java 侧不再持有 ParcelFileDescriptor。
 */
class AndroidVpnPlatform(
    private val service: VpnService,
    private val sessionName: String = "SD-WAN",
) : TunnelPlatform {

    override fun establish(config: NetConfig): Int {
        val builder = service.Builder()
            .setSession(sessionName)
            .setMtu(DEFAULT_MTU)

        for (cidr in config.selfAddrs) {
            val (addr, prefix) = splitCidr(cidr) ?: continue
            builder.addAddress(addr, prefix)
        }
        for (cidr in config.routes) {
            val (addr, prefix) = splitCidr(cidr) ?: continue
            builder.addRoute(addr, prefix)
        }
        for (dns in config.dnsServers) {
            runCatching { builder.addDnsServer(dns) }
        }
        runCatching { builder.addDisallowedApplication(service.packageName) }

        val pfd = builder.establish() ?: error("VpnService.establish() 返回 null（用户未授权）")
        return pfd.detachFd()
    }

    override fun closeTunnel() {
        // TUN fd 已交给 Go，Go 侧关闭即释放；VpnService 随 stopSelf 撤销。
    }

    override fun protect(fd: Int): Boolean = runCatching { service.protect(fd) }.getOrDefault(false)

    companion object {
        /** 内层 MTU：外层 1280，预留 24B 隧道头 + 16B AEAD 标签。 */
        const val DEFAULT_MTU = 1240

        /** "10.0.0.2/32" → ("10.0.0.2", 32)。 */
        fun splitCidr(cidr: String): Pair<String, Int>? {
            val idx = cidr.lastIndexOf('/')
            if (idx <= 0) return null
            val prefix = cidr.substring(idx + 1).toIntOrNull() ?: return null
            return cidr.substring(0, idx) to prefix
        }
    }
}
