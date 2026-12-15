# MyCode Plugin Wire & Security Specification

This document defines the canonical cross-repository wire protocols and security invariants shared across the MyCode plugin ecosystem (`mycode`, `mycode-server`, and `mycode-app`).

## Maintaining the Go SDK

The Go host owns the shared wire types in [internal/contract](../internal/contract). The [SDK generator](../internal/contract/sdkgen/main.go) publishes selected Go files into [sdk/plugin-go](../sdk/plugin-go), rewriting package names and imports. Both modules stay independently buildable. The generated files are checked in, so plugin authors can install the SDK without the host source tree.

| Contract files | SDK package | Content |
| --- | --- | --- |
| `plugin/policy.go`, `plugin/rpc.go`, `plugin/sidecar.go`, `plugin/extensions.go` | `sidecar` | Runtimes, permissions, JSON-RPC envelopes, errors, event frames, hooks, workspace/session snapshots, scheduled tasks and composer extensions |
| `agentkit/contract.go` | `agentkit` | Provider models, requests, streaming events, commands, questions and quotas |
| `sdui/sdui.go` | `sdui` | Render requests, events, UI trees, patches, localized labels and validators |
| `task/contract.go` | `task` | Task, run, step, usage and status declarations |

After editing a shared contract, run these commands in the host repository. Commit the contract and generated SDK files together. For a task-only change, `go generate ./internal/contract/task` still works.

```sh
export CGO_ENABLED=0
go generate ./internal/contract/...
go test -count=1 ./internal/contract/... ./internal/pluginhost/... ./tools/archcheck/...
(cd sdk/plugin-go && go test -count=1 ./... && go vet ./...)
```

The drift check compares each generated file with its canonical source after generation in memory. Host storage, callbacks, provider implementations, UI builders and transport loops stay outside the generated files. JSON fixtures exercise existing field names and omitted optional fields across module boundaries.

The Go SDK uses `question` for the prompt in an `agent.event` question item. The host also accepts legacy `prompt` and retains native options, input constraints and form metadata. If both are provided, a non-empty `prompt` wins. The SDK keeps the original twelve-field `UIPatch` layout for plugins using positional literals. `sdui.FormPatch` embeds `UIPatch` and adds the host's existing optional `fields` array. Both types encode the same flat JSON object when no fields are supplied.

---

## 1. Canonical Runtime Kinds

`manifest.json` declares `runtime` using one of the following canonical values:

| Value | Tier | Description |
| --- | --- | --- |
| `"in_process"` | L0 | First-party in-process Go adapter or deterministic test double (never `"inprocess"`). |
| `"wasm"` | L1 | Pure-Go `wazero` WebAssembly sandbox (`CGO_ENABLED=0`, 32 MiB memory cap). |
| `"sidecar"` | L2 | Supervised out-of-process binary speaking JSON-RPC 2.0 over stdio. |
| `"acp_spec"` | Declarative | Zero-binary ACP coding agent specification (desktop/client). |
| `"ui_patch"` | Declarative | Zero-binary Arc SDUI patch manifest. |

---

## 2. `.mcpkg` Packaging, Canonical JSON, and Ed25519 Signing

### 2.1 Archive Layout & Hardening
- Format: deterministic `tar.gz` archive (UTC Unix epoch timestamps, lexicographically sorted entries, POSIX `/` separators, file modes masked to `0755`).
- Required root entry: `manifest.json`.
- Optional payload entries: declared `entrypoint` (required for `wasm` and `sidecar`), `agent.brand_svg_file`, and auxiliary assets.
- Prebuilt `.wasm` support (`tools/pluginpack`):
  - If a `wasm` plugin directory contains non-test `.go` files, `pluginpack` compiles it with `GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 go build -buildmode=c-shared -trimpath -ldflags="-s -w"`.
  - If no non-test `.go` files exist, `pluginpack` reads `<pluginDir>/<entrypoint>` directly and requires the 4-byte WebAssembly binary magic header (`0x00 0x61 0x73 0x6d` / `\x00asm`).
