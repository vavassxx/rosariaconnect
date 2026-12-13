package com.rosariaconnect.wallet

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import com.google.android.material.button.MaterialButton
import com.google.android.material.card.MaterialCardView
import com.google.android.material.textfield.TextInputEditText
import com.google.android.material.textfield.TextInputLayout
import com.rosariaconnect.mobile.Mobile
import org.json.JSONObject
import java.io.File
import java.math.BigDecimal
import java.math.RoundingMode

/**
 * RosariaConnect Android Wallet & Miner (Material 3 dark UI).
 */
class MainActivity : AppCompatActivity() {

    private val walletFile: File
        get() = File(filesDir, "wallet.json")

    private val chainDbFile: File
        get() = File(filesDir, "chain_devnet.db")

    private lateinit var balanceView: TextView
    private lateinit var networkBadge: TextView
    private lateinit var addressView: TextView
    private lateinit var logView: TextView
    private lateinit var spinner: ProgressBar
    private lateinit var passInput: TextInputEditText
    private lateinit var rpcUrlInput: TextInputEditText
    private lateinit var rpcTokenInput: TextInputEditText
    private lateinit var toInput: TextInputEditText
    private lateinit var amountInput: TextInputEditText
    private lateinit var relayInput: TextInputEditText
    private lateinit var chatToInput: TextInputEditText
    private lateinit var chatMsgInput: TextInputEditText

