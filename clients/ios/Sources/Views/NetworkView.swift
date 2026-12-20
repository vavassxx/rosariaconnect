import SwiftUI

struct NetworkView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var mineOutput = "Miner: STOPPED"
    @State private var nodeOutput = "Not queried yet"
    @State private var embeddedOutput = "Status: STOPPED"

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    GlassCard(alt: true) {
                        Text("Background CPU Miner (\(repo.networkLabel()))")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Mines only when embedded Full Node is running and connected to >= 1 P2P peer (offline fork mining is blocked).")
                            .font(.caption)
                            .foregroundColor(Theme.textSecondary)
                        Stepper("Threads: \(repo.minerThreads)", value: $repo.minerThreads, in: 1...8)
                            .font(.subheadline)
                            .foregroundColor(Theme.textPrimary)
                        Text(mineOutput)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)
                        HStack(spacing: 10) {
                            Button {
                                mineOutput = "Starting background miner..."
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let res = try repo.startBackgroundMiner()
                                        DispatchQueue.main.async { mineOutput = formatMinerStatus(res) }
                                    } catch {
                                        DispatchQueue.main.async { mineOutput = error.localizedDescription }
                                    }
                                }
                            } label: {
                                Label("Start Mining", systemImage: "play.fill")
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(Theme.accent)

                            Button("Stop") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    repo.stopBackgroundMiner()
                                    DispatchQueue.main.async { mineOutput = "Miner: STOPPED" }
                                }
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.danger)
                        }
                    }

                    GlassCard {
                        Text("Core API Node")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        TextField("RPC Endpoint (http://192.168.x.x:19778)", text: $repo.rpcUrl)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        if repo.proMode {
                            SecureField("Bearer Token", text: $repo.rpcToken)
                                .textFieldStyle(.roundedBorder)
                        }
                        Text(nodeOutput)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)
                        HStack(spacing: 10) {
                            Button("Auto-Discover") {
                                nodeOutput = "Scanning LAN (2.5s)..."
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let nodes = try repo.discoverNodes(timeoutMs: 2500)
                                        DispatchQueue.main.async {
                                            guard let best = nodes.first else {
                                                nodeOutput = "No LAN nodes found on UDP :19779"
                                                return
                                            }
                                            let rpc = best["rpc_url"] as? String ?? ""
                                            let p2p = best["p2p_addr"] as? String ?? ""
                                            let h = (best["tip_height"] as? NSNumber)?.int64Value ?? 0
                                            if !rpc.isEmpty { repo.rpcUrl = rpc }
                                            if !p2p.isEmpty { repo.nodeBootstrap = p2p }
                                            nodeOutput = "Found \(nodes.count) node(s):\nRPC: \(rpc)\nTip: #\(h)"
                                        }
                                    } catch {
                                        DispatchQueue.main.async { nodeOutput = "Discovery error: \(error.localizedDescription)" }
                                    }
                                }
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(Theme.accent)

                            Button("Check Info") {
                                nodeOutput = "Connecting..."
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let res = try repo.remoteNodeInfo()
                                        DispatchQueue.main.async { nodeOutput = res }
                                    } catch {
                                        DispatchQueue.main.async { nodeOutput = "Unreachable: \(error.localizedDescription)" }
                                    }
                                }
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.accent)
                        }
                    }

                    GlassCard(alt: true) {
                        Text("Full Node + Relay + Core API")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Runs L1 P2P, E2EE relay, and Core API HTTP/WS server on local Wi-Fi while screen stays awake.")
                            .font(.caption)
                            .foregroundColor(Theme.textSecondary)

                        TextField("P2P Listen (/ip4/0.0.0.0/tcp/19777)", text: $repo.nodeListenP2P)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField("Relay Listen (/ip4/0.0.0.0/tcp/19888)", text: $repo.nodeListenRelay)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField("Core API Listen (0.0.0.0:19778, empty = off)", text: $repo.nodeListenRPC)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField("Core API Token (auto if empty on 0.0.0.0)", text: $repo.nodeRPCToken)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField("Bootstrap Multiaddr(s), comma-separated", text: $repo.nodeBootstrap)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField(
                            "Prune Keep Blocks (0 = full archive)",
                            text: Binding(
                                get: { String(repo.nodePruneKeep) },
                                set: { repo.nodePruneKeep = max(0, Int64($0.trimmingCharacters(in: .whitespaces)) ?? 0) }
                            )
                        )
                        .keyboardType(.numberPad)
                        .textFieldStyle(.roundedBorder)
                        .font(.system(.caption, design: .monospaced))

                        Toggle("LAN Auto-Discovery (192.168.x.x)", isOn: $repo.nodeEnableLAN)
                            .font(.subheadline)
                            .foregroundColor(Theme.textPrimary)
                            .tint(Theme.accent)
                        Toggle("UPnP / NAT-PMP Port Mapping", isOn: $repo.nodeEnableNAT)
                            .font(.subheadline)
                            .foregroundColor(Theme.textPrimary)
                            .tint(Theme.accent)

                        Text(embeddedOutput)
                            .font(.system(.caption2, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)

                        HStack(spacing: 10) {
                            Button("Start") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let st = try repo.startNodeRelay()
                                        DispatchQueue.main.async { embeddedOutput = st }
                                    } catch {
                                        DispatchQueue.main.async { embeddedOutput = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(Theme.accent)

                            Button("Stop") {
                                repo.stopNodeRelay()
                                embeddedOutput = "Status: STOPPED"
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.danger)

                            Button("Status") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let st = try repo.nodeRelayStatus()
                                        DispatchQueue.main.async { embeddedOutput = st }
                                    } catch {
                                        DispatchQueue.main.async { embeddedOutput = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.accent)
                        }
                    }
                }
                .padding(16)
            }
            .background(Theme.bg.ignoresSafeArea())
            .navigationTitle("Network")
            .task {
                while !Task.isCancelled {
                    let raw = await Task.detached(priority: .utility) {
                        try? repo.minerStatus()
                    }.value
                    if let raw {
                        mineOutput = formatMinerStatus(raw)
                    }
                    try? await Task.sleep(nanoseconds: 3_000_000_000)
                }
            }
        }
    }

    private func formatMinerStatus(_ raw: String) -> String {
        guard let d = (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any]),
              (d["running"] as? Bool) == true else {
            return "Miner: STOPPED"
        }
        let thr = (d["threads"] as? NSNumber)?.intValue ?? 1
        let paused = (d["paused"] as? Bool) == true
        let cnt = (d["blocks_mined"] as? NSNumber)?.int64Value ?? 0
        let h = (d["last_height"] as? NSNumber)?.int64Value ?? 0
        let ms = (d["last_elapsed_ms"] as? NSNumber)?.int64Value ?? 0
        let bal = (d["balance"] as? NSNumber)?.int64Value ?? 0
        let err = d["last_error"] as? String ?? ""
        let header = paused ? "Miner: PAUSED (waiting for peers)" : "Miner: RUNNING (\(thr) thread(s))"
        let tail = err.isEmpty ? "" : "\nStatus: \(err)"
        return "\(header)\nBlocks: \(cnt) • Last: #\(h) (\(ms)ms)\nBalance: \(Theme.formatRsria(bal))\(tail)"
    }
}
