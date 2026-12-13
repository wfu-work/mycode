# Tool Guard (`mycode-tool-guard`)

Official MyCode L1 WebAssembly (`wazero`, 32 MiB memory cap, zero filesystem/env access) reference plugin.

## Capabilities

- **`pre_tool_use` (Fail-Closed)**:
  - Blocks destructive commands (`rm -rf /`, `git push --force`, `mkfs.*`, raw disk writes, SQL `DROP TABLE/DATABASE`).
  - Blocks accidental credential exposure (`AKIA...`, `sk-...`, `ghp_...`, `github_pat_...`, PEM private keys).
  - Appends risk annotations for elevated-risk commands (`sudo`, `curl | sh`, `git reset --hard`, `npm publish`, `kubectl delete`) while **never bypassing MyCode's interactive human ApprovalGate**.
- **`pre_prompt` (Fail-Closed)**:
  - Prevents leaking private keys or API credentials in user prompts before forwarding to coding agents.
- **Arc SDUI Views**:
  - Full-pane tab page (`guard`) & Settings tab (`rules`) featuring a live Policy Dry-Run Simulator.
  - Compact `sidebar.footer.widgets` status pill.

## Build Wasm Module

```sh
cd plugins/tool-guard-wasm
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -ldflags="-s -w" -o tool-guard.wasm .
```