    private var currentAddress: String = ""

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.statusBarColor = Color.parseColor("#0B1120")

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Color.parseColor("#0B1120"))
            setPadding(dp(16), dp(24), dp(16), dp(24))
        }

        // Header
        val title = TextView(this).apply {
            text = "RosariaConnect"
            textSize = 24f
            setTextColor(Color.WHITE)
            setTypeface(null, Typeface.BOLD)
        }
        networkBadge = TextView(this).apply {
            text = "DEVNET • RSRIA"
            textSize = 12f
            setTextColor(Color.parseColor("#38BDF8"))
            setPadding(0, dp(2), 0, dp(16))
        }
        root.addView(title)
        root.addView(networkBadge)

        // Card 1: Balance & Address
        balanceView = TextView(this).apply {
            text = "0.0000 RSRIA"
            textSize = 28f
            setTextColor(Color.parseColor("#10B981"))
            setTypeface(null, Typeface.BOLD)
        }
        addressView = TextView(this).apply {
            text = if (walletFile.exists()) "Locked — enter passphrase to unlock" else "No wallet created yet"
            textSize = 12f
            typeface = Typeface.MONOSPACE
            setTextColor(Color.parseColor("#94A3B8"))
            setPadding(0, dp(8), 0, dp(12))
        }
        val copyBtn = makeButton("Copy Address", "#1E293B", "#E2E8F0") {
            if (currentAddress.isNotEmpty()) {
                val cm = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                cm.setPrimaryClip(ClipData.newPlainText("RSRIA Address", currentAddress))
                Toast.makeText(this, "Address copied", Toast.LENGTH_SHORT).show()
            }
        }
        root.addView(makeCard(listOf(balanceView, addressView, copyBtn)))

        // Card 2: Wallet Access
        passInput = makeInput("Passphrase", isPassword = true)
        val createBtn = makeButton("Create New Devnet Wallet", "#2563EB", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            runAsync("Creating wallet...") {
                val seed = Mobile.newSeed()
                val backup = Mobile.createEncryptedWallet(seed, pass, 2L)
                walletFile.writeBytes(backup)
                val addr = Mobile.primaryAddress(backup, pass)
                val sum = JSONObject(Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath))
                Triple(addr, sum, "Wallet created!\nSAVE YOUR SEED:\n$seed")
            }
        }
        val unlockBtn = makeButton("Unlock & Sync Local", "#0F766E", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            runAsync("Syncing local chain...") {
                val backup = walletFile.readBytes()
                val addr = Mobile.primaryAddress(backup, pass)
                val sum = JSONObject(Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath))
                Triple(addr, sum, "Synced local height ${sum.optLong("tip_height")}")
            }
        }
        root.addView(makeCard(listOf(passInput.parent as View, createBtn, unlockBtn)))

        // Card 3: Miner
        val mineBtn = makeButton("Mine Block (Argon2id)", "#7C3AED", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            runAsync("Mining block with Argon2id...") {
                val backup = walletFile.readBytes()
                val res = JSONObject(Mobile.mineNextBlock(backup, pass, chainDbFile.absolutePath))
                val addr = Mobile.primaryAddress(backup, pass)
                val sum = JSONObject(Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath))
                Triple(addr, sum, "Mined block #${res.optLong("height")} in ${res.optLong("elapsed_ms")} ms (nonce=${res.optLong("nonce")})")
            }
        }
        root.addView(makeCard(listOf(mineBtn)))

        // Card 4: Transfer & Core API RPC
        toInput = makeInput("Recipient pubkey (hex)")
        amountInput = makeInput("Amount (base units, 1 RSRIA = 10^12)", isNumber = true)
        rpcUrlInput = makeInput("Node Core API URL (optional, e.g. http://192.168.1.10:19778)")
        rpcTokenInput = makeInput("RPC Bearer Token (optional)", isPassword = true)

        val sendBtn = makeButton("Sign & Broadcast Transfer", "#0284C7", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            val to = toInput.text?.toString()?.trim().orEmpty()
            val amount = amountInput.text?.toString()?.toLongOrNull() ?: 0L
            val rpcUrl = rpcUrlInput.text?.toString()?.trim().orEmpty()
            val rpcToken = rpcTokenInput.text?.toString().orEmpty()
            runAsync("Signing transaction...") {
                val backup = walletFile.readBytes()
                val txHex = Mobile.createTransferHex(backup, pass, to, amount, 100_000_000L, chainDbFile.absolutePath)
                val addr = Mobile.primaryAddress(backup, pass)
                val sum = JSONObject(Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath))
                val msg = if (rpcUrl.isNotEmpty()) {
                    val txid = Mobile.remoteSubmitTx(rpcUrl, rpcToken, txHex)
                    "Broadcasted to node! txid:\n$txid"
                } else {
                    "Signed tx_hex:\n$txHex"
                }
                Triple(addr, sum, msg)
            }
        }
        val pingNodeBtn = makeButton("Check Node RPC Status", "#334155", "#E2E8F0") {
            val rpcUrl = rpcUrlInput.text?.toString()?.trim().orEmpty()
            val rpcToken = rpcTokenInput.text?.toString().orEmpty()
            runAsync("Querying node...") {
                val info = Mobile.remoteNetworkInfoJSON(rpcUrl, rpcToken)
                Triple(currentAddress, null, "Node info:\n$info")
            }
        }
        root.addView(makeCard(listOf(
            toInput.parent as View,
            amountInput.parent as View,
            rpcUrlInput.parent as View,
            rpcTokenInput.parent as View,
            sendBtn,
            pingNodeBtn
        )))

        // Card 5: E2EE Messenger (Off-chain)
        relayInput = makeInput("Relay multiaddr (/ip4/.../tcp/19779/p2p/...)")
        chatToInput = makeInput("Recipient chat pubkey (hex)")
        chatMsgInput = makeInput("Encrypted message text")

        val chatPubBtn = makeButton("Show My Chat PubKey", "#334155", "#E2E8F0") {
            val pass = passInput.text?.toString().orEmpty()
            runAsync("Deriving messenger key...") {
                val backup = walletFile.readBytes()
                val chatPub = Mobile.messengerPubKey(backup, pass)
                Triple(currentAddress, null, "My E2EE Chat PubKey:\n$chatPub")
            }
        }
        val chatSendBtn = makeButton("Send E2EE Message", "#4F46E5", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            val relay = relayInput.text?.toString()?.trim().orEmpty()
            val to = chatToInput.text?.toString()?.trim().orEmpty()
            val text = chatMsgInput.text?.toString().orEmpty()
            runAsync("Encrypting & sending via relay...") {
                val backup = walletFile.readBytes()
                val msgId = Mobile.sendEncryptedViaRelay(backup, pass, relay, to, text)
                Triple(currentAddress, null, "E2EE message delivered to relay! msg_id:\n$msgId")
            }
        }
        val chatFetchBtn = makeButton("Fetch E2EE Inbox", "#0D9488", "#FFFFFF") {
            val pass = passInput.text?.toString().orEmpty()
            val relay = relayInput.text?.toString()?.trim().orEmpty()
            runAsync("Fetching & decrypting inbox...") {
                val backup = walletFile.readBytes()
                val inbox = Mobile.fetchMessagesFromRelay(backup, pass, relay)
                Triple(currentAddress, null, "Decrypted Inbox:\n$inbox")
            }
        }
        root.addView(makeCard(listOf(
            relayInput.parent as View,
            chatToInput.parent as View,
            chatMsgInput.parent as View,
            chatPubBtn,
            chatSendBtn,
            chatFetchBtn
        )))

        // Status & Log
        spinner = ProgressBar(this).apply { visibility = View.GONE }
        logView = TextView(this).apply {
            text = "Ready."
            textSize = 12f
            typeface = Typeface.MONOSPACE
            setTextColor(Color.parseColor("#CBD5E1"))
            setPadding(dp(4), dp(8), dp(4), dp(8))
        }
        root.addView(makeCard(listOf(spinner, logView)))

        setContentView(ScrollView(this).apply {
            setBackgroundColor(Color.parseColor("#0B1120"))
            addView(root)
        })
    }

    private fun runAsync(loadingMsg: String, work: () -> Triple<String, JSONObject?, String>) {
        spinner.visibility = View.VISIBLE
        logView.text = loadingMsg
        Thread {
            try {
                val (addr, sum, msg) = work()
                runOnUiThread {
                    spinner.visibility = View.GONE
                    if (addr.isNotEmpty()) {
                        currentAddress = addr
                        addressView.text = addr
                    }
                    if (sum != null) {
                        val raw = sum.optLong("balance", 0L)
                        balanceView.text = "${formatRSRIA(raw)} RSRIA"
                        networkBadge.text = "${sum.optString("network_name")} • Height #${sum.optLong("tip_height")}"
                    }
                    logView.text = msg
                }
            } catch (e: Exception) {
                runOnUiThread {
                    spinner.visibility = View.GONE
                    logView.text = "Error: ${e.message}"
                }
            }
        }.start()
    }

    private fun formatRSRIA(baseUnits: Long): String {
        val bd = BigDecimal(baseUnits).divide(BigDecimal("1000000000000"), 4, RoundingMode.DOWN)
        return bd.toPlainString()
    }

    private fun makeCard(children: List<View>): MaterialCardView {
        val card = MaterialCardView(this).apply {
            radius = dp(16).toFloat()
            setCardBackgroundColor(Color.parseColor("#1E293B"))
            strokeColor = Color.parseColor("#334155")
            strokeWidth = dp(1)
            val lp = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = dp(12) }
            layoutParams = lp
        }
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(16), dp(16), dp(16), dp(16))
        }
        children.forEach { box.addView(it) }
        card.addView(box)
        return card
    }

    private fun makeInput(hintText: String, isPassword: Boolean = false, isNumber: Boolean = false): TextInputEditText {
        val til = TextInputLayout(this).apply {
            hint = hintText
            val lp = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { bottomMargin = dp(10) }
            layoutParams = lp
        }
        val edit = TextInputEditText(til.context).apply {
            setTextColor(Color.WHITE)
            textSize = 14f
            if (isPassword) {
                inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            } else if (isNumber) {
                inputType = InputType.TYPE_CLASS_NUMBER
            }
        }
        til.addView(edit)
        return edit
    }

    private fun makeButton(label: String, bgHex: String, fgHex: String, onClick: () -> Unit): MaterialButton {
        return MaterialButton(this).apply {
            text = label
            isAllCaps = false
            setBackgroundColor(Color.parseColor(bgHex))
            setTextColor(Color.parseColor(fgHex))
            cornerRadius = dp(12)
            gravity = Gravity.CENTER
            val lp = LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply { topMargin = dp(6) }
            layoutParams = lp
            setOnClickListener { onClick() }
        }
    }

    private fun dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()
}
