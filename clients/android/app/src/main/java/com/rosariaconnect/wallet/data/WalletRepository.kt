package com.rosariaconnect.wallet.data

import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import androidx.core.content.ContextCompat
import com.rosariaconnect.mobile.Mobile
import com.rosariaconnect.wallet.service.NodeForegroundService
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.concurrent.Executors

data class WalletSummary(
    val address: String,
    val messengerPub: String,
    val networkId: Long,
    val balance: Long,
    val utxoCount: Int
)

data class ChatMessage(
    val msgId: String,
    val senderPub: String,
    val text: String,
    val receivedAt: Long
)

/**
 * Single repository mediating between Android UI fragments and the pure-Go Mobile AAR.
 */
class WalletRepository(private val ctx: Context) {

    companion object {
        const val NET_REGTEST = 2L
        const val NET_DEVNET = 1L
        private const val PREFS = "rosaria_prefs"
        private const val KEY_RPC_URL = "rpc_url"
        private const val KEY_RPC_TOKEN = "rpc_token"
        private const val KEY_RELAY = "relay_maddr"
        private const val KEY_PRO_MODE = "pro_mode"
        private const val KEY_NET_ID = "network_id"
    }

    private val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val executor = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private val logLines = ArrayDeque<String>(60)
    val notifications = NotificationHelper(ctx)
    val biometrics = BiometricAuthHelper(ctx)
    var pendingLink: JSONObject? = null

    var sessionPassphrase: String? = null
        private set

    var cachedSummary: WalletSummary? = null
        private set

    val walletFile: File
        get() = File(ctx.filesDir, "wallet.json")

    fun chainDbFile(netId: Long = preferredNetworkId): File {
        val tag = if (netId == NET_DEVNET) "devnet" else "regtest"
        return File(ctx.filesDir, "chain_$tag.db")
    }

    fun hasWallet(): Boolean = walletFile.exists() && walletFile.length() > 0

    fun isUnlocked(): Boolean = sessionPassphrase != null && hasWallet()

    fun lock() {
        sessionPassphrase = null
        cachedSummary = null
    }

    var rpcUrl: String
        get() = prefs.getString(KEY_RPC_URL, "http://127.0.0.1:19778") ?: ""
        set(v) = prefs.edit().putString(KEY_RPC_URL, v.trim()).apply()

    var rpcToken: String
        get() = prefs.getString(KEY_RPC_TOKEN, "") ?: ""
        set(v) = prefs.edit().putString(KEY_RPC_TOKEN, v.trim()).apply()

    var relayMaddr: String
        get() = prefs.getString(KEY_RELAY, "") ?: ""
        set(v) = prefs.edit().putString(KEY_RELAY, v.trim()).apply()

    var proMode: Boolean
        get() = prefs.getBoolean(KEY_PRO_MODE, false)
        set(v) = prefs.edit().putBoolean(KEY_PRO_MODE, v).apply()

    var preferredNetworkId: Long
        get() = prefs.getLong(KEY_NET_ID, NET_DEVNET)
        set(v) = prefs.edit().putLong(KEY_NET_ID, v).apply()

    fun networkLabel(netId: Long = cachedSummary?.networkId ?: preferredNetworkId): String =
        when (netId) {
            NET_DEVNET -> "DEVNET"
            NET_REGTEST -> "REGTEST"
            else -> "NET-$netId"
        }

    fun addLog(msg: String) {
        val ts = SimpleDateFormat("HH:mm:ss", Locale.US).format(Date())
        synchronized(logLines) {
            if (logLines.size >= 50) logLines.removeFirst()
            logLines.addLast("[$ts] $msg")
        }
    }

    fun getLogs(): String = synchronized(logLines) {
        if (logLines.isEmpty()) "No events yet." else logLines.joinToString("\n")
    }

    fun <T> runAsync(work: () -> T, onSuccess: (T) -> Unit, onError: (Throwable) -> Unit) {
        executor.execute {
            try {
                val res = work()
                main.post { onSuccess(res) }
            } catch (t: Throwable) {
                addLog("ERR: ${t.message ?: t.javaClass.simpleName}")
                main.post { onError(t) }
            }
        }
    }

    fun generateSeed(): String = Mobile.newSeed()

    fun createOrRestoreWallet(seedHex: String, pass: String, netId: Long): WalletSummary {
        val backup = Mobile.createEncryptedWallet(seedHex.trim(), pass, netId)
        walletFile.writeBytes(backup)
        preferredNetworkId = netId
        sessionPassphrase = pass
        return loadSummary(pass)
    }

    fun unlock(pass: String): WalletSummary {
        if (!hasWallet()) error("Wallet file not found")
        val sum = loadSummary(pass)
        sessionPassphrase = pass
        return sum
    }

    fun loadSummary(pass: String = requirePass()): WalletSummary {
        val backup = walletFile.readBytes()
        val raw = JSONObject(Mobile.summaryJSON(backup, pass))
        val addr = Mobile.primaryAddress(backup, pass)
        val mPub = Mobile.messengerPubKey(backup, pass)
        val netId = raw.optLong("network_id", preferredNetworkId)
        preferredNetworkId = netId
        val sum = WalletSummary(
            address = addr,
            messengerPub = mPub,
            networkId = netId,
            balance = raw.optLong("balance", 0L),
            utxoCount = raw.optInt("utxo_count", 0)
        )
        cachedSummary = sum
        return sum
    }

