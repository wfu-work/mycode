import SwiftUI

/// Bottom sheet for launching a new Agent task in an isolated Git worktree, main repo,
/// arbitrary Mac directory, or repo-free quick chat.
public struct NewTaskSheet: View {
    @Bindable var store: MyCodeStore
    @Environment(\.dismiss) private var dismiss
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    @State private var draft: NewTaskDraft
    @State private var showDirectoryPicker = false
    @State private var isSubmitting = false

    public init(store: MyCodeStore) {
        self.store = store
        _draft = State(initialValue: store.newTaskDraft())
    }

    private var availableAgents: [HostAgent] {
        store.enabledAgents
    }

    private var hasPrompt: Bool {
        !draft.prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var primaryButtonTitle: String {
        if isSubmitting { return l10n.t("newTask.ctaCreating") }
        switch draft.workspaceMode {
        case .worktree: return hasPrompt ? l10n.t("newTask.ctaWorktreeRun") : l10n.t("newTask.ctaWorktreeEmpty")
        case .mainRepo: return hasPrompt ? l10n.t("newTask.ctaMainRun") : l10n.t("newTask.ctaMainEmpty")
        case .quick: return hasPrompt ? l10n.t("newTask.ctaQuickRun") : l10n.t("newTask.ctaQuickEmpty")
        }
    }

    private var canSubmit: Bool {
        guard !isSubmitting else { return false }
        if draft.workspaceMode == .quick { return true }
        return !draft.repoPath.isEmpty || !draft.repoName.isEmpty
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(l10n.t("newTask.title"))
                    .font(.system(size: 18, weight: .bold))
                    .foregroundStyle(pal.text)
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 14, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 32, height: 32)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 18)
            .padding(.top, 20)
            .padding(.bottom, 14)

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 16) {
                    // Workspace mode
                    VStack(alignment: .leading, spacing: 7) {
                        fieldLabel(draft.workspaceMode == .quick ? l10n.t("newTask.workspaceMode") : l10n.tf("newTask.workspaceBasedOn", ["branch": draft.baseBranch]))
                        MyCodeSegmented(options: WorkspaceMode.allCases, selection: $draft.workspaceMode) { $0.localizedTitle(l10n) }
                    }

                    // Target repo dropdown & remote Mac directory picker
                    if draft.workspaceMode != .quick {
                        VStack(alignment: .leading, spacing: 8) {
                            fieldLabel(l10n.t("newTask.targetRepo"))

                            Menu {
                                if !store.repos.isEmpty {
                                    Section(l10n.t("newTask.existingRepos")) {
                                        ForEach(store.repos) { repo in
                                            let isSelected = draft.repoPath == repo.path || (draft.repoPath.isEmpty && draft.repoName == repo.name)
                                            Button {
                                                store.rememberTaskRepo(repo.path)
                                                withAnimation(MyCodeMotion.fast) {
                                                    draft.repoName = repo.name
                                                    draft.repoPath = repo.path
                                                    draft.baseBranch = repo.baseBranch
                                                }
                                            } label: {
                                                if isSelected {
                                                    Label(repo.name, systemImage: "checkmark")
                                                } else {
                                                    Label(repo.name, systemImage: "folder")
                                                }
                                            }
                                        }
                                    }
                                    Divider()
                                }

                                Button {
                                    showDirectoryPicker = true
                                } label: {
                                    Label(l10n.t("newTask.pickOtherDir"), systemImage: "folder.badge.plus")
                                }
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "folder.fill")
                                        .font(.system(size: 14))
                                        .foregroundStyle(draft.repoName.isEmpty ? pal.textMuted : pal.text)

                                    VStack(alignment: .leading, spacing: 1.5) {
                                        Text(draft.repoName.isEmpty ? l10n.t("newTask.selectRepoPlaceholder") : draft.repoName)
                                            .font(.system(size: 14, weight: .semibold))
                                            .foregroundStyle(draft.repoName.isEmpty ? pal.textMuted : pal.text)
                                            .lineLimit(1)
                                        if !draft.repoPath.isEmpty {
                                            Text(abbreviatedPath(draft.repoPath))
                                                .font(.system(size: 11, design: .monospaced))
                                                .foregroundStyle(pal.textMuted)
                                                .lineLimit(1)
                                                .truncationMode(.middle)
                                        }
                                    }

                                    Spacer(minLength: 4)

                                    Image(systemName: "chevron.up.chevron.down")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(pal.textMuted)
                                }
                                .padding(.horizontal, 13)
                                .padding(.vertical, 10)
                                .frame(maxWidth: .infinity, minHeight: 48, alignment: .leading)
                                .background(
                                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                                        .fill(pal.background)
                                        .overlay(
                                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                                .strokeBorder(pal.border, lineWidth: 1)
                                        )
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    // Agent selector synced with desktop MyCode's enabled agents
                    VStack(alignment: .leading, spacing: 8) {
                        fieldLabel(l10n.t("newTask.agentSection"))
                        LazyVGrid(columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)], spacing: 8) {
                            ForEach(availableAgents) { agent in
                                let selected = draft.provider == agent.provider
                                Button {
                                    withAnimation(MyCodeMotion.fast) {
                                        if !selected { draft.model = nil }
                                        store.rememberTaskAgent(agent.provider)
                                        draft.provider = agent.provider
                                        draft.permissionMode = store.permissionSelection(for: agent.provider)
                                    }
                                } label: {
                                    HStack(spacing: 8) {
                                        ProviderBrandIcon(provider: agent.provider, size: 16)
                                        VStack(alignment: .leading, spacing: 1) {
                                            Text(agent.label)
                                                .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                                                .foregroundStyle(selected ? pal.text : pal.textSecondary)
                                                .lineLimit(1)
                                        }
                                        Spacer(minLength: 2)
                                        if agent.installed {
                                            Circle()
                                                .fill(pal.success)
                                                .frame(width: 6, height: 6)
                                        }
                                    }
                                    .padding(.horizontal, 12)
                                    .frame(maxWidth: .infinity, minHeight: 42)
                                    .background(
                                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                                            .fill(selected ? pal.surfaceMuted : pal.background)
                                            .overlay(
                                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                                    .strokeBorder(selected ? pal.text : pal.border, lineWidth: 1)
                                            )
                                    )
                                }
                                .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.97))
                            }
                        }
                    }

                    let permissions = store.permissionChoices(for: draft.provider)
                    if permissions.count > 1 {
                        Picker(selection: Binding(
                            get: { draft.permissionMode },
                            set: { mode in
                                store.rememberPermission(mode, for: draft.provider)
                                draft.permissionMode = mode
                            }
                        )) {
                            ForEach(permissions) { mode in
                                Text(mode.localizedTitle(l10n)).tag(mode)
                            }
                        } label: {
                            Text(draft.permissionMode.localizedTitle(l10n))
                        }
                        .pickerStyle(.menu)
                        .tint(pal.textSecondary)
                    }

                    let models = store.models(for: draft.provider).filter { !$0.id.isEmpty }
                    if !models.isEmpty {
                        VStack(alignment: .leading, spacing: 7) {
                            fieldLabel(l10n.t("model.pickerTitle"))
                            Picker(l10n.t("model.pickerTitle"), selection: $draft.model) {
                                Text(l10n.t("model.default")).tag(nil as HostModelOption?)
                                ForEach(models) { model in
                                    Text(model.label).tag(Optional(model))
                                }
                            }
                            .pickerStyle(.menu)
                            .labelsHidden()
                            .tint(pal.text)
                        }
                    }

                    // Task prompt (optional)
                    VStack(alignment: .leading, spacing: 7) {
                        fieldLabel(l10n.t("newTask.promptLabel"))
                        TextEditor(text: $draft.prompt)
                            .font(.system(size: 14))
                            .foregroundStyle(pal.text)
                            .scrollContentBackground(.hidden)
                            .padding(10)
                            .frame(minHeight: 112, maxHeight: 160)
                            .background(
                                RoundedRectangle(cornerRadius: 14, style: .continuous)
                                    .fill(pal.background)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                                            .strokeBorder(pal.border, lineWidth: 1)
                                    )
                            )
                            .overlay(alignment: .topLeading) {
                                if draft.prompt.isEmpty {
                                    Text(l10n.t("newTask.promptPlaceholder"))
                                        .font(.system(size: 13.5))
                                        .foregroundStyle(pal.textMuted)
                                        .padding(.horizontal, 14)
                                        .padding(.vertical, 18)
                                        .allowsHitTesting(false)
                                }
                            }
                    }
                }
                .padding(.horizontal, 18)
                .padding(.bottom, 16)
            }

            VStack(spacing: 0) {
                MyCodePrimaryButton(primaryButtonTitle, minHeight: 50) {
                    guard canSubmit else { return }
                    let payload = draft
                    isSubmitting = true
                    Task {
                        await store.createNewTask(payload)
                        isSubmitting = false
                    }
                }
                .opacity(canSubmit ? 1.0 : 0.45)
                .disabled(!canSubmit)
            }
            .padding(.horizontal, 18)
            .padding(.top, 10)
            .padding(.bottom, 16)
        }
        .background(pal.surface.ignoresSafeArea())
        .sheet(isPresented: $showDirectoryPicker) {
            HostDirectoryPickerSheet(store: store, initialPath: draft.repoPath) { pickedPath in
                draft.repoPath = pickedPath
                draft.repoName = URL(fileURLWithPath: pickedPath).lastPathComponent
                if let matched = store.repos.first(where: { $0.path == pickedPath }) {
                    store.rememberTaskRepo(matched.path)
                    draft.baseBranch = matched.baseBranch
                }
            }
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
            .presentationCornerRadius(28)
        }
    }

    private func fieldLabel(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 11.5, weight: .semibold))
            .foregroundStyle(pal.textMuted)
    }

    private func abbreviatedPath(_ path: String) -> String {
        let parts = path.split(separator: "/")
        if parts.count >= 2 && parts[0] == "Users" {
            return "~/" + parts.dropFirst(2).joined(separator: "/")
        }
        return path
    }
}

