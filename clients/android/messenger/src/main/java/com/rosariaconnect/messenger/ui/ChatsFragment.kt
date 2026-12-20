package com.rosariaconnect.messenger.ui

import android.app.AlertDialog
import android.os.Bundle
import android.view.Gravity
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.fragment.app.Fragment
import com.rosariaconnect.messenger.MainActivity
import com.rosariaconnect.messenger.data.ChatItem
import com.rosariaconnect.messenger.ui.UiTheme.dp

/**
 * Chats list with unread counts, direct/group creation dialogs, and relay sync.
 */
class ChatsFragment : Fragment() {

    private lateinit var listBox: LinearLayout
    private lateinit var statusLine: TextView

    private val act get() = requireActivity() as MainActivity
    private val repo get() = act.repo

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(UiTheme.Bg)
            setPadding(ctx.dp(14), ctx.dp(14), ctx.dp(14), ctx.dp(8))
        }

        val header = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        header.addView(UiTheme.heading(ctx, "Rosaria Messenger", 20f).apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        })
        header.addView(UiTheme.secondaryButton(ctx, "Sync") { syncAndReload() })
        root.addView(header)

        statusLine = UiTheme.caption(ctx, "E2EE P2P & Relay Messaging", UiTheme.TextMuted, 12f).apply {
            setPadding(0, ctx.dp(2), 0, ctx.dp(10))
        }
        root.addView(statusLine)

        val actions = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(10) }
        }
        actions.addView(UiTheme.primaryButton(ctx, "+ Direct Chat") { showNewDirectDialog() }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = ctx.dp(6)
            }
        })
        actions.addView(UiTheme.secondaryButton(ctx, "+ Group Chat") { showNewGroupDialog() }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = ctx.dp(6)
            }
        })
        root.addView(actions)

        val scroll = ScrollView(ctx).apply {
            layoutParams = LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f)
        }
        listBox = LinearLayout(ctx).apply { orientation = LinearLayout.VERTICAL }
        scroll.addView(listBox)
        root.addView(scroll)

        return root
    }

    override fun onResume() {
        super.onResume()
        reloadChats()
    }

    private fun syncAndReload() {
        statusLine.text = "Syncing relays..."
        repo.runAsync(
            work = {
                val synced = repo.syncRelays()
                synced to repo.listChats()
            },
            onSuccess = { (synced, chats) ->
                if (isAdded) {
                    statusLine.text = "Synced $synced new message(s) • ${chats.size} chat(s)"
                    renderChats(chats)
                }
            },
            onError = {
                if (isAdded) {
                    statusLine.text = "Sync warning: ${it.message}"
                    reloadChats()
                }
            }
        )
    }

    private fun reloadChats() {
        repo.runAsync(
            work = { repo.listChats() },
            onSuccess = { chats ->
                if (isAdded) {
                    val tag = if (repo.isWalletLinked()) "Wallet Linked" else "Standalone Identity"
                    statusLine.text = "$tag • ${chats.size} chat(s)"
                    renderChats(chats)
                }
            },
            onError = { if (isAdded) statusLine.text = "Error: ${it.message}" }
        )
    }

    private fun renderChats(chats: List<ChatItem>) {
        val ctx = context ?: return
        listBox.removeAllViews()
        if (chats.isEmpty()) {
            val (card, box) = UiTheme.card(ctx)
            box.addView(UiTheme.heading(ctx, "No conversations yet", 15f))
            box.addView(UiTheme.caption(ctx, "Tap + Direct Chat or + Group Chat, or add contacts in the Contacts tab. You can also link your RosariaConnect Wallet in Settings."))
            listBox.addView(card)
            return
        }

        for (chat in chats) {
            val (card, box) = UiTheme.card(ctx)
            val top = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            val kindTag = if (chat.kind == "group") "GRP" else "DM"
            top.addView(UiTheme.badge(ctx, kindTag, if (chat.kind == "group") UiTheme.Warning else UiTheme.SurfaceAlt, if (chat.kind == "group") UiTheme.OnPrimary else UiTheme.Primary).apply {
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply { marginEnd = ctx.dp(8) }
            })
            val title = chat.title.ifBlank { UiTheme.shortHex(chat.peerPub) }
            top.addView(UiTheme.heading(ctx, title, 16f).apply {
                layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
            })
            if (chat.lastMsgAt > 0) {
                top.addView(UiTheme.caption(ctx, UiTheme.formatTime(chat.lastMsgAt), UiTheme.TextMuted, 12f))
            }
            box.addView(top)

            val bottom = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                setPadding(0, ctx.dp(6), 0, 0)
            }
            val preview = chat.lastMsgPreview.ifBlank {
                if (chat.kind == "group") "${chat.members.size} member(s)" else UiTheme.shortHex(chat.peerPub)
            }
            bottom.addView(UiTheme.caption(ctx, preview, UiTheme.TextSecondary, 13f).apply {
                maxLines = 1
                layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
            })
            if (chat.unreadCount > 0) {
                bottom.addView(UiTheme.badge(ctx, chat.unreadCount.toString()))
            }
            box.addView(bottom)

            card.setOnClickListener { act.openChatThread(chat) }
            card.setOnLongClickListener {
                AlertDialog.Builder(ctx)
                    .setTitle("Delete Chat")
                    .setMessage("Delete conversation '$title' and its local history?")
                    .setPositiveButton("Delete") { _, _ ->
                        repo.runAsync(
                            work = { repo.deleteChat(chat.chatId) },
                            onSuccess = { reloadChats() },
                            onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
                        )
                    }
                    .setNegativeButton("Cancel", null)
                    .show()
                true
            }
            listBox.addView(card)
        }
    }

    private fun showNewDirectDialog() {
        val ctx = requireContext()
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(18), ctx.dp(12), ctx.dp(18), ctx.dp(4))
        }
        val (pubTil, pubEd) = UiTheme.inputField(ctx, "Peer Messenger PubKey (66 hex)")
        val (aliasTil, aliasEd) = UiTheme.inputField(ctx, "Alias (optional)")
        box.addView(pubTil)
        box.addView(aliasTil)

        AlertDialog.Builder(ctx)
            .setTitle("New Direct Chat")
            .setView(box)
            .setPositiveButton("Open") { _, _ ->
                val pub = pubEd.text?.toString()?.trim().orEmpty()
                val alias = aliasEd.text?.toString()?.trim().orEmpty()
                if (pub.isEmpty()) return@setPositiveButton
                repo.runAsync(
                    work = { repo.openDirectChat(pub, alias) },
                    onSuccess = { (activity as? MainActivity)?.openChatThread(it) },
                    onError = { err -> context?.let { Toast.makeText(it, "Failed: ${err.message}", Toast.LENGTH_LONG).show() } }
                )
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun showNewGroupDialog() {
        val ctx = requireContext()
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(18), ctx.dp(12), ctx.dp(18), ctx.dp(4))
        }
        val (titleTil, titleEd) = UiTheme.inputField(ctx, "Group Name")
        val (membersTil, membersEd) = UiTheme.inputField(ctx, "Member PubKeys (comma-separated)")
        box.addView(titleTil)
        box.addView(membersTil)

        AlertDialog.Builder(ctx)
            .setTitle("Create E2EE Group")
            .setView(box)
            .setPositiveButton("Create") { _, _ ->
                val title = titleEd.text?.toString()?.trim().orEmpty()
                val members = membersEd.text?.toString()?.trim().orEmpty()
                if (title.isEmpty() || members.isEmpty()) return@setPositiveButton
                repo.runAsync(
                    work = { repo.createGroupChat(title, members) },
                    onSuccess = { (activity as? MainActivity)?.openChatThread(it) },
                    onError = { err -> context?.let { Toast.makeText(it, "Failed: ${err.message}", Toast.LENGTH_LONG).show() } }
                )
            }
            .setNegativeButton("Cancel", null)
            .show()
    }
}
