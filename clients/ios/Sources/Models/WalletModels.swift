import Foundation

struct WalletSummary {
    let address: String
    let messengerPub: String
    let networkId: Int64
    let balance: Int64
    let utxoCount: Int
}

struct ChatMessage: Identifiable {
    let id: String
    let senderPub: String
    let text: String
    let receivedAt: Int64
}

struct AppNotification: Identifiable {
    let id = UUID()
    let title: String
    let body: String
    let time: String
    var unread: Bool = true
}

struct TrackedToken: Identifiable {
    var id: String { assetId }
    let assetId: String
    let name: String
    let symbol: String
    let decimals: Int
    let balance: Int64
    let formattedBalance: String
    let supply: Int64
    let maxSupply: Int64
    let authActive: Bool
}

struct RosariaLink: Identifiable {
    let id = UUID()
    let action: String
    let name: String
    let rpc: String
    let token: String
    let relay: String
    let callback: String
    let scope: String
    let to: String
    let amount: String
    let assetId: String
    let assetName: String
    let assetSymbol: String
    let assetDecimals: Int
    let initialSupply: Int64
    let maxSupply: Int64
    let assetNonce: Int64
    let fee: Int64
    let memo: String
    let text: String
    let challenge: String
}
