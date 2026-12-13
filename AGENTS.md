# AGENTS.md

MyCode is a lightweight, pure-Go desktop workspace for running and reviewing multiple AI coding agents in parallel across isolated Git worktrees. It is built on [MyGo](https://github.com/egoist/mygo)'s GPU-rendered native UI (`package ui`) with zero WebView and zero CGO.

**Read [DESIGN.md](DESIGN.md) before modifying or adding any UI.** It defines MyCode's color tokens, typography, spacing, component contracts, and visual guardrails.

## Hard Rules

- **Pure Go, `CGO_ENABLED=0` always.** Never introduce `import "C"` or CGO-dependent libraries (such as `git2go` or CGO SQLite). Shell out to system `git` / `gh` via `os/exec` and use MyGo's purego `plugins/terminal` (`libghostty-vt`) for embedded terminals.
- **Native UI only.** Do not add WebView pages, HTML/JS frontends, Node, or Bun runtime dependencies. All UI is written in Go using `github.com/egoist/mygo/ui`, `ui/editor`, `ui/markdown`, and `plugins/terminal`.
- **Strict package boundary.** `internal/components` is MyCode's reusable, domain-agnostic native UI kit. It must never import `internal/ui` or reference MyCode domain types (`Repo`, `Thread`, `ChatTab`). Dependency flow is strictly unidirectional:
  `main` -> `internal/ui` -> (`internal/components`, `internal/agent`, `internal/git`, `internal/config`, `internal/i18n`, `internal/updater`) -> `github.com/egoist/mygo/ui`.
- **Unique keys everywhere.** Every dynamic list item, tab, split pane, menu item, and per-tab input must use a stable, unique `c.Key(...)`. Remember that two split panes can render simultaneously; scope per-pane and per-tab widget keys with `pane.ID` / `tab.ID`. `ui.NewTester` panics on duplicate keys under the same parent.
- **Never block the UI frame.** Run `git`, `gh`, CLI agent streams, update checks/downloads, and local hook servers on background goroutines, then apply state mutations on the UI thread via `app.Win.Update(func() { ... })`.
- **Keep headless tests deterministic and isolated.** Never spawn real PTY shells or hit the public internet in unit tests (use `httptest.NewServer` for HTTP logic). Tests must call `app.DisableLiveTerminal()` and use synthetic fixtures only.
- **Keep translations in sync.** All user-facing UI strings belong in all 8 bundled catalogs under `internal/i18n/locales/` (`en`, `zh-Hans`, `zh-Hant`, `ja`, `ko`, `es`, `fr`, `de`, verified by `TestCatalogKeyAndPlaceholderParity`). Never hardcode new UI copy in views.
- **Wire up slash commands for every new Agent.** Surface its available chat commands in the `/` composer menu via `agent.EventCommands`, and route invocations through the Agent's supported prompt or command API with arguments intact. Keep command discovery scoped to the session or worktree and off the UI thread. Cover discovery and invocation with synthetic tests, and document any terminal-only commands or upstream limitations in the integration.

## Architecture & Directory Map

```text
mycode/
├── main.go                       # Desktop window bootstrap, native app menu, shutdown cleanup
├── go.mod                        # Pure-Go module depending on github.com/egoist/mygo
├── DESIGN.md                     # Visual design system specification (getdesign.md format)
├── AGENTS.md                     # Engineering rules and repository guide for coding agents
└── internal/
    ├── agent/                    # Local CLI streaming runners (claude, codex, agy), PATH detection, loopback Hook server
    │   ├── types.go              # Provider, PermissionMode, Event, RunRequest, RunHandle, DetectCLIs, ExecRunner
    │   ├── claude.go             # Claude Code CLI args & stream-json parser (--output-format stream-json, --resume)
    │   ├── codex.go              # OpenAI Codex CLI args & JSONL parser (codex exec --json, exec resume)
    │   ├── antigravity.go        # Antigravity CLI args & stream-json parser (agy -p --output-format stream-json)
    │   ├── hook.go               # Loopback HTTP Hook server (PreToolUse blocking approval, Notification, Stop)
    │   ├── proc_unix.go          # Process-group isolation (Setpgid) and full subtree termination on cancel
    │   └── agent_test.go         # Synthetic stream parser, Hook server, and subprocess cancellation unit tests
    ├── git/                      # Pure-Go wrappers around system git & gh CLIs
    │   ├── git.go                # InspectRepo, CreateWorktree, RemoveWorktree, StatusAndDiffs, CommitAndPush, CreatePR, OpenInEditor
    │   └── git_test.go           # Synthetic temp-repo worktree lifecycle and diff unit tests
    ├── components/               # Reusable, domain-agnostic native UI components (see DESIGN.md)
    │   ├── theme.go              # Palette (Light/Dark OKLCH), Radius/MonoFont tokens, UITheme
    │   ├── button.go             # PrimaryButton, PrimaryKeycapButton, SecondaryButton, GhostButton, IconButton
    │   ├── surface.go            # Card, Inset, ComposerSurface, Divider
    │   ├── controls.go           # Segmented, Switch, NavItem, SettingRow, StatusPill, Badge, Keycap, RemovableChip, SearchInput, TextField
    │   ├── menu.go               # ClampPosition, MenuBackdrop, MenuCard, MenuItem, MenuSubmenuTrigger, MenuDivider, ColorSwatches
    │   ├── modal.go              # Centered modal dialog container
    │   └── components_test.go    # Headless unit tests for generic components
    ├── config/                   # Atomic local JSON preferences (onboarding, locale, enabled agents)
    │   ├── prefs.go
    │   └── prefs_test.go
    ├── i18n/                     # Embedded ARB/ICU message catalogs wired into MyGo's CLDR i18n
    │   ├── i18n.go               # 8-locale registry, Normalize, T, Tf, NextLocale, ShortLabel, NativeName
    │   ├── i18n_test.go          # Key/placeholder parity, terminology, and ICU formatting unit tests
    │   └── locales/              # en, zh-Hans, zh-Hant, ja, ko, es, fr, de JSON catalogs
    ├── updater/                  # Pure-Go GitHub Releases auto-updater (SemVer, SHA-256 verify, atomic swap)
    │   ├── semver.go             # SemVer comparison & prerelease ordering
    │   ├── updater.go            # GitHub Releases API client, asset matching, streaming SHA-256 download
    │   ├── apply.go              # macOS .app ditto swap + relaunch and standalone binary replacement
    │   └── updater_test.go       # Hermetic httptest & synthetic archive unit tests
    └── ui/                       # MyCode workspace views & state (package mycodeui)
        ├── app.go                # Root App state, global shortcuts, nested ui.Split layout, actions
        ├── runtime.go            # Live agent streaming, real Git worktree/diff/PR wiring, native repo picker, Hook callbacks
        ├── model.go              # Domain models (Repo, Thread, Message, DiffFile, ApprovalCard) & seed data
        ├── tabs.go               # Multi-tab & 4-way split pane state (ChatTab, ChatPane, pin/color/rename/move)
        ├── sidebar.go            # Left repo/worktree sidebar, search, status filter, update pill, hook trigger
        ├── chat.go               # Chat-first pane: tab bar, subheader, inline Agent blocks, libghostty-vt tray, composer
        ├── diffpanel.go          # Right collapsible Changes inspector (Unified/Split editor.DiffView)
        ├── commandpalette.go     # Global Cmd+K Command Palette
        ├── contextmenu.go        # Floating tab right-click menu, 4-way split submenu, language picker, modals
        ├── update.go             # Software Update modal, sidebar update pill, background check & apply wiring
        ├── onboarding.go         # First-launch 2-step language & agent selection wizard
        ├── settings.go           # Settings page (General, Appearance, Agents, Worktrees, Notifications)
        ├── icons.go              # Pre-parsed inline SVG icon set
        ├── app_test.go           # Headless ui.NewTester interaction & Light/Dark render tests
        └── update_test.go        # End-to-end hermetic in-app updater UI flow tests
```

## Versioning & Release Convention

MyCode uses **Semantic Versioning 2.0.0** (`vMAJOR.MINOR.PATCH`) with Git tags as the single source of truth.

### Format & Channels

- **Stable releases:** `vMAJOR.MINOR.PATCH` (lowercase `v` prefix, three numeric segments, e.g. `v0.1.0`, `v1.2.3`).
- **Pre-releases:** `vMAJOR.MINOR.PATCH-<channel>.<n>` where `<channel>` is `alpha`, `beta`, or `rc` (e.g. `v0.2.0-beta.1`, `v0.2.0-rc.2`).
  - Tags containing `-` are automatically published as GitHub **Pre-releases** by `.github/workflows/release.yml` and are skipped by GitHub's `/releases/latest` endpoint, so stable users are never auto-prompted to install pre-releases.
  - `internal/updater.CompareVersions` orders pre-releases strictly before their final release (`v0.2.0-alpha.1 < v0.2.0-beta.1 < v0.2.0-rc.1 < v0.2.0`).
- **Mobile releases (iOS & Android, decoupled from desktop):** Desktop `v*.*.*` releases in `.github/workflows/release.yml` build **desktop only** (macOS, Linux, Windows) and never trigger iOS or Android builds. Both mobile apps ship on their own version tracks via `.github/workflows/release-mobile.yml` (`make_latest: false`, so desktop `/releases/latest` is never hijacked):
  - **iOS / TestFlight:**
    - **TestFlight beta iterations:** `ios-vMAJOR.MINOR.PATCH-beta.<n>` (e.g. `ios-v0.2.0-beta.1`, `ios-v0.2.0-beta.2`). All betas in a cycle share `CFBundleShortVersionString = MAJOR.MINOR.PATCH` (`0.2.0`), while CI queries App Store Connect (`scripts/testflight -next-build`) for the highest existing build number and sets `CFBundleVersion = max + 1`. CI automatically sets "What to Test", submits Beta App Review, and distributes to external TestFlight groups (all external groups by default, or `vars.TESTFLIGHT_GROUPS`).
    - **App Store submission candidate:** `ios-vMAJOR.MINOR.PATCH` (no `-beta` suffix, e.g. `ios-v0.2.0`). Select the uploaded build in App Store Connect to submit to the App Store, then bump the iOS marketing version for the next cycle (`ios-v0.2.1-beta.1` or `ios-v0.3.0-beta.1`).
  - **Android:**
    - **Stable APK releases:** `android-vMAJOR.MINOR.PATCH` (e.g. `android-v0.2.0`). Published as a non-latest GitHub Release with `MyCode-<tag>-android.apk` + `SHA256SUMS.txt` and automatically discovered by Android's in-app `CoveAppUpdater` (which paginates past desktop-only releases).
    - **Pre-releases:** `android-vMAJOR.MINOR.PATCH-<channel>.<n>` (e.g. `android-v0.2.0-beta.1`). Published as a GitHub Pre-release (skipped by `CoveAppUpdater` for stable users); `scripts/package-android.sh` encodes channel ordering (`alpha < beta < rc < final`) into `versionCode` so in-place upgrades and Play Store uploads never collide.
    - **Release signing:** Configure `ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`, and `ANDROID_KEY_PASSWORD` secrets so every CI APK shares one signing certificate (required for in-place Android upgrades without uninstalling).
  - **Combined mobile tag (optional):** `mobile-vMAJOR.MINOR.PATCH` builds both Android and iOS together in `.github/workflows/release-mobile.yml`.
  - **Version independence:** Do not try to keep iOS or Android version numbers aligned with frequent desktop `v*.*.*` releases; compatibility is negotiated via runtime API metadata (`host.version`).
- **Local development builds:** Leave `main.version = "dev"`. Never hardcode a release version into Go files, `Info.plist`, or a separate `VERSION` file (updating `CHANGELOG.md` in release commits records human-readable release history and does not change build version injection). Background auto-update checks are disabled automatically on `dev` builds.

### Increment Rules

- **Pre-`1.0.0` (`v0.MINOR.PATCH`):**
  - Bump **`PATCH`** (`v0.1.0` -> `v0.1.1`) for bug fixes, copy/i18n fixes, test/CI fixes, and minor UI polish.
  - Bump **`MINOR`** (`v0.1.0` -> `v0.2.0`) for new user-facing features, new Agent providers, or preference/config changes.
  - Promote to **`v1.0.0`** once core workspace workflows, preferences schema, and auto-updates are stable.
- **Post-`1.0.0` (`vMAJOR.MINOR.PATCH`):**
  - Bump **`MAJOR`** for breaking preference/config migrations or dropped OS support.
  - Bump **`MINOR`** for backward-compatible features.
  - Bump **`PATCH`** for backward-compatible bug fixes and security patches.

### Build Injection & Updater Asset Contract

- Release builds inject the Git tag via `-ldflags "-s -w -X main.version=${TAG}"` (exposed by `mycode --version`, Settings -> General -> Software updates, and `internal/updater`).
- `scripts/package-macos.sh` derives macOS `CFBundleShortVersionString` and `CFBundleVersion` by stripping the leading `v` and any `-prerelease` suffix so `Info.plist` always stays numeric (`X.Y.Z`) for Apple codesigning and notarization.
- `scripts/package-windows.ps1` normalizes Windows installer versions to numeric `X.Y.Z` (MSI) / `X.Y.Z.0` (PE `VERSIONINFO` & Inno Setup), generates a multi-resolution `.ico` from `assets/icon.png` via `scripts/windows/makeico.go`, optionally embeds PE resources via `go-winres`, and builds the portable `.zip`, Inno Setup `-setup.exe`, and WiX v5 `.msi` installers targeting per-user `%LocalAppData%\Programs\MyCode`.
- **Do not rename release artifacts** without updating `.github/workflows/release.yml`, `scripts/package-macos.sh`, `scripts/package-windows.ps1`, and `internal/updater.ExpectedAssetName`:
  - macOS: `MyCode-<tag>-macos-<arm64|amd64>.zip` (in-app updater target, stapled when notarized) and `MyCode-<tag>-macos-<arm64|amd64>.dmg` (manual installer)
  - Linux: `MyCode-<tag>-linux-<amd64|arm64>.tar.gz`
  - Windows: `MyCode-<tag>-windows-amd64.zip` (portable archive & in-app updater target), `MyCode-<tag>-windows-amd64-setup.exe` (Inno Setup installer), and `MyCode-<tag>-windows-amd64.msi` (WiX v5 MSI installer)
  - Headless daemon (`cmd/mycode-serve`, zero GUI dependencies): `mycode-serve-<tag>-<linux|macos>-<amd64|arm64>.tar.gz` and `mycode-serve-<tag>-windows-<amd64|arm64>.zip` (preferred by `scripts/install-serve.sh` and `scripts/install-serve.ps1`, with automatic fallback to desktop archives on older releases)
  - Android: `MyCode-<tag>-android.apk` (Kotlin Jetpack Compose companion app built by `scripts/package-android.sh`, scanned by Android's in-app `CoveAppUpdater`)
  - iOS: `MyCode-<tag>-ios.ipa` (signed via App Store Connect API cloud-managed distribution cert + automatic TestFlight upload & external group distribution when `APPLE_TEAM_ID` and `APPLE_API_KEY_*` secrets are configured) or `MyCode-<tag>-ios-unsigned.ipa` (sideload fallback), built by `scripts/package-ios.sh`
  - Mobile-only releases: `.github/workflows/release-mobile.yml` (`ios-v*.*.*`, `android-v*.*.*`, `mobile-v*.*.*`, or manual dispatch) publishes with `make_latest: false` so desktop `/releases/latest` is never hijacked; desktop `v*.*.*` releases in `.github/workflows/release.yml` build desktop targets only.
  - Checksums: `SHA256SUMS.txt` (required; desktop and Android in-app updaters verify SHA-256 before staging)

### Cutting a Release

Before every release, compare the candidate with the previous published version for each platform being released. Review the changes and run regression checks on existing workflows affected by them before creating or pushing release tags.

If a regression is found, pause the release immediately and try to fix it in a new pull request. Resume the release only after the fix is merged and the regression checks pass on the updated candidate.

Every release across all tracks (`v*.*.*`, `ios-v*.*.*`, `android-v*.*.*`, and `mobile-v*.*.*`) **must** have its own dedicated release commit (`chore(release): <tag>`) that prepends the release notes to `CHANGELOG.md` before tagging. Never attach a release tag directly to a feature, fix, or docs commit.

Use `./scripts/release.sh <tag>` to run verification checks (`gofmt`, `go vet`, `go test`), prepend the release section to `CHANGELOG.md`, create the `chore(release): <tag>` commit, and create the annotated release tag:

```sh
# Preview the CHANGELOG.md entry and release plan without modifying files or git state
./scripts/release.sh --dry-run v0.25.0

# 1. Desktop release (.github/workflows/release.yml)
./scripts/release.sh v0.25.0
git push origin HEAD v0.25.0

# 2. iOS TestFlight beta or App Store release (.github/workflows/release-mobile.yml)
#    Multiple -beta.N tags share one marketing version with auto-incremented ASC build numbers.
./scripts/release.sh ios-v0.6.0-beta.1
git push origin HEAD ios-v0.6.0-beta.1

# 3. Android APK release (.github/workflows/release-mobile.yml)
./scripts/release.sh android-v0.6.0
git push origin HEAD android-v0.6.0

# 4. Combined mobile release (.github/workflows/release-mobile.yml)
./scripts/release.sh mobile-v0.6.0
git push origin HEAD mobile-v0.6.0
```

When `main` requires pull requests, run `./scripts/release.sh --no-tag <tag>` on a release branch, merge the `chore(release): <tag>` PR into `main`, and then create and push the annotated tag on the merged release commit.

## Workspace Shortcuts

Keep global keyboard shortcuts aligned across `internal/ui/app.go` and `main.go`:

| Shortcut | Action |
| :--- | :--- |
| `CmdOrCtrl+T` / `CmdOrCtrl+N` | Open a new blank worktree chat tab in the focused pane |
| `CmdOrCtrl+W` | Close the active tab in the focused pane |
| `CmdOrCtrl+R` | Rename the active tab (`更改标题`) |
| `CmdOrCtrl+\` | Toggle side-by-side split chat panes |
| `CmdOrCtrl+D` | Toggle the right Changes & Diff inspector |
| `CmdOrCtrl+,` | Open or close the Settings page |
| `Ctrl+\`` | Toggle the slide-up `libghostty-vt` terminal tray |
| `Enter` | Submit the active chat composer or new-worktree prompt |
| `CmdOrCtrl+Enter` | Insert a newline in the active chat composer or new-worktree prompt |
| `Escape` | Dismiss open context menus or modals |

## Commands

Run all commands from the repository root:

```sh
# Launch the native desktop app
CGO_ENABLED=0 go run .

# Compile and static-check all packages
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...

# Run all headless UI and component unit tests
CGO_ENABLED=0 go test -v ./...

# Render Light/Dark workspace, split-pane, and context-menu PNG snapshots for visual review
MYCODE_SCREENSHOT_DIR=/tmp/mycode-shots CGO_ENABLED=0 go test -v ./internal/ui
```

## Development & Verification Checklist

1. **Reusable UI first:** Before styling a new control inline in `internal/ui`, check `internal/components` and add a reusable primitive there if it is domain-agnostic.
2. **Test behavior changes with `ui.NewTester`:** Exercise clicks, right-clicks (`tester.RightClick`), tab/pane transitions, and both Light (`ThemeMode = 1`) and Dark (`ThemeMode = 2`) themes.
3. **Avoid brittle wall-clock waits:** Never sleep in tests; assert directly on state after `ui.Tester` input settles.
4. **Verify before finishing:** Always run `CGO_ENABLED=0 go build ./...`, `CGO_ENABLED=0 go vet ./...`, and `CGO_ENABLED=0 go test -v ./...`, and inspect rendered PNG frames whenever changing layout, spacing, overlays, or typography.
