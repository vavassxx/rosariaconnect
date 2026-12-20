import Foundation
import Mobile
import UIKit

/// Single ObservableObject mediating between SwiftUI views and the pure-Go Mobile XCFramework.
final class WalletRepository: ObservableObject {
    static let netMainnet: Int64 = 1
    static let netDevnet: Int64 = 2
    static let netRegtest: Int64 = 3

    @Published var isUnlocked = false
    @Published var summary: WalletSummary?
    @Published var trackedTokens: [TrackedToken] = []
    @Published var inbox: [ChatMessage] = []
    @Published var logs: [String] = []
    @Published var pendingLink: RosariaLink?
    @Published var pendingChatDraft: (to: String, text: String)?
    @Published var selectedTab: Int = 0
    @Published var keepAwake = false {
        didSet { UIApplication.shared.isIdleTimerDisabled = keepAwake }
    }

    @Published var rpcUrl: String {
        didSet { UserDefaults.standard.set(rpcUrl.trimmingCharacters(in: .whitespaces), forKey: "rpc_url") }
    }
    @Published var rpcToken: String {
        didSet { UserDefaults.standard.set(rpcToken.trimmingCharacters(in: .whitespaces), forKey: "rpc_token") }
    }
    @Published var relayMaddr: String {
        didSet { UserDefaults.standard.set(relayMaddr.trimmingCharacters(in: .whitespaces), forKey: "relay_maddr") }
    }
    @Published var proMode: Bool {
        didSet { UserDefaults.standard.set(proMode, forKey: "pro_mode") }
    }
    @Published var preferredNetworkId: Int64 {
        didSet { UserDefaults.standard.set(preferredNetworkId, forKey: "network_id") }
    }
    @Published var nodeListenP2P: String {
        didSet { UserDefaults.standard.set(nodeListenP2P.trimmingCharacters(in: .whitespaces), forKey: "node_listen_p2p") }
    }
    @Published var nodeListenRelay: String {
        didSet { UserDefaults.standard.set(nodeListenRelay.trimmingCharacters(in: .whitespaces), forKey: "node_listen_relay") }
    }
    @Published var nodeListenRPC: String {
        didSet { UserDefaults.standard.set(nodeListenRPC.trimmingCharacters(in: .whitespaces), forKey: "node_listen_rpc") }
    }
    @Published var nodeRPCToken: String {
        didSet { UserDefaults.standard.set(nodeRPCToken.trimmingCharacters(in: .whitespaces), forKey: "node_rpc_token") }
    }
    @Published var nodeBootstrap: String {
        didSet { UserDefaults.standard.set(nodeBootstrap.trimmingCharacters(in: .whitespaces), forKey: "node_bootstrap") }
    }
    @Published var nodeEnableLAN: Bool {
        didSet { UserDefaults.standard.set(nodeEnableLAN, forKey: "node_enable_lan") }
    }
    @Published var nodeEnableNAT: Bool {
        didSet { UserDefaults.standard.set(nodeEnableNAT, forKey: "node_enable_nat") }
    }
    @Published var nodePruneKeep: Int64 {
        didSet { UserDefaults.standard.set(max(0, nodePruneKeep), forKey: "node_prune_keep") }
    }
    @Published var minerThreads: Int {
        didSet { UserDefaults.standard.set(min(max(1, minerThreads), 8), forKey: "miner_threads") }
    }

    let notifications = NotificationHelper()
    let biometrics = BiometricAuthHelper()
    private let passLock = NSLock()
    private var _sessionPassphrase: String?
    private(set) var sessionPassphrase: String? {
        get {
            passLock.lock()
            defer { passLock.unlock() }
            return _sessionPassphrase
        }
        set {
            passLock.lock()
            _sessionPassphrase = newValue
            passLock.unlock()
        }
    }

