package com.rosariaconnect.messenger.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.CheckBox
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.fragment.app.Fragment
import com.rosariaconnect.messenger.MainActivity
import com.rosariaconnect.messenger.data.RelayItem
import com.rosariaconnect.messenger.ui.UiTheme.dp

/**
 * Identity, RosariaConnect Wallet bridge link, and store-and-forward relay configuration.
 */
class SettingsFragment : Fragment() {

    private lateinit var pubKeyView: TextView
    private lateinit var linkStatusView: TextView
    private lateinit var relaysBox: LinearLayout

    private val act get() = requireActivity() as MainActivity
    private val repo get() = act.repo

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        val scroll = ScrollView(ctx).apply { setBackgroundColor(UiTheme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(14), ctx.dp(14), ctx.dp(14), ctx.dp(20))
        }
        scroll.addView(root)

        root.addView(UiTheme.heading(ctx, "Messenger Settings", 20f).apply {
            setPadding(0, 0, 0, ctx.dp(10))
        })

        // Identity & Wallet Bridge card
        val (idCard, idBox) = UiTheme.card(ctx)
        idBox.addView(UiTheme.heading(ctx, "E2EE Identity & Wallet Bridge", 16f))
        pubKeyView = UiTheme.mono(ctx, "Loading...").apply {
            layoutParams = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply {
                topMargin = ctx.dp(6)
                bottomMargin = ctx.dp(8)
            }
        }
        idBox.addView(pubKeyView)
        linkStatusView = UiTheme.caption(ctx, "", UiTheme.TextSecondary, 13f).apply {
            setPadding(0, 0, 0, ctx.dp(10))
        }
        idBox.addView(linkStatusView)

        val btnRow = LinearLayout(ctx).apply { orientation = LinearLayout.HORIZONTAL }
        btnRow.addView(UiTheme.secondaryButton(ctx, "Copy PubKey") {
            val pub = repo.myPubKey
            if (pub.isNotBlank()) UiTheme.copyToClipboard(ctx, "Messenger PubKey", pub)
        }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = ctx.dp(6)
            }
        })
        btnRow.addView(UiTheme.primaryButton(ctx, "Link Rosaria Wallet") {
            runCatching { startActivity(repo.buildWalletLinkIntent()) }
                .onFailure { Toast.makeText(ctx, "Install RosariaConnect Wallet first", Toast.LENGTH_LONG).show() }
        }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = ctx.dp(6)
            }
        })
        idBox.addView(btnRow)
        root.addView(idCard)

        // Relays card
        val (relCard, relBox) = UiTheme.card(ctx)
        relBox.addView(UiTheme.heading(ctx, "Store-and-Forward Relays", 16f))
        relBox.addView(UiTheme.caption(ctx, "Relays deliver encrypted envelopes while peers are offline. Only ciphertext is stored.", UiTheme.TextMuted, 12f).apply {
            setPadding(0, ctx.dp(2), 0, ctx.dp(10))
        })

        val (maddrTil, maddrEd) = UiTheme.inputField(ctx, "Relay Multiaddr (/ip4/.../tcp/19888/p2p/...)")
        val (labelTil, labelEd) = UiTheme.inputField(ctx, "Label (e.g. Home Node)")
        val defaultCheck = CheckBox(ctx).apply {
            text = "Set as default relay"
            setTextColor(UiTheme.TextSecondary)
            isChecked = true
        }
        relBox.addView(maddrTil)
        relBox.addView(labelTil)
        relBox.addView(defaultCheck)

        val relBtns = LinearLayout(ctx).apply {
            orientation = LinearLayout.HORIZONTAL
            setPadding(0, ctx.dp(6), 0, ctx.dp(10))
        }
        relBtns.addView(UiTheme.primaryButton(ctx, "Add Relay") {
            val maddr = maddrEd.text?.toString()?.trim().orEmpty()
            val label = labelEd.text?.toString()?.trim().orEmpty()
            if (maddr.isEmpty()) return@primaryButton
            repo.runAsync(
                work = { repo.addRelay(maddr, label, defaultCheck.isChecked) },
                onSuccess = {
                    maddrEd.setText("")
                    labelEd.setText("")
                    refresh()
                },
                onError = { Toast.makeText(ctx, "Add failed: ${it.message}", Toast.LENGTH_LONG).show() }
            )
        }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginEnd = ctx.dp(6)
            }
        })
        relBtns.addView(UiTheme.secondaryButton(ctx, "Sync Relays") {
            repo.runAsync(
                work = { repo.syncRelays() },
                onSuccess = { n ->
                    Toast.makeText(ctx, "Synced $n message(s)", Toast.LENGTH_SHORT).show()
                    refresh()
                },
                onError = { Toast.makeText(ctx, "Sync failed: ${it.message}", Toast.LENGTH_LONG).show() }
            )
        }.apply {
            layoutParams = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = ctx.dp(6)
            }
        })
        relBox.addView(relBtns)

        relaysBox = LinearLayout(ctx).apply { orientation = LinearLayout.VERTICAL }
        relBox.addView(relaysBox)
        root.addView(relCard)

        return scroll
    }

    override fun onResume() {
        super.onResume()
        refresh()
    }

    private fun refresh() {
        repo.runAsync(
            work = {
                val st = repo.ensureStarted()
                val relays = repo.listRelays()
                st to relays
            },
            onSuccess = { (st, relays) ->
                if (isAdded) {
                    pubKeyView.text = st.pubKey
                    linkStatusView.text = if (repo.isWalletLinked()) {
                        val w = UiTheme.shortHex(repo.linkedWalletAddr(), 8)
                        val rpc = repo.linkedRpcUrl().ifBlank { "local" }
                        "Linked to RosariaConnect Wallet ($w) • Node: $rpc"
                    } else {
                        "Standalone key (not linked). Tap 'Link Rosaria Wallet' to bind your wallet's derived messenger key & relay."
                    }
                    renderRelays(relays)
                }
            },
            onError = { if (isAdded) pubKeyView.text = "Error: ${it.message}" }
        )
    }

    private fun renderRelays(relays: List<RelayItem>) {
        val ctx = context ?: return
        relaysBox.removeAllViews()
        if (relays.isEmpty()) {
            relaysBox.addView(UiTheme.caption(ctx, "No relays configured yet.", UiTheme.TextMuted))
            return
        }
        for (r in relays) {
            val (c, b) = UiTheme.card(ctx, alt = true)
            val title = (if (r.isDefault) "★ " else "") + r.label.ifBlank { "Relay" }
            b.addView(UiTheme.heading(ctx, title, 14f))
            b.addView(UiTheme.mono(ctx, r.maddr))
            b.addView(UiTheme.secondaryButton(ctx, "Remove", UiTheme.Surface, UiTheme.Danger) {
                repo.runAsync(
                    work = { repo.removeRelay(r.maddr) },
                    onSuccess = { refresh() },
                    onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
                )
            }.apply {
                layoutParams = LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.WRAP_CONTENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                ).apply { topMargin = ctx.dp(6) }
            })
            relaysBox.addView(c)
        }
    }
}
