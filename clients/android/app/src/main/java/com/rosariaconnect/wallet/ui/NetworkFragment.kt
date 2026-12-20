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
 * Network participation tab: Local CPU Mining (Argon2id / Regtest) and Remote Core API node status.
 */
class NetworkFragment : Fragment() {

    private lateinit var repo: WalletRepository
    private lateinit var mineResultView: TextView
    private lateinit var nodeStatusView: TextView
    private lateinit var embeddedNodeView: TextView
    private val pollRunnable = object : Runnable {
        override fun run() {
            if (!isAdded) return
            refreshMinerStatus()
            mineResultView.postDelayed(this, 3000L)
        }
    }

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        val ctx = requireContext()
        repo = (requireActivity() as MainActivity).repo

        val scroll = ScrollView(ctx).apply { setBackgroundColor(Theme.Bg) }
        val root = LinearLayout(ctx).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(ctx.dp(16), ctx.dp(16), ctx.dp(16), ctx.dp(24))
        }
        scroll.addView(root)

        // Background Continuous CPU Miner Card
        val (mineCard, mineBox) = Theme.sectionCard(ctx, alt = true)
        mineBox.addView(Theme.heading(ctx, "Background CPU Miner (${repo.networkLabel()})"))
        mineBox.addView(
            Theme.caption(
                ctx,
                "Mines on the embedded Full Node only when connected to >= 1 P2P peer (offline fork mining is blocked).",
                Theme.TextSecondary,
                13f
            ).apply { setPadding(0, 0, 0, ctx.dp(10)) }
        )
        val (thrTil, thrEdit) = Theme.inputField(ctx, "Mining Threads (1–8)", initial = repo.minerThreads.toString(), numeric = true)
        mineBox.addView(thrTil)
        mineResultView = Theme.monoBadge(ctx, "Miner: STOPPED")
        mineBox.addView(mineResultView)

        val startMineBtn = Theme.primaryButton(ctx, "Start Background Mining") {
            try {
                repo.minerThreads = (thrEdit.text?.toString()?.toLongOrNull() ?: 1L).coerceIn(1L, 8L)
                repo.startBackgroundMinerService()
                mineResultView.text = "Starting background miner (${repo.minerThreads} thread(s))..."
                mineResultView.postDelayed({ refreshMinerStatus() }, 800L)
            } catch (e: Exception) {
                Toast.makeText(ctx, e.message, Toast.LENGTH_LONG).show()
            }
        }
        val stopMineBtn = Theme.secondaryButton(ctx, "Stop Miner", Theme.Danger) {
            repo.stopBackgroundMinerService()
            mineResultView.postDelayed({ refreshMinerStatus() }, 400L)
        }
        mineBox.addView(Theme.rowButtons(ctx, startMineBtn, stopMineBtn))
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
        val checkBtn = Theme.secondaryButton(ctx, "Check Node Info", Theme.Primary) {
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
        }
        lateinit var bootEdit: com.google.android.material.textfield.TextInputEditText
        val discoverBtn = Theme.primaryButton(ctx, "Auto-Discover Nodes") {
            nodeStatusView.text = "Scanning LAN for live nodes (2.5s)..."
            repo.runAsync(
                work = { repo.discoverNodes(2500L) },
                onSuccess = { arr ->
                    if (arr.length() == 0) {
                        nodeStatusView.text = "No LAN nodes found on UDP :19779"
                        return@runAsync
                    }
                    val best = arr.getJSONObject(0)
                    val bestRpc = best.optString("rpc_url")
                    val bestP2P = best.optString("p2p_addr")
                    val h = best.optLong("tip_height")
                    if (bestRpc.isNotBlank()) {
                        repo.rpcUrl = bestRpc
                        urlEdit.setText(bestRpc)
                    }
                    if (bestP2P.isNotBlank()) {
                        repo.nodeBootstrap = bestP2P
                        bootEdit.setText(bestP2P)
                    }
                    nodeStatusView.text =
                        "Found ${arr.length()} node(s) — selected best:\n" +
                        "RPC: ${bestRpc.ifBlank { "none" }}\n" +
                        "Tip Height: #$h (${best.optString("source", "lan")})"
                },
                onError = {
                    nodeStatusView.text = "Discovery error: ${it.message}"
                }
            )
        }
        rpcBox.addView(Theme.rowButtons(ctx, discoverBtn, checkBtn))
        root.addView(rpcCard)

        // Embedded Full Node + Messenger Relay + Core API (Configurable + Keep-Awake)
        val (embCard, embBox) = Theme.sectionCard(ctx, alt = true)
        embBox.addView(Theme.heading(ctx, "Full Node + Relay + Core API"))
        embBox.addView(
            Theme.caption(
                ctx,
                "Configure and run an L1 P2P node, E2EE relay, and Core API HTTP/WS server in a foreground Keep-Awake service.",
                Theme.TextSecondary,
                12f
            ).apply { setPadding(0, 0, 0, ctx.dp(8)) }
        )
        val (p2pTil, p2pEdit) = Theme.inputField(ctx, "P2P Listen Multiaddr", initial = repo.nodeListenP2P)
        val (relTil, relEdit) = Theme.inputField(ctx, "Relay Listen Multiaddr", initial = repo.nodeListenRelay)
        val (rpcListenTil, rpcListenEdit) = Theme.inputField(ctx, "Core API Listen (empty = off)", initial = repo.nodeListenRPC)
        val (rpcTokTil, rpcTokEdit) = Theme.inputField(ctx, "Core API Token (auto if empty on 0.0.0.0)", initial = repo.nodeRPCToken)
        val (bootTil, bootField) = Theme.inputField(ctx, "Bootstrap Multiaddr(s) (optional)", initial = repo.nodeBootstrap)
        bootEdit = bootField
        val (pruneTil, pruneEdit) = Theme.inputField(ctx, "Prune Keep Blocks (0 = archive)", initial = repo.nodePruneKeep.toString(), numeric = true)
        val lanSwitch = SwitchMaterial(ctx).apply {
            text = "LAN 192.168.x.x Auto-Discovery (UDP :19779)"
            setTextColor(Theme.TextPrimary)
            isChecked = repo.nodeEnableLAN
        }
        val natSwitch = SwitchMaterial(ctx).apply {
            text = "Enable UPnP / NAT-PMP Port Mapping"
            setTextColor(Theme.TextPrimary)
            isChecked = repo.nodeEnableNAT
        }
        embBox.addView(p2pTil)
        embBox.addView(relTil)
        embBox.addView(rpcListenTil)
        embBox.addView(rpcTokTil)
        embBox.addView(bootTil)
        embBox.addView(pruneTil)
        embBox.addView(lanSwitch)
        embBox.addView(natSwitch)
        embeddedNodeView = Theme.monoBadge(ctx, "Status: STOPPED").apply {
            setOnClickListener {
                val txt = text?.toString().orEmpty()
                if (txt.contains("/p2p/") || txt.contains("RPC:")) Theme.copyToClipboard(ctx, "Node/Relay/API Info", txt)
            }
        }
        embBox.addView(embeddedNodeView)

        val startBtn = Theme.primaryButton(ctx, "Start Node + API") {
            try {
                repo.nodeListenP2P = p2pEdit.text?.toString().orEmpty().ifBlank { "/ip4/0.0.0.0/tcp/19777" }
                repo.nodeListenRelay = relEdit.text?.toString().orEmpty().ifBlank { "/ip4/0.0.0.0/tcp/19888" }
                repo.nodeListenRPC = rpcListenEdit.text?.toString().orEmpty()
                repo.nodeRPCToken = rpcTokEdit.text?.toString().orEmpty()
                repo.nodeBootstrap = bootEdit.text?.toString().orEmpty()
                repo.nodePruneKeep = pruneEdit.text?.toString()?.toLongOrNull() ?: 0L
                repo.nodeEnableLAN = lanSwitch.isChecked
                repo.nodeEnableNAT = natSwitch.isChecked
                repo.startNodeRelayService()
                embeddedNodeView.text = "Starting Keep-Awake service..."
                embeddedNodeView.postDelayed({ refreshEmbeddedStatus() }, 1200L)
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
        refreshMinerStatus()
        mineResultView.postDelayed(pollRunnable, 3000L)
        return scroll
    }

    override fun onDestroyView() {
        mineResultView.removeCallbacks(pollRunnable)
        super.onDestroyView()
    }

    private fun refreshMinerStatus() {
        repo.runAsync(
            work = { repo.minerStatus() },
            onSuccess = { st ->
                if (!st.optBoolean("running", false)) {
                    mineResultView.text = "Miner: STOPPED"
                    return@runAsync
                }
                val thr = st.optInt("threads", 1)
                val paused = st.optBoolean("paused", false)
                val cnt = st.optLong("blocks_mined", 0L)
                val h = st.optLong("last_height", 0L)
                val ms = st.optLong("last_elapsed_ms", 0L)
                val bal = Theme.formatRsria(st.optLong("balance", 0L))
                val err = st.optString("last_error", "")
                val stateLabel = if (paused) "PAUSED (waiting for P2P peers)" else "RUNNING ($thr thread(s), Keep-Awake)"
                mineResultView.text =
                    "Miner: $stateLabel\n" +
                    "Blocks Mined: $cnt • Last Height: #$h (${ms}ms)\n" +
                    "Balance: $bal" +
                    (if (err.isNotBlank()) "\nStatus: $err" else "")
            },
            onError = { mineResultView.text = "Miner error: ${it.message}" }
        )
    }

    private fun refreshEmbeddedStatus() {
        repo.runAsync(
            work = { repo.nodeRelayStatus() },
            onSuccess = { st ->
                if (!st.optBoolean("running", false)) {
                    embeddedNodeView.text = "Status: STOPPED"
                    return@runAsync
                }
                val p2p = st.optJSONArray("p2p_addrs")?.optString(0).orEmpty()
                val relay = st.optJSONArray("relay_addrs")?.optString(0).orEmpty()
                val rpc = st.optString("rpc_addr", "")
                val tok = st.optString("rpc_token", "")
                val peers = st.optInt("peers_count", 0)
                val height = st.optLong("tip_height", 0L)
                embeddedNodeView.text =
                    "Status: RUNNING (Keep-Awake)\n" +
                    "Tip: #$height • Peers: $peers\n" +
                    "Core API: ${rpc.ifBlank { "disabled" }}\n" +
                    (if (tok.isNotBlank()) "API Token: $tok\n" else "") +
                    "P2P: $p2p\n" +
                    "Relay: $relay\n(tap to copy)"
            },
            onError = { embeddedNodeView.text = "Status error: ${it.message}" }
        )
    }
}
