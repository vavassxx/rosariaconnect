import SwiftUI

struct NetworkView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var mineOutput = "Idle — ready to mine"
    @State private var nodeOutput = "Not queried yet"
    @State private var embeddedOutput = "Status: STOPPED"

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    GlassCard(alt: true) {
                        Text("CPU Mining (\(repo.networkLabel()))")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text(mineOutput)
                            .font(.system(.caption, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)
                        Button {
                            mineOutput = "Mining block..."
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    let res = try repo.mineBlock()
                                    DispatchQueue.main.async { mineOutput = res }
                                } catch {
                                    DispatchQueue.main.async { mineOutput = error.localizedDescription }
                                }
                            }
                        } label: {
                            Label("Mine Next Block", systemImage: "hammer.fill")
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(Theme.accent)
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
                        Button("Check Node Info") {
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
        }
    }
}
