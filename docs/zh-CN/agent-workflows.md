# 多 Agent 任务编排

把可以同时做的工作放在同一层，再让一个任务汇总前面的结果。每个节点对应一个独立会话，可以分别选择 Agent 和模型，也可以在会话里查看工具执行、处理审批或回答问卷。

## 从桌面开始

1. 点击左侧「任务编排」，或在命令面板中搜索「任务编排」。
2. 选择轻量对话或已登记的 Git 项目。轻量对话沿用宿主的普通对话工作目录。选项目时，每个节点从同一基线创建独立的 Git 工作树和分支。普通文件夹不能用作项目编排。
3. 编辑第一个节点，点「添加任务」创建第二个独立节点。为两个节点分别选择 Agent，填写任务指令。
4. 新增一个汇总节点，在「等待以下任务完成」中勾选两个前驱。需要汇总正文时，打开「将所选任务的最终回复传给此 Agent」。只选择依赖时，下游仅等待前驱成功。
5. 设定并行数、Token 和美元预算，点击「运行编排」。选中节点可查看状态、用量和尝试次数，点「打开会话」处理交互。关闭面板后工作流继续运行，从「最近运行」可以返回。点「停止编排」可取消本次工作流。

**工作树之间不会自动合并文件。** 传递结果的开关只影响回复文本。运行结束后可在节点会话中审查和保留改动，自行决定是否合并或删除工作树。

## 可执行示例

[离线草稿功能评审](../examples/parallel-review.json) 在轻量会话中运行。Claude 负责设计评审，Codex 列出异常场景，第三个节点在两者都成功后汇总。运行前确认目标宿主已安装并配置示例中的 Agent。实际调用可能产生费用。

命令行连接已运行的桌面内置远程服务或独立服务。下面假设已配置 `MYCODE_SERVER_URL` 和 `MYCODE_TOKEN`。也可在子命令后指定 `--device` 选择已配对设备。两种二进制文件均支持 `workflow`。

```sh
mycode workflow start --json docs/examples/parallel-review.json
mycode workflow list
mycode workflow show --json "$WORKFLOW_ID"
mycode workflow cancel "$WORKFLOW_ID"
```

将 `WORKFLOW_ID` 设为启动结果中的 `id`。也可用 `mycode workflow start -` 从标准输入读取 JSON。命令行退出不会关闭宿主。设置 `MYCODE_ACCESS=readonly` 会禁止该命令行发起启动和取消操作，该变量只约束本地 CLI。

## 调度规则

| 配置 | 语义 |
| --- | --- |
| `nodes` | 1 至 32 个节点，每项必须包含唯一的 `id`、已注册的 `provider` 和非空 `prompt`。每条指令最多 64 KiB，`model` 可省略。 |
| `repo_id` | 必须精确匹配已登记的 Git 项目 ID。省略时使用轻量对话。 |
| `parallelism` | 每张图默认 2，最多 8。每个宿主同时接受一张活动图。等待审批或问卷的任务占用并行名额。 |
| `depends_on` | 列出直接前驱 ID。提交时检查缺失引用、自依赖、重复边和环。失败分支的后继会跳过，其他独立分支继续。 |
| `include_context` | 默认关闭。开启后按依赖列表顺序附加成功前驱的最终回复，共限 16 KiB，按 UTF-8 边界截短。上游工具日志、思考过程和原始提示不会作为独立字段附加。回复可能包含敏感内容，打开前请确认允许发送给目标 Agent。 |
| `retries` | 额外尝试次数，默认 0，最多 3。运行失败或超时后依次等待 100、200、400 毫秒，退避期间释放并行名额。在同一会话重试并通过 `retry_of` 关联前一次执行。验证失败、策略拒绝、无法保存和用户取消不会自动重试。 |
| `timeout_seconds` | 单次尝试的超时秒数，0 表示不限，最大 86400。包括工作树准备和等待人工交互的时间。普通会话中可查看每次尝试。 |
| `token_budget` 和 `cost_budget_usd` | 作用于整张图，0 或省略表示不限。计入失败和重试的已上报用量。达到任一上限时停止派发并取消仍在执行的节点。 |

**预算依据 Agent 上报的用量执行。** 缺少总 Token 数时使用输入与输出之和。缓存和推理 Token 不重复相加。未上报的美元费用不推算。并发请求、延迟上报和进程取消可能使实际费用超出设置值。最后一个节点完成时才达到上限且没有其他待执行任务时，保留已完成的结果。

## 运行记录与恢复

每个节点复用[任务模型](../execution-model.md)中的 Task、Run 和 Step。工作流记录的 `thread_id` 指向节点会话，`run_id` 指向最近一次运行。自动重试不会为同一节点再建工作树。重试可能重复修改文件或调用外部服务，有副作用的工作建议保留默认的零次重试。

配置目录中的 `preferences.json.workflows.json` 保留最近 20 张图的状态、依赖、节点标题、Agent、用量和会话标识。该文件不保存提示词、回复、工作树路径和原始报错。会话仍按工作区原有规则保存正文，标题和模型名称会显示给已配对的客户端。编辑草稿仅在本次应用运行期间保留。需要重复运行时可保存 JSON 规范。

编排节点由当前宿主直接执行。桌面关闭时不会将这些节点移交给后台 Worker。宿主异常退出后，未完成的记录标为中断，未启动的节点跳过。即使开启普通会话的自动恢复，也不会自动重放编排节点。请先审查已有改动，再决定继续会话或重新提交编排。

## 远程接口

先请求 `GET /api/v1/capabilities`，检查返回的 `capabilities.workflows`。以下路由沿用现有配对认证，JSON 请求体最多 4 MiB。未知字段、重复键和无效图会被拒绝。

| 请求 | 返回 |
| --- | --- |
| `POST /api/v1/workflows` | 接收 [Spec](../../internal/core/workflow/types.go)，返回 202 和初始快照。同一宿主已有活动图时返回 409。 |
| `GET /api/v1/workflows` | 返回 `workflows` 数组，最近运行排在前面。 |
| `GET /api/v1/workflows/{id}` | 返回单张图及节点快照，找不到时返回 404。 |
| `POST /api/v1/workflows/{id}/cancel` | 请求体留空或使用 `{}`，返回 202。取消异步收尾，可再查详情确认。 |

收到 `workflow.updated` 事件后按 `workflow_id` 读取详情，ID 为空时刷新列表。状态和用量由[调度器](../../internal/core/workflow/scheduler.go)计算，宿主通过[工作流服务](../../internal/core/workflow_service.go)管理运行记录。测试可在主仓库执行。

```sh
export CGO_ENABLED=0
go test -count=1 ./internal/core/workflow ./tools/archcheck
go test -count=1 -run '^TestWorkflow' ./internal/core ./internal/remote ./internal/ui
```