- Extraction safety limits enforced before activation:
  - Maximum compressed and decompressed archive size: `64 MiB` (`MaxArchiveBytes`).
  - Maximum archive entries: `2048` (`MaxArchiveFiles`).
  - Rejects path traversal (`..`, `sub/../../escape`), absolute paths (`/etc/passwd`, Windows drive prefixes), backslashes (`\`), NUL bytes, symlinks (`tar.TypeSymlink`), hardlinks (`tar.TypeLink`), duplicate normalized entries (`./foo` and `foo`), and non-regular/non-dir tar node types.

### 2.2 Canonical Manifest JSON & Signature Binding
1. Every non-manifest archive file is hashed with SHA-256 and recorded in `manifest.files_sha256` as `normalized/slash/path -> lowercase-64-hex`.
2. Canonical payload bytes are computed by stripping `signature_hex` and `public_key_hex`, marshaling to JSON, and emitting compact UTF-8 JSON with all object keys sorted lexicographically at every nesting depth (no insignificant whitespace).
3. Ed25519 signs the canonical payload bytes and stores lowercase hex `signature_hex` (64 bytes) and `public_key_hex` (32 bytes) in `manifest.json`.
4. Verification checks:
   - `public_key_hex` is in the trusted keyring (built-in official root key + optional `MYCODE_PLUGIN_TRUSTED_PUBKEYS`).
   - Ed25519 signature verifies over canonical manifest JSON.
   - Extracted payload files match `manifest.files_sha256` 1-to-1 using constant-time digest comparison; shipping payload files without `files_sha256` is rejected (`ErrUnsignedPayload`).

---

## 3. L2 Sidecar JSON-RPC 2.0 Envelope

- **Transport**: newline-delimited JSON-RPC 2.0 (`\n`-terminated UTF-8 JSON objects) over `stdin` (host → plugin) and `stdout` (plugin → host). `stderr` is captured into the host log ring buffer. Maximum single frame size: `16 MiB`.
- **Message schema**:
  ```json
  {
    "jsonrpc": "2.0",
    "id": 1,
    "method": "ui.render_view",
    "params": {},
    "result": {},
    "error": { "code": -32001, "message": "missing permission" }
  }
  ```
  - Requests carry a non-null `id` (number or string) and `method`.
  - Responses carry matching `id` and either `result` or `error` (no `method`).
  - Notifications omit `id` (or set `null`) and carry `method`.
- **Standard & Host Error Codes**:
  - `-32700` Parse Error, `-32600` Invalid Request, `-32601` Method Not Found, `-32602` Invalid Params, `-32603` Internal Error
  - `-32001` Permission Denied, `-32002` Conflict (KV CAS), `-32003` Not Found
- **Lifecycle & Streaming**:
  - Startup handshake: `plugin.init` (optional; `-32601` ignored) followed by mandatory `plugin.health`.
  - Dynamic updates & teardown: `plugin.config_updated` (notification), `plugin.shutdown` (notification/request).
  - Streaming calls pass `stream_id` in `params`; sidecars emit correlated `stream_event` or `agent.event` notifications (`{"stream_id": "...", "payload": ...}`) and honor `stream_cancel`.
- **Reverse Host Callbacks (Plugin → Host)**:
  - `host.log`, `host.config.get`
  - `host.kv.get`, `host.kv.put`, `host.kv.delete` (`kv.storage`)
  - `host.notify` (`notify.send`)
  - `host.workspace.info`, `host.workspace.read_file`, `host.workspace.list_dir` (`workspace.read`)
  - `host.session.info`, `host.sessions.list` (`session.read`)
  - `host.remote.endpoint` (`remote.bridge`), `host.task.dispatch` (`task.cron`)

---

## 4. L1 WebAssembly `"mycode"` Host ABI

### 4.1 Sandbox Constraints
- Runtime: pure-Go `wazero` (`CGO_ENABLED=0`) with `wasi_snapshot_preview1` instantiated with **zero** filesystem mounts, ambient environment variables, or CLI arguments.
- Default limits: `512` Wasm memory pages (`32 MiB`), `2s` per-invocation deadline with `WithCloseOnContextDone(true)`, fresh instance per call, optional `_initialize` reactor startup.

### 4.2 Guest Exports & Memory Calling Convention
- `memory`: exported linear memory (required).
- `alloc(size i32) -> ptr i32` (fallback `malloc`): allocates `inLen` bytes in guest linear memory for request JSON.
- `dealloc(ptr i32, len i32)` (safe fallback for 1-arg `dealloc(ptr i32)` or `free(ptr i32)`): invoked on defer after non-trapping calls while context is still active to release the host-allocated input buffer.
- Entrypoints (`on_workspace_hook`, `render_ui_view`, `handle_ui_event`, `get_ui_patches`, `run_cron`):
  - Signature: `fn(inPtr i32, inLen i32) -> packed i64`
  - Packed result layout:
    - Bit 63 (`(packed >> 63) & 1`): `1` indicates guest error message string, `0` indicates JSON result payload.
    - Bits 32..62 (`(packed >> 32) & 0x7fffffff`): `outPtr` in linear memory.
    - Bits 0..31 (`packed & 0xffffffff`): `outLen` in bytes (`0` means empty result).

### 4.3 Host Imports (Module `"mycode"`)

Non-negative return values (`>= 0`) indicate `HostOK` (`0`) or number of bytes written to `(outPtr, outCap)`. Negative return values are standardized error codes:

| Code | Constant | Meaning |
| --- | --- | --- |
| `0` | `HostOK` | Success |
| `-1` | `ErrCodePermissionDenied` | Missing granted permission or reserved `__host_` KV prefix |
| `-2` | `ErrCodeInvalidInput` | Out-of-bounds memory read/write or malformed JSON |
| `-3` | `ErrCodeNotFound` | KV key or config key not found |
| `-4` | `ErrCodeBufferTooSmall` | Response exceeds guest `outCap` |
| `-5` | `ErrCodeHostBlocked` | Outbound HTTP URL blocked by `allowed_hosts` or SSRF policy |
| `-6` | `ErrCodeInternal` | Host I/O or callback failure |
| `-7` | `ErrCodeConflict` | KV optimistic-concurrency version mismatch |

Exported host functions under module `"mycode"`:

| Import | Signature | Permission | Payload / Behavior |
| --- | --- | --- | --- |
| `host_log` | `(lvlPtr, lvlLen, msgPtr, msgLen i32) -> i32` | none | UTF-8 level & message (capped at 4096 bytes). |
| `host_config_get` | `(keyPtr, keyLen, outPtr, outCap i32) -> i32` | none | Empty key returns full config JSON map; non-empty key returns JSON-encoded value or `-3`. |
| `host_kv_get` | `(reqPtr, reqLen, outPtr, outCap i32) -> i32` | `kv.storage` | Req: `{"collection","key"}`. Resp: `{"value":<b64>,"version":N,"found":true}`. |
| `host_kv_put` | `(reqPtr, reqLen, outPtr, outCap i32) -> i32` | `kv.storage` | Req: `{"collection","key","value":<b64>,"expected_version"?:N,"ttl_seconds"?:S}`. Resp: `{"version":N}`. |
| `host_kv_delete` | `(reqPtr, reqLen i32) -> i32` | `kv.storage` | Req: `{"collection","key"}`. |
| `host_http_request` | `(reqPtr, reqLen, outPtr, outCap i32) -> i32` | `net.http_outbound` | Req: `{"method","url","headers"?:{},"body"?:<b64>,"timeout_ms"?:N}`. Resp: `{"status":N,"headers":{},"body":<b64>}` (body capped at `4 MiB`). |
| `host_notify` | `(reqPtr, reqLen i32) -> i32` | `notify.send` | Req: `{"title","body","tone"?:""}`. |

### 4.4 Outbound HTTP SSRF Baseline
All `host_http_request` calls and redirect hops (max 5 redirects, ambient `Proxy: nil`) enforce:
- Scheme limited to `http` / `https`; embedded URL credentials (`user:pass@host`) rejected.
- Host must match `manifest.allowed_hosts` (exact host or subdomain wildcard `*.example.com` with trailing-dot normalization; `*.example.com` matches `api.example.com` and `api.example.com.`, and rejects `example.com`, `.example.com`, `..example.com`, `badexample.com`, and raw IPs).
- Cloud metadata endpoints (`169.254.0.0/16` including `169.254.169.254` & `169.254.170.2`, `fd00:ec2::254`, `::ffff:169.254.169.254`, `metadata.google.internal`, `metadata.goog`) are **unconditionally blocked** even when `allowPrivate=true`.
- When `allowPrivate=false`, all loopback, RFC 1918, CGNAT (`100.64.0.0/10`), `0.0.0.0/8`, `198.18.0.0/15`, `240.0.0.0/4`, `255.255.255.255`, `::1`, `fc00::/7`, `fe80::/10`, `ff00::/8` (including `ff01::1`), and IPv4-mapped IPv6 encodings (`::ffff:127.0.0.1`) are blocked both on URL validation and on DNS-pinned `DialContext`.

---

## 5. Secrets At-Rest Envelope (`enc:v2:`)

- **Ciphertext Format**:
  ```text
  enc:v2:<base64.RawStdEncoding(nonce_12B || aes256_gcm_ciphertext || gcm_tag_16B)>
  ```
- **Key Custody**: 32-byte master key sourced from environment override (`MYCODE_PLUGIN_SECRETS_KEY` / `MYCODE_SERVER_SECRETS_KEY`, 64-char hex or base64), OS native keychain/DPAPI/Secret Service, or an isolated `0600` vault file.
- **Per-Plugin Isolation (HKDF-SHA256 + AAD)**:
  - Each plugin derives a dedicated 32-byte AES-256-GCM subkey via HKDF-SHA256 scoped to its `pluginID` (client salt `"mycode-plugin-secrets-v2"`, info `"plugin:<pluginID>"`).
  - GCM seals the JSON secret map with per-plugin Associated Authenticated Data (`"mycode-plugin-secrets:v2:<pluginID>"`), ensuring ciphertexts copied into another plugin's database row or altered by even a single bit fail authentication.
- **Legacy Compatibility & UI Masking**:
  - Legacy `enc:v1:` envelopes (direct master key, nil AAD) remain transparently decryptable and automatically upgrade to `enc:v2:` on next secret write.
  - Secret schema fields are stripped from plaintext config storage and returned to UI clients as `"••••••••"`; submitting the mask or empty string preserves the existing stored secret.

---

## 6. Conformance Verification

Cross-repo golden security conformance vectors live in [`internal/pluginhost/conformance_vectors_test.go`](../internal/pluginhost/conformance_vectors_test.go) and validate the SSRF matrix, canonical JSON + Ed25519 signing, `enc:v2:` HKDF+AAD isolation, and `.mcpkg` archive hardening.
