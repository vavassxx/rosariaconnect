package com.rosariaconnect.messenger.data

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Handler
import android.os.Looper
import com.rosariaconnect.mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors

data class ContactItem(
    val pubKey: String,
    val alias: String,
    val walletAddr: String,
    val note: String,
    val relayAddr: String
)

data class ChatItem(
    val chatId: String,
    val kind: String,
    val title: String,
    val peerPub: String,
    val groupId: String,
    val members: List<String>,
    val lastMsgPreview: String,
    val lastMsgAt: Long,
    val unreadCount: Int
)

data class MessageItem(
    val msgId: String,
    val chatId: String,
    val senderPub: String,
    val direction: String,
    val kind: Int,
    val body: String,
    val attachmentName: String,
    val attachmentMime: String,
    val status: String,
    val createdAt: Long
)

data class RelayItem(
    val maddr: String,
    val label: String,
    val isDefault: Boolean,
    val lastOkAt: Long
)

data class MessengerStatus(
    val running: Boolean,
    val pubKey: String,
    val addrs: List<String>
)

/**
 * Single repository mediating between Rosaria Messenger UI and the shared Go Mobile AAR.
 * Keeps its own SQLite database and links to RosariaConnect Wallet via rosaria://messenger-link.
 */
class MessengerRepository(private val ctx: Context) {

    companion object {
        private const val PREFS = "rosaria_messenger_prefs"
        private const val KEY_PRIV_HEX = "messenger_priv_hex"
        private const val KEY_WALLET_ADDR = "linked_wallet_addr"
        private const val KEY_RPC_URL = "linked_rpc_url"
        private const val KEY_RPC_TOKEN = "linked_rpc_token"
        private const val KEY_LINKED = "wallet_linked"
        const val MAX_ATTACHMENT_BYTES = 1024 * 1024 // 1 MiB protocol limit
    }

