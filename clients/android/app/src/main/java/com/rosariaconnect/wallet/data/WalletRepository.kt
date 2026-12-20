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

data class TrackedToken(
    val assetId: String,
    val name: String,
    val symbol: String,
    val decimals: Int,
    val balance: Long,
    val formattedBalance: String,
    val supply: Long,
    val maxSupply: Long,
    val authActive: Boolean
)

/**
 * Single repository mediating between Android UI fragments and the pure-Go Mobile AAR.
 */
class WalletRepository(private val ctx: Context) {

    companion object {
        const val NET_MAINNET = 1L
        const val NET_DEVNET = 2L
        const val NET_REGTEST = 3L
        private const val PREFS = "rosaria_prefs"
        private const val KEY_RPC_URL = "rpc_url"
        private const val KEY_RPC_TOKEN = "rpc_token"
        private const val KEY_RELAY = "relay_maddr"
        private const val KEY_PRO_MODE = "pro_mode"
        private const val KEY_NET_ID = "network_id"
        private const val KEY_NODE_P2P = "node_listen_p2p"
        private const val KEY_NODE_RELAY = "node_listen_relay"
        private const val KEY_NODE_RPC = "node_listen_rpc"
        private const val KEY_NODE_RPC_TOKEN = "node_rpc_token"
        private const val KEY_NODE_BOOT = "node_bootstrap"
        private const val KEY_NODE_LAN = "node_enable_lan"
        private const val KEY_NODE_NAT = "node_enable_nat"
        private const val KEY_NODE_PRUNE = "node_prune_keep"
        private const val KEY_MINER_THREADS = "miner_threads"
        private const val KEY_TRACKED_ASSETS = "tracked_assets_csv"
    }

    private val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val executor = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private val logLines = ArrayDeque<String>(60)
    val notifications = NotificationHelper(ctx)
    val biometrics = BiometricAuthHelper(ctx)
    @Volatile
    var pendingLink: JSONObject? = null

    @Volatile
    var sessionPassphrase: String? = null
        private set

    @Volatile
    var cachedSummary: WalletSummary? = null
        private set

    @Volatile
    var cachedTokens: List<TrackedToken> = emptyList()
        private set

    fun shutdown() {
        executor.shutdown()
    }

    fun trackedAssetIds(): List<String> {
        val raw = prefs.getString(KEY_TRACKED_ASSETS, "") ?: ""
        return raw.split(",").map { it.trim().lowercase() }.filter { it.length == 64 }.distinct()
    }

    private fun saveTrackedAssetIds(ids: List<String>) {
        prefs.edit().putString(KEY_TRACKED_ASSETS, ids.distinct().joinToString(",")).apply()
    }

    fun removeTrackedToken(assetIdHex: String) {
        val clean = assetIdHex.trim().lowercase()
        saveTrackedAssetIds(trackedAssetIds().filter { it != clean })
        cachedTokens = cachedTokens.filter { it.assetId.lowercase() != clean }
    }

    val walletFile: File
        get() = File(ctx.filesDir, "wallet.json")

