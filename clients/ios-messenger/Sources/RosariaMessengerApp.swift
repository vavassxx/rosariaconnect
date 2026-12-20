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
        }
    }
}
