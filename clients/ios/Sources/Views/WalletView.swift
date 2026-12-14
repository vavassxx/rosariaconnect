import SwiftUI

struct WalletView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var toAddr = ""
    @State private var amount = ""
    @State private var feeText = "1000"
    @State private var broadcast = true
    @State private var burnAmount = ""
    @State private var burnMemo = ""
    @State private var resultText = ""

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    GlassCard(alt: true) {
                        Text("AVAILABLE BALANCE")
                            .font(.caption.weight(.semibold))
                            .foregroundColor(Theme.textSecondary)
                        Text(Theme.formatRsria(repo.summary?.balance ?? 0))
                            .font(.system(size: 30, weight: .bold, design: .rounded))
                            .foregroundColor(Theme.textPrimary)
                        Text("\(repo.networkLabel()) • \(repo.summary?.utxoCount ?? 0) UTXOs")
                            .font(.caption)
                            .foregroundColor(Theme.accent)

                        if let addr = repo.summary?.address, !addr.isEmpty {
                            Button {
                                Theme.copy(addr)
                                resultText = "Address copied"
                            } label: {
                                HStack {
                                    Text(addr)
                                        .font(.system(.caption2, design: .monospaced))
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                    Spacer()
                                    Image(systemName: "doc.on.doc")
                                }
                                .padding(10)
                                .background(Theme.bg)
                                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .foregroundColor(Theme.textSecondary)
                        }

                        Button {
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    try repo.syncLocal()
                                    DispatchQueue.main.async { resultText = "Synced local chain" }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        } label: {
                            Label("Sync Local Chain", systemImage: "arrow.triangle.2.circlepath")
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.accent)
                    }

                    GlassCard {
                        Text("Send RSRIA")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        TextField("Recipient PubKey (66 hex)", text: $toAddr)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.footnote, design: .monospaced))
                        TextField("Amount (RSRIA)", text: $amount)
                            .keyboardType(.decimalPad)
                            .textFieldStyle(.roundedBorder)

                        if repo.proMode {
                            TextField("Fee (base units)", text: $feeText)
                                .keyboardType(.numberPad)
                                .textFieldStyle(.roundedBorder)
                            Toggle("Broadcast to Core API node", isOn: $broadcast)
                                .foregroundColor(Theme.textSecondary)
                                .tint(Theme.accent)
                        }

                        Button("Send Transfer") {
                            let fee = Int64(feeText) ?? 1000
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    let amt = try Theme.parseRsria(amount)
                                    let msg = try repo.sendTransfer(toPubHex: toAddr, amountBase: amt, feeBase: fee, broadcast: broadcast)
                                    DispatchQueue.main.async { resultText = msg }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(Theme.accent)
                        .frame(maxWidth: .infinity)
                    }

                    GlassCard {
                        Text("Burn RSRIA")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        TextField("Burn Amount (RSRIA)", text: $burnAmount)
                            .keyboardType(.decimalPad)
                            .textFieldStyle(.roundedBorder)
                        TextField("Optional Memo", text: $burnMemo)
                            .textFieldStyle(.roundedBorder)
                        Button("Sign & Burn") {
                            let fee = Int64(feeText) ?? 1000
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    let amt = try Theme.parseRsria(burnAmount)
                                    let msg = try repo.burnCoins(amountBase: amt, feeBase: fee, memo: burnMemo, broadcast: broadcast)
                                    DispatchQueue.main.async { resultText = msg }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.warning)
                        .frame(maxWidth: .infinity)
                    }

                    if !resultText.isEmpty {
                        GlassCard {
                            Text(resultText)
                                .font(.system(.caption, design: .monospaced))
                                .foregroundColor(Theme.textSecondary)
                        }
                    }
                }
                .padding(16)
            }
            .background(Theme.bg.ignoresSafeArea())
            .navigationTitle("Wallet")
            .onAppear { applyPendingLinkIfNeeded() }
            .onChange(of: repo.pendingLink?.action) { _ in applyPendingLinkIfNeeded() }
        }
    }

    private func applyPendingLinkIfNeeded() {
        guard let link = repo.pendingLink, link.action == "pay" else { return }
        toAddr = link.to
        amount = link.amount
        if link.fee > 0 { feeText = String(link.fee) }
        repo.pendingLink = nil
    }
}
