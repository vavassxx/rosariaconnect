package com.rosariaconnect.messenger.data

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import com.rosariaconnect.mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.security.KeyStore
import java.security.SecureRandom
import java.util.concurrent.Executors
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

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
        private const val KEY_PRIV_ENC = "messenger_priv_enc"
        private const val KEY_WALLET_ADDR = "linked_wallet_addr"
        private const val KEY_RPC_URL = "linked_rpc_url"
        private const val KEY_RPC_TOKEN = "linked_rpc_token"
        private const val KEY_RPC_TOKEN_ENC = "linked_rpc_token_enc"
        private const val KEY_LINKED = "wallet_linked"
        private const val KEY_LINK_STATE = "pending_link_state"
        private const val KEY_LINK_EXP = "pending_link_exp_ms"
        private const val KEYSTORE_ALIAS = "rosaria_messenger_aes_v1"
        private const val LINK_TTL_MS = 300_000L
        const val MAX_ATTACHMENT_BYTES = 1024 * 1024 // 1 MiB protocol limit
    }

    private val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
    private val executor = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())

    private fun getOrCreateKeystoreKey(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(KEYSTORE_ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(
                KEYSTORE_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    private fun sealSecret(plain: String): String {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKeystoreKey())
        val ct = cipher.doFinal(plain.toByteArray(Charsets.UTF_8))
        val combined = ByteArray(1 + cipher.iv.size + ct.size)
        combined[0] = cipher.iv.size.toByte()
        System.arraycopy(cipher.iv, 0, combined, 1, cipher.iv.size)
        System.arraycopy(ct, 0, combined, 1 + cipher.iv.size, ct.size)
        return Base64.encodeToString(combined, Base64.NO_WRAP)
    }

    private fun openSecret(encoded: String): String? {
        if (encoded.isBlank()) return null
        return runCatching {
            val combined = Base64.decode(encoded, Base64.NO_WRAP)
            val ivLen = combined[0].toInt() and 0xff
            val iv = combined.copyOfRange(1, 1 + ivLen)
            val ct = combined.copyOfRange(1 + ivLen, combined.size)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, getOrCreateKeystoreKey(), GCMParameterSpec(128, iv))
            String(cipher.doFinal(ct), Charsets.UTF_8)
        }.getOrNull()
    }

    private fun loadPrivHex(): String {
        val enc = prefs.getString(KEY_PRIV_ENC, "").orEmpty()
        if (enc.isNotEmpty()) {
            openSecret(enc)?.trim()?.let { if (it.length == 64) return it }
        }
        // Migrate legacy plaintext key if present.
        val legacy = prefs.getString(KEY_PRIV_HEX, "").orEmpty().trim()
        if (legacy.length == 64) {
            savePrivHex(legacy)
            return legacy
        }
        return ""
    }

    private fun savePrivHex(privHex: String) {
        val sealed = sealSecret(privHex.trim())
        prefs.edit().putString(KEY_PRIV_ENC, sealed).remove(KEY_PRIV_HEX).apply()
    }

    private fun saveRpcToken(token: String) {
        if (token.isBlank()) {
            prefs.edit().remove(KEY_RPC_TOKEN_ENC).remove(KEY_RPC_TOKEN).apply()
            return
        }
        prefs.edit().putString(KEY_RPC_TOKEN_ENC, sealSecret(token.trim())).remove(KEY_RPC_TOKEN).apply()
    }

    @Volatile
    var myPubKey: String = ""
        private set

    fun shutdown() {
        executor.shutdown()
    }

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
        var priv = loadPrivHex()
        if (priv.length != 64) {
            priv = Mobile.messengerGenerateIdentityHex()
            savePrivHex(priv)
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
        savePrivHex(clean)
        val started = parseStatus(Mobile.messengerStart(dbPath(), clean, "/ip4/0.0.0.0/tcp/0"))
        myPubKey = started.pubKey
        return started
    }

    /**
     * Validates that an incoming `rosaria-chat://linked` callback carries the single-use
     * state nonce generated by an explicit user tap on "Link Rosaria Wallet".
     */
    fun verifyLinkState(uri: Uri): Boolean {
        val got = uri.getQueryParameter("state").orEmpty().trim()
        val want = prefs.getString(KEY_LINK_STATE, "").orEmpty()
        val exp = prefs.getLong(KEY_LINK_EXP, 0L)
        if (want.isEmpty() || got.isEmpty() || System.currentTimeMillis() > exp) {
            return false
        }
        return want == got
    }

    /**
     * Applies callback parameters from `rosaria-chat://linked?...` sent by RosariaConnect Wallet
     * after verifying single-use state and receiving explicit user confirmation.
     */
    fun applyWalletLinkUri(uri: Uri): MessengerStatus {
        require(verifyLinkState(uri)) { "Expired or invalid wallet link state — initiate linking from Settings" }
        prefs.edit().remove(KEY_LINK_STATE).remove(KEY_LINK_EXP).apply()

        val priv = uri.getQueryParameter("messenger_priv").orEmpty().trim()
        val walletAddr = uri.getQueryParameter("wallet_address").orEmpty().trim()
        val rpc = uri.getQueryParameter("rpc").orEmpty().trim()
        val token = uri.getQueryParameter("token").orEmpty().trim()
        val relay = uri.getQueryParameter("relay").orEmpty().trim()
        require(priv.length == 64) { "Missing derived messenger key in link callback" }

        savePrivHex(priv)
        saveRpcToken(token)
        prefs.edit()
            .putString(KEY_WALLET_ADDR, walletAddr)
            .putString(KEY_RPC_URL, rpc)
            .putBoolean(KEY_LINKED, true)
            .apply()

        val status = restartWithIdentity(priv)
        if (relay.isNotEmpty()) {
            runCatching { Mobile.messengerAddRelay(relay, "Linked Wallet Relay", true) }
        }
        return status
    }

    fun buildWalletLinkIntent(): Intent {
        val raw = ByteArray(16)
        SecureRandom().nextBytes(raw)
        val state = raw.joinToString("") { "%02x".format(it) }
        prefs.edit()
            .putString(KEY_LINK_STATE, state)
            .putLong(KEY_LINK_EXP, System.currentTimeMillis() + LINK_TTL_MS)
            .commit()
        val callback = Uri.Builder()
            .scheme("rosaria-chat")
            .authority("linked")
            .appendQueryParameter("state", state)
            .build()
            .toString()
        val uri = Uri.Builder()
            .scheme("rosaria")
            .authority("messenger-link")
            .appendQueryParameter("name", "Rosaria Messenger")
            .appendQueryParameter("callback", callback)
            .build()
        return Intent(Intent.ACTION_VIEW, uri).addFlags(
            Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP
        )
    }

    fun buildWalletPayIntent(toWalletAddr: String, memo: String = ""): Intent {
        val b = Uri.Builder()
            .scheme("rosaria")
            .authority("pay")
            .appendQueryParameter("to", toWalletAddr.trim())
        if (memo.isNotBlank()) {
            b.appendQueryParameter("memo", memo.trim())
        }
        return Intent(Intent.ACTION_VIEW, b.build()).addFlags(
            Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP
        )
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
