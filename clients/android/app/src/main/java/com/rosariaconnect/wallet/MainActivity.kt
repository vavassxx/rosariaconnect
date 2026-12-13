package com.rosariaconnect.wallet

import android.os.Bundle
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import com.rosariaconnect.mobile.Mobile
import java.io.File

/**
 * RosariaConnect Android Wallet client (devnet/testnet).
 * Uses the pure-Go core via gomobile AAR without background mining.
 */
class MainActivity : AppCompatActivity() {

    private val walletFile: File
        get() = File(filesDir, "wallet.json")

    private val chainDbFile: File
        get() = File(filesDir, "chain_devnet.db")

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val passInput = EditText(this).apply { hint = "Wallet passphrase" }
        val toInput = EditText(this).apply { hint = "Recipient pubkey hex" }
        val amountInput = EditText(this).apply { hint = "Amount (base units)" }
        val output = TextView(this).apply {
            text = "RosariaConnect (testnet) — RSRIA\nNo wallet loaded."
            setPadding(0, 24, 0, 24)
        }

        val createBtn = Button(this).apply {
            text = "Create Devnet Wallet"
            setOnClickListener {
                val pass = passInput.text.toString()
                try {
                    val seed = Mobile.newSeed()
                    val backup = Mobile.createEncryptedWallet(seed, pass, 2L) // NetworkTestnet = 2
                    walletFile.writeBytes(backup)
                    val addr = Mobile.primaryAddress(backup, pass)
                    val summary = Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath)
                    output.text = "Address:\n$addr\n\nSummary:\n$summary\n\nBackup your seed:\n$seed"
                } catch (e: Exception) {
                    output.text = "Error: ${e.message}"
                }
            }
        }

        val syncBtn = Button(this).apply {
            text = "Sync & Balance"
            setOnClickListener {
                val pass = passInput.text.toString()
                try {
                    val backup = walletFile.readBytes()
                    val summary = Mobile.syncSummaryJSON(backup, pass, chainDbFile.absolutePath)
                    val addr = Mobile.primaryAddress(backup, pass)
                    output.text = "Address:\n$addr\n\nSummary:\n$summary"
                } catch (e: Exception) {
                    output.text = "Error: ${e.message}"
                }
            }
        }

        val sendBtn = Button(this).apply {
            text = "Sign Transfer Tx"
            setOnClickListener {
                val pass = passInput.text.toString()
                val to = toInput.text.toString().trim()
                val amount = amountInput.text.toString().toLongOrNull() ?: 0L
                try {
                    val backup = walletFile.readBytes()
                    val txHex = Mobile.createTransferHex(
                        backup, pass, to, amount, 1000L, chainDbFile.absolutePath
                    )
                    output.text = "Signed Tx Hex:\n$txHex"
                } catch (e: Exception) {
                    output.text = "Error: ${e.message}"
                }
            }
        }

        val mineBtn = Button(this).apply {
            text = "Mine Block (Devnet)"
            setOnClickListener {
                val pass = passInput.text.toString()
                isEnabled = false
                output.text = "Mining block with Argon2id..."
                Thread {
                    val msg = try {
                        val backup = walletFile.readBytes()
                        val res = Mobile.mineNextBlock(backup, pass, chainDbFile.absolutePath)
                        "Mined Block:\n$res"
                    } catch (e: Exception) {
                        "Mining error: ${e.message}"
                    }
                    runOnUiThread {
                        output.text = msg
                        isEnabled = true
                    }
                }.start()
            }
        }

        val layout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(32, 32, 32, 32)
            addView(passInput)
            addView(createBtn)
            addView(syncBtn)
            addView(mineBtn)
            addView(toInput)
            addView(amountInput)
            addView(sendBtn)
            addView(output)
        }

        setContentView(ScrollView(this).apply { addView(layout) })
    }
}
