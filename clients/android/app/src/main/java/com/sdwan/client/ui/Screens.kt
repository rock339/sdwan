package com.sdwan.client.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.sdwan.client.core.EngineStatus
import com.sdwan.client.core.NetConfig
import com.sdwan.client.core.PeerView
import com.sdwan.client.net.TunnelState
import com.sdwan.client.ui.theme.DsRadius
import com.sdwan.client.ui.theme.DsSize
import com.sdwan.client.ui.theme.DsSpace
import com.sdwan.client.ui.theme.LocalSdwanColors
import com.sdwan.client.ui.theme.NumericStyle

/** 顶栏：标题 + 控制面地址；不透明背景 + 1px 底边框（禁止毛玻璃）。 */
@Composable
fun TopBar(subtitle: String) {
    val colors = LocalSdwanColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surface)
            .padding(horizontal = DsSpace.s4, vertical = DsSpace.s2)
            .statusBarsPadding(),
    ) {
        Text(
            text = "SD-WAN",
            style = MaterialTheme.typography.titleLarge,
            color = colors.textPrimary,
        )
        Text(
            text = subtitle,
            style = MaterialTheme.typography.bodySmall,
            color = colors.textMuted,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Spacer(Modifier.height(DsSpace.s1))
    }
}

/** 两个页签：连接 / 节点。点击高度 44dp。 */
@Composable
fun TabSwitcher(selected: Int, onSelect: (Int) -> Unit) {
    val colors = LocalSdwanColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surface)
            .padding(horizontal = DsSpace.s4),
    ) {
        listOf("连接", "节点").forEachIndexed { index, label ->
            val active = index == selected
            Column(
                modifier = Modifier
                    .weight(1f)
                    .height(DsSize.hitAreaMin)
                    .clickable { onSelect(index) }
                    .testTag(if (index == 0) "tab_connection" else "tab_nodes"),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text(
                    text = label,
                    style = MaterialTheme.typography.labelLarge,
                    color = if (active) colors.accent else colors.textSecondary,
                    fontWeight = if (active) FontWeight.Medium else FontWeight.Normal,
                )
                Spacer(Modifier.height(DsSpace.s1))
                Box(
                    modifier = Modifier
                        .width(DsSpace.s6)
                        .height(2.dp)
                        .background(if (active) colors.accent else Color.Transparent, RoundedCornerShape(DsRadius.r1)),
                )
            }
        }
    }
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(1.dp)
            .background(colors.border),
    )
}

/** 登录页：填写控制面地址与网络，登录即生成密钥并拉取 netmap。 */
@Composable
fun LoginScreen(
    server: String,
    network: String,
    busy: Boolean,
    error: String?,
    onServerChange: (String) -> Unit,
    onNetworkChange: (String) -> Unit,
    onSubmit: () -> Unit,
) {
    val colors = LocalSdwanColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = DsSpace.s4),
    ) {
        Spacer(Modifier.height(DsSpace.s8))
        Text(
            text = "连接到控制面",
            style = MaterialTheme.typography.displaySmall,
            color = colors.textPrimary,
        )
        Spacer(Modifier.height(DsSpace.s2))
        Text(
            text = "使用自研控制面认证；密钥保存在 Android Keystore。",
            style = MaterialTheme.typography.bodyMedium,
            color = colors.textSecondary,
        )
        Spacer(Modifier.height(DsSpace.s8))

        SectionCard(title = "控制面地址") {
            OutlinedTextField(
                value = server,
                onValueChange = onServerChange,
                modifier = Modifier
                    .fillMaxWidth()
                    .testTag("login_server"),
                singleLine = true,
                placeholder = { Text("wss://control.example") },
                textStyle = NumericStyle,
                shape = RoundedCornerShape(DsRadius.r2),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedBorderColor = colors.accent,
                    unfocusedBorderColor = colors.borderStrong,
                    focusedTextColor = colors.textPrimary,
                    unfocusedTextColor = colors.textPrimary,
                    cursorColor = colors.accent,
                ),
            )
            Spacer(Modifier.height(DsSpace.s3))
            Text(
                text = "网络名或数字 ID",
                style = MaterialTheme.typography.bodySmall,
                color = colors.textSecondary,
            )
            Spacer(Modifier.height(DsSpace.s1))
            OutlinedTextField(
                value = network,
                onValueChange = onNetworkChange,
                modifier = Modifier
                    .fillMaxWidth()
                    .testTag("login_network"),
                singleLine = true,
                placeholder = { Text("1") },
                textStyle = NumericStyle,
                shape = RoundedCornerShape(DsRadius.r2),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedBorderColor = colors.accent,
                    unfocusedBorderColor = colors.borderStrong,
                    focusedTextColor = colors.textPrimary,
                    unfocusedTextColor = colors.textPrimary,
                    cursorColor = colors.accent,
                ),
            )
        }

        if (error != null) {
            Spacer(Modifier.height(DsSpace.s4))
            ErrorBanner(error)
        }

        Spacer(Modifier.height(DsSpace.s6))
        PrimaryButton(
            text = if (busy) "正在获取配置…" else "登录",
            modifier = Modifier
                .fillMaxWidth()
                .testTag("login_submit"),
            enabled = !busy,
            onClick = onSubmit,
        )
        if (busy) {
            Spacer(Modifier.height(DsSpace.s4))
            CircularProgressIndicator(
                modifier = Modifier.height(DsSpace.s6),
                color = colors.accent,
                strokeWidth = 2.dp,
            )
        }
        Spacer(Modifier.height(DsSpace.s6))
        Text(
            text = "登录只读取网络视图，不会创建 VPN；点连接时系统会请求 VPN 授权。",
            style = MaterialTheme.typography.bodySmall,
            color = colors.textMuted,
        )
        Spacer(Modifier.height(DsSpace.s12))
    }
}

