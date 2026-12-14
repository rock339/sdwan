package com.sdwan.client.core

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Go 引擎状态总线：Go 侧回调来自任意线程，统一落到 StateFlow 供 Compose 订阅。
 */
object EngineStatusBus {

    private val _status = MutableStateFlow(EngineStatus.stopped)
    val status: StateFlow<EngineStatus> = _status.asStateFlow()

    private val _logs = MutableStateFlow<List<String>>(emptyList())
    val logs: StateFlow<List<String>> = _logs.asStateFlow()

    fun update(json: String) {
        _status.value = runCatching { EngineStatus.parse(json) }.getOrElse {
            EngineStatus("error", 0, 0, 0, emptyList(), it.message)
        }
    }

    fun appendLog(message: String) {
        val next = (_logs.value + message).takeLast(200)
        _logs.value = next
    }

    fun reset() {
        _status.value = EngineStatus.stopped
        _logs.value = emptyList()
    }
}
