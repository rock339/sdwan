import SwiftUI

struct ConnectionView: View {
    @EnvironmentObject private var model: AppModel

    private var stateColor: Color {
        switch model.phase {
        case .connected: return DsColor.success
        case .failed: return DsColor.danger
        default: return model.status.state == "connected" ? DsColor.success : DsColor.textMuted
        }
    }

    private var running: Bool {
        model.phase == .connected || model.status.isConnected
    }

    private var addrs: [String] {
        let fromStatus = model.status.selfAddrs
        return fromStatus.isEmpty ? (model.netConfig?.selfAddrs ?? []) : fromStatus
    }

    var body: some View {
        ScrollView {
            VStack(spacing: DsSpace.s4) {
                DsCard(title: "连接状态") {
                    HStack(spacing: DsSpace.s2) {
                        StatusDot(color: stateColor)
                        Text(model.phase.displayText)
                            .font(DsFont.title)
                            .foregroundColor(DsColor.textPrimary)
                    }
                    Text("隧道、Noise 握手与选路由 Go 引擎完成，iOS 只负责系统集成。")
                        .font(DsFont.caption)
                        .foregroundColor(DsColor.textSecondary)
                    if let error = model.status.error {
                        ErrorBanner(message: error)
                    }
                }

                DsCard(title: "本机虚拟地址") {
                    if addrs.isEmpty {
                        Text("尚未分配")
                            .font(DsFont.body)
                            .foregroundColor(DsColor.textMuted)
                    } else {
                        ForEach(addrs, id: \.self) { addr in
                            Text(addr)
                                .font(DsFont.mono)
                                .foregroundColor(DsColor.textPrimary)
                        }
                    }
                }

                DsCard(title: "运行指标") {
                    metricRow("节点数", String(model.status.peers))
                    metricRow("生效路径", String(model.status.activePaths))
                    metricRow("网络版本", String(model.status.netmapVersion))
                    metricRow("路由条数", String(model.netConfig?.routes.count ?? 0))
                }

                if let error = model.error {
                    ErrorBanner(message: error)
                }

                HStack(spacing: DsSpace.s3) {
                    if running {
                        Button {
                            model.disconnect()
                        } label: {
                            Text("断开")
                        }
                        .buttonStyle(DsButtonStyle(enabled: true))
                    } else {
                        Button {
                            model.connect()
                        } label: {
                            Text(model.phase == .connecting ? "连接中…" : "连接")
                        }
                        .buttonStyle(DsButtonStyle(enabled: model.canConnect))
                        .disabled(!model.canConnect)
                    }

                    Button {
                        model.refresh()
                    } label: {
                        Text("刷新配置")
                    }
                    .buttonStyle(DsButtonStyle(filled: false, enabled: !model.busy))
                    .disabled(model.busy)
                }

                Button {
                    model.logout()
                } label: {
                    Text("退出登录")
                        .font(DsFont.caption)
                        .foregroundColor(DsColor.textMuted)
                }
                .buttonStyle(.plain)
                .padding(.top, DsSpace.s2)
            }
            .padding(DsSpace.s4)
        }
        .background(DsColor.bgBase)
    }

    private func metricRow(_ label: String, _ value: String) -> some View {
        HStack {
            Text(label)
                .font(DsFont.body)
                .foregroundColor(DsColor.textSecondary)
            Spacer()
            Text(value)
                .font(DsFont.mono)
                .foregroundColor(DsColor.textPrimary)
        }
        .padding(.vertical, DsSpace.s1)
    }
}
