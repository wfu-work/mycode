# 工作区协议 v1

本目录维护主机、控制台和移动端共享的工作区协议。协议版本独立于应用版本。

- [OpenAPI 3.1](v1/openapi.json) 覆盖配对、快照、配额、线程、交接、附件、任务、工作流、设备推送设置、消息队列、审批、分页差异、插件能力、插槽和事件。范围限于这些操作及客户端共用字段。中继在路径前拼接 `/h/{relayHostID}`。
- [SSE 数据](v1/events.schema.json) 对应 `/api/v1/events`。普通帧的 `id` 等于 `seq`，事件名等于 `kind`。重连时 `since` 优先于 `Last-Event-ID`。收到 `resync_required` 时以 `latest_seq` 重置游标并重新获取快照，允许游标回退。客户端应忽略未知事件。
- [SDUI](v1/sdui.schema.json) 定义工作区插件插槽和递归节点。Go 测试用主机的节点登记表及树校验器验证示例。
- [共享样例](v1/workspace-v1.json) 使用虚构凭证，各客户端按支持的功能读取对应片段。控制台为每份本地配置保留随机 `client_id`。同一配置重新配对会替换旧令牌，其他配置的配对保持有效。

`GET /api/v1/threads/{id}/task` 只返回执行摘要。后端缺少该能力时返回 501，找不到线程时返回 404，错误正文为含 `error` 字符串的 JSON 对象。已获 `session.read` 的插件可从 `host.session.info` 的可选 `task` 字段读取同一模型。

`GET /api/v1/models?provider=codex` 返回按桌面端顺序排列的模型列表。已有会话附加 `thread_id`，新建项目任务附加 `repo_id`，快速对话省略两者。主机从已有记录解析目录，两个 ID 互斥。桌面端刷新模型后发送 `models.changed`，事件的 `payload.provider` 指定需要刷新的智能体。移动端仅在选择器打开时重新查询，失败时保留同一主机和工作区的上次结果，首次失败或旧版主机使用快照中的 `agents[].models`。

## 下一步建议

活动会话的详情请求可附加 `include_next_prompt=1`。只有最新页且末条普通回复成功、无待处理操作、存在可用候选时才返回 `next_prompt`。按 `message_id` 匹配末条助手消息，结合 `run_id` 和主机、会话、事件流标识去重。按顺序展示最多三条纯文本，采纳只填入空草稿。旧主机或最新详情缺少字段时清空预览。列表快照、历史分页和事件不含建议，不能用它们的字段缺失清除当前建议。建议不写入会话历史。

## 能力与降级

配对后用设备令牌访问 `GET /api/v1/capabilities`。响应中的 `protocol_version` 与 OpenAPI 版本一致。旧主机返回 404 或缺少某项能力时，客户端可仅使用基础接口。401 表示需要重新认证。

| `capabilities` 字段 | 客户端行为 |
| --- | --- |
| `task` | 拉取只读任务、运行、步骤和用量 |
| `workflows` | 列出、读取、创建和取消工作流。节点的 `thread_id` 关联原有会话与审批 |
| `workflow_queue` | 支持排队和优先级 |
| `workflow_pause` | 暂停新节点及自动重试。活动节点照常处理，读取 `paused` 判断是否暂停 |
| `workflow_resume` | 继续暂停中的图或从可恢复的终态检查点续跑 |
| `workflow_events` | 接收 `workflow.updated` 和 `workflow.finished`，以主机最新快照为准 |
| `workflow_apns` | 本次配对已注册且开启工作流 APNs 通知，主机已配置投递。避免与本地提醒重复 |
| `queue` | 结合线程的 `can_manage_queue` 展示提升、发送和移除操作 |
| `models` | 打开模型选择器时获取当前工作区的模型及推理强度 |
| `quotas` | 请求账号配额。旧后端可能返回空列表 |
| `thread_pagination` | 使用 `tail` 和 `before`，单页上限见 `limits.max_thread_tail` |
| `diff_pagination` | 使用 `file`、`offset` 和 `limit`，单页上限见 `limits.max_diff_page_lines` |
| `event_replay` | 断线后携带游标，按 SSE 恢复流程处理 |
| `stream_id` | 用快照里的事件流标识配合游标重连 |
| `message_assets` | 使用助手消息 `assets` 里的资源标识和展示信息 |
| `submission_status` | 向当前工作区查询同一配对设备的提交回执 |
| `submission_ids` | 新建会话、发送文本或附件、确认交接时使用稳定的 `request_id` |
| `handoff` | 允许预览并创建交接会话 |
| `handoff_preview_id` | 确认时回传预览的 `preview_id` |

