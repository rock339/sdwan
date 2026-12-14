import Foundation
import NetworkExtension
import SdwanMobile

/// NEPacketTunnelProvider：系统侧的 TUN 提供者。
///
/// 流程：
///   1. 从 NETunnelProviderProtocol.providerConfiguration 取 payload（App 在 startVPNTunnel 时写入）；
///   2. 用 netmap 的地址/路由/DNS 构造 NEPacketTunnelNetworkSettings；
///   3. setTunnelNetworkSettings 成功后把 packetFlow 交给 Go 引擎（StartPacketFlow）；
///   4. stopTunnel / sleep 时停止 Go 引擎并解除读阻塞。
///
/// 内存限制：iOS 扩展常驻内存上限约 15MB（部分机型更高），Go 运行时 + 256 包队列
/// 必须控制在该量级；packetFlow 队列已设置上限与丢弃策略。
final class PacketTunnelProvider: NEPacketTunnelProvider {

    private var flowBridge: PacketFlowBridge?
    private let logger = GoLogger()

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        GoBridge.setLogger(logger)

        guard let proto = protocolConfiguration as? NETunnelProviderProtocol,
              let raw = proto.providerConfiguration?[TunnelManagerKeys.payload] as? String,
              let payload = TunnelPayload.decode(raw) else {
            completionHandler(PacketTunnelError.invalidPayload)
            return
        }

        let settings = makeSettings(payload.netConfig)
        setTunnelNetworkSettings(settings) { [weak self] error in
            guard let self else { return }
            if let error {
                completionHandler(error)
                return
            }
            let bridge = PacketFlowBridge(flow: self.packetFlow)
            self.flowBridge = bridge
            do {
                try GoBridge.startPacketFlow(payload.engineJSON(), flow: bridge)
                completionHandler(nil)
            } catch {
                bridge.shutdown()
                self.flowBridge = nil
                completionHandler(error)
            }
        }
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        GoBridge.stop()
        flowBridge?.shutdown()
        flowBridge = nil
        completionHandler()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        completionHandler?(GoBridge.status().jsonData())
    }

    override func sleep(completionHandler: @escaping () -> Void) {
        // 不主动拆隧道：iOS 会在网络变化时调用 wake；这里只确认进入休眠。
        completionHandler()
    }

    override func wake() {
        // 无需重建：引擎的 UDP 探测会自行恢复路径。
    }

    private func makeSettings(_ config: NetConfig) -> NEPacketTunnelNetworkSettings {
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        settings.mtu = NSNumber(value: 1240)

        let v4Addrs = config.selfAddrs.compactMap { splitCIDR($0) }.filter { $0.0.contains(".") }
        if !v4Addrs.isEmpty {
            let ipv4 = NEIPv4Settings(
                addresses: v4Addrs.map { $0.0 },
                subnetMasks: v4Addrs.map { ipv4SubnetMask($0.1) }
            )
            let routes = config.routes.compactMap { splitCIDR($0) }.filter { $0.0.contains(".") }
            ipv4.includedRoutes = routes.map {
                NEIPv4Route(destinationAddress: $0.0, subnetMask: ipv4SubnetMask($0.1))
            }
            settings.ipv4Settings = ipv4
        }

        let v6Addrs = config.selfAddrs.compactMap { splitCIDR($0) }.filter { $0.0.contains(":") }
        if !v6Addrs.isEmpty {
            let ipv6 = NEIPv6Settings(
                addresses: v6Addrs.map { $0.0 },
                networkPrefixLengths: v6Addrs.map { NSNumber(value: $0.1) }
            )
            let routes = config.routes.compactMap { splitCIDR($0) }.filter { $0.0.contains(":") }
            ipv6.includedRoutes = routes.map {
                NEIPv6Route(destinationAddress: $0.0, networkPrefixLength: NSNumber(value: $0.1))
            }
            settings.ipv6Settings = ipv6
        }

        if !config.dnsServers.isEmpty {
            settings.dnsSettings = NEDNSSettings(servers: config.dnsServers)
        }
        return settings
    }

    enum PacketTunnelError: LocalizedError {
        case invalidPayload

        var errorDescription: String? {
            switch self {
            case .invalidPayload: return "providerConfiguration 缺少 payload"
            }
        }
    }
}

/// 与 App 侧 TunnelManager.payloadKey 保持一致。
enum TunnelManagerKeys {
    static let payload = "payload"
}

private extension EngineStatus {
    func jsonData() -> Data {
        (try? JSONEncoder().encode(self)) ?? Data("{}".utf8)
    }
}
