import Foundation
import Mobile
import Security
import UIKit

struct PendingWalletLink: Identifiable {
    let id = UUID()
    let privHex: String
    let walletAddr: String
    let rpc: String
    let token: String
    let relay: String
}

/// Single ObservableObject mediating between SwiftUI Messenger views and the shared Go Mobile XCFramework.
final class MessengerRepository: ObservableObject {
    static let maxAttachmentBytes = 1024 * 1024 // 1 MiB
    private static let linkTTLSeconds: TimeInterval = 180

    @Published var selectedTab = 0
    @Published var myPubKey = ""
    @Published var isWalletLinked = false
    @Published var linkedWalletAddr = ""
    @Published var linkedRpcUrl = ""
    @Published var chats: [ChatItem] = []
    @Published var contacts: [ContactItem] = []
    @Published var relays: [RelayItem] = []
    @Published var statusMessage = "E2EE P2P & Relay Messaging"
    @Published var pendingWalletLink: PendingWalletLink?

    private let queue = DispatchQueue(label: "com.rosariaconnect.messenger.worker", qos: .userInitiated)
    private let defaults = UserDefaults.standard

    private let keychainService = "com.rosariaconnect.messenger"
    private let keyPriv = "rosaria_messenger_priv_hex"
    private let keyLinked = "rosaria_messenger_linked"
    private let keyWalletAddr = "rosaria_messenger_wallet_addr"
    private let keyRpcUrl = "rosaria_messenger_rpc_url"
    private let keyRpcToken = "rosaria_messenger_rpc_token"
    private let keyLinkState = "rosaria_messenger_link_state"
    private let keyLinkExp = "rosaria_messenger_link_exp"

    init() {
        self.isWalletLinked = defaults.bool(forKey: keyLinked)
        self.linkedWalletAddr = defaults.string(forKey: keyWalletAddr) ?? ""
        self.linkedRpcUrl = defaults.string(forKey: keyRpcUrl) ?? ""
    }

