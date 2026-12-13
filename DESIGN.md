---
name: "MyCode Design System"
version: "1.0"
spec: "https://getdesign.md/"
description: "Self-contained calm monochrome desktop design system for MyCode, a pure-Go multi-agent Git worktree workspace built on MyGo native UI."

colors:
  light:
    stage: "oklch(97.8% 0 0)"
    background: "oklch(100% 0 0)"
    surface: "oklch(100% 0 0)"
    surface-muted: "oklch(96.2% 0 0)"
    surface-hover: "oklch(15% 0 0 / 0.045)"
    surface-active: "oklch(15% 0 0 / 0.08)"
    border: "oklch(92.5% 0 0)"
    border-subtle: "oklch(95.5% 0 0)"
    border-strong: "oklch(82% 0 0)"
    text: "oklch(15% 0 0)"
    text-secondary: "oklch(46% 0 0)"
    text-muted: "oklch(56% 0 0)"
    link: "oklch(49% 0.11 255)"
    unread: "#005FCC"
    primary-bg: "oklch(22% 0 0)"
    primary-text: "oklch(100% 0 0)"
    success: "oklch(50% 0.12 162)"
    warning: "oklch(55% 0.12 68)"
    danger: "oklch(53% 0.18 10)"
  dark:
    stage: "oklch(16.5% 0 0)"
    background: "oklch(19% 0 0)"
    surface: "oklch(21.5% 0 0)"
    surface-muted: "oklch(25.5% 0 0)"
    surface-hover: "oklch(96% 0 0 / 0.055)"
    surface-active: "oklch(96% 0 0 / 0.095)"
    border: "oklch(29.5% 0 0)"
    border-subtle: "oklch(25.5% 0 0)"
    border-strong: "oklch(40% 0 0)"
    text: "oklch(96% 0 0)"
    text-secondary: "oklch(77% 0 0)"
    text-muted: "oklch(64% 0 0)"
    link: "oklch(76% 0.09 250)"
    unread: "#75B8FF"
    primary-bg: "oklch(93% 0 0)"
    primary-text: "oklch(19% 0 0)"
    success: "oklch(79% 0.14 162)"
    warning: "oklch(83% 0.12 78)"
    danger: "oklch(71% 0.155 8)"
  brand:
    claude: "oklch(64% 0.14 38)"
    antigravity: "oklch(58% 0.15 245)"
  tab-swatches:
    blue: "#3B82F6"
    purple: "#A855F7"
    pink: "#EC4899"
    red: "#EF4444"
    orange: "#F97316"
    yellow: "#EAB308"
    green: "#22C55E"
    teal: "#14B8A6"
    slate: "#94A3B8"

typography:
  font-sans: "Inter, Hiragino Sans GB, PingFang SC, system-ui, sans-serif"
  font-mono: "SF Mono, Menlo, Monaco, Consolas, monospace"
  weights:
    regular: "300 (calibrated for CoreText smoothing to match Arc 400)"
    medium: "400 (calibrated for CoreText smoothing to match Arc 500)"
  tracking:
    body: "-0.10px"
    heading: "-0.25px"
  scale:
    micro: "11px"
    caption: "12px"
    body: "13px"
    title: "14px"
    heading: "15px"
    hero: "16px-18px"

rounded:
  xs: "5px"
  sm: "8px"
  control: "10px"
  card-sm: "12px"
  menu: "14px"
  panel: "16px"
  surface: "20px"
  pill: "999px"

spacing:
  unit: "4px"
  xs: "4px"
  sm: "8px"
  md: "12px"
  lg: "16px"
  xl: "22px"
  xxl: "28px"

elevation:
  resting: "0 1px 2px rgba(0, 0, 0, 0.055)"
  thumb: "0 1px 2px rgba(0, 0, 0, 0.075)"
  composer: "0 6px 20px rgba(0, 0, 0, 0.055)"
  floating: "0 12px 32px rgba(0, 0, 0, 0.055)"
  modal: "0 16px 40px rgba(0, 0, 0, 0.055)"

