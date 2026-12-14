package com.sdwan.client.core

import com.sdwan.client.net.AndroidVpnPlatform
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** 桥接层 JSON 编解码与 CIDR 解析的纯 JVM 单测。 */
class BridgeConfigTest {

    @Test
    fun `cidr parsing handles v4 v6 and invalid input`() {
        assertEquals("10.0.0.2" to 32, AndroidVpnPlatform.splitCidr("10.0.0.2/32"))
        assertEquals("fd00::2" to 128, AndroidVpnPlatform.splitCidr("fd00::2/128"))
        assertNull(AndroidVpnPlatform.splitCidr("10.0.0.2"))
        assertNull(AndroidVpnPlatform.splitCidr("10.0.0.2/abc"))
    }

    @Test
    fun `netconfig parses netscape style payload`() {
        val json = """
            {"version":3,"selfAddrs":["10.0.0.2/32"],"routes":["10.0.0.3/32"],
             "dnsServers":["10.0.0.1"],
             "peers":[{"key":"YWJjZGVmZ2hpams=","addrs":["10.0.0.3/32"],"online":true,"endpoints":2}]}
        """.trimIndent()

        val config = NetConfig.parse(json)

        assertEquals(3L, config.version)
        assertEquals(listOf("10.0.0.2/32"), config.selfAddrs)
        assertEquals(1, config.peers.size)
        assertEquals("YWJjZGVmZ2hp", config.peers[0].shortKey)
        assertTrue(config.peers[0].online)
        assertEquals(json.trimIndent(), config.raw.trimIndent())
    }

    @Test
    fun `session config round trips through json and embeds tun fd at engine boundary`() {
        val net = NetConfig(1, listOf("10.0.0.2/32"), emptyList(), emptyList(), emptyList(), "{}")
        val session = SessionConfig("wss://c.example", "1", "bWFjaGluZQ==", "bm9kZQ==", 1240, "tun0", net)

        val restored = SessionConfig.fromJson(session.toJson())
        assertEquals(session.controlUrl, restored.controlUrl)
        assertEquals(session.network, restored.network)
        assertEquals(session.machineKey, restored.machineKey)

        assertTrue(session.engineJson(7).contains("\"tunFd\":7"))
        assertTrue(session.prepareJson().contains("\"controlUrl\":\"wss://c.example\""))
    }

    @Test
    fun `engine status defaults and error parsing`() {
        val ok = EngineStatus.parse("""{"state":"connected","netmapVersion":4,"peers":2,"activePaths":1}""")
        assertTrue(ok.isConnected)
        assertEquals(4L, ok.netmapVersion)
        assertNull(ok.error)

        val bad = EngineStatus.parse("""{"state":"error","error":"bind failed"}""")
        assertEquals("bind failed", bad.error)
    }
}