/** 连接状态页。 */
@Composable
fun ConnectionScreen(
    status: EngineStatus,
    tunnel: TunnelState,
    config: NetConfig?,
    busy: Boolean,
    error: String?,
    onConnect: () -> Unit,
    onDisconnect: () -> Unit,
    onRefresh: () -> Unit,
) {
    val colors = LocalSdwanColors.current
    val running = tunnel is TunnelState.Active || status.state == "connected"
    val stateText = when {
        tunnel is TunnelState.Establishing -> "正在建立隧道"
        tunnel is TunnelState.Failed -> "连接失败"
        status.state == "connected" -> "已连接"
        status.state == "error" -> "引擎异常"
        running -> "已连接"
        else -> "未连接"
    }
    val stateColor = when {
        tunnel is TunnelState.Failed || status.state == "error" -> colors.danger
        status.state == "connected" || running -> colors.success
        else -> colors.textMuted
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .verticalScroll(rememberScrollState())
            .padding(DsSpace.s4),
    ) {
        SectionCard(title = "连接状态") {
            Row(verticalAlignment = Alignment.CenterVertically) {
                StatusDot(stateColor)
                Spacer(Modifier.width(DsSpace.s2))
                Text(
                    text = stateText,
                    style = MaterialTheme.typography.titleLarge,
                    color = colors.textPrimary,
                )
            }
            Spacer(Modifier.height(DsSpace.s2))
            Text(
                text = "隧道、握手与选路全部由 Go 引擎完成，移动端只负责系统集成。",
                style = MaterialTheme.typography.bodySmall,
                color = colors.textSecondary,
            )
            if (status.error != null) {
                Spacer(Modifier.height(DsSpace.s3))
                ErrorBanner(status.error)
            }
        }

        Spacer(Modifier.height(DsSpace.s4))

        SectionCard(title = "本机虚拟地址") {
            val addrs = status.selfAddrs.ifEmpty { config?.selfAddrs.orEmpty() }
            if (addrs.isEmpty()) {
                Text("尚未分配", style = MaterialTheme.typography.bodyMedium, color = colors.textMuted)
            } else {
                addrs.forEach { addr ->
                    Text(addr, style = NumericStyle, color = colors.textPrimary)
                }
            }
        }

        Spacer(Modifier.height(DsSpace.s4))

        SectionCard(title = "运行指标") {
            LabelValueRow("节点数", status.peers.toString(), mono = true)
            LabelValueRow("生效路径", status.activePaths.toString(), mono = true)
            LabelValueRow("网络版本", status.netmapVersion.toString(), mono = true)
            LabelValueRow("路由条数", (config?.routes?.size ?: 0).toString(), mono = true)
        }

        if (error != null) {
            Spacer(Modifier.height(DsSpace.s4))
            ErrorBanner(error)
        }

        Spacer(Modifier.height(DsSpace.s6))
        Row(horizontalArrangement = Arrangement.spacedBy(DsSpace.s3)) {
            if (running) {
                PrimaryButton(
                    text = "断开",
                    modifier = Modifier
                        .weight(1f)
                        .testTag("action_disconnect"),
                    onClick = onDisconnect,
                )
            } else {
                PrimaryButton(
                    text = if (tunnel is TunnelState.Establishing) "连接中…" else "连接",
                    modifier = Modifier
                        .weight(1f)
                        .testTag("action_connect"),
                    enabled = !busy && tunnel !is TunnelState.Establishing,
                    onClick = onConnect,
                )
            }
            SecondaryButton(
                text = "刷新配置",
                modifier = Modifier
                    .weight(1f)
                    .testTag("action_refresh"),
                enabled = !busy,
                onClick = onRefresh,
            )
        }
        Spacer(Modifier.height(DsSpace.s8))
    }
}

