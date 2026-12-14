import SwiftUI
import UIKit

/// 设计令牌：与《前端 UI 与交互开发规范》的 --ds-* 对齐，禁止组件内写死色值。
enum DsColor {
    static let bgBase = dynamic(light: 0xF6F7F9, dark: 0x121418)
    static let surface = dynamic(light: 0xFFFFFF, dark: 0x1B1E24)
    static let surfaceSubtle = dynamic(light: 0xF9FAFB, dark: 0x252931)
    static let textPrimary = dynamic(light: 0x171A1F, dark: 0xE6E8EC)
    static let textSecondary = dynamic(light: 0x5F6672, dark: 0xAEB4BE)
    static let textMuted = dynamic(light: 0x8A919D, dark: 0x8A919D)
    static let border = dynamic(light: 0xE3E6EA, dark: 0x2B3038)
    static let borderStrong = dynamic(light: 0xD4D8DE, dark: 0x363C46)
    static let accent = dynamic(light: 0x1688F8, dark: 0x3A9AFF)
    static let accentSoft = dynamic(light: 0xEAF4FF, dark: 0x142A41)
    static let success = dynamic(light: 0x1F8A5B, dark: 0x1F8A5B)
    static let danger = dynamic(light: 0xC0392B, dark: 0xC0392B)

    private static func dynamic(light: UInt32, dark: UInt32) -> Color {
        Color(UIColor { traits in
            traits.userInterfaceStyle == .dark ? UIColor(hex: dark) : UIColor(hex: light)
        })
    }
}

enum DsSpace {
    static let s1: CGFloat = 4
    static let s2: CGFloat = 8
    static let s3: CGFloat = 12
    static let s4: CGFloat = 16
    static let s6: CGFloat = 24
    static let s8: CGFloat = 32
    static let s10: CGFloat = 40
    static let s12: CGFloat = 48
}

enum DsRadius {
    static let r1: CGFloat = 4
    static let r2: CGFloat = 8
    static let r3: CGFloat = 12
    static let r4: CGFloat = 16
}

enum DsFont {
    static let caption = Font.system(size: 12, weight: .regular)
    static let body = Font.system(size: 14, weight: .regular)
    static let subtitle = Font.system(size: 16, weight: .medium)
    static let title = Font.system(size: 20, weight: .semibold)
    static let display = Font.system(size: 32, weight: .semibold)
    static let mono = Font.system(size: 14, weight: .medium, design: .monospaced)
}

extension UIColor {
    convenience init(hex: UInt32) {
        self.init(
            red: CGFloat((hex >> 16) & 0xFF) / 255,
            green: CGFloat((hex >> 8) & 0xFF) / 255,
            blue: CGFloat(hex & 0xFF) / 255,
            alpha: 1
        )
    }
}

/// 卡片：浅色用柔和阴影，深色用 1px 淡边框（规范 1.8）。
struct DsCard<Content: View>: View {
    var title: String? = nil
    @ViewBuilder var content: Content

    @Environment(\.colorScheme) private var scheme

    var body: some View {
        VStack(alignment: .leading, spacing: DsSpace.s2) {
            if let title {
                Text(title)
                    .font(DsFont.caption)
                    .foregroundColor(DsColor.textSecondary)
            }
            content
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(DsSpace.s4)
        .background(DsColor.surface)
        .clipShape(RoundedRectangle(cornerRadius: DsRadius.r3, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: DsRadius.r3, style: .continuous)
                .stroke(scheme == .dark ? DsColor.border : Color.clear, lineWidth: 1)
        )
        .shadow(color: scheme == .dark ? .clear : Color.black.opacity(0.06), radius: 8, x: 0, y: 2)
    }
}

struct DsButtonStyle: ButtonStyle {
    var filled: Bool = true
    var enabled: Bool = true

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(DsFont.body)
            .frame(maxWidth: .infinity)
            .frame(height: 44)
            .foregroundColor(filled ? Color.white : DsColor.textPrimary)
            .background(filled ? DsColor.accent.opacity(enabled ? 1 : 0.4) : Color.clear)
            .overlay(
                RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous)
                    .stroke(filled ? Color.clear : DsColor.borderStrong, lineWidth: 1)
            )
            .clipShape(RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous))
            .opacity(configuration.isPressed ? 0.85 : 1)
    }
}

struct StatusDot: View {
    var color: Color
    var body: some View {
        Circle().fill(color).frame(width: 8, height: 8)
    }
}

struct ErrorBanner: View {
    var message: String
    var body: some View {
        HStack(spacing: DsSpace.s2) {
            StatusDot(color: DsColor.danger)
            Text(message)
                .font(DsFont.caption)
                .foregroundColor(DsColor.danger)
            Spacer(minLength: 0)
        }
        .padding(DsSpace.s3)
        .background(DsColor.danger.opacity(0.08))
        .clipShape(RoundedRectangle(cornerRadius: DsRadius.r2, style: .continuous))
    }
}
