package com.rosariaconnect.wallet.service

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import com.rosariaconnect.mobile.Mobile
import java.util.concurrent.Executors

/**
 * Foreground Keep-Awake service that keeps the embedded L1 P2P full node and E2EE relay
 * alive in the background with a PARTIAL_WAKE_LOCK and foreground OOM priority.
 */
class NodeForegroundService : Service() {

    companion object {
        const val ACTION_START = "com.rosariaconnect.wallet.ACTION_START_NODE"
        const val ACTION_STOP = "com.rosariaconnect.wallet.ACTION_STOP_NODE"
        const val ACTION_START_MINER = "com.rosariaconnect.wallet.ACTION_START_MINER"
        const val ACTION_STOP_MINER = "com.rosariaconnect.wallet.ACTION_STOP_MINER"
        const val EXTRA_BACKUP = "backup"
        const val EXTRA_PASS = "pass"
        const val EXTRA_DB = "db"
        const val EXTRA_LISTEN_P2P = "listen_p2p"
        const val EXTRA_LISTEN_RELAY = "listen_relay"
        const val EXTRA_LISTEN_RPC = "listen_rpc"
        const val EXTRA_RPC_TOKEN = "rpc_token"
        const val EXTRA_BOOTSTRAP = "bootstrap"
        const val EXTRA_REMOTE_RPC_URL = "remote_rpc_url"
        const val EXTRA_REMOTE_RPC_TOKEN = "remote_rpc_token"
        const val EXTRA_ENABLE_LAN = "enable_lan"
        const val EXTRA_ENABLE_NAT = "enable_nat"
        const val EXTRA_PRUNE_KEEP = "prune_keep"
        const val EXTRA_MINER_THREADS = "miner_threads"

        private const val CHANNEL_ID = "rosaria_node_service"
        private const val NOTIF_ID = 2001
    }

