package com.sdwan.client.net

import com.sdwan.client.core.EngineFacade
import com.sdwan.client.core.NetConfig
import com.sdwan.client.core.PeerView
import com.sdwan.client.core.SessionConfig
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * VpnService 生命周期单测：不依赖 Android 运行时，用 Fake 平台验证
 * establish → protect → engine.start 的顺序、失败回滚与撤销清理。
 */
class TunnelControllerTest {

    private val sampleNetConfig = NetConfig(
        version = 7,
        selfAddrs = listOf("10.0.0.2/32", "fd00::2/128"),
        routes = listOf("10.0.0.3/32"),
        dnsServers = listOf("10.0.0.1"),
        peers = listOf(PeerView("peerkey", listOf("10.0.0.3/32"), true, 1)),
        raw = """{"version":7}""",
    )

    private val session = SessionConfig(
        controlUrl = "wss://control.example",
        network = "1",
        machineKey = "bWFjaGluZQ==",
        nodeKey = "bm9kZQ==",
        mtu = 1240,
        tunName = "tun0",
        netConfig = sampleNetConfig,
    )

    @Test
    fun `start establishes tun and passes fd to engine`() {
        val platform = FakePlatform(fd = 42)
        val engine = FakeEngine()
        val flow = MutableStateFlow<TunnelState>(TunnelState.Idle)
        val controller = TunnelController(platform, engine, flow)

        val result = controller.start(session)

        assertTrue(result.isSuccess)
        assertEquals(1, platform.establishCount)
        assertEquals(42, engine.startedTunFd)
        assertTrue(engine.startedJson!!.contains("\"tunFd\":42"))
        assertEquals(TunnelState.Active, flow.value)
        assertEquals(1, engine.protectorRegistrations)
    }

    @Test
    fun `establish failure keeps engine stopped and reports error`() {
        val platform = FakePlatform().apply { establishError = IllegalStateException("未授权") }
        val engine = FakeEngine()
        val flow = MutableStateFlow<TunnelState>(TunnelState.Idle)
        val controller = TunnelController(platform, engine, flow)

        val result = controller.start(session)

        assertTrue(result.isFailure)
        assertEquals(0, engine.startCalls)
        assertTrue(flow.value is TunnelState.Failed)
        assertEquals("未授权", (flow.value as TunnelState.Failed).message)
    }

    @Test
    fun `engine start failure rolls back tunnel`() {
        val platform = FakePlatform()
        val engine = FakeEngine().apply { startError = RuntimeException("bind failed") }
        val flow = MutableStateFlow<TunnelState>(TunnelState.Idle)
        val controller = TunnelController(platform, engine, flow)

        val result = controller.start(session)

        assertTrue(result.isFailure)
        assertEquals(1, platform.closeCount)
        assertEquals(0, flow.value.let { if (it is TunnelState.Active) 1 else 0 })
        assertTrue(flow.value is TunnelState.Failed)
    }

    @Test
    fun `stop is idempotent and revoke reuses stop path`() {
        val platform = FakePlatform()
        val engine = FakeEngine()
        val flow = MutableStateFlow<TunnelState>(TunnelState.Idle)
        val controller = TunnelController(platform, engine, flow)

        controller.start(session)
        controller.stop()

        assertEquals(1, engine.stopCalls)
        assertEquals(1, platform.closeCount)
        assertEquals(TunnelState.Idle, flow.value)

        controller.stop()
        assertEquals(1, engine.stopCalls)

        controller.start(session)
        controller.onRevoke()
        assertEquals(TunnelState.Idle, flow.value)
        assertEquals(2, engine.stopCalls)
    }

    @Test
    fun `second start while active is rejected`() {
        val platform = FakePlatform()
        val engine = FakeEngine()
        val flow = MutableStateFlow<TunnelState>(TunnelState.Idle)
        val controller = TunnelController(platform, engine, flow)

        controller.start(session)
        val second = controller.start(session)

        assertFalse(second.isSuccess)
        assertEquals(1, platform.establishCount)
        assertEquals(1, engine.startCalls)
    }

    @Test
    fun `protector delegates to vpn service and is wired before start`() {
        val platform = FakePlatform()
        val engine = FakeEngine()
        val controller = TunnelController(platform, engine, MutableStateFlow(TunnelState.Idle))

        controller.start(session)
        val protector = engine.currentProtector()
        assertTrue(protector.invoke(7))
        assertEquals(1, platform.protectCount)
    }

    private class FakePlatform(private val fd: Int = 42) : TunnelPlatform {
        var establishCount = 0
        var closeCount = 0
        var protectCount = 0
        var establishError: Throwable? = null

        override fun establish(config: NetConfig): Int {
            establishCount++
            establishError?.let { throw it }
            return fd
        }

        override fun closeTunnel() {
            closeCount++
        }

        override fun protect(fd: Int): Boolean {
            protectCount++
            return true
        }
    }

    private class FakeEngine : EngineFacade {
        var startedJson: String? = null
        var startedTunFd: Int = -1
        var startCalls = 0
        var stopCalls = 0
        var protectorRegistrations = 0
        var startError: Throwable? = null
        private var protector: ((Int) -> Boolean)? = null

        override fun generateKeys(): String = "{}"
        override fun prepare(configJson: String): String = "{}"

        override fun start(configJson: String) {
            startCalls++
            startError?.let { throw it }
            startedJson = configJson
            startedTunFd = Regex("\"tunFd\":(\\d+)").find(configJson)?.groupValues?.get(1)?.toInt() ?: -1
        }

        override fun stop() {
            stopCalls++
        }

        override fun status(): String = "{}"

        override fun setProtector(protector: (Int) -> Boolean) {
            protectorRegistrations++
            this.protector = protector
        }

        override fun setLogger(logger: (String) -> Unit) = Unit
        override fun setStatusListener(listener: (String) -> Unit) = Unit

        fun currentProtector(): (Int) -> Boolean = protector ?: error("protector 未注册")
    }
}
