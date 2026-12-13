# MyCode Plugin SDK for Go (`sdk/plugin-go`)

Zero-external-dependency, pure-Go (`CGO_ENABLED=0`) SDK for building MyCode plugins:

- **`sdui`**: All 29 Arc SDUI native GPU UI primitives, fluent node builders, `UIPatch`, `ThemeOverride`, and structural/protected-surface validators.
- **`sidecar`**: JSON-Line JSON-RPC 2.0 over stdio server with concurrent dispatch, streaming notifications, graceful shutdown, and reverse `HostClient` callbacks (`host.log`, `host.config.get`, `host.kv.*`, `host.notify`, `host.workspace.*`).
- **`agentkit`**: Idiomatic `AgentHandler` contract that mounts all 11 MyCode `agent.provider` JSON-RPC methods (`agent.describe`, `agent.detect`, `agent.probe_auth`, `agent.list_models`, `agent.list_commands`, `agent.interactive_spec`, `agent.run_start`, `agent.resolve_approval`, `agent.resolve_question`, `agent.steer`, `agent.stop_task`, `agent.cancel`, `agent.close_thread`, `agent.probe_quota`).
- **`plugintest`**: Contract compliance harness for validating `manifest.json` files and exercising live sidecar/agent/UI handlers over in-memory pipes.
