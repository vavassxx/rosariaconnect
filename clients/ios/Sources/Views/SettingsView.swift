import SwiftUI

struct SettingsView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var bioEnabled = false
    @State private var status = ""

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    GlassCard(alt: true) {
                        Text("Preferences")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Active Network: \(repo.networkLabel())")
                            .font(.caption)
                            .foregroundColor(Theme.accent)

                        Toggle("Pro / Developer Mode", isOn: $repo.proMode)
                            .foregroundColor(Theme.textPrimary)
                            .tint(Theme.accent)

                        if repo.biometrics.isAvailable() {
                            Toggle("Face ID / Touch ID Unlock", isOn: $bioEnabled)
                                .foregroundColor(Theme.textPrimary)
                                .tint(Theme.accent)
                                .onChange(of: bioEnabled) { enabled in
                                    if !enabled {
                                        repo.biometrics.disable()
                                    } else if let pass = repo.sessionPassphrase {
                                        do {
                                            try repo.biometrics.enable(passphrase: pass)
                                            status = "Biometric unlock enabled"
                                        } catch {
                                            bioEnabled = false
                                            status = error.localizedDescription
                                        }
                                    }
                                }
                        }
                    }

                    GlassCard {
                        Text("Notifications (\(repo.notifications.unreadCount) unread)")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        if repo.notifications.items.isEmpty {
                            Text("No notifications yet.")
                                .font(.caption)
                                .foregroundColor(Theme.textSecondary)
                        } else {
                            ForEach(repo.notifications.items.prefix(8)) { item in
                                Text("[\(item.time)] \(item.title): \(item.body)")
                                    .font(.system(.caption2, design: .monospaced))
                                    .foregroundColor(item.unread ? Theme.accent : Theme.textSecondary)
                            }
                        }
                        Button("Mark All Read") {
                            repo.notifications.markAllRead()
                        }
                        .buttonStyle(.bordered)
                        .tint(Theme.accent)
                    }

                    GlassCard {
                        Text("Security & Backup")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        HStack(spacing: 10) {
                            Button("Copy Backup") {
                                Theme.copy(repo.exportBackupText())
                                status = "Encrypted backup copied"
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.accent)

                            Button("Lock Wallet") {
                                repo.lock()
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.danger)
                        }
                        if !status.isEmpty {
                            Text(status).font(.caption).foregroundColor(Theme.accent)
                        }
                    }

                    GlassCard {
                        Text("Diagnostics Log")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text(repo.logs.isEmpty ? "No events yet." : repo.logs.joined(separator: "\n"))
                            .font(.system(.caption2, design: .monospaced))
                            .foregroundColor(Theme.textSecondary)
                    }
                }
                .padding(16)
            }
            .background(Theme.bg.ignoresSafeArea())
            .navigationTitle("Settings")
            .onAppear { bioEnabled = repo.biometrics.isEnabled() }
        }
    }
}
