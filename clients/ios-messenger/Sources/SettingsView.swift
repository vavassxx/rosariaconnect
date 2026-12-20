import SwiftUI
import UIKit

struct SettingsView: View {
    @EnvironmentObject var repo: MessengerRepository
    @State private var newRelay = ""
    @State private var newLabel = ""
    @State private var isDefault = true
    @State private var notice = ""

    var body: some View {
        NavigationStack {
            Form {
                Section("E2EE Identity & Wallet Bridge") {
                    VStack(alignment: .leading, spacing: 6) {
                        Text("Messenger PubKey")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                        Text(repo.myPubKey.isEmpty ? "Starting..." : repo.myPubKey)
                            .font(.caption2.monospaced())
                            .textSelection(.enabled)
                    }
                    Button("Copy Messenger PubKey") {
                        UIPasteboard.general.string = repo.myPubKey
                        notice = "PubKey copied"
                    }

                    if repo.isWalletLinked {
                        VStack(alignment: .leading, spacing: 2) {
                            Label("Linked to RosariaConnect Wallet", systemImage: "checkmark.seal.fill")
                                .foregroundStyle(MessengerTheme.success)
                            Text("Wallet: \(MessengerTheme.shortHex(repo.linkedWalletAddr))")
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                            if !repo.linkedRpcUrl.isEmpty {
                                Text("Node: \(repo.linkedRpcUrl)")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                            }
                        }
                    }

                    Button {
                        repo.openWalletLink()
                    } label: {
                        Label("Link with RosariaConnect Wallet", systemImage: "link")
                    }
                }

                Section("Store-and-Forward Relays") {
                    TextField("Relay Multiaddr (/ip4/.../tcp/19888/p2p/...)", text: $newRelay)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                    TextField("Label (e.g. Home Node)", text: $newLabel)
                    Toggle("Default Relay", isOn: $isDefault)

                    HStack {
                        Button("Add Relay") {
                            guard !newRelay.trimmingCharacters(in: .whitespaces).isEmpty else { return }
                            repo.addRelay(maddr: newRelay, label: newLabel, isDefault: isDefault) { err in
                                if let err {
                                    notice = err.localizedDescription
                                } else {
                                    newRelay = ""; newLabel = ""; notice = "Relay added"
                                }
                            }
                        }
                        Spacer()
                        Button("Sync All") {
                            repo.syncRelays { n, err in
                                notice = err?.localizedDescription ?? "Synced \(n) message(s)"
                            }
                        }
                    }

                    ForEach(repo.relays) { r in
                        VStack(alignment: .leading, spacing: 3) {
                            Text((r.isDefault ? "★ " : "") + (r.label.isEmpty ? "Relay" : r.label))
                                .font(.subheadline.bold())
                            Text(r.maddr)
                                .font(.caption2.monospaced())
                                .foregroundStyle(.secondary)
                        }
                        .swipeActions {
                            Button(role: .destructive) {
                                repo.removeRelay(r.maddr)
                            } label: {
                                Label("Remove", systemImage: "trash")
                            }
                        }
                    }
                }

                if !notice.isEmpty {
                    Section {
                        Text(notice).font(.caption).foregroundStyle(MessengerTheme.accent)
                    }
                }
            }
            .navigationTitle("Settings")
        }
    }
}
