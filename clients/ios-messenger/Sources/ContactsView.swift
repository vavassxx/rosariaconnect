import SwiftUI

struct ContactsView: View {
    @EnvironmentObject var repo: MessengerRepository
    @State private var showAdd = false
    @State private var pubHex = ""
    @State private var alias = ""
    @State private var walletAddr = ""
    @State private var relayAddr = ""
    @State private var note = ""
    @State private var errMsg = ""

    var body: some View {
        NavigationStack {
            List {
                if repo.contacts.isEmpty {
                    Text("No contacts yet. Tap + to add a Messenger PubKey and optional RSRIA wallet address.")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(repo.contacts) { c in
                        VStack(alignment: .leading, spacing: 6) {
                            Text(c.alias.isEmpty ? MessengerTheme.shortHex(c.pubkey) : c.alias)
                                .font(.headline)
                            Text("Msg: \(MessengerTheme.shortHex(c.pubkey, keep: 10))")
                                .font(.caption.monospaced())
                                .foregroundStyle(.secondary)
                            if let w = c.walletAddr, !w.isEmpty {
                                Text("Wallet: \(MessengerTheme.shortHex(w, keep: 10))")
                                    .font(.caption.monospaced())
                                    .foregroundStyle(MessengerTheme.success)
                            }
                            HStack(spacing: 10) {
                                Button("Chat") {
                                    repo.openDirectChat(peerPub: c.pubkey, alias: c.alias) { _ in
                                        repo.selectedTab = 0
                                    }
                                }
                                .buttonStyle(.borderedProminent)
                                .controlSize(.small)

                                if let w = c.walletAddr, !w.isEmpty {
                                    Button("Pay RSRIA") {
                                        repo.openWalletPay(to: w)
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.small)
                                }
                            }
                        }
                        .padding(.vertical, 4)
                        .swipeActions {
                            Button(role: .destructive) {
                                repo.deleteContact(c.pubkey)
                            } label: {
                                Label("Delete", systemImage: "trash")
                            }
                        }
                    }
                }
            }
            .navigationTitle("Contacts")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        pubHex = ""; alias = ""; walletAddr = ""; relayAddr = ""; note = ""; errMsg = ""
                        showAdd = true
                    } label: {
                        Image(systemName: "plus")
                    }
                }
            }
            .sheet(isPresented: $showAdd) {
                NavigationStack {
                    Form {
                        TextField("Alias", text: $alias)
                        TextField("Messenger PubKey (66 hex)", text: $pubHex)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                        TextField("Wallet Address (optional, 66 hex)", text: $walletAddr)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                        TextField("Relay Multiaddr (optional)", text: $relayAddr)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                        TextField("Note (optional)", text: $note)
                        if !errMsg.isEmpty {
                            Text(errMsg).foregroundStyle(.red).font(.caption)
                        }
                    }
                    .navigationTitle("Add Contact")
                    .toolbar {
                        ToolbarItem(placement: .cancellationAction) {
                            Button("Cancel") { showAdd = false }
                        }
                        ToolbarItem(placement: .confirmationAction) {
                            Button("Save") {
                                repo.upsertContact(pubHex: pubHex, alias: alias, walletAddr: walletAddr, note: note, relayAddr: relayAddr) { err in
                                    if let err {
                                        errMsg = err.localizedDescription
                                    } else {
                                        showAdd = false
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
