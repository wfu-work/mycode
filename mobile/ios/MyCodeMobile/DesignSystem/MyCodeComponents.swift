import ImageIO
import SwiftUI

/// Spring-animated sliding segmented control matching desktop `components.Segmented`.
public struct MyCodeSegmented<Option: Hashable & Identifiable>: View {
    public let options: [Option]
    @Binding public var selection: Option
    public let label: (Option) -> String
    @Namespace private var thumbNamespace
    @Environment(\.mycodePalette) private var pal

    public init(
        options: [Option],
        selection: Binding<Option>,
        label: @escaping (Option) -> String
    ) {
        self.options = options
        self._selection = selection
        self.label = label
    }

    public var body: some View {
        HStack(spacing: 2) {
            ForEach(options) { option in
                let isSelected = option == selection
                Button {
                    MyCodeHaptics.selection()
                    withAnimation(MyCodeMotion.spring) {
                        selection = option
                    }
                } label: {
                    Text(label(option))
                        .font(.system(size: 13, weight: isSelected ? .semibold : .medium))
                        .foregroundStyle(isSelected ? pal.text : pal.textSecondary)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity)
                        .frame(minHeight: 40)
                        .contentShape(Rectangle())
                        .background {
                            if isSelected {
                                RoundedRectangle(cornerRadius: 9, style: .continuous)
                                    .fill(pal.surface)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 9, style: .continuous)
                                            .strokeBorder(pal.borderSubtle, lineWidth: 0.5)
                                    )
                                    .shadow(color: .black.opacity(pal.isDark ? 0.35 : 0.08), radius: 2.5, y: 1)
                                    .matchedGeometryEffect(id: "seg-thumb", in: thumbNamespace)
                            }
                        }
                }
                .buttonStyle(.plain)
                .contentShape(Rectangle())
            }
        }
        .padding(3)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(pal.surfaceMuted)
        )
    }
}

/// Morphing semantic status pill matching `components.StatusPill` (`StatusMorphTransition`).
public struct MyCodeStatusPill: View {
    public let status: ThreadStatus
    public var prNumber: String? = nil

    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(status: ThreadStatus, prNumber: String? = nil) {
        self.status = status
        self.prNumber = prNumber
    }

    public var body: some View {
        HStack(spacing: 4.5) {
            switch status {
            case .waiting:
                Image(systemName: "hand.raised")
                    .font(.system(size: 10.5, weight: .semibold))
                Text(l10n.t("status.waiting"))
            case .running:
                MyCodeSpinner(size: 10, lineWidth: 1.5)
                Text(l10n.t("status.running"))
                    .mycodeLivePulse()
            case .ready:
                Image(systemName: "checkmark")
                    .font(.system(size: 10.5, weight: .bold))
                Text(prNumber.map { l10n.tf("status.pr", ["number": $0]) } ?? l10n.t("status.ready"))
            }
        }
        .font(.system(size: 11, weight: .semibold))
        .foregroundStyle(foregroundColor)
        .padding(.horizontal, 8.5)
        .padding(.vertical, 4)
        .background(Capsule().fill(backgroundColor))
        .animation(MyCodeMotion.spring, value: status)
        .animation(MyCodeMotion.spring, value: prNumber)
    }

    private var foregroundColor: Color {
        switch status {
        case .waiting: pal.warning
        case .running: pal.textSecondary
        case .ready: pal.success
        }
    }

    private var backgroundColor: Color {
        switch status {
        case .waiting: pal.warningBg
        case .running: pal.surfaceMuted
        case .ready: pal.successBg
        }
    }
}

/// Proportional 5-square green/red diff meter used on Diff summary cards & Diff toolbar.
public struct MyCodeDiffSquares: View {
    public let added: Int
    public let deleted: Int
    @Environment(\.mycodePalette) private var pal

    public init(added: Int, deleted: Int) {
        self.added = added
        self.deleted = deleted
    }

