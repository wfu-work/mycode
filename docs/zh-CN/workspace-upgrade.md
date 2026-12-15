# 工作区架构与升级指南

桌面端和独立服务都能打开原有配置目录。**一个配置目录同时只能由一个宿主写入**。需要手机连接正在使用的桌面时，开启桌面内置远程服务即可。若要同时运行独立服务，请通过 `MYCODE_HOME` 指定另一个目录。两个目录独立保存会话和配对状态。

## 离线备份与回滚

在首次打开待升级配置之前，停止所有宿主和后台写入。使用**新版** `mycode-serve` 备份。备份会申请独占锁并直接复制文件，避免提前打开或迁移数据库。恢复路径必须是源目录以外、父目录已存在的全新目录。以下示例中 `profile-copy` 是准备好的测试副本。

```sh
MYCODE_HOME="$PWD/profile-copy" ./bin/mycode-serve workspace backup --out "$PWD/before-upgrade"
./bin/mycode-serve workspace restore --from "$PWD/before-upgrade" --out "$PWD/rollback-copy"
MYCODE_HOME="$PWD/rollback-copy" /path/to/previous/mycode
```

备份目录包含版本为 1 的 `manifest.json` 和 `workspace/`。仅复制设置、SQLite 主库和现存 WAL 或回滚日志、分文件会话、工作流摘要及其私有检查点、草稿和模板。恢复时重新扫描允许的文件，逐一核验 SHA-256，拒绝未知清单版本、异常路径、符号链接、损坏内容以及已存在的目的目录。请等待命令成功退出后再启动宿主，遇到中断请换一个新目录重新恢复。

**备份未加密，可能包含对话、提示词、回复和私有配置。** 请离线保管并确认来源可信。校验和仅用于检查内容与清单是否一致。不要在备份目录内增加额外文件。项目源码、工作树、附件、独立配对文件、插件数据库、后台日志和中继服务器数据需要另外备份，恢复后可能需要重新配对。旧版本只应打开它所支持格式的副本。回滚不会合并升级后产生的新消息，请保留原目录并单独导出需要的记录。

如果没有升级前的备份，下面的 `workspace export` 可将当前会话写出为旧 JSON 格式。更多验收范围及发布条件见[第七阶段验收与发布回滚](release-readiness.md)。

## 升级前后

1. 先让桌面端处理完未确认的后台任务，关闭旧版桌面端和独立服务。旧版本不会检查新目录锁。建议先备份整个配置目录，尤其是附件、配对文件和插件数据。
2. 新版读取旧的单文件或分文件 JSON，首次保存时自动迁移。已有的版本 1 SQLite 数据库会在新版首次打开时升级，请在打开之前备份。也可以在宿主停止时运行 `mycode-serve workspace migrate`。该命令会提交当前工作区，重复执行不会重复导入线程。
3. 启动一个宿主，核对项目、历史消息和队列。重启恢复的草稿需要逐条确认。包含附件或插件上下文的草稿需重新补充上下文。后台任务尚未由桌面确认时，独立服务会对冲突操作返回 409。请先关闭独立服务，再用桌面恢复。
4. 若要降级，先停止宿主，使用新版命令将当前会话和设置导出到**尚不存在的目录**，然后给旧版单独指定该目录。保留原目录，方便重新打开新版。请勿让旧版直接改写已迁移目录中的镜像。

下列命令使用同一份已经复制好的测试配置。将 `profile-copy` 换成实际副本目录。两个二进制都支持 `workspace` 子命令。

```sh
MYCODE_HOME="$PWD/profile-copy" ./bin/mycode-serve workspace migrate
MYCODE_HOME="$PWD/profile-copy" ./bin/mycode-serve workspace export --out "$PWD/legacy-copy"
MYCODE_HOME="$PWD/legacy-copy" /path/to/old/mycode
```

导出内容为 `preferences.json` 和 `threads/*.json`。导出不会复制项目源码、附件、SSH 密钥、配对凭据、插件数据库或后台任务日志，也不会改写工作树路径。旧版会忽略不认识的字段。退回旧版后产生的新消息不会自动合并进原目录。导出的历史可能包含私有内容，请妥善保管。

## 运行与持久化边界

四个共享服务的职责、任务状态、事件顺序与 SDK 验证命令见[工作区服务与执行边界](workspace-services.md)。

