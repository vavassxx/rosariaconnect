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
import com.rosariaconnect.wallet.MainActivity
import com.rosariaconnect.wallet.data.WalletRepository
import com.rosariaconnect.wallet.ui.Theme.dp

/**
 * Network participation tab: Local CPU Mining (Argon2id / Regtest) and Remote Core API node status.
 */
class NetworkFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var mineResultView: TextView
    private lateinit var nodeStatusView: TextView
    private lateinit var embeddedNodeView: TextView

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(24))
        }
        scroll.addView(root)

        // CPU Mining Card
        val (mineCard, mineBox) = Theme.sectionCard(ctx, alt = true)
        mineBox.addView(Theme.heading(ctx, "CPU Mining (${repo.networkLabel()})"))
        mineBox.addView(
            Theme.caption(
                ctx,
                "Mines the next block on local chain DB (1 thread, 2 ms thermal throttle).",
                Theme.TextSecondary,
                13f
            ).apply { setPadding(0, 0, 0, ctx.dp(12)) }
        )
        mineResultView = Theme.monoBadge(ctx, "Idle — ready to mine")
        mineBox.addView(mineResultView)
        mineBox.addView(Theme.primaryButton(ctx, "Mine Next Block") {
            mineResultView.text = "Mining block..."
            repo.runAsync(
                work = { repo.mineBlock() },
                onSuccess = { res ->
                    val h = res.optLong("height")
                    val ms = res.optLong("elapsed_ms")
                    val bal = Theme.formatRsria(res.optLong("balance"))
                    val hash = res.optString("hash").take(16)
                    mineResultView.text = "Block #$h mined in ${ms}ms\nHash: $hash...\nBalance: $bal"
                },
                onError = {
                    mineResultView.text = "Mining failed: ${it.message}"
                    Toast.makeText(ctx, it.message, Toast.LENGTH_LONG).show()
                }
            )
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(10) })
        root.addView(mineCard)

        // Remote Core API Node Card
        val (rpcCard, rpcBox) = Theme.sectionCard(ctx)
        rpcBox.addView(Theme.heading(ctx, "Core API Node"))
        val (urlTil, urlEdit) = Theme.inputField(ctx, "RPC Endpoint (http://host:19778)", initial = repo.rpcUrl)
        val (tokTil, tokEdit) = Theme.inputField(ctx, "Bearer Token (optional)", initial = repo.rpcToken, password = true)
        rpcBox.addView(urlTil)
        if (repo.proMode) {
            rpcBox.addView(tokTil)
        }
        nodeStatusView = Theme.monoBadge(ctx, "Not queried yet")
        rpcBox.addView(nodeStatusView)
        rpcBox.addView(Theme.secondaryButton(ctx, "Check Node Info", Theme.Primary) {
            repo.rpcUrl = urlEdit.text?.toString().orEmpty()
            if (repo.proMode) repo.rpcToken = tokEdit.text?.toString().orEmpty()
            nodeStatusView.text = "Connecting..."
            repo.runAsync(
                work = { repo.remoteNetworkInfo() },
                onSuccess = { info ->
                    nodeStatusView.text =
                        "Network ID: ${info.optLong("network_id")}\n" +
                        "Tip Height: ${info.optLong("tip_height")}\n" +
                        "API Version: ${info.optString("api_version")}"
                },
                onError = {
                    nodeStatusView.text = "Unreachable: ${it.message}"
                }
            )
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(10) })
        root.addView(rpcCard)

        // Embedded Full Node + Messenger Relay (CGNAT Tunnel + Keep-Awake)
        val (embCard, embBox) = Theme.sectionCard(ctx, alt = true)
        embBox.addView(Theme.heading(ctx, "Full Node + Relay (CGNAT & Keep-Awake)"))
        embBox.addView(
            Theme.caption(
                ctx,
                "Exposes L1 P2P (:19777) + E2EE relay (:19888) through mobile CGNAT via Bore/Pinggy.",
                Theme.TextSecondary,
                12f
            ).apply { setPadding(0, 0, 0, ctx.dp(8)) }
        )
        val tunnelModes = arrayOf("bore", "pinggy", "none")
        val tunnelLabels = arrayOf("Tunnel: Bore (bore.pub:7835)", "Tunnel: Pinggy (SSH :443)", "Tunnel: Local / UPnP Only")
        var tunnelIdx = 0
        lateinit var modeBtn: com.google.android.material.button.MaterialButton
        modeBtn = Theme.secondaryButton(ctx, tunnelLabels[0], Theme.Primary) {
            tunnelIdx = (tunnelIdx + 1) % tunnelModes.size
            modeBtn.text = tunnelLabels[tunnelIdx]
        }
        embBox.addView(modeBtn)
        val (bootTil, bootEdit) = Theme.inputField(ctx, "Bootstrap Multiaddr (optional)")
        embBox.addView(bootTil)
        embeddedNodeView = Theme.monoBadge(ctx, "Status: STOPPED").apply {
            setOnClickListener {
                val txt = text?.toString().orEmpty()
                if (txt.contains("/p2p/")) Theme.copyToClipboard(ctx, "Public Node/Relay Info", txt)
            }
        }
        embBox.addView(embeddedNodeView)

        val startBtn = Theme.primaryButton(ctx, "Start Node + Relay") {
            try {
                repo.startNodeRelayService(bootEdit.text?.toString().orEmpty(), tunnelModes[tunnelIdx])
                embeddedNodeView.text = "Starting Keep-Awake + ${tunnelModes[tunnelIdx]} tunnel..."
                embeddedNodeView.postDelayed({ refreshEmbeddedStatus() }, 2000L)
            } catch (e: Exception) {
                Toast.makeText(ctx, e.message, Toast.LENGTH_LONG).show()
            }
        }
        val stopBtn = Theme.secondaryButton(ctx, "Stop", Theme.Danger) {
            repo.stopNodeRelayService()
            embeddedNodeView.postDelayed({ refreshEmbeddedStatus() }, 400L)
        }
        embBox.addView(Theme.rowButtons(ctx, startBtn, stopBtn))
        embBox.addView(Theme.secondaryButton(ctx, "Refresh Node+Relay Status", Theme.Primary) {
            refreshEmbeddedStatus()
        }.apply { (layoutParams as LinearLayout.LayoutParams).topMargin = ctx.dp(6) })
        root.addView(embCard)

        refreshEmbeddedStatus()
        return scroll
    }

    private fun refreshEmbeddedStatus() {
        repo.runAsync(
            work = { repo.nodeRelayStatus() },
            onSuccess = { st ->
                if (!st.optBoolean("running", false)) {
                    embeddedNodeView.text = "Status: STOPPED"
                    return@runAsync
                }
                val pubP2P = st.optString("public_p2p_addr")
                val pubRelay = st.optString("public_relay_addr")
                val p2p = pubP2P.ifEmpty { st.optJSONArray("p2p_addrs")?.optString(0).orEmpty() }
                val relay = pubRelay.ifEmpty { st.optJSONArray("relay_addrs")?.optString(0).orEmpty() }
                val mode = st.optString("tunnel_mode", "none")
                val peers = st.optInt("peers_count", 0)
                val height = st.optLong("tip_height", 0L)
                embeddedNodeView.text =
                    "Status: RUNNING (Keep-Awake • tunnel=$mode)\n" +
                    "Tip: #$height • Peers: $peers\n" +
                    "Public P2P: $p2p\n" +
                    "Public Relay: $relay\n(tap to copy)"
            },
            onError = { embeddedNodeView.text = "Status error: ${it.message}" }
        )
    }
}