    private func saveKeychain(account: String, value: String) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keychainService,
            kSecAttrAccount as String: account,
        ]
        SecItemDelete(query as CFDictionary)
        guard !value.isEmpty, let data = value.data(using: .utf8) else { return }
        var item = query
        item[kSecValueData as String] = data
        item[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        SecItemAdd(item as CFDictionary, nil)
    }

    private func loadKeychain(account: String) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: keychainService,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var ref: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &ref) == errSecSuccess,
              let data = ref as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    private func loadPrivHex() -> String {
        if let kc = loadKeychain(account: keyPriv)?.trimmingCharacters(in: .whitespacesAndNewlines), kc.count == 64 {
            return kc
        }
        // Migrate legacy plaintext UserDefaults entry if present.
        if let legacy = defaults.string(forKey: keyPriv)?.trimmingCharacters(in: .whitespacesAndNewlines), legacy.count == 64 {
            saveKeychain(account: keyPriv, value: legacy)
            defaults.removeObject(forKey: keyPriv)
            return legacy
        }
        return ""
    }

    private var dbPath: String {
        let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
        return docs.appendingPathComponent("messenger.db").path
    }

    private func callGo<T>(_ block: (NSErrorPointer) -> T?) throws -> T {
        var err: NSError?
        let val = block(&err)
        if let err { throw err }
        guard let val else {
            throw NSError(domain: "RosariaMessenger", code: -1, userInfo: [NSLocalizedDescriptionKey: "Empty response"])
        }
        return val
    }

    private func ensureStartedSync() throws -> MessengerStatus {
        var priv = loadPrivHex()
        if priv.count != 64 {
            priv = try callGo { MobileMessengerGenerateIdentityHex($0) }
            saveKeychain(account: keyPriv, value: priv)
        }
        let stRaw = try callGo { MobileMessengerStatusJSON($0) }
        if let data = stRaw.data(using: .utf8),
           let st = try? JSONDecoder().decode(MessengerStatus.self, from: data),
           st.running, let pub = st.pubkey, !pub.isEmpty {
            DispatchQueue.main.async { self.myPubKey = pub }
            return st
        }
        let raw = try callGo { MobileMessengerStart(dbPath, priv, "/ip4/0.0.0.0/tcp/0", $0) }
        let st = try JSONDecoder().decode(MessengerStatus.self, from: Data(raw.utf8))
        DispatchQueue.main.async { self.myPubKey = st.pubkey ?? "" }
        return st
    }

    func startIfNeeded() {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                self.refreshAllSync()
            } catch {
                DispatchQueue.main.async { self.statusMessage = "Start failed: \(error.localizedDescription)" }
            }
        }
    }

    func refreshAll() {
        queue.async { self.refreshAllSync() }
    }

    private func refreshAllSync() {
        do {
            _ = try ensureStartedSync()
            let chatsRaw = try callGo { MobileMessengerListChatsJSON($0) }
            let contactsRaw = try callGo { MobileMessengerListContactsJSON($0) }
            let relaysRaw = try callGo { MobileMessengerListRelaysJSON($0) }

            let dec = JSONDecoder()
            let cList = (try? dec.decode([ChatItem].self, from: Data(chatsRaw.utf8))) ?? []
            let kList = (try? dec.decode([ContactItem].self, from: Data(contactsRaw.utf8))) ?? []
            let rList = (try? dec.decode([RelayItem].self, from: Data(relaysRaw.utf8))) ?? []

            DispatchQueue.main.async {
                self.chats = cList
                self.contacts = kList
                self.relays = rList
                let tag = self.isWalletLinked ? "Wallet Linked" : "Standalone Identity"
                self.statusMessage = "\(tag) • \(cList.count) chat(s)"
            }
        } catch {
            DispatchQueue.main.async { self.statusMessage = "Error: \(error.localizedDescription)" }
        }
    }

    func syncRelays(completion: ((Int, Error?) -> Void)? = nil) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                let raw = try self.callGo { MobileMessengerSyncRelaysJSON($0) }
                let dict = (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any]) ?? [:]
                let n = dict["synced"] as? Int ?? 0
                self.refreshAllSync()
                DispatchQueue.main.async {
                    self.statusMessage = "Synced \(n) new message(s)"
                    completion?(n, nil)
                }
            } catch {
                DispatchQueue.main.async {
                    self.statusMessage = "Sync error: \(error.localizedDescription)"
                    completion?(0, error)
                }
            }
        }
    }

    func handleCallbackURL(_ url: URL) {
        guard url.scheme?.lowercased() == "rosaria-chat",
              url.host?.lowercased() == "linked",
              let comps = URLComponents(url: url, resolvingAgainstBaseURL: false) else {
            return
        }
        var params: [String: String] = [:]
        for item in comps.queryItems ?? [] {
            params[item.name] = item.value ?? ""
        }
        let gotState = (params["state"] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let wantState = defaults.string(forKey: keyLinkState) ?? ""
        let exp = defaults.double(forKey: keyLinkExp)
        guard !wantState.isEmpty, gotState == wantState, Date().timeIntervalSince1970 <= exp else {
            DispatchQueue.main.async { self.statusMessage = "Rejected unsolicited or expired wallet link" }
            return
        }
        let priv = (params["messenger_priv"] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard priv.count == 64 else { return }

        DispatchQueue.main.async {
            self.pendingWalletLink = PendingWalletLink(
                privHex: priv,
                walletAddr: params["wallet_address"] ?? "",
                rpc: params["rpc"] ?? "",
                token: params["token"] ?? "",
                relay: params["relay"] ?? ""
            )
        }
    }

    func confirmPendingWalletLink() {
        guard let link = pendingWalletLink else { return }
        pendingWalletLink = nil
        defaults.removeObject(forKey: keyLinkState)
        defaults.removeObject(forKey: keyLinkExp)

        saveKeychain(account: keyPriv, value: link.privHex)
        saveKeychain(account: keyRpcToken, value: link.token)
        defaults.removeObject(forKey: keyPriv)
        defaults.removeObject(forKey: keyRpcToken)
        defaults.set(true, forKey: keyLinked)
        defaults.set(link.walletAddr, forKey: keyWalletAddr)
        defaults.set(link.rpc, forKey: keyRpcUrl)

        isWalletLinked = true
        linkedWalletAddr = link.walletAddr
        linkedRpcUrl = link.rpc

        queue.async {
            do {
                let raw = try self.callGo { MobileMessengerStart(self.dbPath, link.privHex, "/ip4/0.0.0.0/tcp/0", $0) }
                if let st = try? JSONDecoder().decode(MessengerStatus.self, from: Data(raw.utf8)) {
                    DispatchQueue.main.async { self.myPubKey = st.pubkey ?? "" }
                }
                if !link.relay.isEmpty {
                    var rErr: NSError?
                    MobileMessengerAddRelay(link.relay, "Linked Wallet Relay", true, &rErr)
                }
                self.refreshAllSync()
                DispatchQueue.main.async {
                    self.statusMessage = "Linked to RosariaConnect Wallet"
                    self.selectedTab = 0
                }
            } catch {
                DispatchQueue.main.async { self.statusMessage = "Link failed: \(error.localizedDescription)" }
            }
        }
    }

    func openWalletLink() {
        var bytes = [UInt8](repeating: 0, count: 16)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        let state = bytes.map { String(format: "%02x", $0) }.joined()
        defaults.set(state, forKey: keyLinkState)
        defaults.set(Date().timeIntervalSince1970 + Self.linkTTLSeconds, forKey: keyLinkExp)

        var cb = URLComponents()
        cb.scheme = "rosaria-chat"
        cb.host = "linked"
        cb.queryItems = [URLQueryItem(name: "state", value: state)]

        var comps = URLComponents()
        comps.scheme = "rosaria"
        comps.host = "messenger-link"
        comps.queryItems = [
            URLQueryItem(name: "name", value: "Rosaria Messenger"),
            URLQueryItem(name: "callback", value: cb.string ?? "rosaria-chat://linked"),
        ]
        if let url = comps.url {
            UIApplication.shared.open(url, options: [:], completionHandler: nil)
        }
    }

    func openWalletPay(to walletAddr: String, memo: String = "") {
        var comps = URLComponents()
        comps.scheme = "rosaria"
        comps.host = "pay"
        var items = [URLQueryItem(name: "to", value: walletAddr)]
        if !memo.isEmpty {
            items.append(URLQueryItem(name: "memo", value: memo))
        }
        comps.queryItems = items
        if let url = comps.url {
            UIApplication.shared.open(url, options: [:], completionHandler: nil)
        }
    }

    func openDirectChat(peerPub: String, alias: String, completion: @escaping (Result<ChatItem, Error>) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                let raw = try self.callGo { MobileMessengerOpenDirectChat(peerPub.trimmingCharacters(in: .whitespaces), alias.trimmingCharacters(in: .whitespaces), $0) }
                let ch = try JSONDecoder().decode(ChatItem.self, from: Data(raw.utf8))
                self.refreshAllSync()
                DispatchQueue.main.async { completion(.success(ch)) }
            } catch {
                DispatchQueue.main.async { completion(.failure(error)) }
            }
        }
    }

    func createGroupChat(title: String, membersCSV: String, completion: @escaping (Result<ChatItem, Error>) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                let raw = try self.callGo { MobileMessengerCreateGroupChat(title.trimmingCharacters(in: .whitespaces), membersCSV.trimmingCharacters(in: .whitespaces), $0) }
                let ch = try JSONDecoder().decode(ChatItem.self, from: Data(raw.utf8))
                self.refreshAllSync()
                DispatchQueue.main.async { completion(.success(ch)) }
            } catch {
                DispatchQueue.main.async { completion(.failure(error)) }
            }
        }
    }

    func deleteChat(_ chatId: String) {
        queue.async {
            var err: NSError?
            MobileMessengerDeleteChat(chatId, &err)
            self.refreshAllSync()
        }
    }

    func loadMessages(chatId: String, completion: @escaping ([MessageItem]) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                var readErr: NSError?
                MobileMessengerMarkChatRead(chatId, &readErr)
                let raw = try self.callGo { MobileMessengerListMessagesJSON(chatId, 200, $0) }
                let list = (try? JSONDecoder().decode([MessageItem].self, from: Data(raw.utf8))) ?? []
                DispatchQueue.main.async { completion(list) }
            } catch {
                DispatchQueue.main.async { completion([]) }
            }
        }
    }

    func sendText(chatId: String, text: String, completion: @escaping (Result<[MessageItem], Error>) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                _ = try self.callGo { MobileMessengerSendText(chatId, text, $0) }
                let raw = try self.callGo { MobileMessengerListMessagesJSON(chatId, 200, $0) }
                let list = (try? JSONDecoder().decode([MessageItem].self, from: Data(raw.utf8))) ?? []
                self.refreshAllSync()
                DispatchQueue.main.async { completion(.success(list)) }
            } catch {
                DispatchQueue.main.async { completion(.failure(error)) }
            }
        }
    }

    func sendAttachment(chatId: String, filename: String, mimeType: String, data: Data, completion: @escaping (Result<[MessageItem], Error>) -> Void) {
        queue.async {
            do {
                guard data.count <= Self.maxAttachmentBytes else {
                    throw NSError(domain: "RosariaMessenger", code: 413, userInfo: [NSLocalizedDescriptionKey: "Attachment exceeds 1 MiB limit"])
                }
                _ = try self.ensureStartedSync()
                _ = try self.callGo { MobileMessengerSendAttachment(chatId, filename, mimeType, data, $0) }
                let raw = try self.callGo { MobileMessengerListMessagesJSON(chatId, 200, $0) }
                let list = (try? JSONDecoder().decode([MessageItem].self, from: Data(raw.utf8))) ?? []
                self.refreshAllSync()
                DispatchQueue.main.async { completion(.success(list)) }
            } catch {
                DispatchQueue.main.async { completion(.failure(error)) }
            }
        }
    }

    func upsertContact(pubHex: String, alias: String, walletAddr: String, note: String, relayAddr: String, completion: @escaping (Error?) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                var err: NSError?
                MobileMessengerUpsertContact(
                    pubHex.trimmingCharacters(in: .whitespaces),
                    alias.trimmingCharacters(in: .whitespaces),
                    walletAddr.trimmingCharacters(in: .whitespaces),
                    note.trimmingCharacters(in: .whitespaces),
                    relayAddr.trimmingCharacters(in: .whitespaces),
                    &err
                )
                if let err { throw err }
                self.refreshAllSync()
                DispatchQueue.main.async { completion(nil) }
            } catch {
                DispatchQueue.main.async { completion(error) }
            }
        }
    }

    func deleteContact(_ pubHex: String) {
        queue.async {
            var err: NSError?
            MobileMessengerDeleteContact(pubHex, &err)
            self.refreshAllSync()
        }
    }

    func addRelay(maddr: String, label: String, isDefault: Bool, completion: @escaping (Error?) -> Void) {
        queue.async {
            do {
                _ = try self.ensureStartedSync()
                var err: NSError?
                MobileMessengerAddRelay(maddr.trimmingCharacters(in: .whitespaces), label.trimmingCharacters(in: .whitespaces), isDefault, &err)
                if let err { throw err }
                self.refreshAllSync()
                DispatchQueue.main.async { completion(nil) }
            } catch {
                DispatchQueue.main.async { completion(error) }
            }
        }
    }

    func removeRelay(_ maddr: String) {
        queue.async {
            var err: NSError?
            MobileMessengerRemoveRelay(maddr, &err)
            self.refreshAllSync()
        }
    }
}