motion:
  ease-enter: "cubic-bezier(0.16, 1, 0.3, 1)"
  ease-standard: "cubic-bezier(0.22, 1, 0.36, 1)"
  duration-fast: "150ms"
  duration-standard: "200ms"
  duration-considered: "360ms"
---

# MyCode Design System

Authoritative visual design specification for MyCode, implemented natively in Go under `internal/components/`.

## 1. Visual Theme & Atmosphere

- **Design Language:** Calm Monochrome Precision — quiet, restrained, airy, and tool-first. Chrome stays visually silent so code diffs, agent reasoning traces, tool logs, and approval gates command immediate attention.
- **Chromatic Discipline:** Base UI surfaces, borders, text, and primary buttons are strictly achromatic neutrals calibrated in perceptual OKLCH space. Color is reserved exclusively for functional signals: links, semantic states (`success`, `warning`, `danger`), diff additions/deletions, agent provider marks, and explicit user-applied tab tags.
- **Generous Sculptural Geometry:** Instead of tight, sharp IDE boxes, MyCode pairs soft, consistent radii (`10px` controls, `14px` menus, `16px` cards, `20px` composer/modals, `999px` pills) with generous internal padding (`12–28px`) and breathing room around centered reading columns.
- **Calm Motion:** Micro-interactions feel tactile and unhurried—subtle opacity/background shifts (`150–200ms`), smooth spring-like disclosure curves (`cubic-bezier(0.16, 1, 0.3, 1)`), and zero distracting bounce, glow, or decorative gradients. Always honor reduced-motion system preferences.
- **Rendering Target:** MyGo GPU-accelerated native UI (`github.com/egoist/mygo/ui`) compiled with `CGO_ENABLED=0`, maintaining full Light and Dark theme parity.

## 2. Color Palette & Roles

All colors are defined in OKLCH space in `internal/components/theme.go` (`components.NewPalette(dark bool)`). Feature views in `internal/ui` must never hardcode raw hex or RGB colors—always read semantic fields from `components.Palette`.

### Surface & Neutral Hierarchy

Surfaces step smoothly through four luminance tiers so containment is legible without heavy shadows:

| Token | Light Mode | Dark Mode | Role |
| :--- | :--- | :--- | :--- |
| `Stage` | `oklch(97.8% 0 0)` | `oklch(16.5% 0 0)` | Recessed backing canvas for sidebars, tab strips, onboarding backdrop, and settings nav |
| `Background` | `oklch(100% 0 0)` | `oklch(19% 0 0)` | Primary reading canvas for chat transcripts, settings body, diffs, and terminal logs |
| `Surface` | `oklch(100% 0 0)` | `oklch(21.5% 0 0)` | Elevated cards, composer, secondary buttons, active nav pills, floating menus, and modals |
| `SurfaceMuted` | `oklch(96.2% 0 0)` | `oklch(25.5% 0 0)` | User chat bubbles, segmented tracks, inset parameter boxes, branch pills, and selected onboarding cards |
| `SurfaceHover` | `Text @ 4.5%` | `Text @ 5.5%` | Quiet hover fill on ghost buttons, menu items, and inactive rows |
| `SurfaceActive` | `Text @ 8%` | `Text @ 9.5%` | Pressed/toggled icon buttons and open cascading submenu triggers |
| `Border` | `oklch(92.5% 0 0)` | `oklch(29.5% 0 0)` | Standard 1px hairline outline for cards, inputs, secondary buttons, menus, and modals |
| `BorderSubtle` | `oklch(95.5% 0 0)` | `oklch(25.5% 0 0)` | Low-contrast dividers between panes, header rules, setting rows, and tool-call rows |
| `BorderStrong` | `oklch(82% 0 0)` | `oklch(40% 0 0)` | Hovered interactive borders, unchecked checkbox/radio outlines, and focused split-pane accents |
| `Text` | `oklch(15% 0 0)` | `oklch(96% 0 0)` | Primary ink (avoids harsh pure `#000000` in light mode and pure `#FFFFFF` glare in dark mode) |
| `TextSecondary` | `oklch(46% 0 0)` | `oklch(77% 0 0)` | Secondary descriptions, menu icons, inactive navigation labels, suggestion text |
| `TextMuted` | `oklch(56% 0 0)` | `oklch(64% 0 0)` | Input placeholders, durations, shortcuts (`⌘W`, `⌘R`), timestamps, and subtle metadata |

