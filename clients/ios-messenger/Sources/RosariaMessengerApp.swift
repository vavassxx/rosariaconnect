import SwiftUI

@main
struct RosariaMessengerApp: App {
    @StateObject private var repo = MessengerRepository()

    var body: some Scene {
        WindowGroup {
            TabView(selection: $repo.selectedTab) {
                ChatsView()
                    .tabItem { Label("Chats", systemImage: "bubble.left.and.bubble.right.fill") }
                    .tag(0)
                ContactsView()
                    .tabItem { Label("Contacts", systemImage: "person.2.fill") }
                    .tag(1)
                SettingsView()
                    .tabItem { Label("Settings", systemImage: "gearshape.fill") }
                    .tag(2)
            }
            .tint(MessengerTheme.accent)
            .environmentObject(repo)
            .preferredColorScheme(.dark)
            .onAppear { repo.startIfNeeded() }
            .onOpenURL { url in repo.handleCallbackURL(url) }
            .alert(
                "Confirm Wallet Link",
                isPresented: Binding(
                    get: { repo.pendingWalletLink != nil },
                    set: { if !$0 { repo.pendingWalletLink = nil } }
                ),
                presenting: repo.pendingWalletLink
            ) { _ in
                Button("Cancel", role: .cancel) { repo.pendingWalletLink = nil }
                Button("Confirm Link") { repo.confirmPendingWalletLink() }
            } message: { link in
                Text("Replace this Messenger E2EE identity with the derived key from RosariaConnect Wallet (\(MessengerTheme.shortHex(link.walletAddr)))?")
            }
        }
    }
}
