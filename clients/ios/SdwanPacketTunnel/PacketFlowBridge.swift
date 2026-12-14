import Foundation
import NetworkExtension
import SdwanMobile

/// 把 NEPacketTunnelFlow 的异步 readPackets/writePackets 适配成 Go 侧同步的 PacketFlow 协议。
///
/// 线程模型：
/// - Go 在独立 goroutine 调 `readPacket()`，本类用 NSCondition 阻塞等待；
/// - `readPackets` 的回调在 NE 队列上追加队列并唤醒；
/// - 队列上限 256 个包，超过时丢最旧包（移动端优先保证时延，不做无限缓冲）。
final class PacketFlowBridge: NSObject, SdwanmobilePacketFlow {

    private let flow: NEPacketTunnelFlow
    private let condition = NSCondition()
    private var packets: [(Data, NSNumber)] = []
    private var stopped = false
    private let maxQueue = 256
    private let maxReadBatch = 64

    init(flow: NEPacketTunnelFlow) {
        self.flow = flow
        super.init()
        readPackets()
    }

    func readPacket() throws -> Data {
        condition.lock()
        while packets.isEmpty && !stopped {
            condition.wait()
        }
        if stopped && packets.isEmpty {
            condition.unlock()
            throw NSError(domain: "sdwan", code: 1, userInfo: [NSLocalizedDescriptionKey: "tunnel stopped"])
        }
        let (packet, _) = packets.removeFirst()
        condition.unlock()
        return packet
    }

    func writePacket(_ pkt: Data?) throws {
        guard let pkt, !pkt.isEmpty else { return }
        let proto = pkt[0] >> 4 == 6 ? AF_INET6 : AF_INET
        flow.writePackets([pkt], withProtocols: [NSNumber(value: proto)])
    }

    func shutdown() {
        condition.lock()
        stopped = true
        packets.removeAll()
        condition.broadcast()
        condition.unlock()
    }

    private func readPackets() {
        flow.readPackets { [weak self] packets, protocols in
            guard let self else { return }
            self.condition.lock()
            if !self.stopped {
                for (packet, proto) in zip(packets, protocols) {
                    if self.packets.count >= self.maxQueue {
                        self.packets.removeFirst()
                    }
                    self.packets.append((packet, proto))
                }
                self.condition.broadcast()
            }
            let stop = self.stopped
            self.condition.unlock()

            if !stop {
                self.readPackets()
            }
        }
    }
}