    public var body: some View {
        let total = max(added + deleted, 1)
        let greens = max(added > 0 ? 1 : 0, Int(round(Double(added) / Double(total) * 5.0)))
        let reds = min(5 - greens, deleted > 0 ? max(1, Int(round(Double(deleted) / Double(total) * 5.0))) : 0)
        let neutrals = max(0, 5 - greens - reds)

        HStack(spacing: 2) {
            ForEach(0..<greens, id: \.self) { _ in
                RoundedRectangle(cornerRadius: 1.5).fill(pal.success).frame(width: 6, height: 6)
            }
            ForEach(0..<reds, id: \.self) { _ in
                RoundedRectangle(cornerRadius: 1.5).fill(pal.danger).frame(width: 6, height: 6)
            }
            ForEach(0..<neutrals, id: \.self) { _ in
                RoundedRectangle(cornerRadius: 1.5).fill(pal.border).frame(width: 6, height: 6)
            }
        }
    }
}

/// Dismissible `@file` / screenshot chip matching desktop `components.RemovableChip` (`ChipTransition`).
public struct MyCodeRemovableChip: View {
    public let chip: ComposerChip
    public let onRemove: () -> Void
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n
    @State private var thumbnail: UIImage?

    public init(chip: ComposerChip, onRemove: @escaping () -> Void) {
        self.chip = chip
        self.onRemove = onRemove
    }

    public var body: some View {
        HStack(spacing: 6) {
            if let thumbnail {
                Image(uiImage: thumbnail)
                    .resizable()
                    .scaledToFill()
                    .frame(width: 20, height: 20)
                    .clipShape(RoundedRectangle(cornerRadius: 4))
            } else if chip.kind == .image {
                Image(systemName: "photo")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(pal.textSecondary)
            }
            Text(chip.kind == .file && chip.attachmentData == nil ? "@\(chip.label)" : chip.label)
                .font(.system(size: 11, weight: .medium, design: .monospaced))
                .foregroundStyle(pal.textSecondary)
                .lineLimit(1)
            Button(action: onRemove) {
                Image(systemName: "xmark")
                    .font(.system(size: 9.5, weight: .bold))
                    .foregroundStyle(pal.textMuted)
                    .padding(3)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(l10n.tf("detail.removeAttachment", ["name": chip.label]))
        }
        .padding(.leading, 9)
        .padding(.trailing, 6)
        .padding(.vertical, 5)
        .background(
            Capsule()
                .fill(pal.surfaceMuted)
                .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
        )
        .task(id: chip.id) {
            guard chip.kind == .image, let data = chip.attachmentData else { return }
            let image = await Task.detached { () -> CGImage? in
                guard let source = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
                return CGImageSourceCreateThumbnailAtIndex(source, 0, [
                    kCGImageSourceCreateThumbnailFromImageAlways: true,
                    kCGImageSourceCreateThumbnailWithTransform: true,
                    kCGImageSourceThumbnailMaxPixelSize: 80
                ] as CFDictionary)
            }.value
            thumbnail = image.map { UIImage(cgImage: $0) }
        }
        .transition(.scale(scale: 0.92).combined(with: .opacity))
    }
}

/// Calm monochrome pill toggle switch matching `components.Switch`:
/// uses `primaryBg` track + inverted `primaryText` thumb so contrast stays crisp in Dark Mode.
public struct MyCodeSwitch: View {
    @Binding public var isOn: Bool
    @Environment(\.mycodePalette) private var pal

    public init(isOn: Binding<Bool>) {
        self._isOn = isOn
    }

    public var body: some View {
        Button {
            MyCodeHaptics.selection()
            withAnimation(MyCodeMotion.spring) {
                isOn.toggle()
            }
        } label: {
            Capsule()
                .fill(isOn ? pal.primaryBg : pal.borderStrong)
                .frame(width: 46, height: 27)
                .overlay(alignment: isOn ? .trailing : .leading) {
                    Circle()
                        .fill(isOn ? pal.primaryText : pal.surface)
                        .frame(width: 22, height: 22)
                        .shadow(color: .black.opacity(0.22), radius: 2.5, y: 1)
                        .padding(2.5)
                }
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(.isButton)
        .accessibilityValue(isOn ? "开" : "关")
    }
}

/// Calm monochrome primary & secondary buttons with `>=44pt` touch targets.
public struct MyCodePrimaryButton: View {
    public let title: String
    public var systemImage: String? = nil
    public var minHeight: CGFloat = 44
    public let action: () -> Void

