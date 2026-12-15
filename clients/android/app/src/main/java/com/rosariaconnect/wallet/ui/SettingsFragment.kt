package com.rosariaconnect.wallet.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import androidx.fragment.app.Fragment
import com.google.android.material.switchmaterial.SwitchMaterial
import com.rosariaconnect.wallet.MainActivity
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.Theme.dp

/**
 * Settings & Security tab: Pro mode toggle, encrypted backup export, lock wallet, diagnostics log.
 */
class SettingsFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var logView: TextView

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(24))
        }
        scroll.addView(root)

        val (prefCard, prefBox) = Theme.sectionCard(ctx, alt = true)
        prefBox.addView(Theme.heading(ctx, "Preferences"))
        prefBox.addView(Theme.caption(ctx, "Active Network: ${repo.networkLabel()}", Theme.Primary, 13f).apply {
            setPadding(0, 0, 0, ctx.dp(8))
        })

        val proSwitch = SwitchMaterial(ctx).apply {
            text = "Pro / Developer Mode (raw fees, RPC token, diagnostics)"
            setTextColor(Theme.TextPrimary)
            isChecked = repo.proMode
            setOnCheckedChangeListener { _, checked -> repo.proMode = checked }
        }
        prefBox.addView(proSwitch)

        if (repo.biometrics.isAvailable()) {
            val bioSwitch = SwitchMaterial(ctx).apply {
                text = "Biometric Unlock (KeyStore + Fingerprint/Face)"
                setTextColor(Theme.TextPrimary)
                isChecked = repo.biometrics.isEnabled()
                setOnCheckedChangeListener { btn, checked ->
                    if (!checked) {
                        repo.biometrics.disable()
                    } else {
                        val pass = repo.sessionPassphrase
                        if (pass == null) {
                            btn.isChecked = false
                            return@setOnCheckedChangeListener
                        }
                        repo.biometrics.enable(
                            requireActivity(),
                            pass,
                            onSuccess = {
                                android.widget.Toast.makeText(ctx, "Biometric unlock enabled", android.widget.Toast.LENGTH_SHORT).show()
                            },
                            onError = { err ->
                                btn.isChecked = false
                                android.widget.Toast.makeText(ctx, err, android.widget.Toast.LENGTH_LONG).show()
                            }
                        )
                    }
                }
            }
            prefBox.addView(bioSwitch)
        }
        root.addView(prefCard)

        val (secCard, secBox) = Theme.sectionCard(ctx)
        secBox.addView(Theme.heading(ctx, "Security & Backup"))
        val exportBtn = Theme.secondaryButton(ctx, "Copy Encrypted Backup", Theme.Primary) {
            Theme.copyToClipboard(ctx, "Encrypted Wallet Backup", repo.exportBackupText())
        }
        val lockBtn = Theme.secondaryButton(ctx, "Lock Wallet", Theme.Danger) {
            (requireActivity() as MainActivity).lockWallet()
        }
        secBox.addView(Theme.rowButtons(ctx, exportBtn, lockBtn))
        root.addView(secCard)

        val (notifCard, notifBox) = Theme.sectionCard(ctx)
        val unread = repo.notifications.unreadCount()
        val notifHeading = Theme.heading(ctx, "Notifications ($unread unread)")
        notifBox.addView(notifHeading)
        val notifList = repo.notifications.list()
        val notifText = if (notifList.isEmpty()) {
            "No notifications yet."
        } else {
            notifList.take(8).joinToString("\n") { "[${it.time}] ${it.title}: ${it.body}" }
        }
        val notifView = Theme.monoBadge(ctx, notifText)
        notifBox.addView(notifView)
        notifBox.addView(Theme.secondaryButton(ctx, "Mark All Read", Theme.Primary) {
            repo.notifications.markAllRead()
            notifHeading.text = "Notifications (0 unread)"
            notifView.text = repo.notifications.list().take(8).joinToString("\n") { "[${it.time}] ${it.title}: ${it.body}" }.ifEmpty { "No notifications yet." }
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(8) })
        root.addView(notifCard)

        val (logCard, logBox) = Theme.sectionCard(ctx)
        logBox.addView(Theme.heading(ctx, "Diagnostics Log"))
        logView = Theme.monoBadge(ctx, repo.getLogs())
        logBox.addView(logView)
        logBox.addView(Theme.secondaryButton(ctx, "Refresh Log") {
            logView.text = repo.getLogs()
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(8) })
        root.addView(logCard)

        return scroll
    }
}
