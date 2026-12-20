package com.rosariaconnect.wallet.ui

import android.annotation.SuppressLint
import android.content.Context
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import androidx.fragment.app.FragmentActivity
import com.google.android.material.bottomsheet.BottomSheetDialog
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.Theme.dp
import org.json.JSONObject
import java.math.BigDecimal

/**
 * Trust Wallet / Tonkeeper-style draggable slider requiring an intentional swipe to confirm.
 */
class SwipeToConfirmView(
    context: Context,
    private val labelText: String,
    private val onConfirmed: () -> Unit
) : FrameLayout(context) {

    private val thumbSize = context.dp(48)
    private val pad = context.dp(4)
    private var confirmed = false
    private var dragStartX = 0f
    private var thumbStartX = 0f

    private val progressView = View(context).apply {
        background = GradientDrawable().apply {
            setColor(0x334CC9F0)
            cornerRadius = context.dp(28).toFloat()
        }
        layoutParams = LayoutParams(0, LayoutParams.MATCH_PARENT)
    }

    private val labelView = TextView(context).apply {
        text = labelText
        setTextColor(Theme.TextPrimary)
        textSize = 14f
        typeface = Typeface.DEFAULT_BOLD
        gravity = Gravity.CENTER
        layoutParams = LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT)
    }

    private val thumbView = TextView(context).apply {
        text = "→"
        setTextColor(0xFF071019.toInt())
        textSize = 20f
        typeface = Typeface.DEFAULT_BOLD
        gravity = Gravity.CENTER
        background = GradientDrawable().apply {
            setColor(Theme.Primary)
            cornerRadius = (thumbSize / 2).toFloat()
        }
        layoutParams = LayoutParams(thumbSize, thumbSize).apply {
            gravity = Gravity.START or Gravity.CENTER_VERTICAL
            marginStart = pad
        }
    }

    init {
        minimumHeight = context.dp(56)
        background = GradientDrawable().apply {
            setColor(0xFF0E1522.toInt())
            setStroke(context.dp(1), Theme.Border)
            cornerRadius = context.dp(28).toFloat()
        }
        addView(progressView)
        addView(labelView)
        addView(thumbView)
        setupTouch()
    }

    @SuppressLint("ClickableViewAccessibility")
    private fun setupTouch() {
        thumbView.setOnTouchListener { v, ev ->
            if (confirmed) return@setOnTouchListener true
            val maxDrag = (width - thumbSize - pad * 2).coerceAtLeast(1)
            when (ev.actionMasked) {
                MotionEvent.ACTION_DOWN -> {
                    parent?.requestDisallowInterceptTouchEvent(true)
                    dragStartX = ev.rawX
                    thumbStartX = v.translationX
                    true
                }
                MotionEvent.ACTION_MOVE -> {
                    val dx = (ev.rawX - dragStartX + thumbStartX).coerceIn(0f, maxDrag.toFloat())
                    v.translationX = dx
                    progressView.layoutParams = (progressView.layoutParams as LayoutParams).apply {
                        width = (dx + thumbSize + pad).toInt().coerceAtMost(this@SwipeToConfirmView.width)
                    }
                    labelView.alpha = (1f - (dx / maxDrag) * 0.85f).coerceIn(0.15f, 1f)
                    true
                }
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                    parent?.requestDisallowInterceptTouchEvent(false)
                    if (v.translationX >= maxDrag * 0.84f) {
                        confirmed = true
                        v.translationX = maxDrag.toFloat()
                        thumbView.text = "✓"
                        labelView.text = "Confirming..."
                        labelView.alpha = 1f
                        performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
                        onConfirmed()
                    } else {
                        reset()
                    }
                    true
                }
                else -> false
            }
        }
    }

    fun reset() {
        confirmed = false
        thumbView.animate().translationX(0f).setDuration(180).start()
        thumbView.text = "→"
        progressView.layoutParams = (progressView.layoutParams as LayoutParams).apply { width = 0 }
        labelView.text = labelText
        labelView.alpha = 1f
    }
}

