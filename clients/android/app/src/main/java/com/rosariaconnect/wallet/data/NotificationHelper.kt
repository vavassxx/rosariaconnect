package com.rosariaconnect.wallet.data

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.atomic.AtomicInteger

data class AppNotification(
    val title: String,
    val body: String,
    val time: String,
    val unread: Boolean = true
)

/**
 * Handles both OS-level Android notifications and the in-app notification feed.
 */
class NotificationHelper(private val ctx: Context) {

    companion object {
        private const val CHANNEL_ID = "rosaria_events"
    }

    private val nextId = AtomicInteger(100)
    private val items = ArrayDeque<AppNotification>(40)

    init {
        ensureChannel()
    }

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = ctx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            if (nm.getNotificationChannel(CHANNEL_ID) == null) {
                val ch = NotificationChannel(
                    CHANNEL_ID,
                    "RosariaConnect Events",
                    NotificationManager.IMPORTANCE_DEFAULT
                ).apply {
                    description = "Incoming transfers, mined blocks, and E2EE messages"
                }
                nm.createNotificationChannel(ch)
            }
        }
    }

    fun post(title: String, body: String) {
        val ts = SimpleDateFormat("HH:mm:ss", Locale.US).format(Date())
        synchronized(items) {
            if (items.size >= 40) items.removeLast()
            items.addFirst(AppNotification(title, body, ts, unread = true))
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            val granted = ContextCompat.checkSelfPermission(
                ctx, Manifest.permission.POST_NOTIFICATIONS
            ) == PackageManager.PERMISSION_GRANTED
            if (!granted) return
        }
        val nm = ctx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val notif = NotificationCompat.Builder(ctx, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.ic_dialog_info)
            .setContentTitle(title)
            .setContentText(body)
            .setAutoCancel(true)
            .build()
        nm.notify(nextId.incrementAndGet(), notif)
    }

    fun list(): List<AppNotification> = synchronized(items) { items.toList() }

    fun unreadCount(): Int = synchronized(items) { items.count { it.unread } }

    fun markAllRead() {
        synchronized(items) {
            for (i in items.indices) {
                items[i] = items[i].copy(unread = false)
            }
        }
    }
}