    init() {
        let d = UserDefaults.standard
        self.rpcUrl = d.string(forKey: "rpc_url") ?? "http://127.0.0.1:19778"
        self.rpcToken = d.string(forKey: "rpc_token") ?? ""
        self.relayMaddr = d.string(forKey: "relay_maddr") ?? ""
        self.proMode = d.bool(forKey: "pro_mode")
        let nid = d.integer(forKey: "network_id")
        self.preferredNetworkId = (nid == Int(Self.netMainnet) || nid == Int(Self.netDevnet) || nid == Int(Self.netRegtest)) ? Int64(nid) : Self.netDevnet
        self.nodeListenP2P = d.string(forKey: "node_listen_p2p") ?? "/ip4/0.0.0.0/tcp/19777"
        self.nodeListenRelay = d.string(forKey: "node_listen_relay") ?? "/ip4/0.0.0.0/tcp/19888"
        self.nodeListenRPC = d.string(forKey: "node_listen_rpc") ?? "0.0.0.0:19778"
        self.nodeRPCToken = d.string(forKey: "node_rpc_token") ?? ""
        self.nodeBootstrap = d.string(forKey: "node_bootstrap") ?? ""
        self.nodeEnableLAN = (d.object(forKey: "node_enable_lan") as? Bool) ?? true
        self.nodeEnableNAT = (d.object(forKey: "node_enable_nat") as? Bool) ?? true
        self.nodePruneKeep = max(0, Int64(d.integer(forKey: "node_prune_keep")))
        let thr = d.integer(forKey: "miner_threads")
        self.minerThreads = (thr >= 1 && thr <= 8) ? thr : 1
    }

    private var docsDir: URL {
        FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
    }

    var walletFile: URL { docsDir.appendingPathComponent("wallet.json") }

    func chainDbFile() -> URL {
        let nid = summary?.networkId ?? preferredNetworkId
        let tag: String
        switch nid {
        case Self.netMainnet: tag = "mainnet"
        case Self.netDevnet: tag = "devnet"
        default: tag = "regtest"
        }
        return docsDir.appendingPathComponent("chain_\(tag).db")
    }

    func hasWallet() -> Bool {
        FileManager.default.fileExists(atPath: walletFile.path)
    }

    func networkLabel() -> String {
        switch summary?.networkId ?? preferredNetworkId {
        case Self.netMainnet: return "MAINNET"
        case Self.netDevnet: return "DEVNET"
        default: return "REGTEST"
        }
    }

    func addLog(_ msg: String) {
        let fmt = DateFormatter()
        fmt.dateFormat = "HH:mm:ss"
        let line = "[\(fmt.string(from: Date()))] \(msg)"
        DispatchQueue.main.async {
            if self.logs.count >= 50 { self.logs.removeFirst() }
            self.logs.append(line)
        }
    }

    private func callGo<T>(_ block: (NSErrorPointer) -> T?) throws -> T {
        var err: NSError?
        let val = block(&err)
        if let err { throw err }
        guard let val else {
            throw NSError(domain: "Rosaria", code: -1, userInfo: [NSLocalizedDescriptionKey: "Empty response"])
        }
        return val
    }

    func generateSeed() throws -> String {
        try callGo { MobileNewSeed($0) }
    }

    func createOrRestoreWallet(seedHex: String, pass: String, netId: Int64) throws {
        let backup = try callGo { MobileCreateEncryptedWallet(seedHex.trimmingCharacters(in: .whitespacesAndNewlines), pass, netId, $0) }
        try backup.write(to: walletFile, options: .atomic)
        DispatchQueue.main.async {
            self.preferredNetworkId = netId
        }
        try unlock(pass: pass)
    }

