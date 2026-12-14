import Foundation
import SdwanMobile

/// gomobile 生成的 KeyMaterial（见 clients/bridge/keys.go）。
struct GeneratedKeys: Codable {
    let machineKey: String
    let machinePub: String
    let nodeKey: String
    let nodePub: String
}

/// 所有对 Go 框架的调用集中在这里：框架名/符号名变化只影响本文件。
///
/// 生成方式（macOS + Xcode）：
///   ./clients/ios/scripts/build-xcframework.sh
/// 产物：clients/ios/Frameworks/SdwanMobile.xcframework（module 名 SdwanMobile）。
///
/// 若 Xcode 报 "No such module 'SdwanMobile'"：检查 xcframework 内实际的 .framework
/// 目录名（gomobile 可能按 Go 包名生成 Sdwanmobile.framework），把本文件的 import
/// 与工程里的框架引用改成实际名字即可，其它代码无需改动。
enum GoBridge {

    static func generateKeys() throws -> GeneratedKeys {
        let json = try SdwanmobileGenerateKeys()
        guard let data = json.data(using: .utf8),
              let keys = try? JSONDecoder().decode(GeneratedKeys.self, from: data) else {
            throw BridgeError.invalidPayload
        }
        return keys
    }

    static func prepare(_ configJSON: String) throws -> NetConfig {
        let json = try SdwanmobilePrepare(configJSON)
        guard let config = NetConfig.decode(json) else {
            throw BridgeError.invalidPayload
        }
        return config
    }

    static func startPacketFlow(_ configJSON: String, flow: SdwanmobilePacketFlow) throws {
        try SdwanmobileStartPacketFlow(configJSON, flow)
    }

    static func stop() {
        try? SdwanmobileStop()
    }

    static func status() -> EngineStatus {
        EngineStatus.decode(SdwanmobileStatus())
    }

    static func setLogger(_ logger: SdwanmobileLogger?) {
        SdwanmobileSetLogger(logger)
    }

    static func setStatusListener(_ listener: SdwanmobileStatusListener?) {
        SdwanmobileSetStatusListener(listener)
    }

    enum BridgeError: LocalizedError {
        case invalidPayload

        var errorDescription: String? {
            switch self {
            case .invalidPayload: return "桥接层返回的 JSON 无法解析"
            }
        }
    }
}

/// 把 Go 日志转 os_log。
final class GoLogger: NSObject, SdwanmobileLogger {
    func log(_ msg: String?) {
        NSLog("[sdwan-go] %@", msg ?? "")
    }
}

/// 把 Go 状态 JSON 转给 AppModel（主线程刷新 UI）。
final class GoStatusListener: NSObject, SdwanmobileStatusListener {
    private let handler: (EngineStatus) -> Void

    init(handler: @escaping (EngineStatus) -> Void) {
        self.handler = handler
    }

    func onStatus(_ json: String?) {
        let status = EngineStatus.decode(json ?? "{}")
        DispatchQueue.main.async { [handler] in
            handler(status)
        }
    }
}