    fun chainDbFile(netId: Long = cachedSummary?.networkId ?: preferredNetworkId): File {
        val tag = when (netId) {
            NET_MAINNET -> "mainnet"
            NET_DEVNET -> "devnet"
            else -> "regtest"
        }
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

    var nodeListenP2P: String
        get() = prefs.getString(KEY_NODE_P2P, "/ip4/0.0.0.0/tcp/19777") ?: "/ip4/0.0.0.0/tcp/19777"
        set(v) = prefs.edit().putString(KEY_NODE_P2P, v.trim()).apply()

    var nodeListenRelay: String
        get() = prefs.getString(KEY_NODE_RELAY, "/ip4/0.0.0.0/tcp/19888") ?: "/ip4/0.0.0.0/tcp/19888"
        set(v) = prefs.edit().putString(KEY_NODE_RELAY, v.trim()).apply()

    var nodeListenRPC: String
        get() = prefs.getString(KEY_NODE_RPC, "0.0.0.0:19778") ?: "0.0.0.0:19778"
        set(v) = prefs.edit().putString(KEY_NODE_RPC, v.trim()).apply()

    var nodeRPCToken: String
        get() = prefs.getString(KEY_NODE_RPC_TOKEN, "") ?: ""
        set(v) = prefs.edit().putString(KEY_NODE_RPC_TOKEN, v.trim()).apply()

    var nodeBootstrap: String
        get() = prefs.getString(KEY_NODE_BOOT, "") ?: ""
        set(v) = prefs.edit().putString(KEY_NODE_BOOT, v.trim()).apply()

    var nodeEnableLAN: Boolean
        get() = prefs.getBoolean(KEY_NODE_LAN, true)
        set(v) = prefs.edit().putBoolean(KEY_NODE_LAN, v).apply()

    var nodeEnableNAT: Boolean
        get() = prefs.getBoolean(KEY_NODE_NAT, true)
        set(v) = prefs.edit().putBoolean(KEY_NODE_NAT, v).apply()

    var nodePruneKeep: Long
        get() = prefs.getLong(KEY_NODE_PRUNE, 0L)
        set(v) = prefs.edit().putLong(KEY_NODE_PRUNE, v.coerceAtLeast(0L)).apply()

    var minerThreads: Long
        get() = prefs.getLong(KEY_MINER_THREADS, 1L).coerceIn(1L, 8L)
        set(v) = prefs.edit().putLong(KEY_MINER_THREADS, v.coerceIn(1L, 8L)).apply()

    fun networkLabel(netId: Long = cachedSummary?.networkId ?: preferredNetworkId): String =
        when (netId) {
            NET_MAINNET -> "MAINNET"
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
        // Never silently mix remote node state with an unrelated local chain DB.
        val rawStr = if (rpcUrl.isNotBlank()) {
            Mobile.syncRemoteSummaryJSON(backup, pass, rpcUrl, rpcToken)
        } else {
            Mobile.syncSummaryJSON(backup, pass, chainDbFile().absolutePath)
        }
        val raw = JSONObject(rawStr)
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
        addLog("Synced balance=${sum.balance}, utxos=${sum.utxoCount}")
        if (sum.balance > prevBalance) {
            notifications.post("Balance Updated", "New balance: ${sum.balance - prevBalance} base units received")
        }
        return sum
    }

    fun sendTransfer(toPubHex: String, amountBase: Long, feeBase: Long, broadcast: Boolean): Pair<String, String?> {
        val pass = requirePass()
        Mobile.validateAddress(toPubHex.trim())
        val backup = walletFile.readBytes()
        val txHex = if (rpcUrl.isNotBlank()) {
            Mobile.createRemoteTransferHex(backup, pass, toPubHex.trim(), amountBase, feeBase, rpcUrl, rpcToken)
        } else {
            Mobile.createTransferHex(backup, pass, toPubHex.trim(), amountBase, feeBase, chainDbFile().absolutePath)
        }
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
        val backup = walletFile.readBytes()
        val txHex = if (rpcUrl.isNotBlank()) {
            Mobile.createRemoteBurnHex(backup, pass, amountBase, feeBase, memo, rpcUrl, rpcToken)
        } else {
            Mobile.createBurnHex(backup, pass, amountBase, feeBase, memo, chainDbFile().absolutePath)
        }
        var txid: String? = null
        if (broadcast && rpcUrl.isNotBlank()) {
            txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
            addLog("Broadcast BURN txid=$txid")
        } else {
            addLog("Built BURN tx (${txHex.length / 2} bytes)")
        }
        return txHex to txid
    }

    fun estimateTransferFee(toPubHex: String, amountBase: Long): JSONObject {
        val pass = requirePass()
        val raw = Mobile.estimateTransferFeeJSON(
            walletFile.readBytes(),
            pass,
            toPubHex.trim(),
            amountBase,
            rpcUrl,
            rpcToken,
            chainDbFile().absolutePath
        )
        return JSONObject(raw)
    }

    fun estimateBurnFee(amountBase: Long, memo: String): JSONObject {
        val pass = requirePass()
        val raw = Mobile.estimateBurnFeeJSON(
            walletFile.readBytes(),
            pass,
            amountBase,
            memo,
            rpcUrl,
            rpcToken,
            chainDbFile().absolutePath
        )
        return JSONObject(raw)
    }

    fun fetchAndTrackToken(assetIdHex: String): TrackedToken {
        val pass = requirePass()
        val clean = assetIdHex.trim().lowercase()
        val obj = JSONObject(
            Mobile.fetchAssetBalanceJSON(
                walletFile.readBytes(),
                pass,
                clean,
                rpcUrl,
                rpcToken,
                chainDbFile().absolutePath
            )
        )
        val tok = TrackedToken(
            assetId = obj.optString("asset_id", clean),
            name = obj.optString("name", "Unknown"),
            symbol = obj.optString("symbol", "RNA"),
            decimals = obj.optInt("decimals", 0),
            balance = obj.optLong("balance", 0L),
            formattedBalance = obj.optString("formatted_balance", "0"),
            supply = obj.optLong("supply", 0L),
            maxSupply = obj.optLong("max_supply", 0L),
            authActive = obj.optBoolean("auth_active", false)
        )
        val ids = trackedAssetIds().toMutableList()
        if (!ids.contains(tok.assetId.lowercase())) {
            ids.add(tok.assetId.lowercase())
            saveTrackedAssetIds(ids)
        }
        cachedTokens = cachedTokens.filter { !it.assetId.equals(tok.assetId, ignoreCase = true) } + tok
        addLog("Tracked RNA ${tok.symbol}: ${tok.formattedBalance}")
        return tok
    }

    fun refreshTrackedTokens(): List<TrackedToken> {
        val ids = trackedAssetIds()
        if (ids.isEmpty()) {
            cachedTokens = emptyList()
            return emptyList()
        }
        val out = ArrayList<TrackedToken>(ids.size)
        for (id in ids) {
            try {
                out.add(fetchAndTrackToken(id))
            } catch (_: Throwable) {
            }
        }
        cachedTokens = out
        return out
    }

    fun createAsset(
        name: String,
        symbol: String,
        decimals: Int,
        initialSupply: Long,
        maxSupply: Long,
        nonce: Long,
        feeBase: Long,
        broadcast: Boolean
    ): JSONObject {
        val pass = requirePass()
        val obj = JSONObject(
            Mobile.createAssetJSON(
                walletFile.readBytes(),
                pass,
                name.trim(),
                symbol.trim(),
                decimals.toLong(),
                initialSupply,
                maxSupply,
                nonce,
                feeBase,
                rpcUrl,
                rpcToken,
                chainDbFile().absolutePath
            )
        )
        val txHex = obj.optString("tx_hex")
        if (broadcast && rpcUrl.isNotBlank() && txHex.isNotBlank()) {
            val txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
            obj.put("txid", txid)
            addLog("Broadcast ASSET_CREATE ${symbol.trim()} txid=$txid")
            notifications.post("RNA Token Created", "${symbol.trim()} submitted to network")
        }
        val assetId = obj.optString("asset_id")
        if (assetId.length == 64) {
            val ids = trackedAssetIds().toMutableList()
            if (!ids.contains(assetId.lowercase())) {
                ids.add(assetId.lowercase())
                saveTrackedAssetIds(ids)
            }
        }
        return obj
    }

    fun sendAssetTransfer(assetIdHex: String, toPubHex: String, amountBase: Long, feeBase: Long, broadcast: Boolean): Pair<String, String?> {
        val pass = requirePass()
        Mobile.validateAddress(toPubHex.trim())
        val txHex = Mobile.createAssetTransferHex(
            walletFile.readBytes(),
            pass,
            assetIdHex.trim(),
            toPubHex.trim(),
            amountBase,
            feeBase,
            rpcUrl,
            rpcToken,
            chainDbFile().absolutePath
        )
        var txid: String? = null
        if (broadcast && rpcUrl.isNotBlank()) {
            txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
            addLog("Broadcast RNA TRANSFER txid=$txid")
            notifications.post("Token Sent", "TXID: ${txid.take(14)}...")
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
        if (nodeBootstrap.isBlank()) {
            try {
                val boot = Mobile.resolveBootstrapFromRPC(rpcUrl, rpcToken)
                if (boot.isNotBlank()) nodeBootstrap = boot
            } catch (_: Throwable) {
            }
        }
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

    fun startNodeRelayService() {
        val pass = requirePass()
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_START
            putExtra(NodeForegroundService.EXTRA_BACKUP, walletFile.readBytes())
            putExtra(NodeForegroundService.EXTRA_PASS, pass)
            putExtra(NodeForegroundService.EXTRA_DB, chainDbFile().absolutePath)
            putExtra(NodeForegroundService.EXTRA_LISTEN_P2P, nodeListenP2P)
            putExtra(NodeForegroundService.EXTRA_LISTEN_RELAY, nodeListenRelay)
            putExtra(NodeForegroundService.EXTRA_LISTEN_RPC, nodeListenRPC)
            putExtra(NodeForegroundService.EXTRA_RPC_TOKEN, nodeRPCToken)
            putExtra(NodeForegroundService.EXTRA_BOOTSTRAP, nodeBootstrap)
            putExtra(NodeForegroundService.EXTRA_REMOTE_RPC_URL, rpcUrl)
            putExtra(NodeForegroundService.EXTRA_REMOTE_RPC_TOKEN, rpcToken)
            putExtra(NodeForegroundService.EXTRA_ENABLE_LAN, nodeEnableLAN)
            putExtra(NodeForegroundService.EXTRA_ENABLE_NAT, nodeEnableNAT)
            putExtra(NodeForegroundService.EXTRA_PRUNE_KEEP, nodePruneKeep)
        }
        ContextCompat.startForegroundService(ctx, intent)
        addLog("Started Keep-Awake Node+Relay (LAN=$nodeEnableLAN, NAT=$nodeEnableNAT, prune=$nodePruneKeep)")
        notifications.post("Node + Relay Started", "Running with Keep-Awake service")
    }

    fun stopNodeRelayService() {
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_STOP
        }
        runCatching { ctx.startService(intent) }.onFailure {
            runCatching { ctx.stopService(Intent(ctx, NodeForegroundService::class.java)) }
        }
        addLog("Stopped Keep-Awake Node+Relay service")
    }

    fun startBackgroundMinerService() {
        val pass = requirePass()
        val netId = cachedSummary?.networkId ?: preferredNetworkId
        if (netId != 3L) {
            val st = nodeRelayStatus()
            if (!st.optBoolean("running", false)) {
                error("Start embedded Full Node first — offline wallet mining is disabled")
            }
            if (st.optInt("peers_count", 0) <= 0) {
                error("Connect embedded Full Node to at least 1 P2P peer before mining")
            }
        }
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_START_MINER
            putExtra(NodeForegroundService.EXTRA_BACKUP, walletFile.readBytes())
            putExtra(NodeForegroundService.EXTRA_PASS, pass)
            putExtra(NodeForegroundService.EXTRA_DB, chainDbFile().absolutePath)
            putExtra(NodeForegroundService.EXTRA_MINER_THREADS, minerThreads)
        }
        ContextCompat.startForegroundService(ctx, intent)
        addLog("Started background CPU miner ($minerThreads thread(s))")
        notifications.post("Background Miner Started", "Mining with $minerThreads thread(s) in Keep-Awake service")
    }

