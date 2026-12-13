import SwiftUI
import UIKit

/// Inbox-first primary mobile view: pinned PreToolUse approval gates at top,
/// sliding segmented filter, and calm grouped-inset thread rows.
public struct InboxView: View {
    @Bindable var store: MyCodeStore
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    @State private var pendingDeleteThread: AgentThread? = nil
    @State private var pendingIgnoredDelete: (threadID: String, count: Int)?

    public init(store: MyCodeStore) {
        self.store = store
    }

    public var body: some View {
        VStack(spacing: 0) {
            // Top Large Title + Tailscale live status badge
            HStack(alignment: .bottom, spacing: 10) {
                Text(l10n.t("inbox.title"))
                    .font(.system(size: 28, weight: .bold))
                    .tracking(-0.6)
                    .foregroundStyle(pal.text)

                Spacer()

                Button {
                    switch store.connectionState {
                    case .disconnected:
                        store.showQRPairingSheet = true
                    case .reconnecting, .offline:
                        Task { await store.reconnectNow() }
                    case .live:
                        withAnimation(MyCodeMotion.spring) {
                            store.activeTab = .host
                        }
                    }
                } label: {
                    let conn = store.connectionState
                    let dotColor: Color = switch conn {
                    case .live: pal.success
                    case .reconnecting: pal.warning
                    case .offline: pal.danger
                    case .disconnected: pal.borderStrong
                    }
                    let pillText: String = switch conn {
                    case .live:
                        store.host.map { "\($0.name) · \($0.latencyMs)ms" } ?? l10n.t("conn.connectedFallback")
                    case .reconnecting:
                        l10n.t("conn.reconnecting")
                    case .offline:
                        l10n.t("conn.offline")
                    case .disconnected:
                        l10n.t("conn.unpairedPill")
                    }
                    let textColor: Color = switch conn {
                    case .reconnecting: pal.warning
                    case .offline: pal.danger
                    case .live, .disconnected: pal.textSecondary
                    }
                    HStack(spacing: 6) {
                        Circle()
                            .fill(dotColor)
                            .frame(width: 7, height: 7)
                            .opacity(conn == .reconnecting ? 0.9 : 1)
                        Text(pillText)
                            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                            .foregroundStyle(textColor)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 11)
                    .frame(height: 30)
                    .background(
                        Capsule()
                            .fill(pal.surface)
                            .overlay(
                                Capsule().strokeBorder(
                                    conn == .reconnecting ? pal.warningBorder : pal.border,
                                    lineWidth: 1
                                )
                            )
                    )
                    .shadow(color: .black.opacity(pal.isDark ? 0.25 : 0.04), radius: 3, y: 1)
                }
                .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.96))
            }
            .padding(.horizontal, 18)
            .padding(.top, 10)
            .padding(.bottom, 12)