### Actions, Semantic Tones & Swatches

| Token | Light Mode | Dark Mode | Usage |
| :--- | :--- | :--- | :--- |
| `PrimaryBg` / `PrimaryText` | `oklch(22% 0 0)` / `oklch(100% 0 0)` | `oklch(93% 0 0)` / `oklch(19% 0 0)` | Solid high-contrast monochrome primary CTAs (`Send`, `Approve`, `Create PR`, `Start`), active switches, checked checkboxes |
| `Link` | `oklch(49% 0.11 255)` | `oklch(76% 0.09 250)` | Markdown hyperlinks and their inline icons, plus pull request links in the transcript |
| `Success` / `SuccessBg` | `oklch(50% 0.12 162)` / `11%` | `oklch(79% 0.14 162)` / `14%` | Ready status pills, passed tool checkmarks, diff `+` additions |
| `Warning` / `WarningBg` | `oklch(55% 0.12 68)` / `12%` | `oklch(83% 0.12 78)` / `14%` | `Waiting` / `Needs input` badges, permission banners, modified file indicators |
| `Danger` / `DangerBg` | `oklch(53% 0.18 10)` / `11%` | `oklch(71% 0.155 8)` / `14%` | High-risk approval labels, diff `-` deletions, destructive actions (`Delete Worktree`) |

- **Agent Provider Marks:** Preserve native SVG brand colors and gradients, including Claude coral and the Codex blue gradient. Monochrome marks inherit the theme foreground (`Text`) via `currentColor`. Use the same foreground for dark marks that lose contrast in dark mode.
- **Tab Color Swatches:** 10 circular options (`None` + Blue, Purple, Pink, Red, Orange, Yellow, Green, Teal, Gray), rendered strictly as a `2–2.5px` top edge accent and `7px` leading dot on the tagged tab.

## 3. Typography Rules

- **UI Sans (`components.UIFont`):** Bundled official Inter v4 (`Inter-Light`, `Inter-Regular`, `Inter-Medium`, `Inter-SemiBold`) with CJK and native system-ui fallbacks.
- **Monospace (`components.MonoFont`):** `SF Mono, Menlo, Monaco, Consolas, monospace` — reserved for Git branches, worktree paths, file paths, `+N -M` diff counters, tool durations (`0.9s`), shell commands, keycaps (`⌘`, `↵`, `⌘K`), and terminal output.
- **Strict Two-Weight Hierarchy (Arc UI):** Never use `Semibold (600)` or `Bold (700)` in UI views. Because macOS CoreText font smoothing renders ~0.5–1 step heavier than web antialiased text, MyCode maps Arc's two weights to semantic tokens in `internal/components/theme.go`:
  - `components.WeightRegular` (`300`): body prose, descriptions, inactive sidebar/nav labels, Markdown text.
  - `components.WeightMedium` (`400`): buttons, tabs, active nav/sidebar items, section headings, modal titles, badges, and key labels. Hierarchy comes from size, ink contrast (`Text` vs `TextSecondary` / `TextMuted`), and spacing rather than bold weight.
