package com.kursatkaankara.fastshare

import android.Manifest
import android.annotation.SuppressLint
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat

/**
 * Foreground service that keeps the process (and Wi-Fi) awake while the app
 * is searching for a peer or connected, so transfers continue in the
 * background and the screen can be turned off.
 */
class ConnectionService : Service() {
    private var multicastLock: WifiManager.MulticastLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var wakeLock: PowerManager.WakeLock? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        Notifier.ensureChannels(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val n = Notifier.serviceNotification(this)
        try {
            ServiceCompat.startForeground(
                this, Notifier.SERVICE_ID, n,
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC else 0,
            )
        } catch (t: Throwable) {
            stopSelf()
            return START_NOT_STICKY
        }
        instance = this
        // A stop requested before the service reached the foreground is
        // handled here: stopping it earlier would crash the app on Android 9+.
        if (!running || Core.state.value.idle) {
            stopSelf()
            return START_NOT_STICKY
        }
        acquireLocks()
        return START_NOT_STICKY
    }

    @SuppressLint("WakelockTimeout")
    private fun acquireLocks() {
        val wifi = applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
        if (multicastLock == null && wifi != null) {
            multicastLock = wifi.createMulticastLock("fastshare:discovery").apply {
                setReferenceCounted(false)
                runCatching { acquire() }
            }
        }
        if (wifiLock == null && wifi != null) {
            @Suppress("DEPRECATION")
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) WifiManager.WIFI_MODE_FULL_LOW_LATENCY else WifiManager.WIFI_MODE_FULL_HIGH_PERF
            wifiLock = wifi.createWifiLock(mode, "fastshare:transfer").apply {
                setReferenceCounted(false)
                runCatching { acquire() }
            }
        }
        if (wakeLock == null) {
            val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "fastshare:transfer").apply {
                setReferenceCounted(false)
                runCatching { acquire() }
            }
        }
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        // Android 15 limits dataSync services to a few hours per day.
        Core.stop()
        stopSelf()
    }

    override fun onDestroy() {
        if (instance === this) instance = null
        runCatching { multicastLock?.release() }
        runCatching { wifiLock?.release() }
        runCatching { wakeLock?.release() }
        multicastLock = null
        wifiLock = null
        wakeLock = null
        super.onDestroy()
    }

    companion object {
        /** A start was requested and no stop since. Main thread only. */
        private var running = false

        /** The service, once it is in the foreground. */
        private var instance: ConnectionService? = null

        fun start(ctx: Context) {
            if (running) {
                refresh(ctx)
                return
            }
            try {
                ContextCompat.startForegroundService(ctx, Intent(ctx, ConnectionService::class.java))
                running = true
            } catch (ignored: Throwable) {
                // Not allowed from the background; the app keeps working while visible.
            }
        }

        fun stop(@Suppress("UNUSED_PARAMETER") ctx: Context) {
            if (!running) return
            running = false
            // If the service has not reached onStartCommand yet, it stops
            // itself there once it is in the foreground.
            instance?.stopSelf()
        }

        @SuppressLint("MissingPermission")
        fun refresh(ctx: Context) {
            if (!running) return
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) return
            NotificationManagerCompat.from(ctx).notify(Notifier.SERVICE_ID, Notifier.serviceNotification(ctx))
        }
    }
}

object Notifier {
    const val SERVICE_ID = 1
    private const val CH_SERVICE = "connection"
    private const val CH_INCOMING = "incoming"
    private var nextId = 100

    fun ensureChannels(ctx: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(CH_SERVICE, "Bağlantı durumu", NotificationManager.IMPORTANCE_LOW).apply {
                setShowBadge(false)
            },
        )
        nm.createNotificationChannel(
            NotificationChannel(CH_INCOMING, "Gelen dosya ve metinler", NotificationManager.IMPORTANCE_DEFAULT),
        )
    }

    private fun openApp(ctx: Context): PendingIntent = PendingIntent.getActivity(
        ctx, 0,
        Intent(ctx, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    fun serviceNotification(ctx: Context): android.app.Notification {
        ensureChannels(ctx)
        val s = Core.state.value
        val active = Core.items.value.mapNotNull { it.transfer }.filter { it.active }
        val title = when {
            s.connected -> "Bağlı: ${s.peer?.name ?: ""}"
            s.reconnecting -> "Yeniden bağlanıyor…"
            s.role == "paired" -> "Eşleşmiş cihaz aranıyor"
            else -> "Kod ${formatCode(s.code)} ile aranıyor"
        }
        val b = NotificationCompat.Builder(ctx, CH_SERVICE)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setContentIntent(openApp(ctx))
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
        if (active.isNotEmpty()) {
            val size = active.sumOf { maxOf(it.size, 0L) }
            val done = active.sumOf { it.done }
            val t = active.first()
            b.setContentText(if (active.size == 1) t.name else "${active.size} dosya aktarılıyor")
            if (size > 0) b.setProgress(1000, ((done * 1000) / size).toInt(), false) else b.setProgress(0, 0, true)
        } else {
            b.setContentText(if (s.connected) "Dosya ve metin göndermeye hazır" else s.detail)
        }
        return b.build()
    }

    private fun canNotify(ctx: Context) =
        Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU ||
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    @SuppressLint("MissingPermission")
    fun incomingText(ctx: Context, text: String) {
        if (MainActivity.visible || !canNotify(ctx)) return
        ensureChannels(ctx)
        val n = NotificationCompat.Builder(ctx, CH_INCOMING)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Yeni metin")
            .setContentText(text.take(200))
            .setStyle(NotificationCompat.BigTextStyle().bigText(text.take(1000)))
            .setAutoCancel(true)
            .setContentIntent(openApp(ctx))
            .build()
        NotificationManagerCompat.from(ctx).notify(nextId++, n)
    }

    @SuppressLint("MissingPermission")
    fun incomingFile(ctx: Context, t: TransferItem) {
        if (MainActivity.visible || !canNotify(ctx)) return
        ensureChannels(ctx)
        val open = Storage.viewIntent(ctx, t.path, t.name)?.let {
            PendingIntent.getActivity(ctx, nextId, it, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        } ?: openApp(ctx)
        val n = NotificationCompat.Builder(ctx, CH_INCOMING)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Dosya alındı")
            .setContentText(t.name + " · " + formatBytes(t.size))
            .setAutoCancel(true)
            .setContentIntent(open)
            .build()
        NotificationManagerCompat.from(ctx).notify(nextId++, n)
    }
}