            // Pinned top segmented filter stays fixed while scrolling the thread list
            if store.isLiveMode {
                MyCodeSegmented(
                    options: InboxFilter.allCases,
                    selection: $store.inboxFilter
                ) { filter in
                    switch filter {
                    case .all: l10n.tf("inbox.filterAll", ["count": "\(store.threads.count)"])
                    case .active: l10n.tf("inbox.filterActive", ["count": "\(store.runningThreadCount)"])
                    case .ready: l10n.tf("inbox.filterReady", ["count": "\(store.readyThreadCount)"])
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
                .background(pal.stage)
                .overlay(alignment: .bottom) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                }
            }

            // Native List avoids custom DragGesture contention with ScrollView,
            // keeping 120Hz scrolling smooth and right-swipe delete completely native.
            List {
                if !store.isLiveMode {
                    Section {
                        unpairedHeroCard
                    }
                    .listRowInsets(EdgeInsets())
                    .listRowBackground(Color.clear)
                    .listRowSeparator(.hidden)
                } else {
                    if !store.pendingApprovals.isEmpty || store.approvals.contains(where: { !$0.isPending }) {
                        Section {
                            approvalsSection
                        }
                        .listRowInsets(EdgeInsets())
                        .listRowBackground(Color.clear)
                        .listRowSeparator(.hidden)
                    }

                    if !store.filteredActiveThreads.isEmpty {
                        Section {
                            groupedThreadRows(store.filteredActiveThreads)
                        } header: {
                            sectionHeader(title: l10n.t("inbox.sectionActive"), count: store.filteredActiveThreads.count)
                        }
                    }

                    if !store.filteredReadyThreads.isEmpty {
                        Section {
                            groupedThreadRows(store.filteredReadyThreads)
                        } header: {
                            sectionHeader(title: l10n.t("inbox.sectionReady"), count: store.filteredReadyThreads.count)
                        }
                    }

                    if store.filteredActiveThreads.isEmpty && store.filteredReadyThreads.isEmpty {
                        Section {
                            emptyThreadsCard
                        }
                        .listRowInsets(EdgeInsets())
                        .listRowBackground(Color.clear)
                        .listRowSeparator(.hidden)
                    }
                }
            }
            .listStyle(.insetGrouped)
            .listSectionSpacing(12)
            .scrollContentBackground(.hidden)
            .scrollIndicators(.hidden)
            .environment(\.defaultMinListRowHeight, 0)
            .contentMargins(.top, 8, for: .scrollContent)
            .contentMargins(.bottom, 108, for: .scrollContent)
            .refreshable {
                await store.refreshSnapshot(forceDiffs: true)
            }
        }
        .background(pal.stage)
        .alert(
            pendingDeleteThread.map { l10n.tf("inbox.deleteConfirmTitle", ["title": $0.title]) } ?? l10n.t("inbox.menuDelete"),
            isPresented: Binding(
                get: { pendingDeleteThread != nil },
                set: { if !$0 { pendingDeleteThread = nil } }
            )
        ) {
            if let target = pendingDeleteThread {
                Button(l10n.t("inbox.deleteSessionOnly"), role: .destructive) {
                    let tid = target.id
                    pendingDeleteThread = nil
                    Task { await store.deleteThread(threadID: tid, removeWorktree: false) }
                }
                if target.workspace == "worktree" {
                    Button(l10n.t("inbox.deleteWithWorktree"), role: .destructive) {
                        let tid = target.id
                        pendingDeleteThread = nil
                        Task {
                            if let count = await store.deleteThread(threadID: tid, removeWorktree: true) {
                                pendingIgnoredDelete = (tid, count)
                            }
                        }
                    }
                }
                Button(l10n.t("common.cancel"), role: .cancel) {
                    pendingDeleteThread = nil
                }
            }
        } message: {
            if let target = pendingDeleteThread {
                Text(target.workspace == "worktree" ? l10n.t("inbox.deleteWorktreeMsg") : l10n.t("inbox.deleteSessionMsg"))
            }
        }
        .alert(
            l10n.t("confirm.deleteWorktreeTitle"),
            isPresented: Binding(
                get: { pendingIgnoredDelete != nil },
                set: { if !$0 { pendingIgnoredDelete = nil } }
            ),
            presenting: pendingIgnoredDelete
        ) { target in
            Button(l10n.t("common.cancel"), role: .cancel) {}
            Button(l10n.t("confirm.worktreeDeleteAnyway"), role: .destructive) {
                Task { await store.deleteThread(threadID: target.threadID, removeWorktree: true, discardIgnored: true) }
            }
        } message: { target in
            Text(l10n.tf("confirm.worktreeIgnored", ["count": String(target.count)]))
        }
    }

    @ViewBuilder
    private var approvalsSection: some View {
        let pending = store.pendingApprovals
        if !pending.isEmpty {
            HStack {
                Text(l10n.t("inbox.approvalsTitle"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                Spacer()
                HStack(spacing: 4) {
                    Image(systemName: "hand.raised")
                        .font(.system(size: 10, weight: .semibold))
                    Text(l10n.tf("inbox.approvalsBlocked", ["count": "\(pending.count)"]))
                        .font(.system(size: 11, weight: .semibold))
                }
                .foregroundStyle(pal.warning)
                .padding(.horizontal, 8.5)
                .padding(.vertical, 3.5)
                .background(Capsule().fill(pal.warningBg))
            }
            .padding(.horizontal, 4)
            .padding(.top, 2)
            .padding(.bottom, 8)

            ForEach(pending) { gate in
                ApprovalGateHeroCard(
                    gate: gate,
                    onDecision: { decision in
                        Task {
                            await store.resolveApprovalWithAuth(id: gate.id, decision: decision)
                        }
                    }
                )
                .padding(.bottom, 10)
            }
        } else if let resolved = store.approvals.first(where: { !$0.isPending }) {
            ResolvedApprovalBar(gate: resolved)
                .padding(.bottom, 6)
        }
    }

    private func sectionHeader(title: String, count: Int) -> some View {
        HStack {
            Text(title)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(pal.textMuted)
            Spacer()
            Text("\(count)")
                .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                .foregroundStyle(pal.textMuted)
        }
        .textCase(nil)
        .padding(.bottom, 2)
    }

    @ViewBuilder
    private func groupedThreadRows(_ items: [AgentThread]) -> some View {
        ForEach(items) { thread in
            Button {
                store.openThread(id: thread.id)
            } label: {
                threadRow(thread)
            }
            .buttonStyle(.plain)
            .listRowInsets(EdgeInsets())
            .listRowBackground(pal.surface)
            .listRowSeparatorTint(pal.borderSubtle)
            .swipeActions(edge: .leading, allowsFullSwipe: false) {
                Button(role: .destructive) {
                    pendingDeleteThread = thread
                } label: {
                    Label(l10n.t("inbox.delete"), systemImage: "trash")
                }
                .tint(pal.danger)
            }
            .contextMenu {
                Button {
                    store.openThread(id: thread.id, tab: .chat)
                } label: {
                    Label(l10n.t("inbox.menuOpenChat"), systemImage: "bubble.left")
                }
                Button {
                    store.openThread(id: thread.id, tab: .diff)
                } label: {
                    Label(l10n.t("inbox.menuReviewDiff"), systemImage: "doc.text.magnifyingglass")
                }
                Button {
                    Task { await store.setThreadUnread(id: thread.id, unread: thread.unread != true) }
                } label: {
                    Label(
                        l10n.t(thread.unread == true ? "inbox.markRead" : "inbox.markUnread"),
                        systemImage: thread.unread == true ? "checkmark.circle" : "circle.fill"
                    )
                }
                Button {
                    UIPasteboard.general.string = thread.branch
                    store.showToast(title: l10n.t("toast.copiedBranch"), subtitle: thread.branch)
                } label: {
                    Label(l10n.t("inbox.menuCopyBranch"), systemImage: "doc.on.doc")
                }
                Divider()
                Button(role: .destructive) {
                    pendingDeleteThread = thread
                } label: {
                    Label(l10n.t("inbox.menuDelete"), systemImage: "trash")
                }
            }
        }
    }

    private func threadRow(_ thread: AgentThread) -> some View {
        HStack(alignment: .top, spacing: 11) {
            ProviderAvatarBadge(provider: thread.provider, status: thread.status, size: 32)
                .padding(.top, 1)

            VStack(alignment: .leading, spacing: 4) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if thread.unread == true {
                        Circle()
                            .fill(pal.unread)
                            .frame(width: 8, height: 8)
                            .accessibilityLabel(l10n.t("inbox.unread"))
                    }
                    Text(thread.title)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Text(thread.timeLabel)
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                }

                if thread.status == .running {
                    MyCodeTextShimmer(thread.snippet, font: .system(size: 12))
                } else {
                    Text(thread.snippet)
                        .font(.system(size: 12))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                }

                HStack(spacing: 6) {
                    Text("\(thread.repoName) / \(thread.branch)")
                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(pal.textSecondary)
                        .lineLimit(1)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(pal.surfaceMuted)
                        )

                    Spacer(minLength: 4)

                    if thread.added > 0 || thread.deleted > 0 {
                        HStack(spacing: 4) {
                            Text("+\(thread.added)")
                                .foregroundStyle(pal.success)
                            Text("-\(thread.deleted)")
                                .foregroundStyle(pal.danger)
                        }
                        .font(.system(size: 11, weight: .semibold, design: .monospaced))
                    }

                    if thread.status != .ready || thread.prNumber != nil {
                        MyCodeStatusPill(status: thread.status, prNumber: thread.prNumber)
                    }
                }
                .padding(.top, 3)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 13)
        .contentShape(Rectangle())
    }

    private var unpairedHeroCard: some View {
        VStack(spacing: 14) {
            MyCodeLogoMark(size: 48)
            VStack(spacing: 5) {
                Text(l10n.t("inbox.unpairedTitle"))
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(pal.text)
                Text(l10n.t("inbox.unpairedDesc"))
                    .font(.system(size: 13))
                    .foregroundStyle(pal.textSecondary)
                    .multilineTextAlignment(.center)
                    .lineSpacing(3)
            }
            MyCodePrimaryButton(l10n.t("inbox.connectCTA"), systemImage: "qrcode.viewfinder") {
                store.showQRPairingSheet = true
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 22)
        .padding(.vertical, 28)
        .background(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .fill(pal.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                        .strokeBorder(pal.border, lineWidth: 1)
                )
        )
    }

    private var emptyThreadsCard: some View {
        VStack(spacing: 10) {
            Image(systemName: "tray")
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(pal.textMuted)
            Text(store.threads.isEmpty ? l10n.t("inbox.emptyTitle") : l10n.t("inbox.emptyFilteredTitle"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(pal.text)
            Text(store.threads.isEmpty ? l10n.t("inbox.emptyDesc") : l10n.t("inbox.emptyFilteredDesc"))
                .font(.system(size: 12.5))
                .foregroundStyle(pal.textSecondary)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 20)
        .padding(.vertical, 32)
        .background(
            RoundedRectangle(cornerRadius: 18, style: .continuous)
                .fill(pal.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(pal.border, lineWidth: 1)
                )
        )
    }
}

/// Reusable 3-action PreToolUse Approval Gate Card shared between Inbox and Thread Detail.
public struct ApprovalGateHeroCard: View {
    public let gate: ApprovalGate
    public let onDecision: (ApprovalDecision) -> Void
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(gate: ApprovalGate, onDecision: @escaping (ApprovalDecision) -> Void) {
        self.gate = gate
        self.onDecision = onDecision
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 11) {
            HStack(spacing: 8) {
                ProviderAvatarBadge(provider: gate.provider, status: .waiting, size: 30)
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(l10n.tf("approval.requestTitle", ["provider": gate.provider.displayName]))
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .lineLimit(1)
                    Text("\(gate.repoName) · \(gate.branch)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(pal.textMuted)
                        .lineLimit(1)
                }
                Spacer(minLength: 6)
                Text(gate.toolName)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(pal.warning)
                    .padding(.horizontal, 8.5)
                    .padding(.vertical, 3.5)
                    .background(Capsule().fill(pal.warningBg))
            }

            VStack(alignment: .leading, spacing: 7) {
                Text("$ \(gate.command)")
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(pal.text)
                    .fixedSize(horizontal: false, vertical: true)
                    .textSelection(.enabled)

                Rectangle()
                    .fill(pal.borderSubtle)
                    .frame(height: 1)

                HStack {
                    Text(l10n.tf("approval.workDir", ["path": gate.worktreeRelativePath]))
                        .lineLimit(1)
                    Spacer()
                    Text(gate.timestampText)
                }
                .font(.system(size: 11))
                .foregroundStyle(pal.textMuted)
            }
            .padding(11)
            .background(
                RoundedRectangle(cornerRadius: 13, style: .continuous)
                    .fill(pal.codeBg)
                    .overlay(
                        RoundedRectangle(cornerRadius: 13, style: .continuous)
                            .strokeBorder(pal.borderSubtle, lineWidth: 1)
                    )
            )

            HStack(spacing: 8) {
                MyCodeSecondaryButton(l10n.t("approval.deny")) {
                    onDecision(.denied)
                }
                MyCodeSecondaryButton(l10n.t("approval.always")) {
                    onDecision(.alwaysAllowed)
                }
                MyCodePrimaryButton(l10n.t("approval.allow"), systemImage: "checkmark") {
                    onDecision(.approved)
                }
            }
        }
        .padding(15)
        .background(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .fill(pal.surface)
                .overlay(alignment: .top) {
                    Rectangle()
                        .fill(pal.warning.opacity(0.85))
                        .frame(height: 2.5)
                }
                .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                        .strokeBorder(pal.warningBorder, lineWidth: 1)
                )
                .shadow(color: pal.warning.opacity(pal.isDark ? 0.10 : 0.08), radius: 12, y: 4)
        )
        .transition(.opacity.combined(with: .offset(y: -4)))
    }
}

public struct ResolvedApprovalBar: View {
    public let gate: ApprovalGate
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(gate: ApprovalGate) {
        self.gate = gate
    }

    public var body: some View {
        let isDenied = gate.decision == .denied
        let label = gate.decision == .alwaysAllowed ? l10n.t("approval.badgeAlways") : isDenied ? l10n.t("approval.badgeDenied") : l10n.t("approval.badgeAllowed")

        HStack(spacing: 8) {
            Text(label)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(isDenied ? pal.danger : pal.success)
                .padding(.horizontal, 8)
                .padding(.vertical, 3.5)
                .background(Capsule().fill(isDenied ? pal.dangerBg : pal.successBg))

            Text(gate.command)
                .font(.system(size: 11.5, design: .monospaced))
                .foregroundStyle(pal.textSecondary)
                .lineLimit(1)

            Spacer(minLength: 4)
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 10)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(pal.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .strokeBorder(pal.border, lineWidth: 1)
                )
        )
        .transition(.opacity.combined(with: .offset(y: -4)))
    }
}