- **Tracking & Tabular Numerals:** Body applies subtle negative tracking (`components.TrackingBody`), headings `14–18px` apply `components.TrackingHeading`, and changing/aligned counters (`+N -M`, file/group counts, sizes, progress) enable `s.FontFeatures(components.TabularNums)` (`tnum`).
- **Type Scale:** Sizes are measured at 100% zoom. The default appearance setting scales the `13px` body size to `14px`.
  - `11px`: micro metadata — branch pills, diff counts, keycaps, section captions (`Tab color`), CLI tags, terminal lines.
  - `12px`: buttons, tabs, sidebar thread titles, status pills, setting descriptions, tool rows.
  - `13px`: chat prose, user bubbles, composer input, context menu items, setting row titles, onboarding option titles.
  - `14px–15px`: brand mark (`MyCode`), modal titles, section headings (`Settings`).
  - `16px–18px`: onboarding step headings and empty new-chat hero titles.
- **Truncation Rule:** Single-line titles, tabs, and list rows must apply `.SingleLine()` and `.MinWidth(0)` inside flex rows so long text elides cleanly without colliding with trailing badges or buttons.

## 4. Component Stylings

Reusable primitives live in `internal/components/` and establish MyCode's visual vocabulary:

- **Buttons (`internal/components/button.go`):**
  - `PrimaryButton` / `PrimaryKeycapButton`: solid monochrome (`PrimaryBg` + `PrimaryText`), `RadiusControl (10px)`, `Padding(6, 13)`, border-first at rest with subtle `ShadowSoft` on hover (`88%` opacity). Never use gradients.
  - `SecondaryButton`: `Surface` fill, `1px Border`, `RadiusControl (10px)`, hover transitions to `SurfaceMuted` + `BorderStrong` + `ShadowSoft`.
  - `GhostButton` / `IconButton`: transparent at rest, `SurfaceHover` on hover, `SurfaceActive` when toggled on; icon buttons are `28×28` (`8px` radius) with explicit accessibility labels.
- **Surfaces (`internal/components/surface.go`):**
  - `Card`: `Surface` fill, `1px Border`, `RadiusPanel (16px)`, zero resting shadow (shadows are reserved for floating layers).
  - `Inset`: `SurfaceMuted` fill, `1px BorderSubtle`, concentric `10px` radius — used for key-value approval parameters, expanded tool outputs, and collapsed resolved gates.
  - `ComposerSurface`: `Surface` fill, `1px Border`, `RadiusSurface (20px)`, diffused `composer` shadow (`0, 6, 20`).
  - `Divider`: `1px` full-width `BorderSubtle` rule.
- **Controls (`internal/components/controls.go`):**
  - `Segmented`: `SurfaceMuted` track (`11px` radius, `3px` padding) with a raised `Surface` active thumb (`8px` radius, `1px BorderSubtle`, `ShadowThumb`) driven by a zero-bounce spring. Labels keep constant `WeightMedium` with zero press-scale so only the highlight and ink color shift. Set `stretch=true` to distribute equally (sidebar filter bar) and `stretch=false` to hug compact labels (`Unified | Split`, `Light | Dark | System`).
  - `Switch`: `40×22` pill toggle (`PrimaryBg` when on, `ControlTrack` when off) with a `16×16` circular thumb (`ControlThumb` / `ControlThumbOn` + `ShadowThumb`).
  - `StatusPill` & `Badge`: full-pill (`999px`) tinted semantic capsules (`WarningBg`, `SuccessBg`, `SurfaceMuted`).
  - `Keycap`: `5px` radius monospace cap (`⌘`, `↵`, `⌘K`), with an inverted translucent variant inside dark primary buttons.
  - `RemovableChip`: full-pill `Surface` tag with `1px Border` and trailing `×` for `@file` composer citations.
  - `SearchInput` / `TextField`: `10px` radius, `1px Border`, `Surface` or `Background` fill with muted placeholder; pointer focus elevates the border to `BorderStrong` without drawing a focus halo.
  - `NavItem` & `SettingRow`: Settings navigation pill (`Surface` + `1px Border` + `ShadowSoft` when active) and two-column setting row (`title + muted description` left, control slot right, `16px` vertical padding, `1px BorderSubtle` bottom rule).
