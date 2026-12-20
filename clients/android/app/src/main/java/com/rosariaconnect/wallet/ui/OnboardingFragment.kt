package com.rosariaconnect.wallet.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.fragment.app.Fragment
import com.google.android.material.switchmaterial.SwitchMaterial
import com.rosariaconnect.wallet.MainActivity
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.Theme.dp

/**
 * Clean entry flow: Unlock existing wallet, Create new seed, or Restore from seed.
 */
class OnboardingFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var statusView: TextView

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(20), ctx.dp(40), ctx.dp(20), ctx.dp(32))
        }
        scroll.addView(root)

        root.addView(Theme.heading(ctx, "RosariaConnect", 26f))
        root.addView(Theme.caption(ctx, "Minimalist UTXO Wallet • PoW • E2EE Messenger", Theme.Primary, 13f).apply {
            setPadding(0, 0, 0, ctx.dp(20))
        })

        statusView = Theme.caption(ctx, "", Theme.Danger, 13f).apply {
            setPadding(0, ctx.dp(8), 0, ctx.dp(8))
            visibility = View.GONE
        }

        if (repo.hasWallet()) {
            val (card, box) = Theme.sectionCard(ctx)
            box.addView(Theme.heading(ctx, "Unlock Wallet"))
            box.addView(Theme.caption(ctx, "Enter your passphrase to decrypt local keys.").apply {
                setPadding(0, 0, 0, ctx.dp(12))
            })
            val (passTil, passEdit) = Theme.inputField(ctx, "Passphrase", password = true)
            box.addView(passTil)
            if (repo.biometrics.isAvailable() && repo.biometrics.isEnabled()) {
                box.addView(Theme.primaryButton(ctx, "Unlock with Biometrics") {
                    repo.biometrics.authenticateAndDecrypt(
                        requireActivity(),
                        onPassphrase = { decryptedPass ->
                            repo.runAsync(
                                work = { repo.unlock(decryptedPass) },
                                onSuccess = { (activity as? MainActivity)?.onWalletReady() },
                                onError = { if (isAdded) showError(it.message ?: "Biometric unlock failed") }
                            )
                        },
                        onError = { showError(it) }
                    )
                })
            }
            box.addView(Theme.primaryButton(ctx, "Unlock") {
                val pass = passEdit.text?.toString().orEmpty()
                if (pass.isEmpty()) return@primaryButton showError("Passphrase required")
                repo.runAsync(
                    work = { repo.unlock(pass) },
                    onSuccess = { (activity as? MainActivity)?.onWalletReady() },
                    onError = { if (isAdded) showError(it.message ?: "Invalid passphrase") }
                )
            })
            root.addView(card)
        }

        val (createCard, createBox) = Theme.sectionCard(ctx, alt = repo.hasWallet())
        createBox.addView(Theme.heading(ctx, if (repo.hasWallet()) "Replace / Restore Wallet" else "Create or Restore Wallet"))
        createBox.addView(Theme.caption(ctx, "Generate a fresh 256-bit seed or paste an existing seed hex.").apply {
            setPadding(0, 0, 0, ctx.dp(12))
        })

        val (seedTil, seedEdit) = Theme.inputField(ctx, "Seed Hex (leave empty or tap Generate)", multiline = true)
        val (newPassTil, newPassEdit) = Theme.inputField(ctx, "New Passphrase", password = true)
        val devnetSwitch = SwitchMaterial(ctx).apply {
            text = "Use Devnet (Argon2id + LWMA-120)"
            setTextColor(Theme.TextPrimary)
            isChecked = true
            setPadding(0, ctx.dp(4), 0, ctx.dp(8))
        }

        createBox.addView(seedTil)
        createBox.addView(newPassTil)
        createBox.addView(devnetSwitch)

        val genBtn = Theme.secondaryButton(ctx, "Generate Seed", Theme.Primary) {
            repo.runAsync(
                work = { repo.generateSeed() },
                onSuccess = { seed ->
                    seedEdit.setText(seed)
                    Theme.copyToClipboard(ctx, "Seed", seed)
                    Toast.makeText(ctx, "Back up this seed securely!", Toast.LENGTH_LONG).show()
                },
                onError = { showError(it.message ?: "Seed generation failed") }
            )
        }
        val saveBtn = Theme.primaryButton(ctx, "Initialize") {
            val seed = seedEdit.text?.toString()?.trim().orEmpty()
            val pass = newPassEdit.text?.toString().orEmpty()
            if (seed.isEmpty() || pass.isEmpty()) return@primaryButton showError("Seed and passphrase are required")
            val netId = if (devnetSwitch.isChecked) WalletRepository.NET_DEVNET else WalletRepository.NET_REGTEST
            repo.runAsync(
                work = { repo.createOrRestoreWallet(seed, pass, netId) },
                onSuccess = { (activity as? MainActivity)?.onWalletReady() },
                onError = { if (isAdded) showError(it.message ?: "Wallet initialization failed") }
            )
        }
        createBox.addView(Theme.rowButtons(ctx, genBtn, saveBtn))
        root.addView(createCard)
        root.addView(statusView)

        return scroll
    }

    private fun showError(msg: String) {
        statusView.text = msg
        statusView.visibility = View.VISIBLE
    }
}
