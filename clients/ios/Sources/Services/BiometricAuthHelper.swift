import Foundation
import LocalAuthentication
import Security

/// Keychain + Face ID / Touch ID helper storing the passphrase encrypted by Secure Enclave / Keychain ACL.
final class BiometricAuthHelper {
    private let service = "com.rosariaconnect.wallet.biometric"
    private let account = "wallet_passphrase"
    private let enabledKey = "rosaria_bio_enabled"

    func isAvailable() -> Bool {
        let ctx = LAContext()
        var err: NSError?
        return ctx.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &err)
    }

    func isEnabled() -> Bool {
        UserDefaults.standard.bool(forKey: enabledKey)
    }

    func enable(passphrase: String) throws {
        disable()
        guard let data = passphrase.data(using: .utf8) else { return }
        var accessErr: Unmanaged<CFError>?
        guard let access = SecAccessControlCreateWithFlags(
            nil,
            kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
            .biometryCurrentSet,
            &accessErr
        ) else {
            throw accessErr?.takeRetainedValue() ?? NSError(domain: "RosariaBio", code: 1)
        }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrAccessControl as String: access,
            kSecValueData as String: data
        ]
        let status = SecItemAdd(query as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
        }
        UserDefaults.standard.set(true, forKey: enabledKey)
    }

    func disable() {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        SecItemDelete(query as CFDictionary)
        UserDefaults.standard.set(false, forKey: enabledKey)
    }

    func authenticateAndReadPassphrase(completion: @escaping (Result<String, Error>) -> Void) {
        DispatchQueue.global(qos: .userInitiated).async {
            let ctx = LAContext()
            ctx.localizedReason = "Unlock your RosariaConnect wallet"
            let query: [String: Any] = [
                kSecClass as String: kSecClassGenericPassword,
                kSecAttrService as String: self.service,
                kSecAttrAccount as String: self.account,
                kSecReturnData as String: true,
                kSecUseAuthenticationContext as String: ctx
            ]
            var item: CFTypeRef?
            let status = SecItemCopyMatching(query as CFDictionary, &item)
            DispatchQueue.main.async {
                if status == errSecSuccess, let data = item as? Data, let pass = String(data: data, encoding: .utf8) {
                    completion(.success(pass))
                } else {
                    completion(.failure(NSError(domain: NSOSStatusErrorDomain, code: Int(status), userInfo: [
                        NSLocalizedDescriptionKey: "Biometric authentication failed"
                    ])))
                }
            }
        }
    }
}
