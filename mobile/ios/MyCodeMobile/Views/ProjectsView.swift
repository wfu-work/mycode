import SwiftUI

/// Repository & Worktree overview tab grouped cleanly by Git repo.
public struct ProjectsView: View {
    @Bindable var store: MyCodeStore
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    public init(store: MyCodeStore) {
        self.store = store
    }

    private struct RepoGroup: Identifiable {
        var id: String { name }
        let name: String
        let baseBranch: String
        let path: String?
        let threads: [AgentThread]
    }

    private var groupedRepos: [RepoGroup] {
        var order: [String] = []
        var threadsByName: [String: [AgentThread]] = [:]
        var metaByName: [String: HostRepo] = [:]

        for repo in store.repos {
            if metaByName[repo.name] == nil {
                order.append(repo.name)
                metaByName[repo.name] = repo
            }
        }
        for thread in store.threads {
            if threadsByName[thread.repoName] == nil && metaByName[thread.repoName] == nil {
                order.append(thread.repoName)
            }
            threadsByName[thread.repoName, default: []].append(thread)
        }
        return order.map { name in
            let meta = metaByName[name]
            return RepoGroup(
                name: name,
                baseBranch: meta?.baseBranch ?? threadsByName[name]?.first?.baseBranch ?? "main",
                path: meta?.path,
                threads: threadsByName[name] ?? []
            )
        }
    }

    public var body: some View {
        VStack(spacing: 0) {
            HStack(alignment: .bottom) {
                Text(l10n.t("projects.title"))
                    .font(.system(size: 28, weight: .bold))
                    .tracking(-0.6)
                    .foregroundStyle(pal.text)

                Spacer()

                Button {
                    if store.isLiveMode {
                        store.showNewTaskSheet = true
                    } else {
                        store.showQRPairingSheet = true
                    }
                } label: {
                    Image(systemName: "plus")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .frame(width: 36, height: 36)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(pal.surface)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                                        .strokeBorder(pal.border, lineWidth: 1)
                                )
                        )
                }
                .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.94))
                .accessibilityLabel(l10n.t("projects.newWorktree"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 10)
            .padding(.bottom, 12)

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 0) {
                    if !store.isLiveMode {
                        VStack(spacing: 12) {
                            Image(systemName: "folder.badge.questionmark")
                                .font(.system(size: 28, weight: .light))
                                .foregroundStyle(pal.textMuted)
                            Text(l10n.t("projects.unpairedTitle"))
                                .font(.system(size: 15.5, weight: .semibold))
                                .foregroundStyle(pal.text)
                            Text(l10n.t("projects.unpairedDesc"))
                                .font(.system(size: 12.5))
                                .foregroundStyle(pal.textSecondary)
                                .multilineTextAlignment(.center)
                            MyCodePrimaryButton(l10n.t("inbox.connectCTA"), systemImage: "qrcode.viewfinder") {
                                store.showQRPairingSheet = true
                            }
                            .padding(.top, 4)
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.horizontal, 22)
                        .padding(.vertical, 30)
                        .background(
                            RoundedRectangle(cornerRadius: 18, style: .continuous)
                                .fill(pal.surface)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                                        .strokeBorder(pal.border, lineWidth: 1)
                                )
                        )
                        .padding(.top, 12)
                    } else if groupedRepos.isEmpty {
                        VStack(spacing: 10) {
                            Image(systemName: "folder")
                                .font(.system(size: 26, weight: .light))
                                .foregroundStyle(pal.textMuted)
                            Text(l10n.t("projects.emptyTitle"))
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundStyle(pal.text)
                            Text(l10n.t("projects.emptyDesc"))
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
                        .padding(.top, 12)
                    } else {
                        ForEach(groupedRepos) { group in
                            HStack(alignment: .firstTextBaseline) {
                                Text(group.name)
                                    .font(.system(size: 13, weight: .semibold))
                                    .foregroundStyle(pal.text)
                                Spacer()
                                Text(l10n.tf("projects.sessionsCount", ["branch": group.baseBranch, "count": "\(group.threads.count)"]))
                                    .font(.system(size: 11.5, design: .monospaced))
                                    .foregroundStyle(pal.textMuted)
                            }
                            .padding(.horizontal, 4)
                            .padding(.top, 14)
                            .padding(.bottom, 8)

                            VStack(spacing: 0) {
                                if group.threads.isEmpty {
                                    HStack(spacing: 10) {
                                        Image(systemName: "folder")
                                            .font(.system(size: 14))
                                            .foregroundStyle(pal.textMuted)
                                        Text(group.path ?? l10n.t("projects.noSessions"))
                                            .font(.system(size: 11.5, design: .monospaced))
                                            .foregroundStyle(pal.textMuted)
                                            .lineLimit(1)
                                            .truncationMode(.middle)
                                        Spacer()
                                    }
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 13)
                                } else {
                                    ForEach(Array(group.threads.enumerated()), id: \.element.id) { index, thread in
                                        Button {
                                            store.openThread(id: thread.id)
                                        } label: {
                                            HStack(spacing: 11) {
                                                ProviderAvatarBadge(provider: thread.provider, status: thread.status, size: 30)
                                                VStack(alignment: .leading, spacing: 2) {
                                                    HStack(spacing: 6) {
                                                        if thread.unread == true {
                                                            Circle()
                                                                .fill(pal.unread)
                                                                .frame(width: 8, height: 8)
                                                                .accessibilityLabel(l10n.t("inbox.unread"))
                                                        }
                                                        Text(thread.branch)
                                                            .font(.system(size: 12.5, weight: .semibold, design: .monospaced))
                                                            .foregroundStyle(pal.text)
                                                            .lineLimit(1)
                                                    }
                                                    Text(thread.title)
                                                        .font(.system(size: 12))
                                                        .foregroundStyle(thread.unread == true ? pal.text : pal.textSecondary)
                                                        .lineLimit(1)
                                                }
                                                Spacer(minLength: 6)
                                                if thread.added > 0 || thread.deleted > 0 {
                                                    HStack(spacing: 4) {
                                                        Text("+\(thread.added)").foregroundStyle(pal.success)
                                                        Text("-\(thread.deleted)").foregroundStyle(pal.danger)
                                                    }
                                                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                                                }
                                            }
                                            .padding(.horizontal, 14)
                                            .padding(.vertical, 12)
                                            .contentShape(Rectangle())
                                        }
                                        .buttonStyle(.plain)
                                        .contextMenu {
                                            Button {
                                                Task { await store.setThreadUnread(id: thread.id, unread: thread.unread != true) }
                                            } label: {
                                                Label(
                                                    l10n.t(thread.unread == true ? "inbox.markRead" : "inbox.markUnread"),
                                                    systemImage: thread.unread == true ? "checkmark.circle" : "circle.fill"
                                                )
                                            }
                                        }

                                        if index < group.threads.count - 1 {
                                            Rectangle()
                                                .fill(pal.borderSubtle)
                                                .frame(height: 1)
                                                .padding(.leading, 54)
                                                .padding(.trailing, 14)
                                        }
                                    }
                                }
                            }
                            .background(
                                RoundedRectangle(cornerRadius: 18, style: .continuous)
                                    .fill(pal.surface)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                                            .strokeBorder(pal.border, lineWidth: 1)
                                    )
                                    .shadow(color: .black.opacity(pal.isDark ? 0.25 : 0.04), radius: 5, y: 2)
                            )
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 108)
            }
            .refreshable {
                await store.refreshSnapshot(forceDiffs: true)
            }
        }
        .background(pal.stage)
    }
}
