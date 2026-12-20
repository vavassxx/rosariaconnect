import SwiftUI
import UIKit

/// Trust Wallet / Tonkeeper-style draggable confirmation slider.
struct SwipeToConfirmSlider: View {
    let label: String
    @Binding var isProcessing: Bool
    let onConfirm: () -> Void

    @State private var dragX: CGFloat = 0
    @State private var confirmed = false
    private let height: CGFloat = 56
    private let thumbSize: CGFloat = 48

    var body: some View {
        GeometryReader { geo in
            let maxDrag = max(1, geo.size.width - thumbSize - 8)
            ZStack(alignment: .leading) {
                Capsule()
                    .fill(Color(red: 0.06, green: 0.09, blue: 0.14))
                    .overlay(Capsule().stroke(Theme.accent.opacity(0.35), lineWidth: 1))

                Capsule()
                    .fill(Theme.accent.opacity(0.25))
                    .frame(width: min(geo.size.width, dragX + thumbSize + 8))

                Text(confirmed ? "Confirming..." : label)
                    .font(.subheadline.bold())
                    .foregroundColor(Theme.textPrimary)
                    .opacity(confirmed ? 1 : max(0.15, 1 - Double(dragX / maxDrag) * 0.85))
                    .frame(maxWidth: .infinity)

                Circle()
                    .fill(Theme.accent)
                    .frame(width: thumbSize, height: thumbSize)
                    .overlay(
                        Image(systemName: confirmed ? "checkmark" : "arrow.right")
                            .font(.headline.bold())
                            .foregroundColor(Color(red: 0.03, green: 0.06, blue: 0.1))
                    )
                    .offset(x: 4 + dragX)
                    .gesture(
                        DragGesture()
                            .onChanged { val in
                                guard !confirmed && !isProcessing else { return }
                                dragX = min(max(0, val.translation.width), maxDrag)
                            }
                            .onEnded { _ in
                                guard !confirmed && !isProcessing else { return }
                                if dragX >= maxDrag * 0.84 {
                                    withAnimation(.easeOut(duration: 0.15)) {
                                        dragX = maxDrag
                                        confirmed = true
                                    }
                                    UINotificationFeedbackGenerator().notificationOccurred(.success)
                                    onConfirm()
                                } else {
                                    withAnimation(.spring(response: 0.3, dampingFraction: 0.7)) {
                                        dragX = 0
                                    }
                                }
                            }
                    )
            }
        }
        .frame(height: height)
        .onChange(of: isProcessing) { processing in
            if !processing && confirmed {
                withAnimation(.spring()) {
                    confirmed = false
                    dragX = 0
                }
            }
        }
    }
}

/// Full confirmation sheet for rosaria://connect, rosaria://sign, rosaria://pay, and rosaria://chat.
struct ActionConfirmSheet: View {
    @EnvironmentObject var repo: WalletRepository
    @Environment(\.dismiss) private var dismiss
    let link: RosariaLink

    @State private var isProcessing = false
    @State private var errorMsg = ""
    @State private var customAmountText = ""
    @State private var customFeeText = ""

