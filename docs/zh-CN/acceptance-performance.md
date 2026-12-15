# 工作区稳定性验收与性能实测

2026 年 12 月 15–16 日在 Apple M4、macOS arm64 上执行。存储格式升级至 SQLite 版本 2，HTTP 和事件契约保持 `workspace-v1`。生产配置未执行迁移，实际升级和降级步骤见[工作区升级指南](workspace-upgrade.md)。

## 第一阶段 · 稳定性验收

| 场景 | 核对结果 |
| --- | --- |
| 旧版数据 | 在临时目录复制会话索引和相关消息文件。两次运行迁移，检查 SQLite 完整性，按会话顺序、消息数量和规范化字段比对 3 个会话的 8 条消息。数据库、JSON 镜像和独立降级导出均一致，源文件 SHA-256 未变。副本已清理。 |
| 迁移失败与进程崩溃 | [存储测试](../../internal/storage/messages_test.go)验证版本 1 里有损坏记录时整体回滚。分别在事务提交前、提交后且镜像写入前退出子进程，验证锁释放、未提交写入回滚和镜像重建。 |
| 任务中断 | [子进程测试](../../internal/core/execution_crash_test.go)在合成运行器回复中、第二条消息已确认排队后强制终止进程。重启保留已保存的部分回复和消息 ID，原任务标为中断，队列暂停。连续 20 次通过。 |
| 双宿主同步 | [回环联测](../../internal/ui/workspace_stream_recovery_test.go)通过临时 HTTP 服务连接桌面适配器与独立引擎。断开连接后顺序重放 300 个增量和结束事件，超过 5,000 条缓冲容量后重新获取快照。Android 客户端分别执行改名、重连和游标重置，桌面客户端回读最终结果。 |
| 旧消息与分页 | [历史测试](../../internal/ui/history_test.go)覆盖首尾、跨页和未知游标，确认打开标签保留原始工具详情、未保存回复和用量。[HTTP 测试](../../internal/ui/remote_history_projection_test.go)验证模型更新与完整读取的消息、时间线和 Markdown 图片一致。 |
| 移动与服务端 | Android 90 项常规测试和 1 项独立回环测试通过。iPhone 18 Pro 模拟器（iOS 27.3）69 项通过，使用 URLSession 测试数据验证半帧断线与恢复。服务端通过原生、WASM、SDK 和插件检查。审计日期分组在 UTC、上海和纽约三个时区验证。 |

这里的网络故障由本机连接关闭、截断帧和事件溢出触发。未接入公网中继、付费模型或物理手机，也未做物理断电实验。原始会话、设备凭据和测试令牌均未放入仓库。

## 第二阶段 · 性能

| 场景 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 48 个未打开的会话，每个 128 条消息，启动读取 | 19.49 ms | 3.16 ms |
| 同一启动读取，每次分配 | 22.52 MB | 1.01 MB |
| 2,048 条消息，修改末条并提交，含兼容镜像 | 10.05 ms | 2.18 ms |
| 同一提交，每次分配 | 27.55 MB | 2.52 MB |
| Git 热刷新，24 个已改文件和 1 个新增文件 | 236–240 ms | 7.83–7.85 ms |
| Diff 从第 1,200 行偏移处读取 50 行 | 200–205 ms | 7.11–7.63 ms |
| 上述分页的 Git 进程调用数 | 26 | 1 |
| 一万条消息的桌面标量信号同步 | 15.63 μs | 0.56 μs |
| 一万条消息跳滚 60 次后保留的 Markdown 缓存条目 | 335 | 6 |
| SSE 重放 5,000 个事件的响应写入次数 | 5,001 | 80 |

存储结果使用相同的合成文本和本地磁盘，在升级前后交替各测三轮，每轮八次，表中取中位数。启动计时仅包括存储读取，不含首次迁移、窗口绘制、模型启动和 Git 扫描。末条提交在写入缓存预热后计时。分配量为 Go 基准的 B/op，按十进制 MB 换算，不代表进程常驻内存。实际会话含复杂工具输出和大量用量记录时，耗时会变化。

Git 基准使用独立测试仓库和预热缓存，每轮五次，共两轮。每次请求发起新的工作区状态检查，按对象 ID 缓存原始内容，按内容复用行差异计算结果。两个缓存各有 12 MiB 预算。较早请求仍在运行时，较晚的读取也必须看到中间发生的编辑，见[并发回归测试](../../internal/core/diff_status_test.go)。

已载入的 100 条和 10,000 条消息会话各取最后 25 条，独立引擎两种情况均分配 32,832 字节、51 次。未加载的历史通过 SQLite 按需查询。消息写入比较缓存的估算预算为 16 MiB，淘汰后依赖数据库比较。修改时仍需比较已加载的行。桌面端只保留挂载行的显示状态，滚动一帧的耗时变化很小。详见[长对话渲染测试](../chat-performance.md)。

SSE 合并传输写入，保留每个事件的序号和帧边界。读取批次最多 128 条，缓存达到 16 KiB 或本批结束就刷新。表中统计响应写入调用，网络分包由运行环境决定。

## 复测

在主仓库根目录运行。Android 联测需要相邻的移动端仓库及已缓存的 Gradle 依赖。测试以临时配置和合成运行器执行。

```sh
export CGO_ENABLED=0
go build ./...
go vet ./...
go test -count=1 ./...
make test-plugins
python3 -B contracts/sync.py
MYCODE_ANDROID_PROJECT="$PWD/../mycode-app/android" go test -count=1 ./internal/ui -run '^Test(WorkspaceStreamBothHosts|AndroidWorkspaceLoopback)$'
(cd ../mycode-app/android && ./gradlew testDebugUnitTest --offline --no-configuration-cache --max-workers=2)
(cd ../mycode-server && make gate-all)
go test -run '^$' -bench '^BenchmarkWorkspace' -benchmem -benchtime=8x -count=3 ./internal/storage
go test -run '^$' -bench '^BenchmarkWorktreeDiff$' -benchmem -benchtime=5x -count=2 ./internal/core
go test -run '^$' -bench '^BenchmarkThreadPage$' -benchmem -benchtime=100x ./internal/core
go test -run '^$' -bench '^BenchmarkWorkspaceSSEReplay$' -benchmem -benchtime=10x ./internal/remote
go test -run '^$' -bench '^BenchmarkChatHistory$' -benchmem -benchtime=60x -count=3 ./internal/ui
```

iOS 可在 Xcode 中打开 `mycode-app/ios/MyCodeMobile.xcodeproj`，选择 MyCodeMobile 和已安装的 iPhone 模拟器，关闭并行测试后运行测试套件。