    fun stopBackgroundMinerService() {
        val intent = Intent(ctx, NodeForegroundService::class.java).apply {
            action = NodeForegroundService.ACTION_STOP_MINER
        }
        runCatching { ctx.startService(intent) }.onFailure {
            runAsync(work = { Mobile.stopBackgroundMiner() }, onSuccess = {}, onError = {})
        }
        addLog("Stopped background CPU miner")
    }

    fun minerStatus(): JSONObject {
        val st = JSONObject(Mobile.minerStatusJSON())
        if (st.optBoolean("running", false)) {
            val bal = st.optLong("balance", -1L)
            if (bal >= 0L) {
                cachedSummary = cachedSummary?.copy(balance = bal)
            }
        }
        return st
    }

    fun nodeRelayStatus(): JSONObject = JSONObject(Mobile.nodeAndRelayStatusJSON())

    fun parseDeepLink(rawUri: String): JSONObject = JSONObject(Mobile.parseRosariaURIJSON(rawUri))

    fun signAuthChallenge(challenge: String): JSONObject {
        val pass = requirePass()
        val res = JSONObject(Mobile.signChallengeJSON(walletFile.readBytes(), pass, challenge))
        addLog("Signed service auth challenge")
        return res
    }

    fun exportMessengerBridge(): JSONObject {
        val pass = requirePass()
        val raw = Mobile.walletExportMessengerBridgeJSON(
            walletFile.readBytes(),
            pass,
            rpcUrl,
            rpcToken,
            relayMaddr
        )
        addLog("Exported isolated messenger bridge key")
        return JSONObject(raw)
    }

    fun postCallback(callbackUrl: String, payload: JSONObject) {
        Mobile.postCallbackJSON(callbackUrl, payload.toString())
        addLog("Delivered callback to $callbackUrl")
    }

    fun estimateFeeOrDefault(targetWeight: Long = 500L, fallback: Long = 500_000L): Long {
        if (rpcUrl.isBlank()) return fallback
        return try {
            val est = Mobile.remoteEstimateFee(rpcUrl, rpcToken, targetWeight)
            if (est > fallback) est else fallback
        } catch (_: Throwable) {
            fallback
        }
    }

    fun discoverNodes(timeoutMs: Long = 2500L): JSONArray {
        val netId = cachedSummary?.networkId ?: preferredNetworkId
        val arr = JSONArray(Mobile.discoverNodesJSON(netId, timeoutMs))
        addLog("Discovered ${arr.length()} node(s) on LAN (net=$netId)")
        return arr
    }

    fun broadcastTx(txHex: String): String {
        if (rpcUrl.isBlank()) error("RPC endpoint is not configured")
        val txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
        addLog("Broadcasted tx $txid")
        return txid
    }

    private fun requirePass(): String = sessionPassphrase ?: error("Wallet is locked")
}
