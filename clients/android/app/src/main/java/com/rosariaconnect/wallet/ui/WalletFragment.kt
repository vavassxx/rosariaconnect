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
import com.rosariaconnect.wallet.data.WalletSummary
import com.rosariaconnect.wallet.ui.Theme.dp

/**
 * Primary Wallet tab: Balance, Address, Sync, Send (TRANSFER) and Burn (BURN).
 */
class WalletFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var balanceView: TextView
    private lateinit var metaView: TextView
    private lateinit var addressView: TextView
    private lateinit var txResultView: TextView

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(24))
        }
        scroll.addView(root)

        // Hero Balance Card
        val (heroCard, heroBox) = Theme.sectionCard(ctx, alt = true)
        heroBox.addView(Theme.caption(ctx, "AVAILABLE BALANCE", Theme.TextSecondary, 11f))
        balanceView = Theme.heading(ctx, "0 RSRIA", 28f).apply { setPadding(0, ctx.dp(4), 0, ctx.dp(2)) }
        metaView = Theme.caption(ctx, "${repo.networkLabel()} • 0 UTXOs", Theme.Primary, 12f).apply {
            setPadding(0, 0, 0, ctx.dp(12))
        }
        addressView = Theme.monoBadge(ctx, "Loading...").apply {
            setOnClickListener {
                val addr = repo.cachedSummary?.address.orEmpty()
                if (addr.isNotEmpty()) Theme.copyToClipboard(ctx, "Address", addr)
            }
        }
        heroBox.addView(balanceView)
        heroBox.addView(metaView)
        heroBox.addView(Theme.caption(ctx, "Primary Address (tap to copy)", Theme.TextMuted, 11f).apply {
            setPadding(0, 0, 0, ctx.dp(4))
        })
        heroBox.addView(addressView)
        heroBox.addView(Theme.secondaryButton(ctx, "Sync Local Chain", Theme.Primary) {
            repo.runAsync(
                work = { repo.syncLocal() },
                onSuccess = { renderSummary(it); Toast.makeText(ctx, "Synced", Toast.LENGTH_SHORT).show() },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(10) })
        root.addView(heroCard)

        // Send Transfer Card
        val (sendCard, sendBox) = Theme.sectionCard(ctx)
        sendBox.addView(Theme.heading(ctx, "Send RSRIA"))
        val (toTil, toEdit) = Theme.inputField(ctx, "Recipient PubKey (66 hex chars)")
        val (amtTil, amtEdit) = Theme.inputField(ctx, "Amount (RSRIA)", numeric = true)
        val autoFeeSwitch = SwitchMaterial(ctx).apply {
            text = "Auto Fee (exact network minimum)"
            setTextColor(Theme.TextPrimary)
            isChecked = true
        }
        val (feeTil, feeEdit) = Theme.inputField(ctx, "Manual Fee (base units)", initial = "", numeric = true)
        feeTil.visibility = View.GONE
        val feeHintView = Theme.caption(ctx, "Auto calculates exact min fee by tx weight & UTXOs.", Theme.TextMuted, 11f).apply {
            setPadding(0, 0, 0, ctx.dp(6))
        }
        autoFeeSwitch.setOnCheckedChangeListener { _, checked ->
            feeTil.visibility = if (checked) View.GONE else View.VISIBLE
        }
        repo.pendingLink?.let { link ->
            if (link.optString("action") == "pay") {
                toEdit.setText(link.optString("to"))
                amtEdit.setText(link.optString("amount"))
                val f = link.optLong("fee", 0L)
                if (f > 0L) {
                    autoFeeSwitch.isChecked = false
                    feeTil.visibility = View.VISIBLE
                    feeEdit.setText(f.toString())
                }
                repo.pendingLink = null
            }
        }
        val broadcastSwitch = SwitchMaterial(ctx).apply {
            text = "Broadcast to Core API node"
            setTextColor(Theme.TextSecondary)
            isChecked = true
        }
        sendBox.addView(toTil)
        sendBox.addView(amtTil)
        sendBox.addView(autoFeeSwitch)
        sendBox.addView(feeTil)
        sendBox.addView(feeHintView)
        sendBox.addView(Theme.secondaryButton(ctx, "Calculate Min Fee", Theme.Primary) {
            val to = toEdit.text?.toString().orEmpty()
            val amt = try {
                Theme.parseRsria(amtEdit.text?.toString().orEmpty())
            } catch (e: Exception) {
                return@secondaryButton Toast.makeText(ctx, e.message, Toast.LENGTH_SHORT).show()
            }
            repo.runAsync(
                work = { repo.estimateTransferFee(to, amt) },
                onSuccess = { q ->
                    val minFee = q.optLong("min_fee", 0L)
                    val recFee = q.optLong("fee", minFee)
                    val weight = q.optLong("weight", 0L)
                    val inputs = q.optInt("inputs", 0)
                    feeHintView.text = "Min: $minFee base (${Theme.formatRsria(minFee)}) • Rec: $recFee • $inputs in, weight $weight"
                    if (!autoFeeSwitch.isChecked) {
                        feeEdit.setText(recFee.toString())
                    }
                },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        })
        if (repo.proMode) {
            sendBox.addView(broadcastSwitch)
        }
        sendBox.addView(Theme.primaryButton(ctx, "Send Transfer") {
            val to = toEdit.text?.toString().orEmpty()
            val fee = if (autoFeeSwitch.isChecked) {
                0L
            } else {
                val parsed = feeEdit.text?.toString()?.trim()?.toLongOrNull()
                if (parsed == null || parsed <= 0L) {
                    return@primaryButton Toast.makeText(ctx, "Enter a positive manual fee or enable Auto Fee", Toast.LENGTH_SHORT).show()
                }
                parsed
            }
            val amt = try {
                Theme.parseRsria(amtEdit.text?.toString().orEmpty())
            } catch (e: Exception) {
                return@primaryButton Toast.makeText(ctx, e.message, Toast.LENGTH_SHORT).show()
            }
            repo.runAsync(
                work = { repo.sendTransfer(to, amt, fee, broadcastSwitch.isChecked) },
                onSuccess = { (hex, txid) ->
                    val msg = if (txid != null) "Broadcast TXID:\n$txid" else "Signed TX (offline):\n${hex.take(64)}..."
                    txResultView.text = msg
                    txResultView.visibility = View.VISIBLE
                    if (repo.proMode) Theme.copyToClipboard(ctx, "TX", txid ?: hex)
                },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        })
        root.addView(sendCard)

        // Burn Card
        val (burnCard, burnBox) = Theme.sectionCard(ctx)
        burnBox.addView(Theme.heading(ctx, "Burn RSRIA"))
        val (burnAmtTil, burnAmtEdit) = Theme.inputField(ctx, "Burn Amount (RSRIA)", numeric = true)
        val (memoTil, memoEdit) = Theme.inputField(ctx, "Optional Memo")
        burnBox.addView(burnAmtTil)
        burnBox.addView(memoTil)
        burnBox.addView(Theme.secondaryButton(ctx, "Sign & Burn", Theme.Warning) {
            val amt = try {
                Theme.parseRsria(burnAmtEdit.text?.toString().orEmpty())
            } catch (e: Exception) {
                return@secondaryButton Toast.makeText(ctx, e.message, Toast.LENGTH_SHORT).show()
            }
            val memo = memoEdit.text?.toString().orEmpty()
            val fee = if (autoFeeSwitch.isChecked) {
                0L
            } else {
                feeEdit.text?.toString()?.trim()?.toLongOrNull() ?: 0L
            }
            repo.runAsync(
                work = { repo.burnCoins(amt, fee, memo, broadcastSwitch.isChecked) },
                onSuccess = { (hex, txid) ->
                    txResultView.text = if (txid != null) "Burn TXID:\n$txid" else "Signed Burn TX:\n${hex.take(64)}..."
                    txResultView.visibility = View.VISIBLE
                },
                onError = { Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show() }
            )
        })
        root.addView(burnCard)

        txResultView = Theme.monoBadge(ctx).apply { visibility = View.GONE }
        root.addView(txResultView)

        repo.cachedSummary?.let { renderSummary(it) }
        return scroll
    }

    private fun renderSummary(s: WalletSummary) {
        balanceView.text = Theme.formatRsria(s.balance)
        metaView.text = "${repo.networkLabel(s.networkId)} • ${s.utxoCount} UTXOs"
        addressView.text = s.address
    }
}
