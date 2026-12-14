import SwiftUI

struct OnboardingView: View {
    @EnvironmentObject var repo: WalletRepository
    @State private var pass = ""
    @State private var seed = ""
    @State private var useDevnet = true
    @State private var status = ""

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    VStack(alignment: .leading, spacing: 4) {
                        Text("RosariaConnect")
                            .font(.largeTitle.bold())
                            .foregroundColor(Theme.textPrimary)
                        Text("UTXO Wallet • PoW • E2EE Messenger")
                            .font(.subheadline)
                            .foregroundColor(Theme.accent)
                    }
                    .padding(.top, 12)

                    if repo.hasWallet() {
                        GlassCard(alt: true) {
                            Text("Unlock Wallet")
                                .font(.headline)
                                .foregroundColor(Theme.textPrimary)

                            if repo.biometrics.isAvailable() && repo.biometrics.isEnabled() {
                                Button {
                                    repo.biometrics.authenticateAndReadPassphrase { res in
                                        switch res {
                                        case .success(let p): unlockAsync(p)
                                        case .failure(let e): status = e.localizedDescription
                                        }
                                    }
                                } label: {
                                    Label("Unlock with Face ID / Touch ID", systemImage: "faceid")
                                        .frame(maxWidth: .infinity)
                                }
                                .buttonStyle(.borderedProminent)
                                .tint(Theme.accent)
                            }

                            SecureField("Passphrase", text: $pass)
                                .textFieldStyle(.roundedBorder)

                            Button("Unlock") { unlockAsync(pass) }
                                .buttonStyle(.borderedProminent)
                                .tint(Theme.accent)
                                .frame(maxWidth: .infinity)
                        }
                    }

                    GlassCard {
                        Text(repo.hasWallet() ? "Replace or Restore Wallet" : "Create or Restore Wallet")
                            .font(.headline)
                            .foregroundColor(Theme.textPrimary)
                        Text("Generate a new 256-bit seed or paste an existing seed hex.")
                            .font(.caption)
                            .foregroundColor(Theme.textSecondary)

                        TextField("Seed Hex", text: $seed, axis: .vertical)
                            .textFieldStyle(.roundedBorder)
                            .lineLimit(2...4)

                        SecureField("New Passphrase", text: $pass)
                            .textFieldStyle(.roundedBorder)

                        Toggle("Use Devnet (Argon2id + LWMA-120)", isOn: $useDevnet)
                            .foregroundColor(Theme.textPrimary)
                            .tint(Theme.accent)

                        HStack(spacing: 10) {
                            Button("Generate Seed") {
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        let s = try repo.generateSeed()
                                        DispatchQueue.main.async {
                                            seed = s
                                            Theme.copy(s)
                                            status = "Seed generated & copied — back it up!"
                                        }
                                    } catch {
                                        DispatchQueue.main.async { status = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.bordered)
                            .tint(Theme.accent)

                            Button("Initialize") {
                                let netId = useDevnet ? WalletRepository.netDevnet : WalletRepository.netRegtest
                                DispatchQueue.global(qos: .userInitiated).async {
                                    do {
                                        try repo.createOrRestoreWallet(seedHex: seed, pass: pass, netId: netId)
                                        DispatchQueue.main.async { pass = ""; seed = "" }
                                    } catch {
                                        DispatchQueue.main.async { status = error.localizedDescription }
                                    }
                                }
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(Theme.accent)
                        }
                    }

                    if !status.isEmpty {
                        Text(status)
                            .font(.footnote)
                            .foregroundColor(Theme.warning)
                    }
                }
                .padding(20)
            }
            .background(Theme.bg.ignoresSafeArea())
        }
    }

    private func unlockAsync(_ p: String) {
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                try repo.unlock(pass: p)
                DispatchQueue.main.async { pass = "" }
            } catch {
                DispatchQueue.main.async { status = error.localizedDescription }
            }
        }
    }
}
