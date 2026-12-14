package com.sdwan.client.net

import com.sdwan.client.core.EngineFacade
import com.sdwan.client.core.NetConfig
import com.sdwan.client.core.SessionConfig
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/** 隧道生命周期状态，UI 与单测共用。 */
sealed interface TunnelState {
    data object Idle : TunnelState
    data object Establishing : TunnelState
    data object Active : TunnelState
    data class Failed(val message: String) : TunnelState
}

/**
 * VpnService 提供给控制器的平台能力。
 * 真实实现见 [AndroidVpnPlatform]，单测用 Fake 替代（不依赖 Android 运行时）。
 */
interface TunnelPlatform {
    /** 建立 TUN 并返回 detachFd() 后的文件描述符；失败抛异常。 */
    fun establish(config: NetConfig): Int

    /** 关闭隧道（VpnService 场景下由 stopSelf/系统回收兜底）。 */
    fun closeTunnel()

    /** 把 Go 创建的 socket 从 VPN 路由中排除。 */
    fun protect(fd: Int): Boolean
}

/**
 * 隧道控制器：Android 侧唯一的生命周期编排，服务与单测都跑这段逻辑。
 *
 * 顺序固定为：establish() → 注册 protect → engine.start(fd)。
 * 任一步失败都必须回滚到 Idle，避免 VpnService 泄漏。
 */
class TunnelController(
    private val platform: TunnelPlatform,
    private val engine: EngineFacade,
    private val stateSink: MutableStateFlow<TunnelState> = TunnelStateBus.state,
) {

    val state: StateFlow<TunnelState> = stateSink.asStateFlow()

    @Synchronized
    fun start(session: SessionConfig): Result<Unit> {
        if (stateSink.value is TunnelState.Active) {
            return Result.failure(IllegalStateException("隧道已在运行"))
        }
        stateSink.value = TunnelState.Establishing

        val fd = try {
            platform.establish(session.netConfig)
        } catch (t: Throwable) {
            stateSink.value = TunnelState.Failed(t.message ?: "建立 TUN 失败")
            return Result.failure(t)
        }

        engine.setProtector(platform::protect)

        return try {
            engine.start(session.engineJson(fd))
            stateSink.value = TunnelState.Active
            Result.success(Unit)
        } catch (t: Throwable) {
            platform.closeTunnel()
            engine.stop()
            stateSink.value = TunnelState.Failed(t.message ?: "启动引擎失败")
            Result.failure(t)
        }
    }

    @Synchronized
    fun stop() {
        if (stateSink.value is TunnelState.Idle) return
        runCatching { engine.stop() }
        runCatching { platform.closeTunnel() }
        stateSink.value = TunnelState.Idle
    }

    /** 系统撤销 VPN 授权（用户在其他应用里断开）时调用。 */
    fun onRevoke() = stop()
}
