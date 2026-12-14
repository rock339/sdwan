import Foundation
import NetworkExtension

/// App 侧唯一的状态持有者：登录、刷新、连接、断开与状态同步。
@MainActor
final class AppModel: ObservableObject {

    @Published private(set) var machine = TunnelStateMachine()
    @Published var server: String
    @Published var network: String
    @Published var status: EngineStatus = .stopped
    @Published var busy = false
    @Published var error: String?
    @Published var logs: [String] = []

    private let tunnel = TunnelManager()
    private let logger = GoLogger()
    private var statusListener: GoStatusListener?
    private var machineKey: String?
    private var nodeKey: String?

    var phase: TunnelPhase { machine.phase }
    var netConfig: NetConfig? { machine.config }
    var canConnect: Bool { !busy && machine.canConnect }

    init() {
        let defaults = AppGroup.defaults
        server = defaults.string(forKey: AppGroup.Key.controlURL) ?? "wss://"
        network = defaults.string(forKey: AppGroup.Key.network) ?? "1"
        if let raw = defaults.string(forKey: AppGroup.Key.netConfig),
           let cached = NetConfig.decode(raw) {
            machine.loginSucceeded(cached)
        }
        machineKey = KeychainStore.load(account: KeychainStore.Account.machineKey)
        nodeKey = KeychainStore.load(account: KeychainStore.Account.nodeKey)

        GoBridge.setLogger(logger)
        statusListener = GoStatusListener { [weak self] status in
            guard let self else { return }
            self.status = status
            if status.isConnected {
                self.machine.tunnelStarted()
            }
        }
        GoBridge.setStatusListener(statusListener)

        tunnel.onPhaseChange = { [weak self] phase in
            guard let self else { return }
            switch phase {
            case .connected:
                self.machine.tunnelStarted()
            case .idle:
                self.machine.tunnelStopped()
            case .disconnecting:
                self.machine.beginDisconnect()
            case .connecting:
                _ = self.machine.beginConnect()
            default:
                break
            }
        }
        status = GoBridge.status()
    }

    func onServerChange(_ value: String) {
        server = value
        error = nil
    }

    func onNetworkChange(_ value: String) {
        network = value
        error = nil
    }

    /// 登录 = 生成/加载密钥 + 向控制面拉取一次 netmap（不启动隧道）。
    func login() {
        let url = server.trimmingCharacters(in: .whitespacesAndNewlines)
        let net = network.trimmingCharacters(in: .whitespacesAndNewlines)
        guard url.hasPrefix("ws://") || url.hasPrefix("wss://") else {
            error = "控制面地址需以 ws:// 或 wss:// 开头"
            return
        }
        guard !net.isEmpty else {
            error = "网络 ID 不能为空"
            return
        }
        guard machine.beginLogin() else { return }
        busy = true
        error = nil

        Task {
            do {
                try ensureKeys()
                guard let machineKey, let nodeKey else { throw LoginError.missingKeys }
                let payload = TunnelPayload(
                    controlUrl: url,
                    network: net,
                    machineKey: machineKey,
                    nodeKey: nodeKey,
                    mtu: 1240,
                    tunName: "utun",
                    netConfig: NetConfig(version: 0, selfAddrs: [], routes: [], dnsServers: [], peers: [])
                )
                let config = try await Task.detached(priority: .userInitiated) {
                    try GoBridge.prepare(payload.prepareJSON())
                }.value

                AppGroup.defaults.set(url, forKey: AppGroup.Key.controlURL)
                AppGroup.defaults.set(net, forKey: AppGroup.Key.network)
                AppGroup.defaults.set(config.encode(), forKey: AppGroup.Key.netConfig)
                machine.loginSucceeded(config)
                server = url
                network = net
            } catch {
                machine.loginFailed(error.localizedDescription)
                self.error = error.localizedDescription
            }
            busy = false
        }
    }

    func refresh() {
        guard !busy, machine.config != nil else { return }
        login()
    }

    func connect() {
        guard machine.beginConnect(), let config = machine.config else { return }
        guard let machineKey, let nodeKey else {
            error = "密钥缺失，请重新登录"
            return
        }
        busy = true
        error = nil
        let payload = TunnelPayload(
            controlUrl: server,
            network: network,
            machineKey: machineKey,
            nodeKey: nodeKey,
            mtu: 1240,
            tunName: "utun",
            netConfig: config
        )
        Task {
            do {
                try await tunnel.start(payload: payload)
            } catch {
                machine.fail(error.localizedDescription)
                self.error = error.localizedDescription
            }
            busy = false
        }
    }

    func disconnect() {
        machine.beginDisconnect()
        tunnel.stop()
        GoBridge.stop()
    }

    func logout() {
        tunnel.stop()
        GoBridge.stop()
        KeychainStore.deleteAll()
        AppGroup.defaults.removeObject(forKey: AppGroup.Key.controlURL)
        AppGroup.defaults.removeObject(forKey: AppGroup.Key.network)
        AppGroup.defaults.removeObject(forKey: AppGroup.Key.netConfig)
        machineKey = nil
        nodeKey = nil
        machine.reset()
        status = .stopped
        server = "wss://"
        network = "1"
        error = nil
    }

    private func ensureKeys() throws {
        if machineKey != nil && nodeKey != nil { return }
        let keys = try GoBridge.generateKeys()
        guard KeychainStore.save(keys.machineKey, account: KeychainStore.Account.machineKey),
              KeychainStore.save(keys.nodeKey, account: KeychainStore.Account.nodeKey) else {
            throw LoginError.keychain
        }
        machineKey = keys.machineKey
        nodeKey = keys.nodeKey
    }

    enum LoginError: LocalizedError {
        case missingKeys
        case keychain

        var errorDescription: String? {
            switch self {
            case .missingKeys: return "机器密钥/节点密钥缺失"
            case .keychain: return "写入 Keychain 失败"
            }
        }
    }
}
