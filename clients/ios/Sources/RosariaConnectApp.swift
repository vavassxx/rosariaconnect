import SwiftUI

@main
struct RosariaConnectApp: App {
    @StateObject private var repo = WalletRepository()

    var body: some Scene {
        WindowGroup {
            Group {
                if repo.isUnlocked {
                    TabView(selection: $repo.selectedTab) {
                        WalletView()
                            .tabItem { Label("Wallet", systemImage: "wallet.pass") }
                            .tag(0)
                        ChatView()
                            .tabItem { Label("Chat", systemImage: "lock.message") }
                            .tag(1)
                        NetworkView()
                            .tabItem { Label("Network", systemImage: "network") }
                            .tag(2)
                        SettingsView()
                            .tabItem { Label("Settings", systemImage: "gearshape") }
                            .tag(3)
                    }
                    .tint(Theme.accent)
                    .sheet(item: $repo.pendingLink) { link in
                        ActionConfirmSheet(link: link)
                            .environmentObject(repo)
                    }
                } else {
                    OnboardingView()
                }
            }
            .environmentObject(repo)
            .preferredColorScheme(.dark)
            .onAppear { repo.notifications.requestPermission() }
            .onOpenURL { url in repo.handleDeepLink(url) }
        }
    }
}
