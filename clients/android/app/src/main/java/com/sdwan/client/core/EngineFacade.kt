package com.sdwan.client.core

import com.sdwan.sdwanmobile.Logger
import com.sdwan.sdwanmobile.Protector
import com.sdwan.sdwanmobile.Sdwanmobile
import org.json.JSONArray
import org.json.JSONObject

/**
 * 引擎门面：把 gomobile 生成的静态方法收敛到一个接口，便于单测替换。
 */
interface EngineFacade {
    fun generateKeys(): String
    fun prepare(configJson: String): String
    fun start(configJson: String)
    fun stop()
    fun status(): String
    fun setProtector(protector: (Int) -> Boolean)
    fun setLogger(logger: (String) -> Unit)
    fun setStatusListener(listener: (String) -> Unit)
}

/**
 * 真实实现，直接调用 AAR 中的 `com.sdwan.sdwanmobile.Sdwanmobile`。
 * 所有方法都可能抛异常（gomobile 把 Go error 映射为 Java Exception）。
 */
class GoEngine : EngineFacade {
    override fun generateKeys(): String = Sdwanmobile.generateKeys()

    override fun prepare(configJson: String): String = Sdwanmobile.prepare(configJson)

    override fun start(configJson: String) {
        Sdwanmobile.start(configJson)
    }

    override fun stop() {
        Sdwanmobile.stop()
    }

    override fun status(): String = Sdwanmobile.status()

    override fun setProtector(protector: (Int) -> Boolean) {
        Sdwanmobile.setProtector(object : Protector {
            override fun protect(fd: Long): Boolean = protector(fd.toInt())
        })
    }

    override fun setLogger(logger: (String) -> Unit) {
        Sdwanmobile.setLogger(object : Logger {
            override fun log(msg: String?) = logger(msg ?: "")
        })
    }

    override fun setStatusListener(listener: (String) -> Unit) {
        Sdwanmobile.setStatusListener(object : com.sdwan.sdwanmobile.StatusListener {
            override fun onStatus(json: String?) = listener(json ?: "{}")
        })
    }
}

/** 节点列表中的一行。 */
data class PeerView(
    val key: String,
    val addrs: List<String>,
    val online: Boolean,
    val endpoints: Int,
) {
    /** 界面上只展示公钥前 8 字节（base64 前 12 字符）。 */
    val shortKey: String get() = if (key.length > 12) key.substring(0, 12) else key
}

/**
 * Prepare 的结果：建立隧道前必须交给系统（VpnService.Builder / NE settings）的配置。
 * raw 保留原始 JSON，便于整体传给前台服务。
 */
data class NetConfig(
    val version: Long,
    val selfAddrs: List<String>,
    val routes: List<String>,
    val dnsServers: List<String>,
    val peers: List<PeerView>,
    val raw: String,
) {
    companion object {
        fun parse(json: String): NetConfig {
            val obj = JSONObject(json)
            return NetConfig(
                version = obj.optLong("version"),
                selfAddrs = obj.stringList("selfAddrs"),
                routes = obj.stringList("routes"),
                dnsServers = obj.stringList("dnsServers"),
                peers = obj.optJSONArray("peers").peerList(),
                raw = json,
            )
        }
    }
}

/** 引擎运行状态（与 Go 侧 Status 结构对应）。 */
data class EngineStatus(
    val state: String,
    val netmapVersion: Long,
    val peers: Int,
    val activePaths: Int,
    val selfAddrs: List<String>,
    val error: String?,
) {
    val isConnected: Boolean get() = state == "connected"

    companion object {
        val stopped = EngineStatus("stopped", 0, 0, 0, emptyList(), null)

        fun parse(json: String): EngineStatus {
            val obj = JSONObject(json)
            return EngineStatus(
                state = obj.optString("state", "stopped"),
                netmapVersion = obj.optLong("netmapVersion"),
                peers = obj.optInt("peers"),
                activePaths = obj.optInt("activePaths"),
                selfAddrs = obj.stringList("selfAddrs"),
                error = obj.optString("error").takeIf { it.isNotBlank() },
            )
        }
    }
}

/** 新生成的密钥对（base64）。 */
data class KeyMaterial(
    val machineKey: String,
    val machinePub: String,
    val nodeKey: String,
    val nodePub: String,
) {
    companion object {
        fun parse(json: String): KeyMaterial {
            val obj = JSONObject(json)
            return KeyMaterial(
                machineKey = obj.getString("machineKey"),
                machinePub = obj.getString("machinePub"),
                nodeKey = obj.getString("nodeKey"),
                nodePub = obj.getString("nodePub"),
            )
        }
    }
}

/** 一次连接所需的全部输入。 */
data class SessionConfig(
    val controlUrl: String,
    val network: String,
    val machineKey: String,
    val nodeKey: String,
    val mtu: Int,
    val tunName: String,
    val netConfig: NetConfig,
) {
    fun engineJson(tunFd: Int): String = JSONObject().apply {
        put("controlUrl", controlUrl)
        put("network", network)
        put("machineKey", machineKey)
        put("nodeKey", nodeKey)
        put("listen", "0.0.0.0:41641")
        put("mtu", mtu)
        put("tunFd", tunFd)
        put("tunName", tunName)
    }.toString()

    fun prepareJson(): String = JSONObject().apply {
        put("controlUrl", controlUrl)
        put("network", network)
        put("machineKey", machineKey)
        put("nodeKey", nodeKey)
        put("mtu", mtu)
        put("tunName", tunName)
    }.toString()

    fun toJson(): String = JSONObject().apply {
        put("controlUrl", controlUrl)
        put("network", network)
        put("machineKey", machineKey)
        put("nodeKey", nodeKey)
        put("mtu", mtu)
        put("tunName", tunName)
        put("netConfig", netConfig.raw)
    }.toString()

    companion object {
        fun fromJson(json: String): SessionConfig {
            val obj = JSONObject(json)
            return SessionConfig(
                controlUrl = obj.getString("controlUrl"),
                network = obj.getString("network"),
                machineKey = obj.getString("machineKey"),
                nodeKey = obj.getString("nodeKey"),
                mtu = obj.optInt("mtu", 1240),
                tunName = obj.optString("tunName", "tun0"),
                netConfig = NetConfig.parse(obj.getString("netConfig")),
            )
        }
    }
}

private fun JSONObject.stringList(name: String): List<String> {
    val arr: JSONArray = optJSONArray(name) ?: return emptyList()
    return (0 until arr.length()).map { arr.optString(it) }
}

private fun JSONArray?.peerList(): List<PeerView> {
    if (this == null) return emptyList()
    return (0 until length()).map { i ->
        val obj = optJSONObject(i) ?: JSONObject()
        PeerView(
            key = obj.optString("key"),
            addrs = obj.stringList("addrs"),
            online = obj.optBoolean("online"),
            endpoints = obj.optInt("endpoints"),
        )
    }
}
