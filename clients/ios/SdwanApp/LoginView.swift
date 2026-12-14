import SwiftUI

struct LoginView: View {
    @EnvironmentObject private var model: AppModel

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: DsSpace.s6) {
                VStack(alignment: .leading, spacing: DsSpace.s2) {
                    Text("连接到控制面")
                        .font(DsFont.display)
                        .foregroundColor(DsColor.textPrimary)
                    Text("密钥保存在 Keychain，登录只拉取网络视图，不创建 VPN。")
                        .font(DsFont.body)
                        .foregroundColor(DsColor.textSecondary)
                }

                DsCard(title: "控制面地址") {
                    TextField("wss://control.example", text: Binding(
                        get: { model.server },
                        set: { model.onServerChange($0) }
                    ))
                    .font(DsFont.mono)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .padding(DsSpace.s3)
                    .background(DsColor.surfaceSubtle)
                    .clipShape(RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous)
                            .stroke(DsColor.borderStrong, lineWidth: 1)
                    )

                    Text("网络名或数字 ID")
                        .font(DsFont.caption)
                        .foregroundColor(DsColor.textSecondary)
                    TextField("1", text: Binding(
                        get: { model.network },
                        set: { model.onNetworkChange($0) }
                    ))
                    .font(DsFont.mono)
                    .keyboardType(.numbersAndPunctuation)
                    .padding(DsSpace.s3)
                    .background(DsColor.surfaceSubtle)
                    .clipShape(RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous)
                            .stroke(DsColor.borderStrong, lineWidth: 1)
                    )
                }

                if let error = model.error {
                    ErrorBanner(message: error)
                }

                Button {
                    model.login()
                } label: {
                    Text(model.busy ? "正在获取配置…" : "登录")
                }
                .buttonStyle(DsButtonStyle(enabled: !model.busy))
                .disabled(model.busy)

                if model.busy {
                    HStack {
                        Spacer()
                        ProgressView().tint(DsColor.accent)
                        Spacer()
                    }
                }

                Text("连接时系统会弹出 VPN 授权；仅转发 SD-WAN 虚拟网段与子网路由。")
                    .font(DsFont.caption)
                    .foregroundColor(DsColor.textMuted)
            }
            .padding(DsSpace.s4)
        }
        .background(DsColor.bgBase)
    }
}