/**
 * Full confirmation bottom sheet for rosaria://connect, rosaria://sign, rosaria://pay, and rosaria://chat.
 */
object ActionConfirmSheet {

    fun show(
        activity: FragmentActivity,
        repo: WalletRepository,
        link: JSONObject,
        onCompleted: (navigateTab: Int?) -> Unit
    ) {
        val action = link.optString("action").lowercase()
        val dialog = BottomSheetDialog(activity)
        val root = LinearLayout(activity).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Theme.Surface)
            setPadding(activity.dp(20), activity.dp(18), activity.dp(20), activity.dp(26))
        }

        // Handle bar
        root.addView(View(activity).apply {
            background = GradientDrawable().apply {
                setColor(Theme.Border)
                cornerRadius = activity.dp(3).toFloat()
            }
            layoutParams = LinearLayout.LayoutParams(activity.dp(42), activity.dp(4)).apply {
                gravity = Gravity.CENTER_HORIZONTAL
                bottomMargin = activity.dp(16)
            }
        })

        val svcName = link.optString("name").ifBlank { "External Service" }
        val callback = link.optString("callback")

        val (title, subtitle, swipeLabel) = when (action) {
            "connect" -> Triple("Connect Service", svcName, "Swipe to Connect")
            "sign" -> Triple("Sign Login Challenge", svcName, "Swipe to Sign & Login")
            "pay" -> Triple("Confirm Payment", svcName, "Swipe to Pay")
            "asset-create" -> Triple("Create RNA Token", svcName, "Swipe to Create Token")
            "messenger-link" -> Triple("Link Rosaria Messenger", svcName, "Swipe to Link Messenger")
            "chat" -> Triple("Open Encrypted Chat", "E2EE Messenger", "Swipe to Open Chat")
            else -> Triple("Rosaria Action", action, "Swipe to Confirm")
        }

        root.addView(Theme.heading(activity, title, 21f))
        root.addView(Theme.caption(activity, subtitle, Theme.Primary, 13f).apply {
            setPadding(0, activity.dp(2), 0, activity.dp(14))
        })

        // Details card
        val (card, details) = Theme.sectionCard(activity, alt = true)
        fun addRow(k: String, v: String) {
            if (v.isBlank()) return
            details.addView(Theme.caption(activity, k, Theme.TextSecondary, 11f))
            details.addView(TextView(activity).apply {
                text = v
                setTextColor(Theme.TextPrimary)
                textSize = 13f
                typeface = Typeface.MONOSPACE
                setPadding(0, activity.dp(2), 0, activity.dp(8))
            })
        }

        when (action) {
            "connect" -> {
                addRow("SERVICE", svcName)
                addRow("CORE API RPC", link.optString("rpc"))
                addRow("RELAY", link.optString("relay"))
                addRow("PERMISSIONS", link.optString("scope", "read").uppercase())
                addRow("AUTH CHALLENGE", link.optString("challenge"))
                addRow("CALLBACK URL", callback)
            }
            "sign" -> {
                addRow("SERVICE", svcName)
                addRow("SIGNING KEY", repo.cachedSummary?.address.orEmpty())
                addRow("CHALLENGE", link.optString("challenge"))
                addRow("AUTO-CALLBACK", callback.ifBlank { "Clipboard (manual paste)" })
            }
            "pay" -> {
                val amtStr = link.optString("amount").ifBlank { "0" }
                val asset = link.optString("asset_id")
                val feeHint = link.optLong("fee", 0L)
                addRow("RECIPIENT", link.optString("to"))
                addRow("AMOUNT", if (asset.isBlank()) "$amtStr RSRIA" else "$amtStr (RNA ${asset.take(12)}...)")
                addRow("NETWORK FEE", if (feeHint > 0L) "${Theme.formatRsria(feeHint)} (or exact min)" else "Auto (exact min by tx weight)")
                addRow("MEMO", link.optString("memo"))
                addRow("CALLBACK URL", callback)
            }
            "asset-create" -> {
                addRow("TOKEN NAME", link.optString("asset_name"))
                addRow("SYMBOL", link.optString("asset_symbol"))
                addRow("DECIMALS", link.optInt("asset_decimals", 0).toString())
                addRow("INITIAL SUPPLY (BASE)", link.optLong("initial_supply", 0L).toString())
                val maxSup = link.optLong("max_supply", 0L)
                addRow("MAX SUPPLY (BASE)", if (maxSup > 0L) maxSup.toString() else "Unlimited")
                addRow("NONCE", link.optLong("asset_nonce", 0L).toString())
                addRow("REGISTRATION FEE", "15,000 RSRIA + network weight fee")
                addRow("CALLBACK URL", callback)
            }
            "messenger-link" -> {
                addRow("APP", svcName)
                addRow("SHARED ACCESS", "Derived E2EE chat key + wallet address + RPC/Relay (NO seed or spending keys)")
                addRow("CALLBACK", callback)
            }
            "messenger-link" -> {
                repo.runAsync(
                    work = {
                        val bridge = repo.exportMessengerBridge()
                        if (callback.startsWith("http://") || callback.startsWith("https://")) {
                            repo.postCallback(callback, bridge)
                            ""
                        } else {
                            val sep = if (callback.contains("?")) "&" else "?"
                            val enc = { s: String -> java.net.URLEncoder.encode(s, "UTF-8") }
                            callback + sep +
                                "messenger_priv=" + enc(bridge.optString("messenger_priv_hex")) +
                                "&messenger_pub=" + enc(bridge.optString("messenger_pub")) +
                                "&wallet_address=" + enc(bridge.optString("wallet_address")) +
                                "&rpc=" + enc(bridge.optString("rpc_url")) +
                                "&token=" + enc(bridge.optString("rpc_token")) +
                                "&relay=" + enc(bridge.optString("relay"))
                        }
                    },
                    onSuccess = { redirectUri ->
                        repo.pendingLink = null
                        if (redirectUri.isNotEmpty()) {
                            try {
                                val intent = android.content.Intent(
                                    android.content.Intent.ACTION_VIEW,
                                    android.net.Uri.parse(redirectUri)
                                )
                                activity.startActivity(intent)
                            } catch (e: Exception) {
                                return@runAsync onError("Messenger app not installed: ${e.message}")
                            }
                        }
                        onSuccess("Messenger linked to wallet", null)
                    },
                    onError = { onError(it.message ?: "Messenger link failed") }
                )
            }

            "chat" -> {
                addRow("RECIPIENT PUBKEY", link.optString("to"))
                addRow("RELAY", link.optString("relay"))
                addRow("MESSAGE", link.optString("text"))
            }
        }
        root.addView(card)

        var manualFeeEdit: com.google.android.material.textfield.TextInputEditText? = null
        if (action == "pay") {
            val initFee = link.optLong("fee", 0L)
            val (fTil, fEd) = Theme.inputField(
                activity,
                "Custom Fee (base units, leave blank for Auto)",
                initial = if (initFee > 0L) initFee.toString() else "",
                numeric = true
            )
            manualFeeEdit = fEd
            root.addView(fTil)
        }

        val statusView = Theme.caption(activity, "", Theme.Danger, 12f).apply {
            setPadding(0, activity.dp(6), 0, activity.dp(8))
            visibility = View.GONE
        }
        root.addView(statusView)

        lateinit var swiper: SwipeToConfirmView
        swiper = SwipeToConfirmView(activity, swipeLabel) {
            statusView.visibility = View.GONE
            val overrideFee = manualFeeEdit?.text?.toString()?.trim()?.toLongOrNull() ?: 0L
            executeAction(activity, repo, link, overrideFee, onSuccess = { msg, navTab ->
                Toast.makeText(activity, msg, Toast.LENGTH_LONG).show()
                dialog.dismiss()
                onCompleted(navTab)
            }, onError = { err ->
                swiper.reset()
                statusView.text = err
                statusView.visibility = View.VISIBLE
            })
        }
        root.addView(swiper, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            activity.dp(56)
        ).apply { topMargin = activity.dp(8) })

        root.addView(Theme.secondaryButton(activity, "Reject / Cancel", Color.parseColor("#FF5C77")) {
            repo.pendingLink = null
            dialog.dismiss()
            onCompleted(null)
        }.apply {
            (layoutParams as LinearLayout.LayoutParams).topMargin = activity.dp(10)
        })

        dialog.setContentView(root)
        dialog.setOnCancelListener { repo.pendingLink = null }
        dialog.show()
    }

    private fun executeAction(
        activity: FragmentActivity,
        repo: WalletRepository,
        link: JSONObject,
        overrideFee: Long,
        onSuccess: (String, Int?) -> Unit,
        onError: (String) -> Unit
    ) {
        val action = link.optString("action").lowercase()
        val callback = link.optString("callback")
        val svcName = link.optString("name").ifBlank { "Service" }

        when (action) {
            "connect" -> {
                repo.runAsync(
                    work = {
                        val rpc = link.optString("rpc")
                        val token = link.optString("token")
                        val relay = link.optString("relay")
                        val ch = link.optString("challenge")
                        if (rpc.isNotEmpty()) repo.rpcUrl = rpc
                        if (token.isNotEmpty()) repo.rpcToken = token
                        if (relay.isNotEmpty()) repo.relayMaddr = relay
                        val payload = if (ch.isNotEmpty()) {
                            repo.signAuthChallenge(ch)
                        } else {
                            JSONObject().put("pubkey", repo.cachedSummary?.address.orEmpty()).put("connected", true)
                        }
                        if (callback.isNotEmpty()) {
                            repo.postCallback(callback, payload)
                        }
                        repo.addLog("Connected $svcName via rosaria://")
                        repo.notifications.post("Service Connected", "$svcName linked to wallet")
                        if (callback.isNotEmpty()) "Connected & authenticated with $svcName" else "Connected: $svcName"
                    },
                    onSuccess = { msg ->
                        repo.pendingLink = null
                        onSuccess(msg, null)
                    },
                    onError = { onError(it.message ?: "Connect failed") }
                )
            }

            "sign" -> {
                val ch = link.optString("challenge")
                repo.runAsync(
                    work = {
                        val signed = repo.signAuthChallenge(ch)
                        if (callback.isNotEmpty()) {
                            repo.postCallback(callback, signed)
                            "Signed & logged into $svcName!"
                        } else {
                            signed.toString()
                        }
                    },
                    onSuccess = { res ->
                        repo.pendingLink = null
                        if (callback.isEmpty()) {
                            Theme.copyToClipboard(activity, "Signed Challenge", res)
                            onSuccess("Challenge signed & copied to clipboard", null)
                        } else {
                            onSuccess(res, null)
                        }
                    },
                    onError = { onError(it.message ?: "Sign failed") }
                )
            }

            "pay" -> {
                val to = link.optString("to")
                val amtStr = link.optString("amount").ifBlank { "0" }
                val assetId = link.optString("asset_id")
                val memo = link.optString("memo")
                repo.runAsync(
                    work = {
                        // 0 delegates exact weight-based min fee calculation to Go wallet core.
                        val fee = if (overrideFee > 0L) overrideFee else 0L
                        val doBroadcast = repo.rpcUrl.isNotBlank()
                        val (txHex, txid) = if (assetId.isNotBlank()) {
                            val tok = repo.fetchAndTrackToken(assetId)
                            val units = parseDecimalToUnits(amtStr, tok.decimals)
                            if (units <= 0L) error("Token amount must be > 0")
                            repo.sendAssetTransfer(assetId, to, units, fee, broadcast = doBroadcast)
                        } else {
                            val units = parseRsriaToBaseUnits(amtStr)
                            if (units <= 0L) error("Payment amount must be > 0")
                            repo.sendTransfer(to, units, fee, broadcast = doBroadcast)
                        }
                        val broadcastNote = if (txid != null) "broadcasted to node" else "signed locally"
                        if (callback.isNotEmpty()) {
                            val receipt = JSONObject()
                                .put("txid", txid.orEmpty())
                                .put("tx_hex", txHex)
                                .put("to", to)
                                .put("amount", amtStr)
                                .put("asset_id", assetId)
                                .put("memo", memo)
                            repo.postCallback(callback, receipt)
                        }
                        if (txid != null) "Payment $broadcastNote (txid ${txid.take(12)}...)" else "Payment signed locally"
                    },
                    onSuccess = { msg ->
                        repo.pendingLink = null
                        onSuccess(msg, null)
                    },
                    onError = { onError(it.message ?: "Payment failed") }
                )
            }

            "asset-create" -> {
                val assetName = link.optString("asset_name")
                val assetSymbol = link.optString("asset_symbol")
                val decimals = link.optInt("asset_decimals", 0)
                val initSupply = link.optLong("initial_supply", 0L)
                val maxSupply = link.optLong("max_supply", 0L)
                val nonce = link.optLong("asset_nonce", 0L)
                val feeHint = link.optLong("fee", 0L)
                repo.runAsync(
                    work = {
                        val doBroadcast = repo.rpcUrl.isNotBlank()
                        val res = repo.createAsset(
                            assetName, assetSymbol, decimals, initSupply, maxSupply, nonce,
                            if (overrideFee > 0L) overrideFee else feeHint,
                            broadcast = doBroadcast
                        )
                        if (callback.isNotEmpty()) {
                            repo.postCallback(callback, res)
                        }
                        "Created RNA $assetSymbol (id ${res.optString("asset_id").take(12)}...)"
                    },
                    onSuccess = { msg ->
                        repo.pendingLink = null
                        onSuccess(msg, null)
                    },
                    onError = { onError(it.message ?: "Token creation failed") }
                )
            }

            "messenger-link" -> {
                repo.runAsync(
                    work = {
                        val bridge = repo.exportMessengerBridge()
                        if (callback.startsWith("http://") || callback.startsWith("https://")) {
                            repo.postCallback(callback, bridge)
                            ""
                        } else {
                            val sep = if (callback.contains("?")) "&" else "?"
                            val enc = { s: String -> java.net.URLEncoder.encode(s, "UTF-8") }
                            callback + sep +
                                "messenger_priv=" + enc(bridge.optString("messenger_priv_hex")) +
                                "&messenger_pub=" + enc(bridge.optString("messenger_pub")) +
                                "&wallet_address=" + enc(bridge.optString("wallet_address")) +
                                "&rpc=" + enc(bridge.optString("rpc_url")) +
                                "&token=" + enc(bridge.optString("rpc_token")) +
                                "&relay=" + enc(bridge.optString("relay"))
                        }
                    },
                    onSuccess = { redirectUri ->
                        repo.pendingLink = null
                        if (redirectUri.isNotEmpty()) {
                            try {
                                val intent = android.content.Intent(
                                    android.content.Intent.ACTION_VIEW,
                                    android.net.Uri.parse(redirectUri)
                                )
                                activity.startActivity(intent)
                            } catch (e: Exception) {
                                return@runAsync onError("Messenger app not installed: ${e.message}")
                            }
                        }
                        onSuccess("Messenger linked to wallet", null)
                    },
                    onError = { onError(it.message ?: "Messenger link failed") }
                )
            }

            "chat" -> {
                onSuccess("Opening encrypted chat", 2)
            }

            else -> onError("Unsupported action: $action")
        }
    }

    private fun parseRsriaToBaseUnits(raw: String): Long = parseDecimalToUnits(raw, 12)

    private fun parseDecimalToUnits(raw: String, decimals: Int): Long {
        val cleaned = raw.trim()
        if (cleaned.isEmpty()) return 0L
        val dec = BigDecimal(cleaned)
        return dec.multiply(BigDecimal.TEN.pow(decimals.coerceIn(0, 12))).toLong()
    }
}
