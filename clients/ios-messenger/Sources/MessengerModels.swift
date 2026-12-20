import Foundation
import SwiftUI

enum MessengerTheme {
    static let bg = Color(red: 10/255, green: 15/255, blue: 26/255)
    static let surface = Color(red: 17/255, green: 24/255, blue: 39/255)
    static let bubbleOut = Color(red: 14/255, green: 58/255, blue: 92/255)
    static let bubbleIn = Color(red: 24/255, green: 34/255, blue: 52/255)
    static let accent = Color(red: 56/255, green: 189/255, blue: 248/255)
    static let success = Color(red: 52/255, green: 211/255, blue: 153/255)
    static let warning = Color(red: 251/255, green: 191/255, blue: 36/255)

    static func shortHex(_ s: String, keep: Int = 8) -> String {
        guard s.count > keep * 2 + 2 else { return s }
        return "\(s.prefix(keep))…\(s.suffix(keep))"
    }

    static func formatTime(_ epochSec: Int64) -> String {
        guard epochSec > 0 else { return "" }
        let fmt = DateFormatter()
        fmt.dateFormat = "HH:mm"
        return fmt.string(from: Date(timeIntervalSince1970: TimeInterval(epochSec)))
    }
}

struct ContactItem: Codable, Identifiable, Hashable {
    let pubkey: String
    let alias: String
    let walletAddr: String?
    let note: String?
    let relayAddr: String?

    var id: String { pubkey }

    enum CodingKeys: String, CodingKey {
        case pubkey, alias, note
        case walletAddr = "wallet_addr"
        case relayAddr = "relay_addr"
    }
}

struct ChatItem: Codable, Identifiable, Hashable {
    let chatId: String
    let kind: String
    let title: String
    let peerPub: String?
    let groupId: String?
    let members: [String]?
    let lastMsgPreview: String
    let lastMsgAt: Int64
    let unreadCount: Int

    var id: String { chatId }

    enum CodingKeys: String, CodingKey {
        case kind, title, members
        case chatId = "chat_id"
        case peerPub = "peer_pub"
        case groupId = "group_id"
        case lastMsgPreview = "last_msg_preview"
        case lastMsgAt = "last_msg_at"
        case unreadCount = "unread_count"
    }
}

struct MessageItem: Codable, Identifiable, Hashable {
    let msgId: String
    let chatId: String
    let senderPub: String
    let direction: String
    let kind: Int
    let body: String
    let attachmentName: String?
    let attachmentMime: String?
    let status: String
    let createdAt: Int64

    var id: String { msgId }

    enum CodingKeys: String, CodingKey {
        case direction, kind, body, status
        case msgId = "msg_id"
        case chatId = "chat_id"
        case senderPub = "sender_pub"
        case attachmentName = "attachment_name"
        case attachmentMime = "attachment_mime"
        case createdAt = "created_at"
    }
}

struct RelayItem: Codable, Identifiable, Hashable {
    let maddr: String
    let label: String
    let isDefault: Bool
    let lastOkAt: Int64?

    var id: String { maddr }

    enum CodingKeys: String, CodingKey {
        case maddr, label
        case isDefault = "is_default"
        case lastOkAt = "last_ok_at"
    }
}

struct MessengerStatus: Codable {
    let running: Bool
    let pubkey: String?
    let addrs: [String]?
}