    private var meta: (title: String, icon: String, swipe: String) {
        switch link.action.lowercased() {
        case "connect": return ("Connect Service", "link.circle.fill", "Swipe to Connect")
        case "sign": return ("Sign Login Challenge", "signature", "Swipe to Sign & Login")
        case "pay": return ("Confirm Payment", "arrow.up.circle.fill", "Swipe to Pay")
        case "asset-create": return ("Create RNA Token", "sparkles.rectangle.stack.fill", "Swipe to Create Token")
        case "messenger-link": return ("Link Rosaria Messenger", "bubble.left.and.bubble.right.fill", "Swipe to Link Messenger")
        case "chat": return ("Open Encrypted Chat", "lock.message.fill", "Swipe to Open Chat")
        default: return ("Confirm Action", "checkmark.shield.fill", "Swipe to Confirm")
        }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    HStack(spacing: 12) {
                        Image(systemName: meta.icon)
                            .font(.largeTitle)
                            .foregroundColor(Theme.accent)
                        VStack(alignment: .leading, spacing: 2) {
                            Text(meta.title)
                                .font(.title3.bold())
                                .foregroundColor(Theme.textPrimary)
                            Text(link.name.isEmpty ? "External Service" : link.name)
                                .font(.subheadline)
                                .foregroundColor(Theme.accent)
                        }
                    }

                    GlassCard(alt: true) {
                        if !link.rpc.isEmpty { detailRow("CORE API RPC", link.rpc) }
                        if !link.relay.isEmpty { detailRow("RELAY", link.relay) }
                        if link.action == "connect" { detailRow("PERMISSIONS", link.scope.uppercased()) }
                        if !link.to.isEmpty { detailRow("RECIPIENT", link.to) }
                        if !link.amount.isEmpty {
                            let val = link.assetId.isEmpty ? "\(link.amount) RSRIA" : "\(link.amount) (RNA \(link.assetId.prefix(12))...)"
                            detailRow("AMOUNT", val)
                        }
                        if link.action == "pay" {
                            if link.amount.isEmpty {
                                TextField(
                                    link.assetId.isEmpty ? "Amount (RSRIA)" : "Amount (RNA token)",
                                    text: $customAmountText
                                )
                                .keyboardType(.decimalPad)
                                .textFieldStyle(.roundedBorder)
                            }
                            detailRow("NETWORK FEE", link.fee > 0 ? Theme.formatRsria(link.fee) : "Auto (exact min by tx weight)")
                            TextField("Custom Fee (base units, blank = Auto)", text: $customFeeText)
                                .keyboardType(.numberPad)
                                .textFieldStyle(.roundedBorder)
                                .onAppear {
                                    if customFeeText.isEmpty && link.fee > 0 {
                                        customFeeText = String(link.fee)
                                    }
                                }
                        }
                        if link.action == "asset-create" {
                            detailRow("TOKEN NAME", link.assetName)
                            detailRow("SYMBOL", link.assetSymbol)
                            detailRow("DECIMALS", String(link.assetDecimals))
                            detailRow("INITIAL SUPPLY (BASE)", String(link.initialSupply))
                            detailRow("MAX SUPPLY (BASE)", link.maxSupply > 0 ? String(link.maxSupply) : "Unlimited")
                            detailRow("NONCE", String(link.assetNonce))
                            detailRow("REGISTRATION FEE", "15,000 RSRIA + network weight fee")
                        }
                        if link.action == "messenger-link" {
                            detailRow("SHARED ACCESS", "Derived E2EE chat key + wallet address + RPC/Relay (NO seed or spending keys)")
                        }
                        if !link.memo.isEmpty { detailRow("MEMO", link.memo) }
                        if !link.challenge.isEmpty { detailRow("CHALLENGE", link.challenge) }
                        if !link.text.isEmpty { detailRow("MESSAGE", link.text) }
                        if !link.callback.isEmpty { detailRow("AUTO-CALLBACK", link.callback) }
                    }

                    if !errorMsg.isEmpty {
                        Text(errorMsg)
                            .font(.caption)
                            .foregroundColor(Theme.danger)
                    }

                    SwipeToConfirmSlider(label: meta.swipe, isProcessing: $isProcessing) {
                        isProcessing = true
                        errorMsg = ""
                        let overrideFee = Int64(customFeeText.trimmingCharacters(in: .whitespaces)) ?? 0
                        let overrideAmt = customAmountText.trimmingCharacters(in: .whitespaces)
                        DispatchQueue.global(qos: .userInitiated).async {
                            do {
                                _ = try repo.executeDeepLink(link, overrideFee: overrideFee, overrideAmount: overrideAmt)
                                DispatchQueue.main.async {
                                    repo.pendingLink = nil
                                    dismiss()
                                }
                            } catch {
                                DispatchQueue.main.async {
                                    errorMsg = error.localizedDescription
                                    isProcessing = false
                                }
                            }
                        }
                    }

                    Button("Reject / Cancel") {
                        repo.pendingLink = nil
                        dismiss()
                    }
                    .buttonStyle(.bordered)
                    .tint(Theme.danger)
                    .frame(maxWidth: .infinity)
                }
                .padding(18)
            }
            .background(Theme.bg.ignoresSafeArea())
            .navigationBarTitleDisplayMode(.inline)
        }
        .presentationDetents([.medium, .large])
    }

    @ViewBuilder
    private func detailRow(_ title: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title)
                .font(.caption2.bold())
                .foregroundColor(Theme.textSecondary)
            Text(value)
                .font(.system(.caption, design: .monospaced))
                .foregroundColor(Theme.textPrimary)
                .textSelection(.enabled)
        }
        .padding(.bottom, 4)
    }
}