    private val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val executor = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())

    var myPubKey: String = ""
        private set

    fun dbPath(): String = File(ctx.filesDir, "messenger.db").absolutePath

    fun isWalletLinked(): Boolean = prefs.getBoolean(KEY_LINKED, false)
    fun linkedWalletAddr(): String = prefs.getString(KEY_WALLET_ADDR, "").orEmpty()
    fun linkedRpcUrl(): String = prefs.getString(KEY_RPC_URL, "").orEmpty()

    fun <T> runAsync(work: () -> T, onSuccess: (T) -> Unit, onError: (Throwable) -> Unit) {
        executor.execute {
            try {
                val res = work()
                main.post { onSuccess(res) }
            } catch (t: Throwable) {
                main.post { onError(t) }
            }
        }
    }

    fun ensureStarted(): MessengerStatus {
        var priv = prefs.getString(KEY_PRIV_HEX, "").orEmpty().trim()
        if (priv.length != 64) {
            priv = Mobile.messengerGenerateIdentityHex()
            prefs.edit().putString(KEY_PRIV_HEX, priv).apply()
        }
        val stRaw = Mobile.messengerStatusJSON()
        val st = parseStatus(stRaw)
        if (st.running && st.pubKey.isNotEmpty()) {
            myPubKey = st.pubKey
            return st
        }
        val started = parseStatus(Mobile.messengerStart(dbPath(), priv, "/ip4/0.0.0.0/tcp/0"))
        myPubKey = started.pubKey
        return started
    }

    fun restartWithIdentity(privHex: String): MessengerStatus {
        val clean = privHex.trim()
        require(clean.length == 64) { "Invalid messenger private key" }
        prefs.edit().putString(KEY_PRIV_HEX, clean).apply()
        val started = parseStatus(Mobile.messengerStart(dbPath(), clean, "/ip4/0.0.0.0/tcp/0"))
        myPubKey = started.pubKey
        return started
    }

    /**
     * Applies callback parameters from `rosaria-chat://linked?...` sent by RosariaConnect Wallet.
     */
    fun applyWalletLinkUri(uri: Uri): MessengerStatus {
        val priv = uri.getQueryParameter("messenger_priv").orEmpty().trim()
        val walletAddr = uri.getQueryParameter("wallet_address").orEmpty().trim()
        val rpc = uri.getQueryParameter("rpc").orEmpty().trim()
        val token = uri.getQueryParameter("token").orEmpty().trim()
        val relay = uri.getQueryParameter("relay").orEmpty().trim()
        require(priv.length == 64) { "Missing derived messenger key in link callback" }

        prefs.edit()
            .putString(KEY_PRIV_HEX, priv)
            .putString(KEY_WALLET_ADDR, walletAddr)
            .putString(KEY_RPC_URL, rpc)
            .putString(KEY_RPC_TOKEN, token)
            .putBoolean(KEY_LINKED, true)
            .apply()

        val status = restartWithIdentity(priv)
        if (relay.isNotEmpty()) {
            runCatching { Mobile.messengerAddRelay(relay, "Linked Wallet Relay", true) }
        }
        return status
    }

    fun buildWalletLinkIntent(): Intent {
        val uri = Uri.Builder()
            .scheme("rosaria")
            .authority("messenger-link")
            .appendQueryParameter("name", "Rosaria Messenger")
            .appendQueryParameter("callback", "rosaria-chat://linked")
            .build()
        return Intent(Intent.ACTION_VIEW, uri).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }

    fun buildWalletPayIntent(toWalletAddr: String, memo: String = ""): Intent {
        val b = Uri.Builder()
            .scheme("rosaria")
            .authority("pay")
            .appendQueryParameter("to", toWalletAddr.trim())
        if (memo.isNotBlank()) {
            b.appendQueryParameter("memo", memo.trim())
        }
        return Intent(Intent.ACTION_VIEW, b.build()).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }

    fun status(): MessengerStatus {
        val st = parseStatus(Mobile.messengerStatusJSON())
        if (st.pubKey.isNotEmpty()) myPubKey = st.pubKey
        return st
    }

    fun listChats(): List<ChatItem> {
        ensureStarted()
        val arr = JSONArray(Mobile.messengerListChatsJSON())
        return (0 until arr.length()).map { parseChat(arr.getJSONObject(it)) }
    }

    fun openDirectChat(peerPub: String, alias: String): ChatItem {
        ensureStarted()
        return parseChat(JSONObject(Mobile.messengerOpenDirectChat(peerPub.trim(), alias.trim())))
    }

    fun createGroupChat(title: String, membersCsv: String): ChatItem {
        ensureStarted()
        return parseChat(JSONObject(Mobile.messengerCreateGroupChat(title.trim(), membersCsv.trim())))
    }

    fun markChatRead(chatId: String) {
        ensureStarted()
        Mobile.messengerMarkChatRead(chatId)
    }

    fun deleteChat(chatId: String) {
        ensureStarted()
        Mobile.messengerDeleteChat(chatId)
    }

    fun listMessages(chatId: String, limit: Long = 200): List<MessageItem> {
        ensureStarted()
        val arr = JSONArray(Mobile.messengerListMessagesJSON(chatId, limit))
        return (0 until arr.length()).map { parseMessage(arr.getJSONObject(it)) }
    }

    fun sendText(chatId: String, text: String): MessageItem {
        ensureStarted()
        return parseMessage(JSONObject(Mobile.messengerSendText(chatId, text)))
    }

    fun sendAttachment(chatId: String, filename: String, mimeType: String, data: ByteArray): MessageItem {
        ensureStarted()
        require(data.size <= MAX_ATTACHMENT_BYTES) { "Attachment exceeds 1 MiB limit" }
        return parseMessage(JSONObject(Mobile.messengerSendAttachment(chatId, filename, mimeType, data)))
    }

    fun listContacts(): List<ContactItem> {
        ensureStarted()
        val arr = JSONArray(Mobile.messengerListContactsJSON())
        return (0 until arr.length()).map { i ->
            val o = arr.getJSONObject(i)
            ContactItem(
                pubKey = o.optString("pubkey"),
                alias = o.optString("alias"),
                walletAddr = o.optString("wallet_addr"),
                note = o.optString("note"),
                relayAddr = o.optString("relay_addr")
            )
        }
    }

    fun upsertContact(pubHex: String, alias: String, walletAddr: String, note: String, relayAddr: String) {
        ensureStarted()
        Mobile.messengerUpsertContact(pubHex.trim(), alias.trim(), walletAddr.trim(), note.trim(), relayAddr.trim())
    }

    fun deleteContact(pubHex: String) {
        ensureStarted()
        Mobile.messengerDeleteContact(pubHex.trim())
    }

    fun listRelays(): List<RelayItem> {
        ensureStarted()
        val arr = JSONArray(Mobile.messengerListRelaysJSON())
        return (0 until arr.length()).map { i ->
            val o = arr.getJSONObject(i)
            RelayItem(
                maddr = o.optString("maddr"),
                label = o.optString("label"),
                isDefault = o.optBoolean("is_default"),
                lastOkAt = o.optLong("last_ok_at")
            )
        }
    }

    fun addRelay(maddr: String, label: String, isDefault: Boolean) {
        ensureStarted()
        Mobile.messengerAddRelay(maddr.trim(), label.trim(), isDefault)
    }

    fun removeRelay(maddr: String) {
        ensureStarted()
        Mobile.messengerRemoveRelay(maddr.trim())
    }

    fun syncRelays(): Int {
        ensureStarted()
        val obj = JSONObject(Mobile.messengerSyncRelaysJSON())
        return obj.optInt("synced", 0)
    }

    private fun parseStatus(raw: String): MessengerStatus {
        val o = JSONObject(raw)
        val addrsArr = o.optJSONArray("addrs")
        val addrs = if (addrsArr != null) {
            (0 until addrsArr.length()).map { addrsArr.optString(it) }
        } else emptyList()
        return MessengerStatus(
            running = o.optBoolean("running"),
            pubKey = o.optString("pubkey"),
            addrs = addrs
        )
    }

    private fun parseChat(o: JSONObject): ChatItem {
        val mArr = o.optJSONArray("members")
        val members = if (mArr != null) {
            (0 until mArr.length()).map { mArr.optString(it) }
        } else emptyList()
        return ChatItem(
            chatId = o.optString("chat_id"),
            kind = o.optString("kind"),
            title = o.optString("title"),
            peerPub = o.optString("peer_pub"),
            groupId = o.optString("group_id"),
            members = members,
            lastMsgPreview = o.optString("last_msg_preview"),
            lastMsgAt = o.optLong("last_msg_at"),
            unreadCount = o.optInt("unread_count")
        )
    }

    private fun parseMessage(o: JSONObject): MessageItem = MessageItem(
        msgId = o.optString("msg_id"),
        chatId = o.optString("chat_id"),
        senderPub = o.optString("sender_pub"),
        direction = o.optString("direction"),
        kind = o.optInt("kind"),
        body = o.optString("body"),
        attachmentName = o.optString("attachment_name"),
        attachmentMime = o.optString("attachment_mime"),
        status = o.optString("status"),
        createdAt = o.optLong("created_at")
    )
}
