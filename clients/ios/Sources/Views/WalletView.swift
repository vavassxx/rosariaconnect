import SwiftUI

struct WalletView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var toAddr = ""
    @State private var amount = ""
    @State private var tokenIdInput = ""
    @State private var autoFee = true
    @State private var feeText = ""
    @State private var feeHint = "Auto calculates exact network min by tx weight & UTXOs."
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
                                    repo.refreshTrackedTokens()
                                    DispatchQueue.main.async { resultText = "Synced balance & RNA tokens" }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        } label: {
                            Label("Sync Balance & Tokens", systemImage: "arrow.triangle.2.circlepath")
                                .frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.accent)
                    }

                    GlassCard {
                        Text("RNA Tokens")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Paste a 64-char RNA Asset ID to fetch token metadata and balance.")
                            .font(.caption2)
                            .foregroundColor(Theme.textSecondary)
                        TextField("Token Asset ID (64 hex)", text: $tokenIdInput)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        Button("Add / Fetch Token") {
                            let id = tokenIdInput.trimmingCharacters(in: .whitespaces)
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    let tok = try repo.fetchAndTrackToken(id)
                                    DispatchQueue.main.async {
                                        tokenIdInput = ""
                                        resultText = "Added \(tok.symbol): \(tok.formattedBalance)"
                                    }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.accent)
                        .frame(maxWidth: .infinity)

                        ForEach(repo.trackedTokens) { tok in
                            VStack(alignment: .leading, spacing: 4) {
                                HStack {
                                    Text("\(tok.formattedBalance) \(tok.symbol)")
                                        .font(.subheadline.bold())
                                        .foregroundColor(Theme.textPrimary)
                                    Spacer()
                                    Button("Remove") { repo.removeTrackedToken(tok.assetId) }
                                        .font(.caption)
                                        .foregroundColor(Theme.danger)
                                }
                                Text("\(tok.name) • decimals=\(tok.decimals)")
                                    .font(.caption2)
                                    .foregroundColor(Theme.textSecondary)
                                Text(tok.assetId)
                                    .font(.system(.caption2, design: .monospaced))
                                    .foregroundColor(Theme.accent)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                                    .onTapGesture {
                                        Theme.copy(tok.assetId)
                                        resultText = "Copied Asset ID"
                                    }
                            }
                            .padding(10)
                            .background(Theme.bg)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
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

                        Toggle("Auto Fee (exact network min)", isOn: $autoFee)
                            .foregroundColor(Theme.textPrimary)
                            .tint(Theme.accent)

                        if !autoFee {
                            TextField("Manual Fee (base units)", text: $feeText)
                                .keyboardType(.numberPad)
                                .textFieldStyle(.roundedBorder)
                        }

                        Text(feeHint)
                            .font(.caption2)
                            .foregroundColor(Theme.textSecondary)

                        Button("Calculate Min Fee") {
                            DispatchQueue.global(qos: .userInitiated).async {
                                do {
                                    let amt = try Theme.parseRsria(amount)
                                    let q = try repo.estimateTransferFee(toPubHex: toAddr, amountBase: amt)
                                    let minF = (q["min_fee"] as? NSNumber)?.int64Value ?? 0
                                    let recF = (q["fee"] as? NSNumber)?.int64Value ?? minF
                                    let w = (q["weight"] as? NSNumber)?.int64Value ?? 0
                                    let ins = (q["inputs"] as? NSNumber)?.intValue ?? 0
                                    DispatchQueue.main.async {
                                        feeHint = "Min: \(minF) base (\(Theme.formatRsria(minF))) • \(ins) in, weight \(w)"
                                        if !autoFee { feeText = String(recF) }
                                    }
                                } catch {
                                    DispatchQueue.main.async { resultText = error.localizedDescription }
                                }
                            }
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.accent)
                        .frame(maxWidth: .infinity)

                        if repo.proMode {
                            Toggle("Broadcast to Core API node", isOn: $broadcast)
                                .foregroundColor(Theme.textSecondary)
                                .tint(Theme.accent)
                        }

                        Button("Send Transfer") {
                            let fee: Int64
                            if autoFee {
                                fee = 0
                            } else if let parsed = Int64(feeText.trimmingCharacters(in: .whitespaces)), parsed > 0 {
                                fee = parsed
                            } else {
                                resultText = "Enter a positive manual fee or enable Auto Fee"
                                return
                            }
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
                            let fee: Int64 = autoFee ? 0 : (Int64(feeText.trimmingCharacters(in: .whitespaces)) ?? 0)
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
        if link.fee > 0 {
            autoFee = false
            feeText = String(link.fee)
        }
        repo.pendingLink = nil
    }
}
