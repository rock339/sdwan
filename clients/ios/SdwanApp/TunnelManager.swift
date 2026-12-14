import Foundation
import NetworkExtension

/// NETunnelProviderManager 的封装：负责安装/加载配置、启动与停止扩展。
///
/// 注意：
/// - providerBundleIdentifier 必须与扩展 target 的 Bundle ID 一致；
/// - 私钥通过 providerConfiguration 传给扩展（WireGuard 官方 App 同样做法），
///   App 侧只在 Keychain 持久化；
/// - 系统会在设置中保留 VPN 配置，因此 load 时若已存在则复用。
final class TunnelManager {

    static let providerBundleIdentifier = "com.sdwan.client.PacketTunnel"
    static let payloadKey = "payload"

    private(set) var manager: NETunnelProviderManager?
    private var observer: NSObjectProtocol?

    var onPhaseChange: ((TunnelPhase) -> Void)?

    func loadOrCreate() async throws -> NETunnelProviderManager {
        let managers = try await NETunnelProviderManager.loadAllFromPreferences()
        if let existing = managers.first(where: { $0.protocolConfiguration is NETunnelProviderProtocol }) {
            manager = existing
            return existing
        }

        let manager = NETunnelProviderManager()
        let proto = NETunnelProviderProtocol()
        proto.providerBundleIdentifier = Self.providerBundleIdentifier
        proto.serverAddress = "SD-WAN"
        manager.protocolConfiguration = proto
        manager.localizedDescription = "SD-WAN"
        manager.isEnabled = true
        try await manager.saveToPreferences()
        try await manager.loadFromPreferences()
        self.manager = manager
        observe(manager)
        return manager
    }

    func start(payload: TunnelPayload) async throws {
        let manager = try await loadOrCreate()
        guard let proto = manager.protocolConfiguration as? NETunnelProviderProtocol else {
            throw TunnelError.invalidProtocol
        }
        guard let data = try? JSONEncoder().encode(payload),
              let json = String(data: data, encoding: .utf8) else {
            throw TunnelError.invalidPayload
        }
        proto.providerConfiguration = [Self.payloadKey: json]
        manager.protocolConfiguration = proto
        try await manager.saveToPreferences()
        try await manager.loadFromPreferences()

        try manager.session.startVPNTunnel()
        onPhaseChange?(.connecting)
        observe(manager)
    }

    func stop() {
        manager?.session.stopTunnel()
        onPhaseChange?(.disconnecting)
    }

    private func observe(_ manager: NETunnelProviderManager) {
        if let observer {
            NotificationCenter.default.removeObserver(observer)
        }
        observer = NotificationCenter.default.addObserver(
            forName: .NEVPNStatusDidChange,
            object: manager.session,
            queue: .main
        ) { [weak self] _ in
            guard let self else { return }
            switch manager.session.status {
            case .connected:
                self.onPhaseChange?(.connected)
            case .disconnected, .invalid:
                self.onPhaseChange?(.idle)
            case .disconnecting:
                self.onPhaseChange?(.disconnecting)
            case .connecting, .reasserting:
                self.onPhaseChange?(.connecting)
            @unknown default:
                break
            }
        }
    }

    enum TunnelError: LocalizedError {
        case invalidProtocol
        case invalidPayload

        var errorDescription: String? {
            switch self {
            case .invalidProtocol: return "VPN 配置缺少 NETunnelProviderProtocol"
            case .invalidPayload: return "隧道参数序列化失败"
            }
        }
    }
}
