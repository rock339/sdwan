import XCTest
@testable import SdwanApp

/// 配置编解码与地址工具单测（纯 Swift，未执行，原因同上）。
final class SessionConfigTests: XCTestCase {

    func testNetConfigDecodesGoPayload() throws {
        let json = """
        {"version":7,"selfAddrs":["10.0.0.2/32","fd00::2/128"],
         "routes":["10.0.0.3/32"],"dnsServers":["10.0.0.1"],
         "peers":[{"key":"YWJj","addrs":["10.0.0.3/32"],"online":true,"endpoints":1}]}
        """
        let config = try XCTUnwrap(NetConfig.decode(json))

        XCTAssertEqual(config.version, 7)
        XCTAssertEqual(config.selfAddrs.count, 2)
        XCTAssertEqual(config.peers.first?.shortKey, "YWJj")
        XCTAssertEqual(NetConfig.decode(config.encode()), config)
    }

    func testEngineJSONContainsRequiredFields() throws {
        let payload = TunnelPayload(
            controlUrl: "wss://control.example",
            network: "1",
            machineKey: "bWFjaGluZQ==",
            nodeKey: "bm9kZQ==",
            mtu: 1240,
            tunName: "utun",
            netConfig: NetConfig(version: 1, selfAddrs: [], routes: [], dnsServers: [], peers: [])
        )
        let json = try XCTUnwrap(
            try JSONSerialization.jsonObject(with: Data(payload.engineJSON().utf8)) as? [String: Any]
        )

        XCTAssertEqual(json["controlUrl"] as? String, "wss://control.example")
        XCTAssertEqual(json["network"] as? String, "1")
        XCTAssertEqual(json["mtu"] as? Int, 1240)
        XCTAssertEqual(json["tunName"] as? String, "utun")
        XCTAssertNil(json["tunFd"], "iOS 走 packetFlow，不传 fd")
    }

    func testPayloadRoundTrip() throws {
        let payload = TunnelPayload(
            controlUrl: "ws://10.0.2.2:8443",
            network: "2",
            machineKey: "m",
            nodeKey: "n",
            mtu: 1240,
            tunName: "utun",
            netConfig: NetConfig(version: 3, selfAddrs: ["10.0.0.9/32"], routes: [], dnsServers: [], peers: [])
        )
        let encoded = String(data: try JSONEncoder().encode(payload), encoding: .utf8)
        let decoded = try XCTUnwrap(TunnelPayload.decode(encoded ?? ""))

        XCTAssertEqual(decoded.controlUrl, payload.controlUrl)
        XCTAssertEqual(decoded.netConfig.selfAddrs, payload.netConfig.selfAddrs)
    }

    func testCIDRAndSubnetMask() {
        XCTAssertEqual(splitCIDR("10.0.0.2/32")?.0, "10.0.0.2")
        XCTAssertEqual(splitCIDR("10.0.0.2/32")?.1, 32)
        XCTAssertNil(splitCIDR("10.0.0.2"))
        XCTAssertNil(splitCIDR("10.0.0.2/x"))

        XCTAssertEqual(ipv4SubnetMask(24), "255.255.255.0")
        XCTAssertEqual(ipv4SubnetMask(32), "255.255.255.255")
        XCTAssertEqual(ipv4SubnetMask(0), "0.0.0.0")
        XCTAssertEqual(ipv4SubnetMask(99), "255.255.255.255")
    }

    func testEngineStatusDecoding() {
        let status = EngineStatus.decode(#"{"state":"connected","netmapVersion":9,"peers":2,"activePaths":1,"selfAddrs":["10.0.0.2/32"]}"#)
        XCTAssertTrue(status.isConnected)
        XCTAssertEqual(status.netmapVersion, 9)

        let broken = EngineStatus.decode("not-json")
        XCTAssertEqual(broken, .stopped)
    }
}
