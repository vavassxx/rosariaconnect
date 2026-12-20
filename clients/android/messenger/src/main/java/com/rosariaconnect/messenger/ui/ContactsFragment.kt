package com.rosariaconnect.messenger.ui

import android.app.AlertDialog
import android.os.Bundle
import android.view.Gravity
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Toast
import androidx.fragment.app.Fragment
import com.rosariaconnect.messenger.MainActivity
import com.rosariaconnect.messenger.data.ContactItem
import com.rosariaconnect.messenger.ui.UiTheme.dp

/**
 * Address book for E2EE contacts with optional L1 RSRIA wallet addresses and preferred relays.
 */
class ContactsFragment : Fragment() {

    private lateinit var listBox: LinearLayout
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
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = ctx.dp(10) }
        }
        header.addView(UiTheme.heading(ctx, "Contacts", 20f).apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        })
        header.addView(UiTheme.primaryButton(ctx, "+ Add") { showEditDialog(null) })
        root.addView(header)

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
        reload()
    }

    private fun reload() {
        repo.runAsync(
            work = { repo.listContacts() },
            onSuccess = { render(it) },
            onError = { err -> context?.let { Toast.makeText(it, "Contacts error: ${err.message}", Toast.LENGTH_LONG).show() } }
        )
    }

    private fun render(items: List<ContactItem>) {
        val ctx = context ?: return
        listBox.removeAllViews()
        if (items.isEmpty()) {
            val (card, box) = UiTheme.card(ctx)
            box.addView(UiTheme.heading(ctx, "No contacts yet", 15f))
            box.addView(UiTheme.caption(ctx, "Add a contact's Messenger PubKey (66-hex) and optional RSRIA wallet address for one-tap payments."))
            listBox.addView(card)
            return
        }

        for (c in items) {
            val (card, box) = UiTheme.card(ctx)
            box.addView(UiTheme.heading(ctx, c.alias.ifBlank { UiTheme.shortHex(c.pubKey) }, 16f))
            box.addView(UiTheme.caption(ctx, "Msg Key: ${UiTheme.shortHex(c.pubKey, 10)}", UiTheme.TextSecondary, 12f))
            if (c.walletAddr.isNotBlank()) {
                box.addView(UiTheme.caption(ctx, "Wallet:  ${UiTheme.shortHex(c.walletAddr, 10)}", UiTheme.Success, 12f))
            }
            if (c.note.isNotBlank()) {
                box.addView(UiTheme.caption(ctx, c.note, UiTheme.TextMuted, 12f))
            }

            val row = LinearLayout(ctx).apply {
                orientation = LinearLayout.HORIZONTAL
                setPadding(0, ctx.dp(8), 0, 0)
            }
            row.addView(UiTheme.primaryButton(ctx, "Chat") {
                repo.runAsync(
                    work = { repo.openDirectChat(c.pubKey, c.alias) },
                    onSuccess = { (activity as? MainActivity)?.openChatThread(it) },
                    onError = { err -> context?.let { Toast.makeText(it, err.message, Toast.LENGTH_LONG).show() } }
                )
            }.apply {
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply { marginEnd = ctx.dp(6) }
            })
            if (c.walletAddr.isNotBlank()) {
                row.addView(UiTheme.secondaryButton(ctx, "Pay", UiTheme.SurfaceAlt, UiTheme.Success) {
                    runCatching { startActivity(repo.buildWalletPayIntent(c.walletAddr)) }
                        .onFailure { Toast.makeText(ctx, "RosariaConnect Wallet not installed", Toast.LENGTH_LONG).show() }
                }.apply {
                    layoutParams = LinearLayout.LayoutParams(
                        LinearLayout.LayoutParams.WRAP_CONTENT,
                        LinearLayout.LayoutParams.WRAP_CONTENT
                    ).apply { marginEnd = ctx.dp(6) }
                })
            }
            row.addView(UiTheme.secondaryButton(ctx, "Edit") { showEditDialog(c) }.apply {
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply { marginEnd = ctx.dp(6) }
            })
            row.addView(UiTheme.secondaryButton(ctx, "Del", UiTheme.SurfaceAlt, UiTheme.Danger) {
                repo.runAsync(
                    work = { repo.deleteContact(c.pubKey) },
                    onSuccess = { reload() },
                    onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
                )
            })
            box.addView(row)
            listBox.addView(card)
        }
    }

    private fun showEditDialog(existing: ContactItem?) {
        val ctx = requireContext()
        val box = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(18), ctx.dp(12), ctx.dp(18), ctx.dp(4))
        }
        val (aliasTil, aliasEd) = UiTheme.inputField(ctx, "Alias", existing?.alias.orEmpty())
        val (pubTil, pubEd) = UiTheme.inputField(ctx, "Messenger PubKey (66 hex)", existing?.pubKey.orEmpty())
        if (existing != null) pubEd.isEnabled = false
        val (walletTil, walletEd) = UiTheme.inputField(ctx, "Wallet Address (optional, 66 hex)", existing?.walletAddr.orEmpty())
        val (relayTil, relayEd) = UiTheme.inputField(ctx, "Relay Multiaddr (optional)", existing?.relayAddr.orEmpty())
        val (noteTil, noteEd) = UiTheme.inputField(ctx, "Note (optional)", existing?.note.orEmpty())
        box.addView(aliasTil)
        box.addView(pubTil)
        box.addView(walletTil)
        box.addView(relayTil)
        box.addView(noteTil)

        AlertDialog.Builder(ctx)
            .setTitle(if (existing == null) "Add Contact" else "Edit Contact")
            .setView(box)
            .setPositiveButton("Save") { _, _ ->
                repo.runAsync(
                    work = {
                        repo.upsertContact(
                            pubEd.text?.toString().orEmpty(),
                            aliasEd.text?.toString().orEmpty(),
                            walletEd.text?.toString().orEmpty(),
                            noteEd.text?.toString().orEmpty(),
                            relayEd.text?.toString().orEmpty()
                        )
                    },
                    onSuccess = { reload() },
                    onError = { Toast.makeText(ctx, "Save failed: ${it.message}", Toast.LENGTH_LONG).show() }
                )
            }
            .setNegativeButton("Cancel", null)
            .show()
    }
}
