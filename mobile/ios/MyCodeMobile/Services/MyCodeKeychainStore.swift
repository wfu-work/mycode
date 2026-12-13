import Foundation
import Security
import UIKit

/// Credentials stored securely in the iOS Keychain after pairing with `mycode serve`.
public struct PairedHostCredentials: Codable, Equatable, Sendable {
    public var baseURL: String
    public var token: String
    public var deviceID: String
    public var hostName: String

    public init(baseURL: String, token: String, deviceID: String, hostName: String) {
        self.baseURL = baseURL
        self.token = token
        self.deviceID = deviceID
        self.hostName = hostName
    }
}

/// Thin Keychain wrapper so paired device bearer tokens are never stored in plaintext UserDefaults.
public enum MyCodeKeychainStore {
    private static let service = "com.xiaoxi.mycode.host"
    private static let account = "primary-host"

    static func pairingID(stored: String?, vendor: String?) -> String {
        if let stored, !stored.isEmpty { return stored }
        if let vendor, !vendor.isEmpty { return vendor }
        return UUID().uuidString
    }

    @MainActor
    static func clientID() -> String {
        // Keep the identity separate so disconnecting only clears host credentials.
        let key = "pairing-client-id"
        let stored = read(account: key).flatMap { String(data: $0, encoding: .utf8) }
        let id = pairingID(stored: stored, vendor: UIDevice.current.identifierForVendor?.uuidString)
        if stored == nil {
            // An unavailable Keychain must never overwrite an existing identity.
            SecItemAdd([
                kSecClass as String: kSecClassGenericPassword,
                kSecAttrService as String: service,
                kSecAttrAccount as String: key,
                kSecValueData as String: Data(id.utf8),
                kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            ] as CFDictionary, nil)
        }
        return id
    }

    private static func read(account: String) -> Data? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess, let data = result as? Data else {
            return nil
        }
        return data
    }

    public static func load() -> PairedHostCredentials? {
        guard let data = read(account: account) else { return nil }
        return try? JSONDecoder().decode(PairedHostCredentials.self, from: data)
    }

    public static func save(_ creds: PairedHostCredentials) {
        guard let data = try? JSONEncoder().encode(creds) else { return }
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        let attrs: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        let status = SecItemUpdate(query as CFDictionary, attrs as CFDictionary)
        if status == errSecItemNotFound {
            var addQuery = query
            addQuery[kSecValueData as String] = data
            addQuery[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
            SecItemAdd(addQuery as CFDictionary, nil)
        }
    }

    public static func clear() {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        SecItemDelete(query as CFDictionary)
    }
}
