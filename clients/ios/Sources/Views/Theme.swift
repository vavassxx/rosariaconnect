import SwiftUI
import UIKit

/// Minimalist Apple-native dark design tokens and RSRIA formatting helpers.
enum Theme {
    static let bg = Color(red: 10/255, green: 15/255, blue: 26/255)
    static let surface = Color(red: 17/255, green: 24/255, blue: 39/255)
    static let surfaceAlt = Color(red: 22/255, green: 32/255, blue: 51/255)
    static let border = Color(red: 31/255, green: 41/255, blue: 55/255)
    static let accent = Color(red: 56/255, green: 189/255, blue: 248/255)
    static let textPrimary = Color(red: 248/255, green: 250/255, blue: 252/255)
    static let textSecondary = Color(red: 148/255, green: 163/255, blue: 184/255)
    static let success = Color(red: 52/255, green: 211/255, blue: 153/255)
    static let warning = Color(red: 251/255, green: 191/255, blue: 36/255)
    static let danger = Color(red: 248/255, green: 113/255, blue: 113/255)

    private static let baseUnit = Decimal(string: "1000000000000")!

    static func formatRsria(_ baseUnits: Int64) -> String {
        let dec = Decimal(baseUnits) / baseUnit
        let ns = NSDecimalNumber(decimal: dec)
        let fmt = NumberFormatter()
        fmt.numberStyle = .decimal
        fmt.minimumFractionDigits = 0
        fmt.maximumFractionDigits = 12
        fmt.usesGroupingSeparator = false
        return "\(fmt.string(from: ns) ?? "0") RSRIA"
    }

    static func parseDecimalUnits(_ input: String, decimals: Int) throws -> Int64 {
        let clean = input.trimmingCharacters(in: .whitespacesAndNewlines).replacingOccurrences(of: ",", with: ".")
        guard !clean.isEmpty, let dec = Decimal(string: clean), !dec.isNaN, dec > 0 else {
            throw NSError(domain: "Rosaria", code: 1, userInfo: [NSLocalizedDescriptionKey: "Invalid amount"])
        }
        let d = max(0, min(12, decimals))
        let scaled = dec * pow(Decimal(10), d)
        var rounded = Decimal()
        var scaledCopy = scaled
        NSDecimalRound(&rounded, &scaledCopy, 0, .plain)
        guard rounded == scaled else {
            throw NSError(domain: "Rosaria", code: 2, userInfo: [NSLocalizedDescriptionKey: "Too many decimal places (max \(d))"])
        }
        guard rounded >= 1, rounded <= Decimal(Int64.max) else {
            throw NSError(domain: "Rosaria", code: 3, userInfo: [NSLocalizedDescriptionKey: "Amount out of int64 range"])
        }
        return NSDecimalNumber(decimal: rounded).int64Value
    }

    static func parseRsria(_ input: String) throws -> Int64 {
        try parseDecimalUnits(input, decimals: 12)
    }

    static func copy(_ text: String) {
        UIPasteboard.general.string = text
    }
}

struct GlassCard<Content: View>: View {
    var alt: Bool = false
    @ViewBuilder let content: () -> Content

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            content()
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(alt ? Theme.surfaceAlt : Theme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .stroke(Theme.border, lineWidth: 1)
        )
    }
}
