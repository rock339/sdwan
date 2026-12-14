package com.sdwan.client

import android.app.Application
import com.sdwan.client.core.EngineStatusBus
import com.sdwan.client.core.GoEngine

/**
 * 进程入口：把 Go 桥接层的日志与状态回调接到 UI 状态总线。
 *
 * 注意：AAR（libgojni.so）在 Application 创建时就会被加载，
 * 因此应用必须带 `app/libs/sdwanmobile.aar`（见 clients/android/scripts/build-aar.sh）。
 */
class SdwanApp : Application() {
    override fun onCreate() {
        super.onCreate()
        val engine = GoEngine()
        engine.setLogger { message -> EngineStatusBus.appendLog(message) }
        engine.setStatusListener { json -> EngineStatusBus.update(json) }
    }
}
