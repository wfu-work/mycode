# 工作区服务与执行边界

桌面端和独立服务共用 [core.Workspace](../../internal/core/workspace.go) 接口。第三阶段把项目选择、会话读取、Agent 配置和任务执行规则集中到四个进程内服务。已有的启动命令、配置目录、SQLite 版本 2 和 `workspace-v1` 保持不变。本阶段无需额外迁移。旧版用户可参阅[工作区升级指南](workspace-upgrade.md)。

## 按职责修改代码

| 需要修改的行为 | 共享入口 | 宿主保留的职责 |
| --- | --- | --- |
| 注册项目、默认项目、分支与工作树路径 | [WorkspaceService](../../internal/core/workspace_service.go) 和 [PrepareThread](../../internal/core/thread_plan.go) | 桌面选择当前项目。引擎提交目录变更并执行 Git 操作。 |
| 会话分页、任务摘要、单会话插件快照 | [SessionService](../../internal/core/session_service.go) | [桌面适配器](../../internal/ui/session_service.go) 在 UI 回调内截取目标消息。引擎在读锁内完成同一操作。 |
| 模型目录、权限、启动参数 | [AgentService](../../internal/core/agent_service.go) 和 [Catalog](../../internal/core/agent_catalog.go) | 各宿主提供自己的注册表、运行器和 Hook 服务。桌面补充代理环境、交接上下文和终端设置。 |
| 预留、执行、取消、收尾与队列推进 | [TaskService](../../internal/core/task_service.go) 和 [lifecycle](../../internal/core/lifecycle/state.go) | 宿主负责写入检查点、应用变更和更新界面。后台 Worker 负责持久化事件日志。 |

项目目录采用写时复制。项目顺序决定默认项目，精确 ID 优先于其他项目的同名显示名称。更新失败时，引擎恢复上一个可用目录。会话查询先按 ID 选择目标，再复制目标页及可能继续变化的用量记录。补读历史、计算摘要在 UI 回调或引擎读锁结束后执行。HTTP 查询要求精确 ID，只有插件遥测允许回退到当前或首个会话。

跨会话并行、任务依赖、重试和预算由[任务编排](agent-workflows.md)统一管理。调度器只依赖标准库和任务契约，通过宿主已有的会话接口启动节点。

## 一轮任务如何结束

1. 宿主为新执行分配独立的控制句柄。桌面本地任务在后台等待检查点写入，用户仍可取消。主存储提交失败会阻止启动，已提交但 JSON 镜像待补写时允许继续。
2. 运行器启动期间发出的审批和问卷会等到控制句柄就绪再交付。审批和阻塞问卷使会话进入 `waiting`。回答一个请求后，仍有请求挂起就继续等待。
3. 每个执行只接受一次结束事件。先收到错误再收到普通完成时，保留失败结果。取消后旧回调不能修改下一轮。后台 Worker 等待进程退出后再释放日志，日志缺少终止帧时按中断处理。
4. [WorkspaceEvents](../../internal/core/workspace_events.go) 在下一轮开始前发布 `thread.finished`，携带 `thread_id`、`run_id`、`status` 和 `outcome`。已接入插件的宿主使用同一份完成记录构造 `on_turn_completed`。运行中追加指令被拒绝且下一轮已开始时，先把未送达的指令放回队首。
5. 只有正常完成、没有待处理请求、队首未暂停且宿主未关闭时，队列才自动前进。失败、取消、中断或未解决的交互会暂停后续任务。恢复草稿与附件限制见[任务执行模型](../execution-model.md)。

工作区事件共享序号和重放机制。桌面发送刷新提示，同一会话的连续文本提示可在 80 毫秒内合并。独立服务发送的增量正文逐条保留。两种载荷沿用原有客户端约定。新增事件应从 `WorkspaceEvents` 发出，[架构检查](../../tools/archcheck/host_calls_test.go) 会拦截直接调用事件总线或从 UI 直接启动运行器的常见写法。

## 插件契约与验证

共享类型由 [internal/contract](../../internal/contract) 维护。生成器把 Task、SDUI、Sidecar 和 AgentKit 四组定义同步到 Go SDK 的七个文件。SDK 保持独立模块，兼容旧版 `UIPatch` 和问题字段。修改协议时请一起提交生成结果，详见[协议维护说明](../plugin-wire-spec.md#maintaining-the-go-sdk)。

在主仓库根目录执行以下命令。双宿主用例使用模拟运行器和临时配置目录。

```sh
export CGO_ENABLED=0
go generate ./internal/contract/...
go test -count=1 ./internal/contract/... ./tools/archcheck ./internal/core/...
go test -count=1 -run 'Test(TaskServiceBothHosts|SessionServiceBothHosts|AgentServiceBothHosts|StaleDesktopRefusesLocalLaunch)' ./internal/ui
(cd sdk/plugin-go && GOWORK=off go test ./...)
make test-plugins
```

## 单会话快照开销

2026 年 12 月 16 日在 Apple M4、macOS arm64 上测量。目标会话只有一条消息，另一个运行中会话包含 10,000 条消息。将同一基准放入上一阶段检查点 `a2fea4f` 对比，每次读取的分配量从 7,286,944 字节降至 2,672 字节。当前实现把无关会话缩短为 10 条时仍分配 2,672 字节。读取最近 25 条消息时，含 100 条和 10,000 条常驻消息的会话均分配 32,832 字节。这里测量的是每次操作的内存分配量，未包含冷历史的磁盘读取和渲染。

```sh
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkSessionSnapshotDesktop$' -benchtime=100x -benchmem -count=3 ./internal/ui
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkThreadPage$' -benchtime=20x -benchmem ./internal/core
```
