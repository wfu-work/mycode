# 工作区协议 v1

本目录维护主机、控制台和移动端共享的工作区协议。协议版本独立于应用版本。

- [OpenAPI 3.1](v1/openapi.json) 覆盖配对、快照、配额、线程、任务、工作流、设备推送设置、消息队列、审批、分页差异、插件能力、插槽和事件。范围限于这些操作及客户端共用字段。中继在路径前拼接 `/h/{relayHostID}`。
- [SSE 数据](v1/events.schema.json) 对应 `/api/v1/events`。普通帧的 `id` 等于 `seq`，事件名等于 `kind`。重连时 `since` 优先于 `Last-Event-ID`。收到 `resync_required` 时以 `latest_seq` 重置游标并重新获取快照，允许游标回退。客户端应忽略未知事件。
- [SDUI](v1/sdui.schema.json) 定义工作区插件插槽和递归节点。Go 测试用主机的节点登记表及树校验器验证示例。
- [共享样例](v1/workspace-v1.json) 使用虚构凭证，各客户端按支持的功能读取对应片段。控制台为每份本地配置保留随机 `client_id`。同一配置重新配对会替换旧令牌，其他配置的配对保持有效。

`GET /api/v1/threads/{id}/task` 只返回执行摘要。后端缺少该能力时返回 501，找不到线程时返回 404，错误正文为含 `error` 字符串的 JSON 对象。已获 `session.read` 的插件可从 `host.session.info` 的可选 `task` 字段读取同一模型。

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
| `quotas` | 请求账号配额。旧后端可能返回空列表 |
| `thread_pagination` | 使用 `tail` 和 `before`，单页上限见 `limits.max_thread_tail` |
| `diff_pagination` | 使用 `file`、`offset` 和 `limit`，单页上限见 `limits.max_diff_page_lines` |
| `event_replay` | 断线后携带游标，按 SSE 恢复流程处理 |

错误可附带稳定的 `code`。缺失或未知时按 HTTP 状态处理，保留 `error` 展示给用户。遇到 `workspace_stale` 时重开工作区，`desktop_run_pending` 时先用桌面恢复，`queue_context_lost` 时提示用户重新添加附件或引用。客户端不应自动重发已提交的消息。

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