/** 节点列表页。 */
@Composable
fun NodeListScreen(config: NetConfig?, status: EngineStatus) {
    val colors = LocalSdwanColors.current
    val peers = config?.peers.orEmpty()

    LazyColumn(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = DsSpace.s4),
        verticalArrangement = Arrangement.spacedBy(DsSpace.s4),
    ) {
        item {
            Spacer(Modifier.height(DsSpace.s4))
            SectionCard(title = "本机") {
                val addrs = status.selfAddrs.ifEmpty { config?.selfAddrs.orEmpty() }
                Text(
                    text = addrs.joinToString("  ").ifEmpty { "尚未分配" },
                    style = NumericStyle,
                    color = colors.textPrimary,
                )
                Spacer(Modifier.height(DsSpace.s1))
                Text(
                    text = "网络版本 ${status.netmapVersion}",
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.textMuted,
                )
            }
        }

        if (peers.isEmpty()) {
            item {
                SectionCard {
                    Text(
                        text = "暂无其他节点。控制面加入新设备后，刷新配置即可看到。",
                        style = MaterialTheme.typography.bodyMedium,
                        color = colors.textSecondary,
                    )
                }
            }
        }

        items(peers, key = { it.key }) { peer ->
            PeerRow(peer)
        }

        item {
            Spacer(Modifier.height(DsSpace.s12))
        }
    }
}

@Composable
private fun PeerRow(peer: PeerView) {
    val colors = LocalSdwanColors.current
    SectionCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            StatusDot(if (peer.online) colors.success else colors.textMuted)
            Spacer(Modifier.width(DsSpace.s2))
            Text(
                text = peer.shortKey,
                style = NumericStyle,
                color = colors.textPrimary,
            )
            Spacer(Modifier.weight(1f))
            Text(
                text = if (peer.online) "在线" else "离线",
                style = MaterialTheme.typography.bodySmall,
                color = if (peer.online) colors.success else colors.textMuted,
            )
        }
        Spacer(Modifier.height(DsSpace.s2))
        if (peer.addrs.isEmpty()) {
            Text("无虚拟地址", style = MaterialTheme.typography.bodySmall, color = colors.textMuted)
        } else {
            peer.addrs.forEach { addr ->
                Text(addr, style = NumericStyle, color = colors.textSecondary)
            }
        }
        Spacer(Modifier.height(DsSpace.s1))
        Text(
            text = "候选端点 ${peer.endpoints}",
            style = MaterialTheme.typography.bodySmall,
            color = colors.textMuted,
        )
    }
}

/** 页面容器：Surface + 顶栏 + 页签 + 内容。 */
@Composable
fun MainScaffold(
    subtitle: String,
    selectedTab: Int,
    onSelectTab: (Int) -> Unit,
    content: @Composable () -> Unit,
) {
    val colors = LocalSdwanColors.current
    Surface(modifier = Modifier.fillMaxSize(), color = colors.bgBase) {
        Column {
            TopBar(subtitle)
            TabSwitcher(selectedTab, onSelectTab)
            Box(modifier = Modifier.weight(1f)) { content() }
            Spacer(Modifier.navigationBarsPadding())
        }
    }
}
