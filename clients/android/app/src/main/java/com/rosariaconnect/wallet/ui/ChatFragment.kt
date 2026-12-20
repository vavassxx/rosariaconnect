package com.rosariaconnect.wallet.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Toast
import androidx.fragment.app.Fragment
import com.rosariaconnect.wallet.MainActivity
import com.rosariaconnect.wallet.data.ChatMessage
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.Theme.dp
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * Off-chain E2EE Messenger tab: identity key, relay settings, send & inbox.
 */
class ChatFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var inboxContainer: LinearLayout

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(24))
        }
        scroll.addView(root)

        // Identity & Relay Card
        val (idCard, idBox) = Theme.sectionCard(ctx, alt = true)
        idBox.addView(Theme.heading(ctx, "E2EE Messenger"))
        val myPub = repo.cachedSummary?.messengerPub.orEmpty()
        idBox.addView(Theme.caption(ctx, "Your Messenger PubKey (tap to copy)", Theme.TextMuted, 11f).apply {
            setPadding(0, 0, 0, ctx.dp(4))
        })
        idBox.addView(Theme.monoBadge(ctx, myPub.ifEmpty { "Unavailable" }).apply {
            setOnClickListener { if (myPub.isNotEmpty()) Theme.copyToClipboard(ctx, "Messenger Key", myPub) }
        })
        val (relayTil, relayEdit) = Theme.inputField(ctx, "Relay Multiaddr", initial = repo.relayMaddr)
        relayTil.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(10) }
        idBox.addView(relayTil)
        root.addView(idCard)

        // Compose Card
        val (sendCard, sendBox) = Theme.sectionCard(ctx)
        sendBox.addView(Theme.heading(ctx, "New Encrypted Message"))
        val (toTil, toEdit) = Theme.inputField(ctx, "Recipient Messenger PubKey (hex)")
        val (msgTil, msgEdit) = Theme.inputField(ctx, "Message", multiline = true)
        repo.pendingLink?.let { link ->
            if (link.optString("action") == "chat") {
                val r = link.optString("relay")
                if (r.isNotEmpty()) {
                    repo.relayMaddr = r
                    relayEdit.setText(r)
                }
                toEdit.setText(link.optString("to"))
                msgEdit.setText(link.optString("text"))
                repo.pendingLink = null
            }
        }
        sendBox.addView(toTil)
        sendBox.addView(msgTil)

        val sendBtn = Theme.primaryButton(ctx, "Send E2EE") {
            repo.relayMaddr = relayEdit.text?.toString().orEmpty()
            val to = toEdit.text?.toString().orEmpty()
            val txt = msgEdit.text?.toString().orEmpty()
            repo.runAsync(
                work = { repo.sendChat(to, txt) },
                onSuccess = { id ->
                    msgEdit.setText("")
                    Toast.makeText(ctx, "Sent (${id.take(10)}...)", Toast.LENGTH_SHORT).show()
                },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        }
        val fetchBtn = Theme.secondaryButton(ctx, "Fetch Inbox", Theme.Primary) {
            repo.relayMaddr = relayEdit.text?.toString().orEmpty()
            repo.runAsync(
                work = { repo.fetchChat() },
                onSuccess = { renderInbox(it) },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        }
        sendBox.addView(Theme.rowButtons(ctx, sendBtn, fetchBtn))
        root.addView(sendCard)

        // Inbox List
        root.addView(Theme.heading(ctx, "Inbox", 15f).apply { setPadding(ctx.dp(4), ctx.dp(4), 0, ctx.dp(8)) })
        inboxContainer = LinearLayout(ctx).apply { orientation = LinearLayout.VERTICAL }
        inboxContainer.addView(Theme.caption(ctx, "Tap 'Fetch Inbox' to decrypt messages from your relay.", Theme.TextMuted))
        root.addView(inboxContainer)

        return scroll
    }

    private fun renderInbox(messages: List<ChatMessage>) {
        val ctx = context ?: return
        if (!isAdded) return
        inboxContainer.removeAllViews()
        if (messages.isEmpty()) {
            inboxContainer.addView(Theme.caption(ctx, "No new messages.", Theme.TextMuted))
            return
        }
        val fmt = SimpleDateFormat("HH:mm:ss", Locale.US)
        for (m in messages) {
            val (card, box) = Theme.sectionCard(ctx)
            val timeStr = fmt.format(Date(m.receivedAt * 1000L))
            box.addView(Theme.caption(ctx, "${m.senderPub.take(16)}... • $timeStr", Theme.Primary, 11f))
            box.addView(Theme.caption(ctx, m.text, Theme.TextPrimary, 14f).apply {
                setPadding(0, ctx.dp(4), 0, 0)
            })
            inboxContainer.addView(card)
        }
    }
}