错误可附带稳定的 `code`。缺失或未知时按 HTTP 状态处理，保留 `error` 展示给用户。遇到 `workspace_stale` 时重开工作区，`desktop_run_pending` 时先用桌面恢复，`queue_context_lost` 时提示用户重新添加附件或引用。客户端不应自动重发已提交的消息。

## 消息资源

会话详情中的助手消息可附带 `assets`。原始 Markdown 继续保留，代码围栏内的示例、用户输入和未结束的指令不会创建资源。客户端在正文中匹配 `markup` 所指的整行，按 `kind` 选择本机渲染方式。`visualization` 包含 `id`、可选标题 `title` 和布局 `mode`。客户端把 `id` 当作不透明标识。旧主机没有结构化字段时仍可解析旧版独立行。

图表经 `GET /api/v1/threads/{id}/messages/{message}/visualizations/{visualization}` 读取。可选 `theme=dark`。响应是供隔离容器展示的纯文本，配对令牌只用于原生客户端请求。主机重新检查指定助手消息是否声明了该资源。`version` 表示已归档的内容摘要，`bytes` 为原始 HTML 的字节数。摘要不能代替资源 ID 访问内容。

持久化工作区在助手回复完成并写入时，按消息中的顺序最多尝试归档 16 个不同图表。仅接受工作树内、最多 1 MiB 的独立 HTML 文件，工作区归档正文合计上限为 128 MiB。相同内容共用一份正文。移除最后一个引用后清理正文。无归档时按当前工作区文件读取，其内容可能改变或失效。代码文件、下载链接和外部资源不会随图表复制。

## 提交、交接和断线恢复

主机也会在工作区快照提供 `submission_ids` 和 `stream_id`。缺少这些字段时，客户端可继续按原格式发送。旧客户端无需补充字段。新建和交接仍返回 201 和会话对象，消息仍返回 202 和用户消息。已保存的提交即使在启动运行器时失败，也会返回原对象和 `submission`，避免调用方因丢失 ID 而重复提交。

| `submission.state` | 客户端处理 |
| --- | --- |
| `created` | 已创建会话，未记录首轮运行 |
| `accepted` | 已接收，可能仍在排队。最终执行结果从会话读取 |
| `created_only` | 已建会话，首条消息未提交。在该会话中继续 |
| `start_failed` | 运行已记录，启动失败。打开原会话查看失败详情 |
| `unknown` | 从中断前的保存记录恢复，刷新会话核对状态 |

每次操作生成一个随机 `request_id`，建议使用 UUID，最多 128 字节。主机以工作区、配对设备、操作和标识去重。文本和附件共用消息操作。响应丢失时按原样重发，同一标识返回原 `thread_id` 和可选 `run_id`，并标记 `replayed`。请求内容不同会返回 409 和 `request_conflict`。若主机无法确认上次提交是否保存，返回 409 和 `submission_pending`，客户端应刷新核对，避免自动重跑。显式重试已失败的运行应更换标识并传入 `retry_of`。

持久化工作区将摘要、标识和结果保存在本机 SQLite 中，提交记录不含提示文本、附件或输出，也不进入旧版 JSON 导出。预留记录先于派发写入，保存会话或队列的事务同时标记对应记录。临时工作区只在当前服务进程中去重。控制台和连接旧版主机的手机在当前客户端内保留未确认请求的标识。

持久化主机在快照中给出 `submission_scope`，标识当前配对和配置。手机按连接地址、设备与该标识隔离本地待确认记录，发送前只保存摘要、操作、请求 ID 和创建时间。最多保留 128 条，超过 7 天的记录不再参与恢复。重建客户端后通过 `GET /api/v1/submissions/{action}/{request}` 核对发送结果。`action` 为 `create`、`message` 或 `handoff`，带附件发送也使用 `message`。查询无需重新提交内容，成功时返回 `Submission`。其他设备或不存在的请求返回 404，结果不确定时返回 409。查询失败时先核对原会话，客户端不会自动重新派发。

使用 `POST /api/v1/threads/{id}/handoff/preview` 预览，确认时在同一输入上加上返回的 `preview_id` 和本次 `request_id`，提交到 `POST /api/v1/threads/{id}/handoff`。提示、附带历史、目标模型、权限或已选差异变化时，409 和 `handoff_changed` 表示需要重新预览并确认。先识别业务码，再按 HTTP 状态兜底。

事件游标由 `stream_id` 和 `event_seq` 共同确定。连接事件流时通过查询参数传回 `stream_id` 及 `since`，也可用 `Last-Event-ID` 传序号。新旧流标识不同，即使序号相同也要刷新。移动端和控制台收到 `resync_required` 后重拉工作区、活动会话和工作流，桌面订阅直接接收新快照。未提供流标识的旧客户端继续使用原有序号回放。

## 工作流同步

