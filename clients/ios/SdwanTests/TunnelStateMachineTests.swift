import XCTest
@testable import SdwanApp

/// 隧道状态机单测（纯 Swift，不依赖 NetworkExtension）。
/// 本环境无 Xcode/模拟器，未执行；在 macOS 上运行：
///   xcodebuild test -project SdwanApp.xcodeproj -scheme SdwanApp -destination 'platform=iOS Simulator,name=iPhone 15'
final class TunnelStateMachineTests: XCTestCase {

    private func config(version: UInt64 = 1) -> NetConfig {
        NetConfig(
            version: version,
            selfAddrs: ["10.0.0.2/32"],
            routes: ["10.0.0.3/32"],
            dnsServers: ["10.0.0.1"],
            peers: [PeerInfo(key: "YWJjZGVmZ2hpams=", addrs: ["10.0.0.3/32"], online: true, endpoints: 2)]
        )
    }

    func testInitialStateCannotConnect() {
        let machine = TunnelStateMachine()
        XCTAssertEqual(machine.phase, .idle)
        XCTAssertFalse(machine.canConnect)
    }

    func testLoginSuccessStoresConfig() {
        var machine = TunnelStateMachine()
        XCTAssertTrue(machine.beginLogin())
        XCTAssertEqual(machine.phase, .preparing)

        machine.loginSucceeded(config())
        XCTAssertEqual(machine.phase, .idle)
        XCTAssertEqual(machine.config?.version, 1)
        XCTAssertTrue(machine.canConnect)
    }

    func testLoginFailureKeepsIdleConfig() {
        var machine = TunnelStateMachine()
        _ = machine.beginLogin()
        machine.loginFailed("timeout")

        XCTAssertEqual(machine.phase, .failed("timeout"))
        XCTAssertNil(machine.config)
        XCTAssertFalse(machine.canConnect)
    }

    func testConnectLifecycle() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())

        XCTAssertTrue(machine.beginConnect())
        XCTAssertEqual(machine.phase, .connecting)

        machine.tunnelStarted()
        XCTAssertEqual(machine.phase, .connected)

        machine.beginDisconnect()
        XCTAssertEqual(machine.phase, .disconnecting)

        machine.tunnelStopped()
        XCTAssertEqual(machine.phase, .idle)
        XCTAssertNotNil(machine.config, "断开后应保留配置以便重连")
    }

    func testDuplicateConnectIsRejected() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())
        XCTAssertTrue(machine.beginConnect())
        XCTAssertFalse(machine.beginConnect())
        XCTAssertEqual(machine.phase, .connecting)
    }

    func testRevokeReturnsIdleAndKeepsConfig() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())
        _ = machine.beginConnect()
        machine.tunnelStarted()

        machine.revoke()
        XCTAssertEqual(machine.phase, .idle)
        XCTAssertNotNil(machine.config)
    }

    func testFailureDuringConnectAllowsRetry() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())
        _ = machine.beginConnect()
        machine.fail("extension crashed")

        XCTAssertEqual(machine.phase, .failed("extension crashed"))
        XCTAssertTrue(machine.canConnect)

        XCTAssertTrue(machine.beginConnect())
        machine.tunnelStarted()
        XCTAssertEqual(machine.phase, .connected)
    }

    func testBusyStatesRejectLogin() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())
        _ = machine.beginConnect()

        XCTAssertFalse(machine.beginLogin())
        XCTAssertEqual(machine.phase, .connecting)
    }

    func testResetClearsConfig() {
        var machine = TunnelStateMachine()
        machine.loginSucceeded(config())
        machine.reset()

        XCTAssertEqual(machine.phase, .idle)
        XCTAssertNil(machine.config)
    }
}