    @Environment(\.mycodePalette) private var pal

    public init(_ title: String, systemImage: String? = nil, minHeight: CGFloat = 44, action: @escaping () -> Void) {
        self.title = title
        self.systemImage = systemImage
        self.minHeight = minHeight
        self.action = action
    }

    public var body: some View {
        Button(action: action) {
            HStack(spacing: 6) {
                if let systemImage {
                    Image(systemName: systemImage)
                        .font(.system(size: 13, weight: .bold))
                }
                Text(title)
                    .font(.system(size: 13.5, weight: .semibold))
                    .lineLimit(1)
            }
            .foregroundStyle(pal.primaryText)
            .frame(maxWidth: .infinity)
            .frame(minHeight: minHeight)
            .padding(.horizontal, 12)
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(pal.primaryBg)
            )
            .shadow(color: .black.opacity(pal.isDark ? 0.30 : 0.10), radius: 4, y: 2)
        }
        .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.97, haptic: true))
    }
}

public struct MyCodeSecondaryButton: View {
    public let title: String
    public var minHeight: CGFloat = 44
    public let action: () -> Void

    @Environment(\.mycodePalette) private var pal

    public init(_ title: String, minHeight: CGFloat = 44, action: @escaping () -> Void) {
        self.title = title
        self.minHeight = minHeight
        self.action = action
    }

    public var body: some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(pal.text)
                .lineLimit(1)
                .frame(maxWidth: .infinity)
                .frame(minHeight: minHeight)
                .padding(.horizontal, 12)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(pal.surface)
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(pal.border, lineWidth: 1)
                        )
                )
        }
        .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.97, haptic: true))
    }
}

/// Compact top status strip shown inside Chat/Diff views only when the live
/// SSE stream is reconnecting or the host is offline (auto-hides when live).
public struct MyCodeConnectionBanner: View {
    public let state: HostConnectionState
    public let onAction: () -> Void

    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(state: HostConnectionState, onAction: @escaping () -> Void) {
        self.state = state
        self.onAction = onAction
    }

    public var body: some View {
        if state == .reconnecting || state == .offline {
            let isOffline = state == .offline
            let accent = isOffline ? pal.danger : pal.warning
            let bg = isOffline ? pal.dangerBg : pal.warningBg
            let message = isOffline ? l10n.t("conn.bannerOffline") : l10n.t("conn.bannerReconnecting")
            let actionTitle = isOffline ? l10n.t("conn.retry") : l10n.t("conn.refresh")

            HStack(spacing: 8) {
                Circle()
                    .fill(accent)
                    .frame(width: 6.5, height: 6.5)
                    .modifier(BannerPulse(active: !isOffline))

                Text(message)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(accent)
                    .lineLimit(1)

                Spacer(minLength: 4)

                Button(action: onAction) {
                    Text(actionTitle)
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(accent)
                        .padding(.horizontal, 9)
                        .frame(height: 22)
                        .background(
                            Capsule()
                                .strokeBorder(accent.opacity(0.45), lineWidth: 1)
                        )
                }
                .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.94))
            }
            .padding(.horizontal, 14)
            .frame(height: 32)
            .background(bg)
            .overlay(alignment: .bottom) {
                Rectangle().fill(accent.opacity(0.18)).frame(height: 1)
            }
            .transition(.move(edge: .top).combined(with: .opacity))
        }
    }
}

private struct BannerPulse: ViewModifier {
    let active: Bool
    func body(content: Content) -> some View {
        if active {
            content.mycodeLivePulse()
        } else {
            content
        }
    }
}
