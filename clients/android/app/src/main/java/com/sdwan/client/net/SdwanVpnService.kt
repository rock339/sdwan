package com.sdwan.client.net

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import androidx.core.app.NotificationCompat
import com.sdwan.client.MainActivity
import com.sdwan.client.R
import com.sdwan.client.core.GoEngine
import com.sdwan.client.core.SessionConfig
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/**
 * 前台 VpnService：建立 TUN、把 fd 交给 Go、维护常驻通知。
 *
 * 生命周期：
 *   ACTION_CONNECT    → startForeground → TunnelController.start()
 *   ACTION_DISCONNECT → controller.stop() → stopSelf()
 *   onRevoke          → 系统撤销授权（其他 VPN 抢占/用户关闭）→ 清理
 *   onDestroy         → 兜底 stop，避免 Go 引擎与 uid 泄漏
 */
class SdwanVpnService : VpnService() {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private lateinit var controller: TunnelController

    override fun onCreate() {
        super.onCreate()
        controller = TunnelController(AndroidVpnPlatform(this), GoEngine())
        createChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_CONNECT -> {
                val raw = intent.getStringExtra(EXTRA_SESSION)
                if (raw == null) {
                    stopSelf()
                    return START_NOT_STICKY
                }
                startForegroundCompat()
                scope.launch {
                    val result = controller.start(SessionConfig.fromJson(raw))
                    if (result.isFailure) {
                        stopForegroundCompat()
                        stopSelf()
                    }
                }
            }

            ACTION_DISCONNECT -> {
                controller.stop()
                stopForegroundCompat()
                stopSelf()
            }

            else -> stopSelf()
        }
        return START_NOT_STICKY
    }

    override fun onRevoke() {
        controller.onRevoke()
        stopForegroundCompat()
        stopSelf()
        super.onRevoke()
    }

    override fun onDestroy() {
        controller.stop()
        scope.cancel()
        super.onDestroy()
    }

    private fun startForegroundCompat() {
        val open = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_stat_sdwan)
            .setContentTitle(getString(R.string.notification_title))
            .setContentText(getString(R.string.notification_text))
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .setContentIntent(open)
            .build()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun stopForegroundCompat() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } else {
            @Suppress("DEPRECATION")
            stopForeground(true)
        }
    }

    private fun createChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notification_channel),
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            description = getString(R.string.notification_channel_desc)
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)
    }

    companion object {
        const val ACTION_CONNECT = "com.sdwan.client.action.CONNECT"
        const val ACTION_DISCONNECT = "com.sdwan.client.action.DISCONNECT"
        const val EXTRA_SESSION = "com.sdwan.client.extra.SESSION"

        private const val CHANNEL_ID = "sdwan_vpn"
        private const val NOTIFICATION_ID = 1001
    }
}
