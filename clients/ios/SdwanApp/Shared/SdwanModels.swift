import Foundation

/// App Group：App 与 Network Extension 共享非敏感配置（控制面地址、网络、netmap 缓存）。
/// 私钥只在 App 进程的 Keychain 中保存，启动隧道时通过 providerConfiguration 传给扩展。
enum AppGroup {
    static let identifier = "group.com.sdwan.client"
    static let suiteName = identifier

    static var defaults: UserDefaults {
        UserDefaults(suiteName: suiteName) ?? .standard
    }

    enum Key {
        static let controlURL = "control_url"
        static let network = "network"
        static let netConfig = "net_config"
    }
}

/// 隧道阶段：与 Android 的 TunnelState 对齐，仅描述外壳生命周期。
enum TunnelPhase: Equatable {
    case idle
    case preparing
    case connecting
    case connected
    case disconnecting
    case failed(String)

    var isFailed: Bool {
        if case .failed = self { return true }
        return false
    }

    var isBusy: Bool {
        switch self {
        case .preparing, .connecting, .disconnecting: return true
        default: return false
        }
    }

    var displayText: String {
        switch self {
        case .idle: return "未连接"
        case .preparing: return "正在获取配置"
        case .connecting: return "正在建立隧道"
        case .connected: return "已连接"
        case .disconnecting: return "正在断开"
        case .failed: return "连接失败"
        }
    }
}

/// 纯状态机：不依赖 NetworkExtension，可在 XCTest 中直接验证。
struct TunnelStateMachine {
    private(set) var phase: TunnelPhase = .idle
    private(set) var config: NetConfig?

    var canConnect: Bool {
        config != nil && (phase == .idle || phase.isFailed)
    }

    mutating func beginLogin() -> Bool {
        guard !phase.isBusy else { return false }
        phase = .preparing
        return true
    }

    mutating func loginSucceeded(_ config: NetConfig) {
        self.config = config
        phase = .idle
    }

    mutating func loginFailed(_ message: String) {
        phase = .failed(message)
    }

    mutating func beginConnect() -> Bool {
        guard canConnect else { return false }
        phase = .connecting
        return true
    }

    mutating func tunnelStarted() {
        guard case .connecting = phase else { return }
        phase = .connected
    }

    mutating func beginDisconnect() {
        guard phase == .connected || phase == .connecting else { return }
        phase = .disconnecting
    }

    mutating func tunnelStopped() {
        if phase == .disconnecting || phase == .connecting || phase == .connected {
            phase = .idle
        }
    }

    /// 系统撤销/扩展崩溃：回到 idle，保留最近一次 config 以便重连。
    mutating func revoke() {
        phase = .idle
    }

    mutating func fail(_ message: String) {
        phase = .failed(message)
    }

    mutating func reset() {
        phase = .idle
        config = nil
    }
}

struct PeerInfo: Codable, Identifiable, Equatable {
    let key: String
    let addrs: [String]
    let online: Bool
    let endpoints: Int

    var id: String { key }

    var shortKey: String {
        String(key.prefix(12))
    }
}

/// 与 Go 侧 NetInfo 字段一一对应（见 clients/bridge/config.go）。
struct NetConfig: Codable, Equatable {
    let version: UInt64
    let selfAddrs: [String]
    let routes: [String]
    let dnsServers: [String]
    let peers: [PeerInfo]

    static func decode(_ json: String) -> NetConfig? {
        guard let data = json.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(NetConfig.self, from: data)
    }

    func encode() -> String {
        guard let data = try? JSONEncoder().encode(self) else { return "{}" }
        return String(data: data, encoding: .utf8) ?? "{}"
    }
}

/// 启动隧道所需的完整参数；序列化后放进 NETunnelProviderManager.providerConfiguration。
struct TunnelPayload: Codable {
    let controlUrl: String
    let network: String
    let machineKey: String
    let nodeKey: String
    let mtu: Int
    let tunName: String
    let netConfig: NetConfig

    /// 传给 Go 桥接层（StartPacketFlow）的 JSON。
    func engineJSON() -> String {
        let dict: [String: Any] = [
            "controlUrl": controlUrl,
            "network": network,
            "machineKey": machineKey,
            "nodeKey": nodeKey,
            "listen": "0.0.0.0:41641",
            "mtu": mtu,
            "tunName": tunName,
        ]
        return Self.json(dict)
    }

    /// 传给 Go 桥接层获取 netmap 的 JSON。
    func prepareJSON() -> String {
        let dict: [String: Any] = [
            "controlUrl": controlUrl,
            "network": network,
            "machineKey": machineKey,
            "nodeKey": nodeKey,
            "mtu": mtu,
            "tunName": tunName,
        ]
        return Self.json(dict)
    }

    private static func json(_ dict: [String: Any]) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: dict, options: [.sortedKeys]) else {
            return "{}"
        }
        return String(data: data, encoding: .utf8) ?? "{}"
    }

    static func decode(_ raw: String) -> TunnelPayload? {
        guard let data = raw.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(TunnelPayload.self, from: data)
    }
}

/// 桥接层状态 JSON（Go Status）的 Swift 视图。
struct EngineStatus: Codable, Equatable {
    let state: String
    let netmapVersion: UInt64
    let peers: Int
    let activePaths: Int
    let selfAddrs: [String]
    let error: String?

    static let stopped = EngineStatus(state: "stopped", netmapVersion: 0, peers: 0, activePaths: 0, selfAddrs: [], error: nil)

    static func decode(_ json: String) -> EngineStatus {
        guard let data = json.data(using: .utf8),
              let status = try? JSONDecoder().decode(EngineStatus.self, from: data) else {
            return .stopped
        }
        return status
    }

    var isConnected: Bool { state == "connected" }
}

/// "10.0.0.2/32" → ("10.0.0.2", 32)
func splitCIDR(_ cidr: String) -> (String, Int)? {
    guard let idx = cidr.lastIndex(of: "/") else { return nil }
    let addr = String(cidr[cidr.startIndex..<idx])
    let prefix = String(cidr[cidr.index(after: idx)...])
    guard let bits = Int(prefix) else { return nil }
    return (addr, bits)
}

/// 前缀长度 → IPv4 点分掩码（如 24 → 255.255.255.0）。
func ipv4SubnetMask(_ prefix: Int) -> String {
    let clamped = max(0, min(32, prefix))
    let value: UInt32 = clamped == 0 ? 0 : ~UInt32(0) << (32 - clamped)
    var remaining = value
    var parts: [String] = []
    for _ in 0..<4 {
        parts.append(String(remaining >> 24))
        remaining <<= 8
    }
    return parts.joined(separator: ".")
}
