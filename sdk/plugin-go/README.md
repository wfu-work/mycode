# MyCode Plugin SDK for Go

The standalone SDK targets Go 1.24 or later and uses the standard library. Plugin authors can import its packages without checking out the desktop app or running any code generator.

| Package | Use |
| --- | --- |
| `sdui` | Build native pages and slots with 32 UI primitives. Validate trees and patches, localize labels and describe injected form fields with `FormPatch`. |
| `sidecar` | Serve JSON-RPC 2.0 over stdio. Register hooks and composer extensions, stream events, and call permission-gated host methods through `HostClient`. |
| `agentkit` | Implement `AgentHandler` and call `MountAgent` to expose provider discovery, models, commands, streaming, approvals, questions and quota reporting. |
| `task` | Read Task, Run, Step and Usage from `HostClient.SessionInfo` with the `session.read` permission. The optional `Task` pointer may be nil on older hosts. Restored queued drafts require confirmation. |
| `plugintest` | Validate manifests and exercise sidecars, agents and UI handlers over in-memory pipes. |

Use named fields in struct literals so optional additions remain source-compatible. Existing hooks may assign strings directly to `HookRequest.Stage`. The SDK also provides constants such as `sidecar.HookPrePrompt` and the `sidecar.ValidHookStage` helper.

## Testing

Run from the SDK module directory.

```sh
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go vet ./...
```

The checked-in generated files come from the host wire contracts. For changes in the MyCode repository, see the [generation instructions](../../docs/plugin-wire-spec.md#maintaining-the-go-sdk) and the [execution model](../../docs/execution-model.md).