    func unlock(pass: String) throws {
        let backup = try Data(contentsOf: walletFile)
        let sumStr = try callGo { MobileSummaryJSON(backup, pass, $0) }
        let addr = try callGo { MobilePrimaryAddress(backup, pass, $0) }
        let mPub = try callGo { MobileMessengerPubKey(backup, pass, $0) }
        let dict = (try? JSONSerialization.jsonObject(with: Data(sumStr.utf8)) as? [String: Any]) ?? [:]
        let netId = (dict["network_id"] as? NSNumber)?.int64Value ?? preferredNetworkId
        let sum = WalletSummary(
            address: addr,
            messengerPub: mPub,
            networkId: netId,
            balance: (dict["balance"] as? NSNumber)?.int64Value ?? 0,
            utxoCount: (dict["utxo_count"] as? NSNumber)?.intValue ?? 0
        )
        sessionPassphrase = pass
        DispatchQueue.main.async {
            self.preferredNetworkId = netId
            self.summary = sum
            self.isUnlocked = true
        }
    }

    func lock() {
        sessionPassphrase = nil
        DispatchQueue.main.async {
            self.keepAwake = false
            self.isUnlocked = false
            self.summary = nil
        }
        DispatchQueue.global(qos: .utility).async {
            var err: NSError?
            MobileStopNodeAndRelay(&err)
        }
    }

    func syncLocal() throws {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let prevBal = summary?.balance ?? 0
        let sumStr: String
        if !rpcUrl.isEmpty {
            // Never silently mix remote node state with an unrelated local chain DB.
            sumStr = try callGo { MobileSyncRemoteSummaryJSON(backup, pass, rpcUrl, rpcToken, $0) }
        } else {
            sumStr = try callGo { MobileSyncSummaryJSON(backup, pass, chainDbFile().path, $0) }
        }
        let addr = try callGo { MobilePrimaryAddress(backup, pass, $0) }
        let mPub = try callGo { MobileMessengerPubKey(backup, pass, $0) }
        let dict = (try? JSONSerialization.jsonObject(with: Data(sumStr.utf8)) as? [String: Any]) ?? [:]
        let bal = (dict["balance"] as? NSNumber)?.int64Value ?? 0
        let sum = WalletSummary(
            address: addr,
            messengerPub: mPub,
            networkId: (dict["network_id"] as? NSNumber)?.int64Value ?? preferredNetworkId,
            balance: bal,
            utxoCount: (dict["utxo_count"] as? NSNumber)?.intValue ?? 0
        )
        DispatchQueue.main.async { self.summary = sum }
        addLog("Synced balance=\(bal)")
        if bal > prevBal {
            notifications.post(title: "Balance Updated", body: "+\(bal - prevBal) base units received")
        }
    }

    func sendTransfer(toPubHex: String, amountBase: Int64, feeBase: Int64, broadcast: Bool) throws -> String {
        let pass = try requirePass()
        var vErr: NSError?
        MobileValidateAddress(toPubHex.trimmingCharacters(in: .whitespaces), &vErr)
        if let vErr { throw vErr }
        let backup = try Data(contentsOf: walletFile)
        let trimmedTo = toPubHex.trimmingCharacters(in: .whitespaces)
        let txHex: String
        if !rpcUrl.isEmpty {
            txHex = try callGo { MobileCreateRemoteTransferHex(backup, pass, trimmedTo, amountBase, feeBase, rpcUrl, rpcToken, $0) }
        } else {
            txHex = try callGo { MobileCreateTransferHex(backup, pass, trimmedTo, amountBase, feeBase, chainDbFile().path, $0) }
        }
        if broadcast && !rpcUrl.isEmpty {
            let txid = try callGo { MobileRemoteSubmitTx(rpcUrl, rpcToken, txHex, $0) }
            addLog("Broadcast TRANSFER txid=\(txid)")
            notifications.post(title: "Transfer Sent", body: "TXID: \(txid.prefix(14))...")
            return "Broadcast TXID:\n\(txid)"
        }
        addLog("Signed TRANSFER tx (\(txHex.count / 2) bytes)")
        return "Signed TX:\n\(txHex.prefix(64))..."
    }

    func discoverNodes(timeoutMs: Int64 = 2500) throws -> [[String: Any]] {
        let netId = summary?.networkId ?? preferredNetworkId
        let raw = try callGo { MobileDiscoverNodesJSON(netId, timeoutMs, $0) }
        let arr = (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [[String: Any]]) ?? []
        addLog("Discovered \(arr.count) LAN node(s)")
        return arr
    }

