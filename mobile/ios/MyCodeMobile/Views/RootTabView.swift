import SwiftUI

/// Root container hosting MyCode's 3 primary tabs with a floating frosted glass capsule dock,
/// integrated '+' quick-task button, top ToastTransition banner, and native push navigation.
public struct RootTabView: View {
    @Bindable var store: MyCodeStore
    @Namespace private var dockNamespace
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(store: MyCodeStore) {
        self.store = store
    }

    public var body: some View {
        ZStack(alignment: .top) {
            NavigationStack(path: $store.navigationPath) {
                ZStack(alignment: .bottom) {
                    Group {
                        switch store.activeTab {
                        case .inbox:
                            InboxView(store: store)
                        case .projects:
                            ProjectsView(store: store)
                        case .host:
                            HostSettingsView(store: store)
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(pal.stage.ignoresSafeArea())

                    floatingBottomDock
                }
                .enableNativePopGesture()
                .toolbar(.hidden, for: .navigationBar)
                .navigationDestination(for: String.self) { threadID in
                    ThreadDetailView(store: store, threadID: threadID)
                }
            }

            // Desktop ToastTransition floating banner
            if let toast = store.toast {
                toastBannerView(toast)
                    .padding(.horizontal, 14)
                    .padding(.top, 8)
                    .transition(.move(edge: .top).combined(with: .scale(scale: 0.96)).combined(with: .opacity))
                    .zIndex(50)
            }
        }
        .animation(MyCodeMotion.panel, value: store.toast)
        .sheet(isPresented: $store.showNewTaskSheet) {
            NewTaskSheet(store: store)
                .presentationDetents([.large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(28)
        }
        .sheet(isPresented: $store.showQRPairingSheet) {
            QRPairingSheet(store: store)
                .presentationDetents([.height(490), .large])
                .presentationDragIndicator(.visible)
                .presentationCornerRadius(28)
        }
    }

    private var floatingBottomDock: some View {
        ZStack(alignment: .bottom) {
            // Soft bottom fade guard so scrolled rows dissolve gracefully beneath the glass dock
            LinearGradient(
                colors: [pal.stage.opacity(0), pal.stage.opacity(0.65)],
                startPoint: .top,
                endPoint: .bottom
            )
            .frame(height: 76)
            .allowsHitTesting(false)

            HStack(spacing: 10) {
                HStack(spacing: 0) {
                    ForEach(RootTab.allCases) { tab in
                        let isActive = store.activeTab == tab
                        Button {
                            if store.activeTab != tab {
                                MyCodeHaptics.selection()
                            }
                            withAnimation(MyCodeMotion.spring) {
                                store.activeTab = tab
                            }
                        } label: {
                            ZStack(alignment: .topTrailing) {
                                VStack(spacing: 3) {
                                    Image(systemName: isActive ? activeIcon(for: tab) : tab.iconName)
                                        .font(.system(size: 18, weight: isActive ? .semibold : .regular))
                                    Text(tab.localizedTitle(l10n))
                                        .font(.system(size: 10, weight: .semibold))
                                }
                                .foregroundStyle(isActive ? pal.text : pal.textMuted)
                                .frame(maxWidth: .infinity)
                                .frame(height: 48)
                                .background {
                                    if isActive {
                                        Capsule()
                                            .fill(pal.surfaceMuted)
                                            .matchedGeometryEffect(id: "dock-pill", in: dockNamespace)
                                    }
                                }

                                if tab == .inbox && !store.pendingApprovals.isEmpty {
                                    Text("\(store.pendingApprovals.count)")
                                        .font(.system(size: 10, weight: .bold))
                                        .foregroundStyle(.white)
                                        .frame(minWidth: 16, minHeight: 16)
                                        .padding(.horizontal, 3)
                                        .background(Capsule().fill(pal.warning))
                                        .offset(x: -18, y: 4)
                                        .transition(.scale(scale: 0.85).combined(with: .opacity))
                                }
                            }
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(tab.localizedTitle(l10n))
                    }
                }
                .padding(5)
                .frame(height: 58)
                .background {
                    Capsule()
                        .fill(.ultraThinMaterial)
                        .overlay(Capsule().fill(pal.surface.opacity(pal.isDark ? 0.55 : 0.72)))
                        .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                        .shadow(color: .black.opacity(pal.isDark ? 0.20 : 0.06), radius: 8, y: 3)
                }

                Button {
                    store.showNewTaskSheet = true
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 21, weight: .semibold))
                        .foregroundStyle(pal.primaryText)
                        .frame(width: 58, height: 58)
                        .background(Circle().fill(pal.primaryBg))
                        .shadow(color: .black.opacity(pal.isDark ? 0.20 : 0.08), radius: 8, y: 3)
                }
                .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.92, haptic: true))
                .accessibilityLabel(l10n.t("tab.quickTask"))
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 10)
        }
    }

    private func toastBannerView(_ toast: ToastBanner) -> some View {
        Button {
            if let tid = toast.targetThreadID {
                store.openThread(id: tid)
            }
            withAnimation(MyCodeMotion.fast) {
                store.toast = nil
            }
        } label: {
            HStack(spacing: 11) {
                MyCodeLogoMark(size: 26)
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(toast.title)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(pal.text)
                    Text(toast.subtitle)
                        .font(.system(size: 11.5))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 11)
            .background {
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .fill(.ultraThinMaterial)
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .fill(pal.surface.opacity(pal.isDark ? 0.65 : 0.80))
                    )
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .strokeBorder(pal.border, lineWidth: 1)
                    )
                    .shadow(color: .black.opacity(pal.isDark ? 0.42 : 0.10), radius: 14, y: 6)
            }
        }
        .buttonStyle(.plain)
    }

    private func activeIcon(for tab: RootTab) -> String {
        switch tab {
        case .inbox: "tray.fill"
        case .projects: "folder.fill"
        case .host: "desktopcomputer"
        }
    }
}
