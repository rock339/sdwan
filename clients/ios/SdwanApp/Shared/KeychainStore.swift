import Foundation
import Security

/// App 进程内的 Keychain 封装：机器私钥(Ed25519) 与节点私钥(X25519)。
///
/// 安全约定：
/// - kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly：设备重启后首次解锁才可读，且不随备份迁移；
/// - 扩展不直接读 Keychain，私钥在 startVPNTunnel 时通过 providerConfiguration 传入（见 TunnelManager）；
/// - 若后续需要扩展独立读密钥，把两个 target 的 keychain-access-groups 配成同一组并在此设置 accessGroup。
enum KeychainStore {
    private static let service = "com.sdwan.client.keys"

    enum Account {
        static let machineKey = "machine_key"
        static let nodeKey = "node_key"
    }

    static func save(_ value: String, account: String) -> Bool {
        guard let data = value.data(using: .utf8) else { return false }
        delete(account: account)

        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
            kSecValueData as String: data,
        ]
        return SecItemAdd(query as CFDictionary, nil) == errSecSuccess
    }

    static func load(account: String) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var item: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess,
              let data = item as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    static func delete(account: String) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        SecItemDelete(query as CFDictionary)
    }

    static func deleteAll() {
        delete(account: Account.machineKey)
        delete(account: Account.nodeKey)
    }
}
