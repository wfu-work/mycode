# 桌面工作区保存性能对比

> 本文保留移除 JSON 兼容逻辑之前的测量结果。当前版本只提交 SQLite，读写和备份行为见[工作区升级指南](workspace-upgrade.md)。以下历史数据包含当时的文件导出成本，复测当前版本时不再产生旧文件。

2026 年 12 月 18 日在 Apple M2、macOS arm64、Go 1.27.3 上实测。比较同一工作区第四阶段改动前后的代码，基线包含前三阶段改动。使用临时目录和合成会话，未迁移用户数据。

## 测量结果

当前会话固定为 1 条消息。另一个会话从 100 条增加到 50,000 条时，调整字号所需的同步分配量保持在 25–26 kB，之前会增加至约 64 MB。队列保存也不再复制另一个会话的消息。

| 操作 | 另一会话消息数 | 优化前 ms/次 | 优化后 ms/次 | 耗时比（前 / 后） | 优化前 kB/次 | 优化后 kB/次 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 字号同步 | 100 | 0.0351 | 0.0082 | 4.3× | 168.0 | 25.4 |
| 字号同步 | 10,000 | 2.7026 | 0.0089 | 302.9× | 12,833.5 | 25.6 |
| 字号同步 | 50,000 | 13.9990 | 0.0303 | 461.9× | 64,033.5 | 25.5 |
| 队列同步 | 100 | 0.0336 | 0.0096 | 3.5× | 168.5 | 29.2 |
| 队列同步 | 10,000 | 2.7628 | 0.0111 | 248.2× | 12,833.7 | 29.1 |
| 队列同步 | 50,000 | 13.9119 | 0.0264 | 527.8× | 64,033.8 | 28.8 |
| 字号含落盘 | 100 | 0.4295 | 0.3471 | 1.2× | 185.5 | 43.9 |
| 字号含落盘 | 10,000 | 8.8165 | 0.3808 | 23.2× | 12,849.5 | 42.3 |
| 字号含落盘 | 50,000 | 147.4954 | 0.3503 | 421.1× | 101,890.6 | 42.6 |

[基准代码](../../internal/ui/workspace_save_bench_test.go)用 `longTranscript` 构造全部已加载的短消息。优化前后分别编译测试程序，交替执行 6 轮，奇数轮先测旧版，偶数轮先测新版。表中取各轮单次均值的中位数，耗时比用未取整数据计算。分配量按十进制换算，不能推算进程常驻内存。

- **字号同步、队列同步**每轮各执行 25 次。阻挡后台写入，交替调用 `SetFontSize` 或修改一条排队消息后调用 `publishQueue`，只计入调用线程构造快照和入队等工作，排除绘制与磁盘等待。
- **字号含落盘**每轮执行 15 次。先完整保存一次，再用无窗口模式同步执行 `SetFontSize`，计入 SQLite 事务和旧版 JSON 导出。计时后重读 JSON，核对字号、会话数和历史长度。首次导入和关闭保存不计时。
- 小数据量下磁盘波动明显。100 条场景的含落盘耗时在旧版为 0.406–0.516 ms，新版为 0.326–1.043 ms。表中的倍数只适用于对应场景，不能推算整帧或应用整体速度。

## 保存与兼容约定

- [保存入口](../../internal/ui/app_persistence.go)每次都提交完整的会话索引。设置和索引变更使用 `SaveSettings`。消息、排队草稿或恢复信息变化时，调用 `saveThreads` 并传入所有受影响的会话。启动任务和确认提交使用不可合并的 `saveThreadAfter` 等待落盘。
- [待写队列](../../internal/ui/workspace_save.go)按会话保留最近一次消息快照和对应的历史偏移。省略会话消息会保留旧数据，显式空消息会清空相应范围。事务回滚后，下次保存会重试待写版本。早到的写入确认不能删除后续修改。
- 沿用[现有存储格式和提交约定](../../internal/storage/workspace.go)。SQLite 提交成功后即可确认。旧版 JSON 导出失败时，后续成功提交会补写副本。未修改的导入会话保留原始工具详情。
- 这一阶段的保存成本仍随会话数量增长，后续对会话内部的增量保存见[超长会话自身修改的性能对比](workspace-tail-performance.md)。需要修复数据的迁移、显式 `SavePreferences` 和退出前的最终保存继续执行完整检查点。

## 复测

在主仓库根目录运行。前两条基准命令各测当前版本一次。做配对对比时，两个版本使用同一份基准文件、同一台机器和相同参数，交替执行上述轮次。`make bench-performance` 会将这两项纳入常规离线基准，每项执行三轮。

```sh
export CGO_ENABLED=0 GOMAXPROCS=2 GOPROXY=off
go test -run '^$' -bench '^BenchmarkWorkspaceSaveDispatch$' -benchmem -benchtime=25x ./internal/ui
go test -run '^$' -bench '^BenchmarkWorkspaceSettingsCommit$' -benchmem -benchtime=15x ./internal/ui
go test -count=10 -run 'Workspace|PersistenceCoalescing|DeferredHistory|StaleDesktop|SubmissionBothHosts|ReceiptCheckpoint|StartupLoads|SQLiteOnlyWorkspace' ./internal/ui ./internal/storage
make bench-performance
```

[增量保存回归用例](../../internal/ui/workspace_delta_test.go)同时核对 SQLite 和旧版 JSON，覆盖跨会话合并、确认顺序、回滚重试、延迟加载、旧配置导入、后台回复、镜像修复和关闭前的最后一次修改。
