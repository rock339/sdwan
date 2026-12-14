package com.sdwan.client

import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.sdwan.client.core.EngineStatus
import com.sdwan.client.core.NetConfig
import com.sdwan.client.core.PeerView
import com.sdwan.client.net.TunnelState
import com.sdwan.client.ui.ConnectionScreen
import com.sdwan.client.ui.LoginScreen
import com.sdwan.client.ui.NodeListScreen
import com.sdwan.client.ui.theme.SdwanTheme
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Compose UI 冒烟测试（androidTest）。
 * 本环境无 Android 模拟器/真机，未执行；在有设备的机器上运行：
 *   ./gradlew connectedDebugAndroidTest
 */
@RunWith(AndroidJUnit4::class)
class ScreensTest {

    @get:Rule
    val rule = createComposeRule()

    @Test
    fun loginFormAcceptsInputAndSubmits() {
        var submitted = false
        var server = "wss://"
        rule.setContent {
            SdwanTheme(darkTheme = false) {
                LoginScreen(
                    server = server,
                    network = "1",
                    busy = false,
                    error = null,
                    onServerChange = { server = it },
                    onNetworkChange = {},
                    onSubmit = { submitted = true },
                )
            }
        }

        rule.onNodeWithTag("login_server").assertIsDisplayed()
        rule.onNodeWithTag("login_server").performTextInput("control.example")
        rule.onNodeWithTag("login_network").performTextInput("2")
        rule.onNodeWithTag("login_submit").performClick()

        assertTrue(submitted)
    }

    @Test
    fun loginErrorIsVisible() {
        rule.setContent {
            SdwanTheme(darkTheme = false) {
                LoginScreen(
                    server = "wss://",
                    network = "1",
                    busy = false,
                    error = "控制面地址需以 ws:// 或 wss:// 开头",
                    onServerChange = {},
                    onNetworkChange = {},
                    onSubmit = {},
                )
            }
        }

        rule.onNodeWithText("控制面地址需以 ws:// 或 wss:// 开头").assertIsDisplayed()
    }

    @Test
    fun connectedStateShowsSelfAddrsAndDisconnect() {
        rule.setContent {
            SdwanTheme(darkTheme = false) {
                ConnectionScreen(
                    status = EngineStatus("connected", 5, 2, 1, listOf("10.0.0.2/32"), null),
                    tunnel = TunnelState.Active,
                    config = null,
                    busy = false,
                    error = null,
                    onConnect = {},
                    onDisconnect = {},
                    onRefresh = {},
                )
            }
        }

        rule.onNodeWithText("已连接").assertIsDisplayed()
        rule.onNodeWithText("10.0.0.2/32").assertIsDisplayed()
        rule.onNodeWithTag("action_disconnect").assertIsDisplayed()
    }

    @Test
    fun nodeListRendersPeers() {
        val config = NetConfig(
            version = 2,
            selfAddrs = listOf("10.0.0.2/32"),
            routes = emptyList(),
            dnsServers = emptyList(),
            peers = listOf(PeerView("YWJjZGVmZ2hpams=", listOf("10.0.0.3/32"), true, 1)),
            raw = "{}",
        )
        rule.setContent {
            SdwanTheme(darkTheme = false) {
                NodeListScreen(config = config, status = EngineStatus("connected", 2, 1, 1, listOf("10.0.0.2/32"), null))
            }
        }

        rule.onNodeWithText("YWJjZGVmZ2hp").assertIsDisplayed()
        rule.onNodeWithText("10.0.0.3/32").assertIsDisplayed()
    }
}