    func burnCoins(amountBase: Int64, feeBase: Int64, memo: String, broadcast: Bool) throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let txHex: String
        if !rpcUrl.isEmpty {
            txHex = try callGo { MobileCreateRemoteBurnHex(backup, pass, amountBase, feeBase, memo, rpcUrl, rpcToken, $0) }
        } else {
            txHex = try callGo { MobileCreateBurnHex(backup, pass, amountBase, feeBase, memo, chainDbFile().path, $0) }
        }
        if broadcast && !rpcUrl.isEmpty {
            let txid = try callGo { MobileRemoteSubmitTx(rpcUrl, rpcToken, txHex, $0) }
            addLog("Broadcast BURN txid=\(txid)")
            return "Burn TXID:\n\(txid)"
        }
        return "Signed Burn TX:\n\(txHex.prefix(64))..."
    }

    func estimateTransferFee(toPubHex: String, amountBase: Int64) throws -> [String: Any] {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let raw = try callGo {
            MobileEstimateTransferFeeJSON(backup, pass, toPubHex.trimmingCharacters(in: .whitespaces), amountBase, rpcUrl, rpcToken, chainDbFile().path, $0)
        }
        return (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any]) ?? [:]
    }

    func trackedAssetIds() -> [String] {
        let raw = UserDefaults.standard.string(forKey: "tracked_assets_csv") ?? ""
        return Array(Set(raw.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces).lowercased() }.filter { $0.count == 64 })).sorted()
    }

    private func saveTrackedAssetIds(_ ids: [String]) {
        UserDefaults.standard.set(Array(Set(ids)).sorted().joined(separator: ","), forKey: "tracked_assets_csv")
    }

    func removeTrackedToken(_ assetIdHex: String) {
        let clean = assetIdHex.trimmingCharacters(in: .whitespaces).lowercased()
        saveTrackedAssetIds(trackedAssetIds().filter { $0 != clean })
        DispatchQueue.main.async {
            self.trackedTokens.removeAll { $0.assetId.lowercased() == clean }
        }
    }

    @discardableResult
    func fetchAndTrackToken(_ assetIdHex: String) throws -> TrackedToken {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let clean = assetIdHex.trimmingCharacters(in: .whitespaces).lowercased()
        let raw = try callGo {
            MobileFetchAssetBalanceJSON(backup, pass, clean, rpcUrl, rpcToken, chainDbFile().path, $0)
        }
        let d = (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any]) ?? [:]
        let tok = TrackedToken(
            assetId: d["asset_id"] as? String ?? clean,
            name: d["name"] as? String ?? "Unknown",
            symbol: d["symbol"] as? String ?? "RNA",
            decimals: (d["decimals"] as? NSNumber)?.intValue ?? 0,
            balance: (d["balance"] as? NSNumber)?.int64Value ?? 0,
            formattedBalance: d["formatted_balance"] as? String ?? "0",
            supply: (d["supply"] as? NSNumber)?.int64Value ?? 0,
            maxSupply: (d["max_supply"] as? NSNumber)?.int64Value ?? 0,
            authActive: (d["auth_active"] as? Bool) ?? false
        )
        var ids = trackedAssetIds()
        if !ids.contains(tok.assetId.lowercased()) {
            ids.append(tok.assetId.lowercased())
            saveTrackedAssetIds(ids)
        }
        DispatchQueue.main.async {
            self.trackedTokens.removeAll { $0.assetId.lowercased() == tok.assetId.lowercased() }
            self.trackedTokens.append(tok)
        }
        addLog("Tracked RNA \(tok.symbol): \(tok.formattedBalance)")
        return tok
    }

    func refreshTrackedTokens() {
        let ids = trackedAssetIds()
        var out: [TrackedToken] = []
        for id in ids {
            if let tok = try? fetchAndTrackToken(id) {
                out.append(tok)
            }
        }
        DispatchQueue.main.async { self.trackedTokens = out }
    }

    func mineBlock() throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let resStr = try callGo { MobileMineNextBlock(backup, pass, chainDbFile().path, $0) }
        let dict = (try? JSONSerialization.jsonObject(with: Data(resStr.utf8)) as? [String: Any]) ?? [:]
        let h = (dict["height"] as? NSNumber)?.int64Value ?? 0
        let ms = (dict["elapsed_ms"] as? NSNumber)?.int64Value ?? 0
        let bal = (dict["balance"] as? NSNumber)?.int64Value ?? (summary?.balance ?? 0)
        let hash = dict["hash"] as? String ?? ""
        DispatchQueue.main.async {
            if let cur = self.summary {
                self.summary = WalletSummary(address: cur.address, messengerPub: cur.messengerPub, networkId: cur.networkId, balance: bal, utxoCount: cur.utxoCount)
            }
        }
        addLog("Mined block #\(h) (\(ms) ms)")
        notifications.post(title: "Block Mined #\(h)", body: "Solved in \(ms) ms")
        return "Block #\(h) mined in \(ms)ms\nHash: \(hash.prefix(16))...\nBalance: \(Theme.formatRsria(bal))"
    }

    func remoteNodeInfo() throws -> String {
        let resStr = try callGo { MobileRemoteNetworkInfoJSON(rpcUrl, rpcToken, $0) }
        if nodeBootstrap.isEmpty, let boot = try? callGo({ MobileResolveBootstrapFromRPC(rpcUrl, rpcToken, $0) }), !boot.isEmpty {
            DispatchQueue.main.async { self.nodeBootstrap = boot }
        }
        let dict = (try? JSONSerialization.jsonObject(with: Data(resStr.utf8)) as? [String: Any]) ?? [:]
        return "Network ID: \(dict["network_id"] ?? 0)\nTip Height: \(dict["tip_height"] ?? 0)\nAPI Version: \(dict["api_version"] ?? "")"
    }

    func startNodeRelay() throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let p2p = nodeListenP2P.isEmpty ? "/ip4/0.0.0.0/tcp/19777" : nodeListenP2P
        let relay = nodeListenRelay.isEmpty ? "/ip4/0.0.0.0/tcp/19888" : nodeListenRelay
        var effectiveBootstrap = nodeBootstrap
        if effectiveBootstrap.isEmpty && !rpcUrl.isEmpty,
           let boot = try? callGo({ MobileResolveBootstrapFromRPC(rpcUrl, rpcToken, $0) }),
           !boot.isEmpty {
            effectiveBootstrap = boot
            DispatchQueue.main.async { self.nodeBootstrap = boot }
        }
        let resStr = try callGo {
            MobileStartNodeAndRelay(
                backup,
                pass,
                chainDbFile().path,
                p2p,
                relay,
                nodeListenRPC,
                nodeRPCToken,
                effectiveBootstrap,
                nodeEnableLAN,
                nodeEnableNAT,
                nodePruneKeep,
                $0
            )
        }
        DispatchQueue.main.async { self.keepAwake = true }
        addLog("Started Keep-Awake Node + Relay")
        return resStr
    }

    func stopNodeRelay() {
        DispatchQueue.main.async { self.keepAwake = false }
        DispatchQueue.global(qos: .utility).async {
            var err: NSError?
            MobileStopNodeAndRelay(&err)
            self.addLog("Stopped Node + Relay")
        }
    }

    func startBackgroundMiner() throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let thr = Int64(min(max(1, minerThreads), 8))
        let resStr = try callGo {
            MobileStartBackgroundMiner(backup, pass, chainDbFile().path, thr, $0)
        }
        DispatchQueue.main.async { self.keepAwake = true }
        addLog("Started background CPU miner (\(thr) thread(s))")
        notifications.post(title: "Background Miner Started", body: "Continuous mining active (\(thr) thread(s))")
        return resStr
    }

    func stopBackgroundMiner() {
        var err: NSError?
        MobileStopBackgroundMiner(&err)
        addLog("Stopped background CPU miner")
    }

    func minerStatus() throws -> String {
        let resStr = try callGo { MobileMinerStatusJSON($0) }
        if let dict = (try? JSONSerialization.jsonObject(with: Data(resStr.utf8)) as? [String: Any]),
           (dict["running"] as? Bool) == true,
           let bal = (dict["balance"] as? NSNumber)?.int64Value {
            DispatchQueue.main.async {
                if let cur = self.summary {
                    self.summary = WalletSummary(address: cur.address, messengerPub: cur.messengerPub, networkId: cur.networkId, balance: bal, utxoCount: cur.utxoCount)
                }
            }
        }
        return resStr
    }

    func nodeRelayStatus() throws -> String {
        try callGo { MobileNodeAndRelayStatusJSON($0) }
    }

    func sendChat(toPubHex: String, text: String) throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let msgId = try callGo { MobileSendEncryptedViaRelay(backup, pass, relayMaddr, toPubHex.trimmingCharacters(in: .whitespaces), text, $0) }
        addLog("Sent E2EE msg \(msgId)")
        return msgId
    }

    func fetchChat() throws {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let arrStr = try callGo { MobileFetchMessagesFromRelay(backup, pass, relayMaddr, $0) }
        let arr = (try? JSONSerialization.jsonObject(with: Data(arrStr.utf8)) as? [[String: Any]]) ?? []
        let msgs = arr.map {
            ChatMessage(
                id: $0["msg_id"] as? String ?? UUID().uuidString,
                senderPub: $0["sender_pub"] as? String ?? "",
                text: $0["text"] as? String ?? "",
                receivedAt: ($0["received_at"] as? NSNumber)?.int64Value ?? 0
            )
        }
        DispatchQueue.main.async { self.inbox = msgs }
        addLog("Fetched \(msgs.count) E2EE messages")
        if !msgs.isEmpty {
            notifications.post(title: "New E2EE Messages", body: "Received \(msgs.count) message(s)")
        }
    }

    func handleDeepLink(_ url: URL) {
        guard url.scheme?.lowercased() == "rosaria" else { return }
        guard let str = try? callGo({ MobileParseRosariaURIJSON(url.absoluteString, $0) }),
              let dict = try? JSONSerialization.jsonObject(with: Data(str.utf8)) as? [String: Any] else {
            return
        }
        let link = RosariaLink(
            action: dict["action"] as? String ?? "",
            name: dict["name"] as? String ?? "",
            rpc: dict["rpc"] as? String ?? "",
            token: dict["token"] as? String ?? "",
            relay: dict["relay"] as? String ?? "",
            callback: dict["callback"] as? String ?? "",
            scope: dict["scope"] as? String ?? "read",
            to: dict["to"] as? String ?? "",
            amount: dict["amount"] as? String ?? "",
            assetId: dict["asset_id"] as? String ?? "",
            assetName: dict["asset_name"] as? String ?? "",
            assetSymbol: dict["asset_symbol"] as? String ?? "",
            assetDecimals: (dict["asset_decimals"] as? NSNumber)?.intValue ?? 0,
            initialSupply: (dict["initial_supply"] as? NSNumber)?.int64Value ?? 0,
            maxSupply: (dict["max_supply"] as? NSNumber)?.int64Value ?? 0,
            assetNonce: (dict["asset_nonce"] as? NSNumber)?.int64Value ?? 0,
            fee: (dict["fee"] as? NSNumber)?.int64Value ?? 0,
            memo: dict["memo"] as? String ?? "",
            text: dict["text"] as? String ?? "",
            challenge: dict["challenge"] as? String ?? ""
        )
        DispatchQueue.main.async {
            self.pendingLink = link
        }
    }

    func executeDeepLink(_ link: RosariaLink, overrideFee: Int64 = 0, overrideAmount: String = "") throws -> String {
        let pass = try requirePass()
        let backup = try Data(contentsOf: walletFile)
        let svcName = link.name.isEmpty ? "Service" : link.name

        switch link.action.lowercased() {
        case "connect":
            DispatchQueue.main.async {
                if !link.rpc.isEmpty { self.rpcUrl = link.rpc }
                if !link.token.isEmpty { self.rpcToken = link.token }
                if !link.relay.isEmpty { self.relayMaddr = link.relay }
            }
            let payloadJSON: String
            if !link.challenge.isEmpty {
                payloadJSON = try callGo { MobileSignChallengeJSON(backup, pass, link.challenge, $0) }
            } else {
                let obj: [String: Any] = ["pubkey": summary?.address ?? "", "connected": true]
                let data = try JSONSerialization.data(withJSONObject: obj)
                payloadJSON = String(data: data, encoding: .utf8) ?? "{}"
            }
            if !link.callback.isEmpty {
                var cbErr: NSError?
                MobilePostCallbackJSON(link.callback, payloadJSON, &cbErr)
                if let cbErr { throw cbErr }
            }
            addLog("Connected \(svcName) via rosaria://")
            notifications.post(title: "Service Connected", body: "\(svcName) linked to wallet")
            return link.callback.isEmpty ? "Connected: \(svcName)" : "Connected & logged into \(svcName)"

        case "sign":
            let sigJSON = try callGo { MobileSignChallengeJSON(backup, pass, link.challenge, $0) }
            if !link.callback.isEmpty {
                var cbErr: NSError?
                MobilePostCallbackJSON(link.callback, sigJSON, &cbErr)
                if let cbErr { throw cbErr }
                addLog("Signed & sent login callback to \(svcName)")
                return "Signed & logged into \(svcName)"
            }
            Theme.copy(sigJSON)
            addLog("Signed challenge (copied)")
            return "Challenge signed & copied"

        case "pay":
            // 0 delegates exact weight-based network fee calculation to Go wallet core.
            let rawAmount = overrideAmount.trimmingCharacters(in: .whitespaces).isEmpty ? link.amount : overrideAmount
            let fee: Int64 = overrideFee > 0 ? overrideFee : (link.fee > 0 ? link.fee : 0)
            let txHex: String
            if !link.assetId.isEmpty {
                let tok = try fetchAndTrackToken(link.assetId)
                let units = try Theme.parseDecimalUnits(rawAmount, decimals: tok.decimals)
                txHex = try callGo {
                    MobileCreateAssetTransferHex(backup, pass, link.assetId, link.to, units, fee, rpcUrl, rpcToken, chainDbFile().path, $0)
                }
            } else {
                let units = try Theme.parseRsria(rawAmount)
                if !rpcUrl.isEmpty {
                    txHex = try callGo { MobileCreateRemoteTransferHex(backup, pass, link.to, units, fee, rpcUrl, rpcToken, $0) }
                } else {
                    txHex = try callGo {
                        MobileCreateTransferHex(backup, pass, link.to, units, fee, chainDbFile().path, $0)
                    }
                }
            }
            var txid = ""
            if !rpcUrl.isEmpty {
                txid = try callGo { MobileRemoteSubmitTx(rpcUrl, rpcToken, txHex, $0) }
                addLog("Broadcast pay txid=\(txid)")
            }
            if !link.callback.isEmpty {
                let obj: [String: Any] = [
                    "txid": txid,
                    "tx_hex": txHex,
                    "to": link.to,
                    "amount": link.amount,
                    "asset_id": link.assetId,
                    "memo": link.memo,
                ]
                let data = try JSONSerialization.data(withJSONObject: obj)
                let payload = String(data: data, encoding: .utf8) ?? "{}"
                var cbErr: NSError?
                MobilePostCallbackJSON(link.callback, payload, &cbErr)
                if let cbErr { throw cbErr }
            }
            notifications.post(title: "Payment Confirmed", body: "\(link.amount) sent")
            return txid.isEmpty ? "Payment signed" : "Paid (txid: \(txid.prefix(12))...)"

        case "asset-create":
            let fee: Int64 = overrideFee > 0 ? overrideFee : (link.fee > 0 ? link.fee : 0)
            let raw = try callGo {
                MobileCreateAssetJSON(
                    backup, pass,
                    link.assetName, link.assetSymbol,
                    Int64(link.assetDecimals), link.initialSupply, link.maxSupply, link.assetNonce, fee,
                    rpcUrl, rpcToken, chainDbFile().path, $0
                )
            }
            var dict = (try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any]) ?? [:]
            if !rpcUrl.isEmpty, let txHex = dict["tx_hex"] as? String, !txHex.isEmpty {
                let txid = try callGo { MobileRemoteSubmitTx(rpcUrl, rpcToken, txHex, $0) }
                dict["txid"] = txid
            }
            if let aid = dict["asset_id"] as? String, aid.count == 64 {
                var ids = trackedAssetIds()
                if !ids.contains(aid.lowercased()) {
                    ids.append(aid.lowercased())
                    saveTrackedAssetIds(ids)
                }
            }
            if !link.callback.isEmpty, let data = try? JSONSerialization.data(withJSONObject: dict),
               let payload = String(data: data, encoding: .utf8) {
                var cbErr: NSError?
                MobilePostCallbackJSON(link.callback, payload, &cbErr)
                if let cbErr { throw cbErr }
            }
            notifications.post(title: "RNA Token Created", body: "\(link.assetSymbol) submitted")
            return "Created RNA \(link.assetSymbol)"

        case "messenger-link":
            guard var comps = URLComponents(string: link.callback),
                  comps.scheme?.lowercased() == "rosaria-chat",
                  comps.host?.lowercased() == "linked" else {
                throw NSError(domain: "Rosaria", code: 403, userInfo: [NSLocalizedDescriptionKey: "Rejected untrusted messenger-link callback (must be rosaria-chat://linked)"])
            }
            let raw = try callGo {
                MobileWalletExportMessengerBridgeJSON(backup, pass, rpcUrl, rpcToken, relayMaddr, $0)
            }
            if let dict = try? JSONSerialization.jsonObject(with: Data(raw.utf8)) as? [String: Any] {
                var items = comps.queryItems ?? []
                items.append(URLQueryItem(name: "messenger_priv", value: dict["messenger_priv_hex"] as? String ?? ""))
                items.append(URLQueryItem(name: "messenger_pub", value: dict["messenger_pub"] as? String ?? ""))
                items.append(URLQueryItem(name: "wallet_address", value: dict["wallet_address"] as? String ?? ""))
                items.append(URLQueryItem(name: "rpc", value: dict["rpc_url"] as? String ?? ""))
                items.append(URLQueryItem(name: "token", value: dict["rpc_token"] as? String ?? ""))
                items.append(URLQueryItem(name: "relay", value: dict["relay"] as? String ?? ""))
                comps.queryItems = items
                if let targetURL = comps.url {
                    DispatchQueue.main.async {
                        UIApplication.shared.open(targetURL, options: [:], completionHandler: nil)
                    }
                }
            }
            addLog("Linked Rosaria Messenger via bridge")
            return "Messenger linked"

        case "chat":
            DispatchQueue.main.async {
                if !link.relay.isEmpty { self.relayMaddr = link.relay }
                self.pendingChatDraft = (to: link.to, text: link.text)
                self.selectedTab = 1
            }
            return "Opened encrypted chat"

        default:
            throw NSError(domain: "Rosaria", code: 400, userInfo: [NSLocalizedDescriptionKey: "Unsupported action: \(link.action)"])
        }
    }

    func exportBackupText() -> String {
        (try? String(contentsOf: walletFile, encoding: .utf8)) ?? ""
    }

    private func requirePass() throws -> String {
        guard let p = sessionPassphrase else {
            throw NSError(domain: "Rosaria", code: 401, userInfo: [NSLocalizedDescriptionKey: "Wallet is locked"])
        }
        return p
    }
}
