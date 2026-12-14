package com.sdwan.client

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.core.content.ContextCompat
import com.sdwan.client.core.SessionConfig
import com.sdwan.client.net.SdwanVpnService
import com.sdwan.client.ui.ConnectionScreen
import com.sdwan.client.ui.LoginScreen
import com.sdwan.client.ui.MainScaffold
import com.sdwan.client.ui.MainViewModel
import com.sdwan.client.ui.NodeListScreen
import com.sdwan.client.ui.TopBar
import com.sdwan.client.ui.theme.LocalSdwanColors
import com.sdwan.client.ui.theme.SdwanTheme

/**
 * 单 Activity + Compose：
 * 登录页负责控制面认证并取 netmap；连接页负责申请 VPN 授权并拉起前台服务。
 */
class MainActivity : ComponentActivity() {

    private val vm: MainViewModel by viewModels()
    private var pendingSession: SessionConfig? = null

    private val vpnPermission = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val session = pendingSession
        pendingSession = null
        if (session != null && result.resultCode == RESULT_OK) {
            startTunnelService(session)
        }
    }

    private val notificationPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) { }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            SdwanTheme {
                val ui by vm.ui.collectAsState()
                val status by vm.status.collectAsState()
                val tunnel by vm.tunnel.collectAsState()

                LaunchedEffect(ui.loggedIn) {
                    if (ui.loggedIn && ui.config == null) vm.refresh()
                }

                if (!ui.loggedIn) {
                    LoginRoot(
                        server = ui.server,
                        network = ui.network,
                        busy = ui.busy,
                        error = ui.error,
                        onServerChange = vm::onServerChange,
                        onNetworkChange = vm::onNetworkChange,
                        onSubmit = vm::login,
                    )
                } else {
                    var tab by remember { mutableIntStateOf(0) }
                    MainScaffold(
                        subtitle = ui.server,
                        selectedTab = tab,
                        onSelectTab = { tab = it },
                    ) {
                        when (tab) {
                            0 -> ConnectionScreen(
                                status = status,
                                tunnel = tunnel,
                                config = ui.config,
                                busy = ui.busy,
                                error = ui.error,
                                onConnect = ::requestConnect,
                                onDisconnect = ::disconnect,
                                onRefresh = vm::refresh,
                            )

                            else -> NodeListScreen(config = ui.config, status = status)
                        }
                    }
                }
            }
        }
    }

    private fun requestConnect() {
        val session = vm.sessionConfig() ?: return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        val consent = VpnService.prepare(this)
        if (consent != null) {
            pendingSession = session
            vpnPermission.launch(consent)
        } else {
            startTunnelService(session)
        }
    }

    private fun startTunnelService(session: SessionConfig) {
        val intent = Intent(this, SdwanVpnService::class.java).apply {
            action = SdwanVpnService.ACTION_CONNECT
            putExtra(SdwanVpnService.EXTRA_SESSION, session.toJson())
        }
        ContextCompat.startForegroundService(this, intent)
    }

    private fun disconnect() {
        val intent = Intent(this, SdwanVpnService::class.java).apply { action = SdwanVpnService.ACTION_DISCONNECT }
        startService(intent)
    }
}

@Composable
private fun LoginRoot(
    server: String,
    network: String,
    busy: Boolean,
    error: String?,
    onServerChange: (String) -> Unit,
    onNetworkChange: (String) -> Unit,
    onSubmit: () -> Unit,
) {
    val colors = LocalSdwanColors.current
    Surface(
        modifier = Modifier
            .fillMaxSize()
            .testTag("login_root"),
        color = colors.bgBase,
    ) {
        Column(modifier = Modifier.fillMaxWidth().statusBarsPadding()) {
            TopBar(subtitle = "移动端客户端 · v0.1.0")
            LoginScreen(
                server = server,
                network = network,
                busy = busy,
                error = error,
                onServerChange = onServerChange,
                onNetworkChange = onNetworkChange,
                onSubmit = onSubmit,
            )
        }
    }
}