    private val executor = Executors.newSingleThreadExecutor()
    private var wakeLock: PowerManager.WakeLock? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        ensureChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent == null) {
            promoteToForeground("Stopping RosariaConnect service...")
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
            return START_NOT_STICKY
        }
        when (intent.action) {
            ACTION_STOP -> {
                stopNodeAndService()
                return START_NOT_STICKY
            }
            ACTION_STOP_MINER -> {
                executor.execute {
                    try {
                        Mobile.stopBackgroundMiner()
                        val nodeRunning = org.json.JSONObject(Mobile.nodeAndRelayStatusJSON()).optBoolean("running", false)
                        if (nodeRunning) {
                            updateNotification("Node + Relay + Core API active (Keep-Awake)")
                        } else {
                            releaseWakeLock()
                            stopForeground(STOP_FOREGROUND_REMOVE)
                            stopSelf()
                        }
                    } catch (_: Throwable) {
                    }
                }
                return START_NOT_STICKY
            }
            ACTION_START_MINER -> {
                val backup = intent.getByteArrayExtra(EXTRA_BACKUP)
                val pass = intent.getStringExtra(EXTRA_PASS)
                val db = intent.getStringExtra(EXTRA_DB)
                val threads = intent.getLongExtra(EXTRA_MINER_THREADS, 1L).coerceIn(1L, 8L)
                if (backup == null || pass == null || db == null) {
                    promoteToForeground("Missing miner parameters...")
                    stopForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                    return START_NOT_STICKY
                }
                promoteToForeground("Starting background CPU miner (Keep-Awake)...")
                acquireWakeLock()
                executor.execute {
                    try {
                        Mobile.startBackgroundMiner(backup, pass, db, threads)
                        updateNotification("Background CPU Miner active ($threads thread(s), Keep-Awake)")
                    } catch (t: Throwable) {
                        updateNotification("Miner error: ${t.message}")
                        stopIfNothingRunning()
                    }
                }
                return START_NOT_STICKY
            }
        }

        val backup = intent.getByteArrayExtra(EXTRA_BACKUP)
        val pass = intent.getStringExtra(EXTRA_PASS)
        val db = intent.getStringExtra(EXTRA_DB)
        if (backup == null || pass == null || db == null) {
            promoteToForeground("Missing node parameters...")
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
            return START_NOT_STICKY
        }
        promoteToForeground("Starting P2P Node + E2EE Relay (NAT traversal)...")
        acquireWakeLock()

        val listenP2P = intent.getStringExtra(EXTRA_LISTEN_P2P).orEmpty().ifBlank { "/ip4/0.0.0.0/tcp/19777" }
        val listenRelay = intent.getStringExtra(EXTRA_LISTEN_RELAY).orEmpty().ifBlank { "/ip4/0.0.0.0/tcp/19888" }
        val listenRPC = intent.getStringExtra(EXTRA_LISTEN_RPC).orEmpty()
        val rpcToken = intent.getStringExtra(EXTRA_RPC_TOKEN).orEmpty()
        val bootstrap = intent.getStringExtra(EXTRA_BOOTSTRAP).orEmpty()
        val remoteRpcUrl = intent.getStringExtra(EXTRA_REMOTE_RPC_URL).orEmpty()
        val remoteRpcToken = intent.getStringExtra(EXTRA_REMOTE_RPC_TOKEN).orEmpty()
        val enableLAN = intent.getBooleanExtra(EXTRA_ENABLE_LAN, true)
        val enableNAT = intent.getBooleanExtra(EXTRA_ENABLE_NAT, true)
        val pruneKeep = intent.getLongExtra(EXTRA_PRUNE_KEEP, 0L)

        executor.execute {
            try {
                var effectiveBootstrap = bootstrap
                if (effectiveBootstrap.isBlank() && remoteRpcUrl.isNotBlank()) {
                    try {
                        effectiveBootstrap = Mobile.resolveBootstrapFromRPC(remoteRpcUrl, remoteRpcToken)
                    } catch (_: Throwable) {
                    }
                }
                Mobile.startNodeAndRelay(
                    backup,
                    pass,
                    db,
                    listenP2P,
                    listenRelay,
                    listenRPC,
                    rpcToken,
                    effectiveBootstrap,
                    enableLAN,
                    enableNAT,
                    pruneKeep
                )
                updateNotification("Node + Relay + Core API active (Keep-Awake)")
            } catch (t: Throwable) {
                updateNotification("Node error: ${t.message}")
                stopIfNothingRunning()
            }
        }
        return START_NOT_STICKY
    }

    private fun stopIfNothingRunning() {
        val nodeRunning = runCatching {
            org.json.JSONObject(Mobile.nodeAndRelayStatusJSON()).optBoolean("running", false)
        }.getOrDefault(false)
        val minerRunning = runCatching {
            org.json.JSONObject(Mobile.minerStatusJSON()).optBoolean("running", false)
        }.getOrDefault(false)
        if (!nodeRunning && !minerRunning) {
            releaseWakeLock()
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf()
        }
    }

    override fun onDestroy() {
        executor.execute {
            try {
                Mobile.stopBackgroundMiner()
                Mobile.stopNodeAndRelay()
            } catch (_: Throwable) {
            } finally {
                releaseWakeLock()
            }
        }
        executor.shutdown()
        super.onDestroy()
    }

    private fun stopNodeAndService() {
        executor.execute {
            try {
                Mobile.stopNodeAndRelay()
            } catch (_: Throwable) {
            }
            releaseWakeLock()
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                stopForeground(STOP_FOREGROUND_REMOVE)
            } else {
                @Suppress("DEPRECATION")
                stopForeground(true)
            }
            stopSelf()
        }
    }

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            if (nm.getNotificationChannel(CHANNEL_ID) == null) {
                val ch = NotificationChannel(
                    CHANNEL_ID,
                    "RosariaConnect Node & Relay",
                    NotificationManager.IMPORTANCE_LOW
                ).apply {
                    description = "Keeps the RosariaConnect full node and relay running in background"
                }
                nm.createNotificationChannel(ch)
            }
        }
    }

    private fun promoteToForeground(text: String) {
        val notif = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done)
            .setContentTitle("RosariaConnect Node + Relay")
            .setContentText(text)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    private fun updateNotification(text: String) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val notif = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done)
            .setContentTitle("RosariaConnect Node + Relay")
            .setContentText(text)
            .setOngoing(true)
            .build()
        nm.notify(NOTIF_ID, notif)
    }

    @Synchronized
    private fun acquireWakeLock() {
        if (wakeLock?.isHeld == true) return
        val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
        wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "RosariaConnect::NodeRelayWakeLock").apply {
            setReferenceCounted(false)
            acquire()
        }
    }

    @Synchronized
    private fun releaseWakeLock() {
        try {
            if (wakeLock?.isHeld == true) wakeLock?.release()
        } catch (_: Throwable) {
        }
    }
}