    fun syncLocal(): WalletSummary {
        val pass = requirePass()
        val backup = walletFile.readBytes()
        val raw = JSONObject(Mobile.syncSummaryJSON(backup, pass, chainDbFile().absolutePath))
        val addr = Mobile.primaryAddress(backup, pass)
        val mPub = Mobile.messengerPubKey(backup, pass)
        val sum = WalletSummary(
            address = addr,
            messengerPub = mPub,
            networkId = raw.optLong("network_id", preferredNetworkId),
            balance = raw.optLong("balance", 0L),
            utxoCount = raw.optInt("utxo_count", 0)
        )
        val prevBalance = cachedSummary?.balance ?: 0L
        cachedSummary = sum
        addLog("Synced local DB: balance=${sum.balance}, utxos=${sum.utxoCount}")
        if (sum.balance > prevBalance) {
            notifications.post("Balance Updated", "New balance: ${sum.balance - prevBalance} base units received")
        }
        return sum
    }

    fun sendTransfer(toPubHex: String, amountBase: Long, feeBase: Long, broadcast: Boolean): Pair<String, String?> {
        val pass = requirePass()
        Mobile.validateAddress(toPubHex.trim())
        val txHex = Mobile.createTransferHex(
            walletFile.readBytes(), pass, toPubHex.trim(), amountBase, feeBase, chainDbFile().absolutePath
        )
        var txid: String? = null
        if (broadcast && rpcUrl.isNotBlank()) {
            txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
            addLog("Broadcast TRANSFER txid=$txid")
            notifications.post("Transfer Sent", "TXID: ${txid.take(14)}...")
        } else {
            addLog("Built TRANSFER tx (${txHex.length / 2} bytes)")
        }
        return txHex to txid
    }

    fun burnCoins(amountBase: Long, feeBase: Long, memo: String, broadcast: Boolean): Pair<String, String?> {
        val pass = requirePass()
        val txHex = Mobile.createBurnHex(
            walletFile.readBytes(), pass, amountBase, feeBase, memo, chainDbFile().absolutePath
        )
        var txid: String? = null
        if (broadcast && rpcUrl.isNotBlank()) {
            txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
            addLog("Broadcast BURN txid=$txid")
        } else {
            addLog("Built BURN tx (${txHex.length / 2} bytes)")
        }
        return txHex to txid
    }

    fun mineBlock(): JSONObject {
        val pass = requirePass()
        val res = JSONObject(Mobile.mineNextBlock(walletFile.readBytes(), pass, chainDbFile().absolutePath))
        cachedSummary = cachedSummary?.copy(balance = res.optLong("balance", cachedSummary?.balance ?: 0L))
        val h = res.optLong("height")
        val ms = res.optLong("elapsed_ms")
        addLog("Mined block #$h ($ms ms)")
        notifications.post("Block Mined #$h", "Solved in ${ms}ms")
        return res
    }

    fun remoteNetworkInfo(): JSONObject {
        if (rpcUrl.isBlank()) error("RPC endpoint is empty")
        val json = JSONObject(Mobile.remoteNetworkInfoJSON(rpcUrl, rpcToken))
        addLog("Remote tip height=${json.optLong("tip_height")}")
        return json
    }

    fun sendChat(toPubHex: String, text: String): String {
        val pass = requirePass()
        if (relayMaddr.isBlank()) error("Relay multiaddr is required")
        val msgId = Mobile.sendEncryptedViaRelay(walletFile.readBytes(), pass, relayMaddr, toPubHex.trim(), text)
        addLog("Sent E2EE msg $msgId")
        return msgId
    }

    fun fetchChat(): List<ChatMessage> {
        val pass = requirePass()
        if (relayMaddr.isBlank()) error("Relay multiaddr is required")
        val arr = JSONArray(Mobile.fetchMessagesFromRelay(walletFile.readBytes(), pass, relayMaddr))
        val out = ArrayList<ChatMessage>(arr.length())
        for (i in 0 until arr.length()) {
            val o = arr.getJSONObject(i)
            out.add(
                ChatMessage(
                    msgId = o.optString("msg_id"),
                    senderPub = o.optString("sender_pub"),
                    text = o.optString("text"),
                    receivedAt = o.optLong("received_at")
                )
            )
        }
        addLog("Fetched ${out.size} E2EE messages")
        if (out.isNotEmpty()) {
            notifications.post("New E2EE Messages", "Received ${out.size} encrypted message(s)")
        }
        return out
    }

    fun exportBackupText(): String = walletFile.readText()

    fun startNodeRelayService(bootstrap: String) {
        val pass = requirePass()
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_START
            putExtra(NodeForegroundService.EXTRA_BACKUP, walletFile.readBytes())
            putExtra(NodeForegroundService.EXTRA_PASS, pass)
            putExtra(NodeForegroundService.EXTRA_DB, chainDbFile().absolutePath)
            putExtra(NodeForegroundService.EXTRA_BOOTSTRAP, bootstrap.trim())
        }
        ContextCompat.startForegroundService(ctx, intent)
        addLog("Started Keep-Awake Node+Relay service")
        notifications.post("Node + Relay Started", "Running with Keep-Awake service")
    }

    fun stopNodeRelayService() {
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_STOP
        }
        ctx.startService(intent)
        addLog("Stopped Keep-Awake Node+Relay service")
    }

    fun nodeRelayStatus(): JSONObject = JSONObject(Mobile.nodeAndRelayStatusJSON())

    fun parseDeepLink(rawUri: String): JSONObject = JSONObject(Mobile.parseRosariaURIJSON(rawUri))

    fun signAuthChallenge(challenge: String): JSONObject {
        val pass = requirePass()
        val res = JSONObject(Mobile.signChallengeJSON(walletFile.readBytes(), pass, challenge))
        addLog("Signed service auth challenge")
        return res
    }

    private fun requirePass(): String = sessionPassphrase ?: error("Wallet is locked")
}
