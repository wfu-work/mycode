import SwiftUI

/// MyCode "Worktree Fork" emblem rendered from the verbatim desktop SVG asset
/// (`icons.logo` in `internal/ui/icons.go`).
public struct MyCodeLogoMark: View {
    public var size: CGFloat = 24

    public init(size: CGFloat = 24) {
        self.size = size
    }

    public var body: some View {
        Image("mycode-logo")
            .resizable()
            .renderingMode(.original)
            .scaledToFit()
            .frame(width: size, height: size)
            .accessibilityHidden(true)
    }
}

/// Official desktop vendor brand marks sourced verbatim from `internal/ui/icons.go`
/// (Claude, Codex, Antigravity, OpenCode, Hermes).
public struct ProviderBrandIcon: View {
    public let provider: AgentProvider
    public var size: CGFloat = 16

    @Environment(\.mycodePalette) private var pal

    public init(provider: AgentProvider, size: CGFloat = 16) {
        self.provider = provider
        self.size = size
    }

    public var body: some View {
        Group {
            if let asset = provider.assetName {
                Image(asset)
                    .resizable()
                    .renderingMode(provider.isTemplateIcon ? .template : .original)
                    .scaledToFit()
                    .foregroundStyle(pal.text)
            } else if provider == .kimi {
                KimiBrandMark(color: pal.text)
            } else if provider == .dsh {
                DSHBrandMark(color: pal.text)
            } else if provider == .droid {
                DroidBrandMark(color: pal.text)
            } else {
                Image(systemName: "terminal")
                    .resizable()
                    .scaledToFit()
                    .foregroundStyle(pal.text)
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

/// Rounded square provider avatar with optional live status corner pip.
public struct ProviderAvatarBadge: View {
    public let provider: AgentProvider
    public var status: ThreadStatus? = nil
    public var size: CGFloat = 32

    @Environment(\.mycodePalette) private var pal

    public init(provider: AgentProvider, status: ThreadStatus? = nil, size: CGFloat = 32) {
        self.provider = provider
        self.status = status
        self.size = size
    }

    public var body: some View {
        ZStack(alignment: .bottomTrailing) {
            RoundedRectangle(cornerRadius: 9, style: .continuous)
                .fill(pal.surfaceMuted)
                .overlay(
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .strokeBorder(pal.borderSubtle, lineWidth: 1)
                )
                .overlay {
                    ProviderBrandIcon(provider: provider, size: size * 0.54)
                }
                .frame(width: size, height: size)

            if let status {
                Circle()
                    .fill(pipColor(for: status))
                    .frame(width: 9, height: 9)
                    .overlay(Circle().strokeBorder(pal.surface, lineWidth: 2))
                    .offset(x: 2, y: 2)
                    .modifier(ConditionalPulse(active: status == .running))
            }
        }
    }

    private func pipColor(for status: ThreadStatus) -> Color {
        switch status {
        case .waiting: pal.warning
        case .running: pal.text
        case .ready: pal.success
        }
    }
}

private struct KimiBrandMark: View {
    let color: Color

    var body: some View {
        Canvas { ctx, sz in
            let w = min(sz.width, sz.height)
            let stroke = StrokeStyle(lineWidth: w * 0.13, lineCap: .round, lineJoin: .round)
            var p = Path()
            p.move(to: CGPoint(x: w * 0.25, y: w * 0.18))
            p.addLine(to: CGPoint(x: w * 0.25, y: w * 0.82))
            p.move(to: CGPoint(x: w * 0.72, y: w * 0.20))
            p.addLine(to: CGPoint(x: w * 0.29, y: w * 0.52))
            p.move(to: CGPoint(x: w * 0.36, y: w * 0.47))
            p.addLine(to: CGPoint(x: w * 0.76, y: w * 0.82))
            ctx.stroke(p, with: .color(color), style: stroke)
            let r = w * 0.085
            let dot = Path(ellipseIn: CGRect(x: w * 0.77 - r, y: w * 0.24 - r, width: r * 2, height: r * 2))
            ctx.fill(dot, with: .color(color.opacity(0.45)))
        }
    }
}

private struct DSHBrandMark: View {
    let color: Color

    var body: some View {
        Canvas { ctx, sz in
            let w = min(sz.width, sz.height)
            let stroke = StrokeStyle(lineWidth: w * 0.13, lineCap: .round, lineJoin: .round)
            var d = Path()
            d.move(to: CGPoint(x: w * 0.22, y: w * 0.22))
            d.addLine(to: CGPoint(x: w * 0.50, y: w * 0.22))
            d.addCurve(
                to: CGPoint(x: w * 0.82, y: w * 0.50),
                control1: CGPoint(x: w * 0.76, y: w * 0.22),
                control2: CGPoint(x: w * 0.82, y: w * 0.36)
            )
            d.addCurve(
                to: CGPoint(x: w * 0.50, y: w * 0.78),
                control1: CGPoint(x: w * 0.82, y: w * 0.64),
                control2: CGPoint(x: w * 0.76, y: w * 0.78)
            )
            d.addLine(to: CGPoint(x: w * 0.22, y: w * 0.78))
            d.closeSubpath()
            ctx.stroke(d, with: .color(color), style: stroke)
            let inner = Path(roundedRect: CGRect(x: w * 0.40, y: w * 0.43, width: w * 0.22, height: w * 0.14), cornerRadius: w * 0.07)
            ctx.fill(inner, with: .color(color.opacity(0.42)))
        }
    }
}

private struct DroidBrandMark: View {
    let color: Color

    var body: some View {
        Canvas { ctx, sz in
            let w = min(sz.width, sz.height)
            let stroke = StrokeStyle(lineWidth: w * 0.11, lineCap: .round, lineJoin: .round)
            var stem = Path()
            stem.move(to: CGPoint(x: w * 0.50, y: w * 0.14))
            stem.addLine(to: CGPoint(x: w * 0.50, y: w * 0.28))
            ctx.stroke(stem, with: .color(color), style: stroke)

            let head = Path(roundedRect: CGRect(x: w * 0.16, y: w * 0.28, width: w * 0.68, height: w * 0.54), cornerRadius: w * 0.14)
            ctx.stroke(head, with: .color(color), style: stroke)

            let visor = Path(roundedRect: CGRect(x: w * 0.29, y: w * 0.45, width: w * 0.42, height: w * 0.19), cornerRadius: w * 0.095)
            ctx.fill(visor, with: .color(color.opacity(0.28)))

            let r = w * 0.055
            let leftEye = Path(ellipseIn: CGRect(x: w * 0.40 - r, y: w * 0.545 - r, width: r * 2, height: r * 2))
            let rightEye = Path(ellipseIn: CGRect(x: w * 0.60 - r, y: w * 0.545 - r, width: r * 2, height: r * 2))
            ctx.fill(leftEye, with: .color(color))
            ctx.fill(rightEye, with: .color(color))
        }
    }
}

private struct ConditionalPulse: ViewModifier {
    let active: Bool
    func body(content: Content) -> some View {
        if active {
            content.mycodeLivePulse()
        } else {
            content
        }
    }
}