- **Floating Overlays (`internal/components/menu.go`, `modal.go`):**
  - `MenuCard`: `14px` radius, `6px` padding, `1px Border`, floating shadow (`0, 12, 32`).
  - `MenuItem` / `MenuSubmenuTrigger`: concentric `8px` radius rows (`Padding(7, 10)`), leading `14px` icon, `13px` label, trailing muted shortcut (`⌘W`, `⌘R`) or chevron (`>`).
  - `ColorSwatches`: `20×20` circular hit targets with a `1.5px` selection ring in `pal.Text` around a `12px` inner dot.
  - `Modal`: centered dialog panel (`RadiusSurface 20px`, `20px` padding, `1px Border`, modal shadow) over a `28%` black scrim, dismissible with `Escape`.
- **Workspace & Agent Patterns (`internal/ui/`):**
  - **Multi-Tab Strip:** `40px` `Stage` bar; active tabs connect seamlessly to `Background` with `10, 10, 0, 0` top corners and side hairlines; pinned tabs group left with a quiet pin icon; right-click opens the floating context menu with 4-direction split submenu and color swatches.
  - **Inline Agent Blocks:**
    - *Reasoning Block:* quiet ghost toggle (`Thought for Xs >`) revealing a `2px` left-bordered trace.
    - *Tool Call Group:* collapsible `Card` listing tool icon, action label, monospace duration, and green checkmark; clicking rows expands an `Inset` detail box.
    - *Inline Diff Card:* `Card` with pill file tabs, bounded `190px` GPU-rendered `editor.DiffView`, and pinned approval footer (`Nothing is merged until you approve.` + `Reject` / `Approve`).
    - *Approval Gate Card:* `Card` with warning hand header + risk badge, monospace command headline, `Inset` parameter table, and `Deny` / `Always allow` / `Approve ↵` footer; collapses into a compact `Inset` summary once resolved.
  - **First-Launch Onboarding:** Centered `520px` elevated card on `Stage` with 2-step pill indicator (`1 · Language`, `2 · Agents`), radio language cards (defaulting to Follow System), and multi-select agent cards with `20×20` monochrome checkboxes.

## 5. Layout Principles & Spacing

- **Base Grid:** Strict `4px` spacing increments (`4, 8, 12, 16, 20, 22, 28px`).
- **Primary Workspace Shell:** Nested `ui.Split` layout:
  1. **Left Sidebar (`260px`, resettable):** `54px` header, search + filter bar, repo-grouped thread list, `38px` footer with runtime indicator + hook trigger + Settings gear.
  2. **Center Chat Area (flexible):** 1 pane by default. Each pane can split horizontally (`ui.SplitPercent`) or vertically (`ui.SplitVerticalPercent`) at an initial `50/50` ratio. Each pane has its own `40px` tab bar, `44px` thread subheader, centered scrollable chat stream (`MaxWidth(740)`), optional `200px` slide-up `libghostty-vt` terminal tray, and pinned bottom `ComposerSurface`.
  3. **Right Changes Inspector (`410px`, collapsible via `⌘D`):** `54px` header with `Unified | Split`, `MaxHeight(136)` changed files list, active file bar with `+ Quote in chat`, full-height `editor.DiffView`, and worktree lifecycle footer.
- **Settings Layout:** Full-window layout with `60px` header (`Back` + `Settings` left, `310px` `Search settings ⌘K` right), `236px` `Stage` left nav column, and `MaxWidth(760)` scrollable right column (`Padding(28, 44)`) separated by clean `32px` section gaps.
- **Baseline Alignment:** In split-pane chat mode, blank "New Chat" tabs pin their composer to the bottom so left and right pane composers align on the exact same baseline.

## 6. Depth, Elevation & Shapes