| 模块 | 责任 |
| --- | --- |
| [core.Workspace](../../internal/core/workspace.go) | 两种宿主共同实现工作区接口。共享项目选择、线程创建规则、原始 Diff 分页、执行状态和事件游标。 |
| [桌面适配器](../../internal/ui/remote_bridge_adapter.go) | 在 UI 线程投影实时状态，保留窗口、草稿和编辑器对象的所有权。按提交顺序在后台持久化独立快照。 |
| [独立引擎](../../internal/core/engine.go) | 管理运行器、线程和队列，执行新消息前保存检查点。独立插件主动调度需显式开启。 |
| [storage](../../internal/storage/workspace.go) | 管理配置目录锁、SQLite 版本、修订号、事务和 JSON 镜像。桌面后台 Worker 使用任务日志，不持有工作区写锁。 |
| [remote](../../internal/remote/workspace_stream.go) | 处理鉴权、HTTP、SSE 和回退策略。控制台和移动端通过[共享契约](../../contracts/README.md)检查兼容性。 |
| [任务模型](../execution-model.md) | 以会话为 Task，按执行尝试和步骤统计。依赖限于会话内的串行顺序，插件可按权限读取摘要。 |
| [桌面领域模块](../../internal/ui) | chat 处理时长格式，diff 压缩和恢复快照，plugins 管理视图请求有效期，usage 聚合用量。依赖检查禁止这些模块反向引用 UI 根包。 |

主存储是 `preferences.json.sqlite`，启用 WAL 和完整同步。**数据库版本 2** 将每个会话的消息按顺序拆成独立行，使用消息 ID 索引定位分页游标。版本 1 的消息解析、写入新表、清空旧列和提升版本号在同一事务内完成。任一会话损坏时回滚整次升级。跨端协议仍为 `workspace-v1`。

启动时恢复各分栏当前显示的会话，以及需要处理后台运行、恢复、审批或 PR/CI 状态的会话。其余会话先读最近 8 条正文和较早的用量摘要。桌面切换到旧标签时，后台读取剩余消息并保留最新回复和草稿。独立服务和桌面远程接口按请求读取更早的分页，显式导出始终读取完整工作区。

写入时核对修订号，保留尚未加载的历史，仅更新内容或位置改变的消息行。JSON 兼容镜像仍按会话整份生成，修改超长会话仍有磁盘写入成本。降级请使用独立的导出目录。保留原数据库及其 WAL、SHM 文件，直接复制运行中的单个数据库文件可能遗漏已提交的内容。详见[稳定性验收与性能实测](acceptance-performance.md)。

## 故障处理

| 现象 | 含义与处理 |
| --- | --- |
| `cannot lock workspace` | 先检查其他宿主是否占用该目录。锁由操作系统在进程退出时释放，保留锁文件是正常行为。请勿通过删除锁文件绕过检查。 |
| `workspace changed since it was loaded` | 已拒绝过期快照。保留尚未保存的内容，再重新打开工作区。 |
| `workspace.save_failed` | 主事务失败，检查磁盘和权限。失败时不推进已保存消息的指纹。 |
| `workspace.mirror_pending` | 主事务已提交，JSON 镜像需要修复。解决写入问题后再次保存或运行迁移命令。避免重复发起任务。 |
| 历史损坏或数据库版本过高 | 停止写入并保留完整目录，包括 SQLite 的 WAL 文件。检查损坏的旧版 JSON 或使用能读取对应版本的宿主。 |

## 接口行为与验证

- 创建线程时可指定 `quick`、`main` 或 `worktree`。缺省使用 `main`。需要项目且未指定项目时选用第一个已注册项目，找不到项目时返回错误。无效类型返回 400。
- SSE 省略游标时，移动端接收实时事件，桌面订阅先发快照。显式 `since=0` 请求从头重放。游标超出可用范围时，收到 `resync_required` 的客户端应使用 `latest_seq` 并重新获取快照。事件缓冲区只存在于当前进程。
- [回归测试](../../internal/ui/workspace_api_test.go)用同一个 HTTP 客户端验证两种宿主。存储测试覆盖旧数据、提交冲突、镜像重试、回退和损坏保护。三仓库并排检出时，可从主仓库运行以下检查。

```sh
CGO_ENABLED=0 go test -count=1 ./internal/storage ./internal/core ./internal/remote ./internal/ui/... ./tools/archcheck/...
python3 contracts/sync.py
```