/// Remote host directory browser powered by `GET /api/v1/fs/list`.
private struct HostDirectoryPickerSheet: View {
    @Bindable var store: MyCodeStore
    let initialPath: String
    let onSelect: (String) -> Void

    @Environment(\.dismiss) private var dismiss
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    @State private var listing: HostDirListing?
    @State private var isLoading = false
    @State private var errorMessage: String?

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text(l10n.t("dirPicker.title"))
                    .font(.system(size: 17, weight: .bold))
                    .foregroundStyle(pal.text)
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13.5, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 18)
            .padding(.top, 18)
            .padding(.bottom, 10)

            // Current path breadcrumb bar
            HStack(spacing: 8) {
                if let parent = listing?.parentPath, !parent.isEmpty {
                    Button {
                        Task { await load(path: parent) }
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "chevron.left")
                                .font(.system(size: 11, weight: .bold))
                            Text(l10n.t("dirPicker.parent"))
                                .font(.system(size: 12, weight: .semibold))
                        }
                        .foregroundStyle(pal.text)
                        .padding(.horizontal, 10)
                        .frame(height: 30)
                        .background(
                            Capsule()
                                .fill(pal.background)
                                .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                        )
                    }
                    .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.96))
                }

                Text(listing?.currentPath ?? (initialPath.isEmpty ? "~" : initialPath))
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(pal.textSecondary)
                    .lineLimit(1)
                    .truncationMode(.head)

                Spacer(minLength: 4)

                if listing?.isGitRepo == true {
                    Text("Git")
                        .font(.system(size: 10.5, weight: .bold, design: .monospaced))
                        .foregroundStyle(pal.success)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(Capsule().fill(pal.successBg))
                }
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 10)
            .overlay(alignment: .bottom) {
                Rectangle().fill(pal.borderSubtle).frame(height: 1)
            }

            if isLoading && listing == nil {
                VStack(spacing: 10) {
                    Spacer()
                    ProgressView()
                    Text(l10n.t("dirPicker.loading"))
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let errorMessage {
                VStack(spacing: 12) {
                    Spacer()
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 26, weight: .light))
                        .foregroundStyle(pal.warning)
                    Text(errorMessage)
                        .font(.system(size: 13))
                        .foregroundStyle(pal.textSecondary)
                        .multilineTextAlignment(.center)
                    MyCodeSecondaryButton(l10n.t("common.retry")) {
                        Task { await load(path: listing?.currentPath ?? "") }
                    }
                    .frame(width: 140)
                    Spacer()
                }
                .padding(.horizontal, 24)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView(showsIndicators: false) {
                    LazyVStack(spacing: 0) {
                        let entries = listing?.entries ?? []
                        if entries.isEmpty {
                            Text(l10n.t("dirPicker.empty"))
                                .font(.system(size: 13))
                                .foregroundStyle(pal.textMuted)
                                .padding(.vertical, 40)
                        } else {
                            ForEach(entries) { entry in
                                HStack(spacing: 10) {
                                    Button {
                                        Task { await load(path: entry.path) }
                                    } label: {
                                        HStack(spacing: 10) {
                                            Image(systemName: entry.isGitRepo ? "folder.fill" : "folder")
                                                .font(.system(size: 15))
                                                .foregroundStyle(entry.isGitRepo ? pal.text : pal.textMuted)
                                            Text(entry.name)
                                                .font(.system(size: 14, weight: entry.isGitRepo ? .semibold : .regular))
                                                .foregroundStyle(pal.text)
                                                .lineLimit(1)
                                            if entry.isGitRepo {
                                                Text("git")
                                                    .font(.system(size: 10, weight: .semibold, design: .monospaced))
                                                    .foregroundStyle(pal.success)
                                                    .padding(.horizontal, 6)
                                                    .padding(.vertical, 2)
                                                    .background(Capsule().fill(pal.successBg))
                                            }
                                            Spacer()
                                            Image(systemName: "chevron.right")
                                                .font(.system(size: 11, weight: .semibold))
                                                .foregroundStyle(pal.textMuted)
                                        }
                                        .padding(.vertical, 12)
                                        .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)

                                    Button {
                                        onSelect(entry.path)
                                        dismiss()
                                    } label: {
                                        Text(l10n.t("dirPicker.choose"))
                                            .font(.system(size: 11.5, weight: .semibold))
                                            .foregroundStyle(pal.text)
                                            .padding(.horizontal, 10)
                                            .frame(height: 28)
                                            .background(
                                                Capsule()
                                                    .fill(pal.background)
                                                    .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                                            )
                                    }
                                    .buttonStyle(MyCodePressButtonStyle(pressedScale: 0.95))
                                }
                                .padding(.horizontal, 18)

                                Rectangle()
                                    .fill(pal.borderSubtle)
                                    .frame(height: 1)
                                    .padding(.leading, 44)
                            }
                        }
                    }
                    .padding(.bottom, 16)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            }

            if let cur = listing?.currentPath, !cur.isEmpty {
                VStack(spacing: 0) {
                    Rectangle().fill(pal.borderSubtle).frame(height: 1)
                    MyCodePrimaryButton(l10n.tf("dirPicker.useCurrent", ["name": URL(fileURLWithPath: cur).lastPathComponent]), minHeight: 46) {
                        onSelect(cur)
                        dismiss()
                    }
                    .padding(.horizontal, 18)
                    .padding(.vertical, 12)
                }
                .background(pal.surface)
            }
        }
        .background(pal.surface.ignoresSafeArea())
        .task {
            await load(path: initialPath)
        }
    }

    private func load(path: String) async {
        isLoading = true
        errorMessage = nil
        do {
            listing = try await store.listDirectory(path: path)
        } catch {
            errorMessage = error.localizedDescription
        }
        isLoading = false
    }
}
