package com.rosariaconnect.messenger.ui

import android.graphics.drawable.GradientDrawable
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.OpenableColumns
import android.view.Gravity
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.fragment.app.Fragment
import com.rosariaconnect.messenger.MainActivity
import com.rosariaconnect.messenger.data.MessageItem
import com.rosariaconnect.messenger.data.MessengerRepository
import com.rosariaconnect.messenger.ui.UiTheme.dp

/**
 * Conversation thread view with E2EE message bubbles, file attachments (<= 1 MiB),
 * periodic relay polling, and one-tap RSRIA payment handoff to RosariaConnect Wallet.
 */
class ChatThreadFragment : Fragment() {

    companion object {
        private const val ARG_CHAT_ID = "chat_id"
        private const val ARG_TITLE = "title"
        private const val ARG_KIND = "kind"
        private const val ARG_PEER = "peer_pub"

        fun newInstance(chatId: String, title: String, kind: String, peerPub: String) = ChatThreadFragment().apply {
            arguments = Bundle().apply {
                putString(ARG_CHAT_ID, chatId)
                putString(ARG_TITLE, title)
                putString(ARG_KIND, kind)
                putString(ARG_PEER, peerPub)
            }
        }
    }

    private lateinit var chatId: String
    private lateinit var chatTitle: String
    private lateinit var chatKind: String
    private lateinit var peerPub: String

    private lateinit var messagesScroll: ScrollView
    private lateinit var messagesBox: LinearLayout
    private lateinit var inputEdit: EditText
    private lateinit var sendBtn: View
    private lateinit var payBtn: View
    private var peerWalletAddr: String = ""

    private val act get() = requireActivity() as MainActivity
    private val repo get() = act.repo
    private val pollHandler = Handler(Looper.getMainLooper())
    private val pollRunnable = object : Runnable {
        override fun run() {
            if (!isAdded) return
            syncAndLoad(quiet = true)
            pollHandler.postDelayed(this, 6000L)
        }
    }

    private val pickAttachment = registerForActivityResult(ActivityResultContracts.GetContent()) { uri: Uri? ->
        if (uri != null) sendPickedFile(uri)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        chatId = requireArguments().getString(ARG_CHAT_ID).orEmpty()
        chatTitle = requireArguments().getString(ARG_TITLE).orEmpty()
        chatKind = requireArguments().getString(ARG_KIND).orEmpty()
        peerPub = requireArguments().getString(ARG_PEER).orEmpty()
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(UiTheme.Bg)
        }

