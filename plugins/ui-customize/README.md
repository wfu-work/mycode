# Workspace Branding & Layout (`mycode-ui-customize`)

Official MyCode zero-binary declarative `ui_patch` reference plugin.

## Patches Included

1. **`rename-projects`**: Renames the sidebar `Projects` section to `Workspaces` (`工作空间` in `zh-Hans`).
2. **`hide-chats`**: Hides the standalone `Chats` section in the sidebar.
3. **`brand-theme`**: Applies constrained brand customization (`MyCode Studio` title, footer label, and Light/Dark link accents) while preserving Arc OKLCH monochrome surfaces and contrast guardrails.

## Safe Mode & Granular Controls

- Toggle individual patches (`rename-projects`, `hide-chats`, `brand-theme`) directly from **Settings -> Plugins -> Workspace Branding & Layout**.
- Enable **Safe Mode** in Settings (or launch with `--safe-mode`) to bypass all patches and restore default MyCode surfaces immediately.
- Immutable host security surfaces (`security:*`, including ApprovalGate and Permission Review modals) cannot be patched or hidden.
