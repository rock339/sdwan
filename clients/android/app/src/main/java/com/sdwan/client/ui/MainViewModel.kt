package com.sdwan.client.ui

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.sdwan.client.core.EngineStatusBus
import com.sdwan.client.core.GoEngine
import com.sdwan.client.core.KeyMaterial
import com.sdwan.client.core.NetConfig
import com.sdwan.client.core.SecureStore
import com.sdwan.client.core.SessionConfig
import com.sdwan.client.net.TunnelState
import com.sdwan.client.net.TunnelStateBus
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** 登录页/连接页的可变状态。 */
data class UiState(
    val server: String = "wss://",
    val network: String = "1",
    val loggedIn: Boolean = false,
    val config: NetConfig? = null,
    val busy: Boolean = false,
    val error: String? = null,
)

/**
 * 界面状态与引擎调用的唯一入口。
 * 网络与 netmap 拉取都切到 IO 线程；Go 引擎状态经 [EngineStatusBus] 回传。
 */
class MainViewModel(app: Application) : AndroidViewModel(app) {

    private val store = SecureStore(app)
    private val engine = GoEngine()

    private val _ui = MutableStateFlow(UiState())
    val ui: StateFlow<UiState> = _ui.asStateFlow()

    val status: StateFlow<com.sdwan.client.core.EngineStatus> = EngineStatusBus.status
    val tunnel: StateFlow<TunnelState> = TunnelStateBus.state

    init {
        val server = store.get(SecureStore.KEY_CONTROL_URL)
        val network = store.get(SecureStore.KEY_NETWORK)
        ensureKeys()
        if (server != null) {
            _ui.value = _ui.value.copy(server = server, network = network ?: "1", loggedIn = true)
            refresh()
        }
    }

    fun onServerChange(value: String) {
        _ui.value = _ui.value.copy(server = value, error = null)
    }

    fun onNetworkChange(value: String) {
        _ui.value = _ui.value.copy(network = value, error = null)
    }

    /** 登录 = 校验输入 + 拉取一次 netmap（不建立 VPN）。 */
    fun login() {
        val state = _ui.value
        val server = state.server.trim()
        val network = state.network.trim()
        if (!server.startsWith("ws://") && !server.startsWith("wss://")) {
            _ui.value = state.copy(error = "控制面地址需以 ws:// 或 wss:// 开头")
            return
        }
        if (network.isEmpty()) {
            _ui.value = state.copy(error = "网络 ID 不能为空")
            return
        }
        _ui.value = state.copy(busy = true, error = null)
        viewModelScope.launch {
            val result = runCatching {
                withContext(Dispatchers.IO) {
                    val cfg = buildSession(server, network, config = null)
                    NetConfig.parse(engine.prepare(cfg.prepareJson()))
                }
            }
            result.onSuccess { config ->
                store.put(SecureStore.KEY_CONTROL_URL, server)
                store.put(SecureStore.KEY_NETWORK, network)
                _ui.value = _ui.value.copy(
                    loggedIn = true,
                    config = config,
                    busy = false,
                    error = null,
                )
            }.onFailure { err ->
                _ui.value = _ui.value.copy(busy = false, error = err.message ?: "登录失败")
            }
        }
    }

    /** 重新拉取 netmap（网络里新增节点/路由后使用）。 */
    fun refresh() {
        val state = _ui.value
        if (!state.loggedIn || state.busy) return
        _ui.value = state.copy(busy = true, error = null)
        viewModelScope.launch {
            runCatching {
                withContext(Dispatchers.IO) { NetConfig.parse(engine.prepare(buildSession(state.server, state.network, null).prepareJson())) }
            }.onSuccess { config ->
                _ui.value = _ui.value.copy(config = config, busy = false)
            }.onFailure { err ->
                _ui.value = _ui.value.copy(busy = false, error = err.message ?: "刷新失败")
            }
        }
    }

    /** 交给 MainActivity 构造 Intent 的会话参数；缺少密钥或配置时返回 null。 */
    fun sessionConfig(): SessionConfig? {
        val state = _ui.value
        val config = state.config ?: return null
        return runCatching { buildSession(state.server, state.network, config) }.getOrNull()
    }

    fun logout() {
        viewModelScope.launch {
            withContext(Dispatchers.IO) { runCatching { engine.stop() } }
            store.clear()
            ensureKeys()
            _ui.value = UiState()
        }
    }

    private fun buildSession(server: String, network: String, config: NetConfig?): SessionConfig {
        val machineKey = store.get(SecureStore.KEY_MACHINE_KEY) ?: error("机器密钥缺失")
        val nodeKey = store.get(SecureStore.KEY_NODE_KEY) ?: error("节点密钥缺失")
        return SessionConfig(
            controlUrl = server,
            network = network,
            machineKey = machineKey,
            nodeKey = nodeKey,
            mtu = 1240,
            tunName = "tun0",
            netConfig = config ?: EMPTY_CONFIG,
        )
    }

    private fun ensureKeys() {
        if (store.get(SecureStore.KEY_MACHINE_KEY) != null && store.get(SecureStore.KEY_NODE_KEY) != null) {
            return
        }
        val material = KeyMaterial.parse(runCatching { engine.generateKeys() }.getOrElse {
            // 密钥生成失败时保持未登录，等用户重试。
            return
        })
        store.put(SecureStore.KEY_MACHINE_KEY, material.machineKey)
        store.put(SecureStore.KEY_NODE_KEY, material.nodeKey)
    }

    companion object {
        /** 登录阶段还没有接口配置；连接前会用 refresh 结果替换。 */
        private val EMPTY_CONFIG = NetConfig(0, emptyList(), emptyList(), emptyList(), emptyList(), "{}")
    }
}