启动时发送 `WorkflowSpec`。查询返回的 `Workflow` 不含提示词、回复、工作目录和底层错误。暂停、恢复、取消的请求体都可以留空或使用 `{}`。暂停和恢复返回 202 与快照，取消返回 202 与 `{"ok":true}`。断线或冲突后重新读取工作流，避免自动重放写请求。暂停已结束的图返回 409 和 `workflow_not_pausable`。恢复条件不满足时返回 409 和 `workflow_not_resumable`。

`workflow.updated` 携带 `workflow_id`，空 ID 表示刷新完整列表。节点的 `thread.finished` 事件携带 `source="workflow"`，客户端据此刷新会话并跳过普通回合通知。之后在同一会话手动发送的消息不带此标记。每次新提交的终态还会发送 `workflow.finished`，载荷见 [WorkflowFinished](v1/openapi.json)。同一个工作流续跑后可能再次结束，按配对设备、工作流 ID 和 `finished_at` 区分通知。初次拉取历史时不补发旧提醒。重连沿用 SSE 游标，遇到 `resync_required` 同时重拉工作区和工作流。

`POST /api/v1/devices/push-tokens` 可独立更新布尔值 `workflow_notifications`。新配对默认关闭，省略时保留原设置。关闭它不清除审批和 Live Activity 的令牌。直推主机仅向已开启提醒的设备发送 `MYCODE_WORKFLOW`，附加本次配对的 `device_id`。客户端在跳转前核对配对身份，打开后重新读取详情。

## 修改与验证

在主机仓库根目录运行以下命令。Python 依赖仅用于契约检查。

```sh
python3 -m venv /tmp/mycode-contracts
/tmp/mycode-contracts/bin/python -m pip install -r contracts/requirements.txt
/tmp/mycode-contracts/bin/python -B -m unittest discover -s contracts
/tmp/mycode-contracts/bin/python contracts/verify.py --base HEAD
CGO_ENABLED=0 go test -count=1 ./internal/remote
```

v1 允许新增操作和可选字段。CI 在合并请求中与目标分支的基准提交比较，在主分支推送时与推送前的提交比较。检查保留现有路径、类型、枚举、必填字段和参数，并用新定义重验旧样例。语义变化仍需人工审查。破坏性变更应通过新主版本并行发布。

三个仓库并排检出时，运行 `python3 contracts/sync.py` 比较主机原件与三个测试资源及校验和。可用 `--app` 和 `--server` 指定其他检出路径。修改原件后运行 `python3 contracts/sync.py --write` 并一并提交各仓库更新。各消费方 CI 只核对本仓库的 SHA-256 和运行本地模型测试，独立检出即可工作。跨仓库升级时需要额外运行上述同步检查来发现落后于主机的副本。

## 历史搜索、性能采样与项目记忆

以下接口沿用设备配对认证。旧主机返回 404 或 501 时，手机保留本地标题和命令搜索，隐藏不可用的扩展。旧客户端可以继续使用原有的快照、会话详情和 SSE 接口。

- `POST /api/v1/search` 接收 `{"query":"关键词"}`。按会话顺序返回最多 40 条结果，每个会话保留最新的匹配消息 ID 和节选。搜索范围为消息正文、附件摘要、改动文件路径和公开的命令记录。不会在工作目录递归扫描源文件。每页最多 96 条，HTTP 搜索超时为 12 秒。查询词不放在 URL。
- `GET /api/v1/diagnostics` 返回主机 MyCode 进程的累计 CPU 时间和采样时刻，单位均为纳秒。用两次 CPU 时间差除以采样间隔算出单核使用率，多核并行可超过 100%。计数回退或 CPU 时间为负数时跳过该区间。`heap_bytes` 是 Go 堆对象字节数。`running` 和 `waiting` 统计会话，`queued` 统计排队消息。手机单独测量请求往返时间。
- `GET /api/v1/repos/{id}/memory` 只接受已注册项目的精确 ID。`PUT` 同一路径需带 `previous` 原文和 `text` 新值，最多 2000 个 Unicode 码点。传空字符串并保存可清空。原文不匹配时返回 409，重新打开总览后核对新值。内容保存在本地工作区，配对设备可读写。备注会包含在同项目 Agent 交接的预览中，确认交接后随请求发给目标 Agent。请勿保存密钥。普通快照和其他项目不携带备注。

流式消息更新仅在当前会话有足够的历史、两条尾部 ID 与消息总数一致时使用小页合并。缺少重叠或检测到回退时读取常规 20 条，切换主机后丢弃旧请求结果。完成、审批、重连等事件独立触发校准。手机的会话文件列表随历史分页扩展，图表使用消息资源 ID，未加载的历史需要展开更早的消息。
