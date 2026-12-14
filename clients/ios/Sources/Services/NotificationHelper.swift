import Foundation
import UserNotifications

/// Local iOS UNUserNotificationCenter + in-app notification feed.
final class NotificationHelper: ObservableObject {
    @Published private(set) var items: [AppNotification] = []

    var unreadCount: Int {
        items.filter(\.unread).count
    }

    func requestPermission() {
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
    }

    func post(title: String, body: String) {
        let fmt = DateFormatter()
        fmt.dateFormat = "HH:mm:ss"
        let item = AppNotification(title: title, body: body, time: fmt.string(from: Date()), unread: true)
        DispatchQueue.main.async {
            self.items.insert(item, at: 0)
            if self.items.count > 40 {
                self.items.removeLast()
            }
        }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        let req = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req, withCompletionHandler: nil)
    }

    func markAllRead() {
        for i in items.indices {
            items[i].unread = false
        }
    }
}
