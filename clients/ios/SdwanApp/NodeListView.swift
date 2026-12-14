import SwiftUI

struct NodeListView: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        ScrollView {
            VStack(spacing: DsSpace.s4) {
                DsCard(title: "本机") {
                    let addrs = model.status.selfAddrs.isEmpty
                        ? (model.netConfig?.selfAddrs ?? [])
                        : model.status.selfAddrs
                    Text(addrs.joined(separator: "  "))
                        .font(DsFont.mono)
                        .foregroundColor(DsColor.textPrimary)
                    Text("网络版本 \(model.status.netmapVersion)")
                        .font(DsFont.caption)
                        .foregroundColor(DsColor.textMuted)
                }

                let peers = model.netConfig?.peers ?? []
                if peers.isEmpty {
                    DsCard {
                        Text("暂无其他节点。控制面加入新设备后，刷新配置即可看到。")
                            .font(DsFont.body)
                            .foregroundColor(DsColor.textSecondary)
                    }
                } else {
                    ForEach(peers) { peer in
                        DsCard {
                            HStack(spacing: DsSpace.s2) {
                                StatusDot(color: peer.online ? DsColor.success : DsColor.textMuted)
                                Text(peer.shortKey)
                                    .font(DsFont.mono)
                                    .foregroundColor(DsColor.textPrimary)
                                Spacer()
                                Text(peer.online ? "在线" : "离线")
                                    .font(DsFont.caption)
                                    .foregroundColor(peer.online ? DsColor.success : DsColor.textMuted)
                            }
                            if peer.addrs.isEmpty {
                                Text("无虚拟地址")
                                    .font(DsFont.caption)
                                    .foregroundColor(DsColor.textMuted)
                            } else {
                                ForEach(peer.addrs, id: \.self) { addr in
                                    Text(addr)
                                        .font(DsFont.mono)
                                        .foregroundColor(DsColor.textSecondary)
                                }
                            }
                            Text("候选端点 \(peer.endpoints)")
                                .font(DsFont.caption)
                                .foregroundColor(DsColor.textMuted)
                        }
                    }
                }
            }
            .padding(DsSpace.s4)
        }
        .background(DsColor.bgBase)
    }
}