- **Border-First Separation:** Structural panes meet at crisp `1px BorderSubtle` lines; elevation shadows are reserved exclusively for floating or raised controls.
- **Radius Scale:**
  - `5–6px`: keycaps, mini tab close buttons, checkboxes.
  - `8–10px`: buttons, icon buttons, segmented thumbs, inputs, nav items, top corners of tabs.
  - `12–14px`: sidebar thread items, inset boxes, onboarding choice cards, floating context menus.
  - `16–20px`: agent cards, modals, floating composers (`20px`), user chat bubbles (`18px`), onboarding card (`20px`).
  - `999px`: status pills, badges, switches, radio buttons, color swatches.
- **Z-Index Layers:**
  - `0`: workspace split panes and standard content.
  - `90`: transparent click-away menu backdrop (`MenuBackdrop`).
  - `100`: primary floating context menu (`MenuCard`).
  - `105`: cascading submenu (`tab-menu-submenu`).
  - Dialogs use `ui.DialogBase` above all workspace layers.

## 7. Responsive & Adaptive Behavior

- **Minimum Window Size:** `880×580` DIPs (default launch size `1320×840`).
- **Compact Split-Pane Adaptation:** When multiple chat panes are open (`len(Panes) > 1`), composers automatically hide decorative `⌘ ↵` keycaps, shorten repo/agent labels (`api-server`, `claude`), and use compact primary CTA labels (`Start`) so controls never collide at ~500px pane width.
- **Viewport Clamping:** Context menus clamp inside window bounds via `components.ClampPosition`, and submenus automatically flip to the left side when opening right would clip the window edge.
- **Wrapped Diffs:** Both inline and inspector `editor.DiffState` enable `Wrap: true` so long source lines remain legible in narrow panes.
- **Theme & Locale Parity:** Every frame resolves `components.NewPalette(dark)` and applies `c.SetTheme(components.UITheme(pal))` so native MyGo widgets match both Light and Dark themes. All UI copy comes from `internal/i18n` (`en` and `zh-Hans`) and must fit cleanly without clipping in both languages.

## 8. Do's and Don'ts

- **Do:** Reuse and extend `internal/components` for any generic control needed in more than one view.
- **Do:** Keep primary CTAs solid monochrome (`PrimaryButton`) and reserve color strictly for links, status, diffs, provider icons, and explicit tab tags.
- **Do:** Visually inspect rendered Light/Dark and EN/ZH frames via `MYCODE_SCREENSHOT_DIR` whenever modifying layouts, overlays, or typography.
- **Don't:** Use decorative gradients, neon glows, saturated accent sidebars, or heavy drop shadows.
- **Don't:** Import MyCode domain types (`Thread`, `ChatTab`, `Repo`) into `internal/components`.
- **Don't:** Render unbounded `FitContent` diffs inside chat turns—bound inline diff height so `Reject / Approve` and downstream approval gates stay visible.
- **Don't:** Omit unique `c.Key(...)` calls on dynamic list rows, tabs, or multi-pane widgets.

## 9. Agent Prompt Guide

When prompting a coding agent to build or refine UI in MyCode:

> Follow `DESIGN.md` and `AGENTS.md`. Build in pure Go (`CGO_ENABLED=0`) using MyGo native UI (`github.com/egoist/mygo/ui`) and compose from `internal/components` (`NewPalette`, `PrimaryButton`, `SecondaryButton`, `GhostButton`, `IconButton`, `Card`, `Inset`, `ComposerSurface`, `Segmented`, `Switch`, `NavItem`, `SettingRow`, `StatusPill`, `MenuCard`, `Modal`). Preserve the calm monochrome OKLCH aesthetic across Light and Dark modes, keep all user-facing strings localized in `internal/i18n/locales/{en,zh-Hans}.json`, assign unique `c.Key(...)` values for multi-pane/list elements, and verify with `CGO_ENABLED=0 go test -v ./...`.