        val header = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(UiTheme.Surface)
            setPadding(ctx.dp(10), ctx.dp(10), ctx.dp(10), ctx.dp(10))
        }
        header.addView(UiTheme.secondaryButton(ctx, "←") {
            parentFragmentManager.popBackStack()
        }.apply {
            layoutParams = LinearLayout.LayoutParams(ctx.dp(46), LinearLayout.LayoutParams.WRAP_CONTENT).apply {
                marginEnd = ctx.dp(8)
            }
        })

        val titleCol = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        }
        titleCol.addView(UiTheme.heading(ctx, chatTitle.ifBlank { UiTheme.shortHex(peerPub) }, 16f))
        val sub = if (chatKind == "group") "E2EE Group" else UiTheme.shortHex(peerPub)
        titleCol.addView(UiTheme.caption(ctx, sub, UiTheme.TextMuted, 11f))
        header.addView(titleCol)

        payBtn = UiTheme.secondaryButton(ctx, "Pay", UiTheme.SurfaceAlt, UiTheme.Success) {
            if (peerWalletAddr.isNotEmpty()) {
                runCatching { startActivity(repo.buildWalletPayIntent(peerWalletAddr, "From Messenger")) }
                    .onFailure { Toast.makeText(ctx, "Install RosariaConnect Wallet to pay", Toast.LENGTH_LONG).show() }
            }
        }.apply {
            visibility = View.GONE
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { marginEnd = ctx.dp(6) }
        }
        header.addView(payBtn)

        header.addView(UiTheme.secondaryButton(ctx, "Sync") { syncAndLoad(quiet = false) })
        root.addView(header)

        messagesScroll = ScrollView(ctx).apply {
            layoutParams = LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f)
        }
        messagesBox = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(12), ctx.dp(12), ctx.dp(12), ctx.dp(12))
        }
        messagesScroll.addView(messagesBox)
        root.addView(messagesScroll)

        val composer = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(UiTheme.Surface)
            setPadding(ctx.dp(8), ctx.dp(8), ctx.dp(8), ctx.dp(8))
        }
        composer.addView(UiTheme.secondaryButton(ctx, "📎") {
            pickAttachment.launch("*/*")
        }.apply {
            layoutParams = LinearLayout.LayoutParams(ctx.dp(48), LinearLayout.LayoutParams.WRAP_CONTENT).apply {
                marginEnd = ctx.dp(6)
            }
        })
        inputEdit = EditText(ctx).apply {
            hint = "Encrypted message..."
            setHintTextColor(UiTheme.TextMuted)
            setTextColor(UiTheme.TextPrimary)
            textSize = 14f
            background = GradientDrawable().apply {
                setColor(UiTheme.Bg)
                cornerRadius = ctx.dp(12).toFloat()
                setStroke(ctx.dp(1), UiTheme.Border)
            }
            setPadding(ctx.dp(12), ctx.dp(10), ctx.dp(12), ctx.dp(10))
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = ctx.dp(6)
            }
        }
        composer.addView(inputEdit)
        sendBtn = UiTheme.primaryButton(ctx, "Send") { sendText() }
        composer.addView(sendBtn)
        root.addView(composer)

        return root
    }

    override fun onResume() {
        super.onResume()
        lookupContactWallet()
        loadMessages()
        pollHandler.postDelayed(pollRunnable, 4000L)
    }

    override fun onPause() {
        super.onPause()
        pollHandler.removeCallbacks(pollRunnable)
    }

    private fun lookupContactWallet() {
        if (chatKind != "direct" || peerPub.isBlank()) return
        repo.runAsync(
            work = { repo.listContacts().firstOrNull { it.pubKey.equals(peerPub, ignoreCase = true) }?.walletAddr.orEmpty() },
            onSuccess = { addr ->
                peerWalletAddr = addr
                payBtn.visibility = if (addr.isNotBlank()) View.VISIBLE else View.GONE
            },
            onError = {}
        )
    }

    private fun syncAndLoad(quiet: Boolean) {
        repo.runAsync(
            work = {
                runCatching { repo.syncRelays() }
                repo.markChatRead(chatId)
                repo.listMessages(chatId)
            },
            onSuccess = { msgs ->
                renderMessages(msgs)
                if (!quiet) context?.let { Toast.makeText(it, "Synced", Toast.LENGTH_SHORT).show() }
            },
            onError = { err ->
                if (!quiet) context?.let { Toast.makeText(it, "Sync failed: ${err.message}", Toast.LENGTH_SHORT).show() }
            }
        )
    }

    private fun loadMessages() {
        repo.runAsync(
            work = {
                repo.markChatRead(chatId)
                repo.listMessages(chatId)
            },
            onSuccess = { renderMessages(it) },
            onError = { err -> context?.let { Toast.makeText(it, "Load failed: ${err.message}", Toast.LENGTH_LONG).show() } }
        )
    }

    private fun sendText() {
        val text = inputEdit.text?.toString()?.trim().orEmpty()
        if (text.isEmpty()) return
        sendBtn.isEnabled = false
        repo.runAsync(
            work = {
                repo.sendText(chatId, text)
                repo.listMessages(chatId)
            },
            onSuccess = {
                if (isAdded) {
                    sendBtn.isEnabled = true
                    inputEdit.setText("")
                    renderMessages(it)
                }
            },
            onError = { err ->
                if (isAdded) {
                    sendBtn.isEnabled = true
                    context?.let { Toast.makeText(it, "Send failed: ${err.message}", Toast.LENGTH_LONG).show() }
                }
            }
        )
    }

    private fun sendPickedFile(uri: Uri) {
        val ctx = context ?: return
        repo.runAsync(
            work = {
                val resolver = ctx.contentResolver
                val mime = resolver.getType(uri) ?: "application/octet-stream"
                var name = "attachment.bin"
                resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { c ->
                    if (c.moveToFirst()) {
                        val idx = c.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                        if (idx >= 0) name = c.getString(idx) ?: name
                    }
                }
                val bytes = resolver.openInputStream(uri)?.use { stream ->
                    val out = java.io.ByteArrayOutputStream()
                    val buf = ByteArray(8192)
                    var total = 0
                    while (true) {
                        val n = stream.read(buf)
                        if (n <= 0) break
                        total += n
                        if (total > MessengerRepository.MAX_ATTACHMENT_BYTES) {
                            error("File exceeds 1 MiB attachment limit")
                        }
                        out.write(buf, 0, n)
                    }
                    out.toByteArray()
                } ?: error("Cannot read selected file")
                repo.sendAttachment(chatId, name, mime, bytes)
                repo.listMessages(chatId)
            },
            onSuccess = {
                renderMessages(it)
                Toast.makeText(ctx, "Attachment sent", Toast.LENGTH_SHORT).show()
            },
            onError = { Toast.makeText(ctx, "Attachment failed: ${it.message}", Toast.LENGTH_LONG).show() }
        )
    }

    private fun renderMessages(msgs: List<MessageItem>) {
        val ctx = context ?: return
        messagesBox.removeAllViews()
        if (msgs.isEmpty()) {
            messagesBox.addView(UiTheme.caption(ctx, "No messages yet. Say hello — end-to-end encrypted via secp256k1 ECDH + XChaCha20-Poly1305.", UiTheme.TextMuted).apply {
                gravity = Gravity.CENTER
                setPadding(ctx.dp(16), ctx.dp(32), ctx.dp(16), ctx.dp(32))
            })
            return
        }

        for (m in msgs) {
            val isOut = m.direction == "out"
            val row = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = if (isOut) Gravity.END else Gravity.START
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply { bottomMargin = ctx.dp(8) }
            }

            val bubble = LinearLayout(ctx).apply {
                orientation = LinearLayout.VERTICAL
                background = GradientDrawable().apply {
                    setColor(if (isOut) UiTheme.BubbleOut else UiTheme.BubbleIn)
                    cornerRadius = ctx.dp(14).toFloat()
                    setStroke(ctx.dp(1), UiTheme.Border)
                }
                setPadding(ctx.dp(12), ctx.dp(8), ctx.dp(12), ctx.dp(8))
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply {
                    if (isOut) marginStart = ctx.dp(48) else marginEnd = ctx.dp(48)
                }
            }

            if (!isOut && chatKind == "group") {
                bubble.addView(UiTheme.caption(ctx, UiTheme.shortHex(m.senderPub, 6), UiTheme.Primary, 11f))
            }

            if (m.attachmentName.isNotBlank()) {
                bubble.addView(UiTheme.badge(ctx, "📎 ${m.attachmentName} (${m.attachmentMime})", UiTheme.SurfaceAlt, UiTheme.Primary).apply {
                    layoutParams = LinearLayout.LayoutParams(
                        LinearLayout.LayoutParams.WRAP_CONTENT,
                        LinearLayout.LayoutParams.WRAP_CONTENT
                    ).apply { bottomMargin = ctx.dp(4) }
                })
            }

            val bodyText = m.body.ifBlank { if (m.attachmentName.isNotBlank()) "[Attachment]" else "" }
            if (bodyText.isNotEmpty()) {
                bubble.addView(TextView(ctx).apply {
                    text = bodyText
                    textSize = 14f
                    setTextColor(UiTheme.TextPrimary)
                })
            }

            val meta = buildString {
                append(UiTheme.formatTime(m.createdAt))
                if (isOut && m.status.isNotBlank()) {
                    append(" • ")
                    append(m.status)
                }
            }
            bubble.addView(UiTheme.caption(ctx, meta, UiTheme.TextMuted, 10f).apply {
                gravity = Gravity.END
                setPadding(0, ctx.dp(4), 0, 0)
            })

            row.addView(bubble)
            messagesBox.addView(row)
        }

        messagesScroll.post { messagesScroll.fullScroll(View.FOCUS_DOWN) }
    }
}
