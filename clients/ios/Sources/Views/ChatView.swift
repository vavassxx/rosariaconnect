import SwiftUI

struct ChatView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var toPub = ""
    @State private var msgText = ""
    @State private var status = ""

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    GlassCard(alt: true) {
                        Text("Your Messenger PubKey")
                            .font(.caption)
                            .foregroundColor(Theme.textSecondary)
                        if let mPub = repo.summary?.messengerPub, !mPub.isEmpty {
                            Button {
                                Theme.copy(mPub)
                                status = "Messenger key copied"
                            } label: {
                                HStack {
                                    Text(mPub)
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
                        TextField("Relay Multiaddr", text: $repo.relayMaddr)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                    }

                    GlassCard {
                        Text("New Encrypted Message")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        TextField("Recipient Messenger PubKey", text: $toPub)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                        TextField("Message", text: $msgText, axis: .vertical)
                            .textFieldStyle(.roundedBorder)
                            .lineLimit(2...4)

                        HStack(spacing: 10) {
                            Button("Send E2EE") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let id = try repo.sendChat(toPubHex: toPub, text: msgText)
                                        DispatchQueue.main.async {
                                            msgText = ""
                                            status = "Sent (\(id.prefix(10))...)"
                                        }
                                    } catch {
                                        DispatchQueue.main.async { status = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(Theme.accent)

                            Button("Fetch Inbox") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        try repo.fetchChat()
                                    } catch {
                                        DispatchQueue.main.async { status = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.accent)
                        }
                    }

                    if !status.isEmpty {
                        Text(status)
                            .font(.caption)
                            .foregroundColor(Theme.accent)
                    }

                    ForEach(repo.inbox) { m in
                        GlassCard {
                            Text("\(m.senderPub.prefix(16))...")
                                .font(.caption2.monospaced())
                                .foregroundColor(Theme.accent)
                            Text(m.text)
                                .font(.body)
                                .foregroundColor(Theme.textPrimary)
                        }
                    }
                }
                .padding(16)
            }
            .background(Theme.bg.ignoresSafeArea())
            .navigationTitle("Chat")
            .onAppear { applyPendingChat() }
            .onChange(of: repo.pendingLink?.action) { _ in applyPendingChat() }
        }
    }

    private func applyPendingChat() {
        guard let link = repo.pendingLink, link.action == "chat" else { return }
        toPub = link.to
        msgText = link.text
        repo.pendingLink = nil
    }
}
