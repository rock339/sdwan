import SwiftUI

@main
@MainActor
struct SdwanAppMain: App {
    @StateObject private var model = AppModel()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(model)
                .preferredColorScheme(nil)
        }
    }
}

struct RootView: View {
    @EnvironmentObject private var model: AppModel
    @State private var tab = 0

    var body: some View {
        ZStack {
            DsColor.bgBase.ignoresSafeArea()
            if model.netConfig == nil && !model.busy {
                LoginView()
            } else {
                VStack(spacing: 0) {
                    TopBar(subtitle: model.server)
                    TabSwitcher(selected: $tab)
                    if tab == 0 {
                        ConnectionView()
                    } else {
                        NodeListView()
                    }
                }
            }
        }
    }
}

struct TopBar: View {
    var subtitle: String

    var body: some View {
        VStack(alignment: .leading, spacing: DsSpace.s1) {
            Text("SD-WAN")
                .font(DsFont.title)
                .foregroundColor(DsColor.textPrimary)
            Text(subtitle)
                .font(DsFont.caption)
                .foregroundColor(DsColor.textMuted)
                .lineLimit(1)
                .truncationMode(.middle)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, DsSpace.s4)
        .padding(.vertical, DsSpace.s2)
        .background(DsColor.surface)
    }
}

struct TabSwitcher: View {
    @Binding var selected: Int

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 0) {
                ForEach(Array(["连接", "节点"].enumerated()), id: \.offset) { index, label in
                    Button {
                        selected = index
                    } label: {
                        VStack(spacing: DsSpace.s1) {
                            Text(label)
                                .font(DsFont.body)
                                .foregroundColor(selected == index ? DsColor.accent : DsColor.textSecondary)
                            Rectangle()
                                .fill(selected == index ? DsColor.accent : Color.clear)
                                .frame(width: DsSpace.s6, height: 2)
                                .clipShape(RoundedRectangle(cornerRadius: DsRadius.r1))
                        }
                        .frame(maxWidth: .infinity)
                        .frame(height: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, DsSpace.s4)
            .background(DsColor.surface)
            Divider().overlay(DsColor.border)
        }
    }
}
