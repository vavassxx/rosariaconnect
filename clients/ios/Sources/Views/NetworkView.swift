import SwiftUI

struct NetworkView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var mineOutput = "Idle — ready to mine"
    @State private var nodeOutput = "Not queried yet"
    @State private var bootstrap = ""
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
                        Text("Full Node + Relay (Keep-Awake)")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Runs L1 P2P (:19777) + E2EE relay (:19888) on local Wi-Fi while screen stays awake.")
                            .font(.caption)
                            .foregroundColor(Theme.textSecondary)
                        TextField("Bootstrap Multiaddr (optional)", text: $bootstrap)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        Text(embeddedOutput)
                            .font(.system(.caption2, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)

                        HStack(spacing: 10) {
                            Button("Start") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let st = try repo.startNodeRelay(bootstrap: bootstrap)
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
