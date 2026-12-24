<div align="center">

<img src="assets/logo.svg" width="84" height="84" alt="MyCode Logo" />

# MyCode

**纯 Go 零 CGO 原生 GPU 渲染的多 AI Coding Agent 桌面工作台与无头守护服务**

[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![CGO](https://img.shields.io/badge/CGO__ENABLED-0-2EA44F?style=flat-square)](#-核心架构与工程约束)
[![UI](https://img.shields.io/badge/UI-MyGo_Native_GPU-111111?style=flat-square)](https://github.com/egoist/mygo)
[![License](https://img.shields.io/badge/License-MIT-blue?style=flat-square)](LICENSE)

[快速开始](#-快速开始) · [核心特性](#-核心特性) · [架构全景](#-架构全景) · [插件生态](#-插件平台与官方插件) · [关联仓库](#-mycode-全家桶)

</div>

---

**MyCode** 让你在本地电脑上以 **Git Worktree 隔离工作区** 的方式并行驱动、审查与审批多个 AI Coding Agent（Claude Code、Codex、Antigravity、通用 API 等）。工作树与分支保存在宿主机，模型服务会收到请求所需的上下文。你可以通过局域网、Tailscale 或自托管中继将会话同步到移动端与网页控制台。

## ✨ 核心特性

- **极速纯 Go 原生桌面（零 WebView · 零 CGO）**：基于 [MyGo](https://github.com/egoist/mygo) 原生 GPU 渲染与 `purego` 驱动的 `libghostty-vt` 内嵌终端，遵循 [DESIGN.md](DESIGN.md) 的 Calm Monochrome OKLCH 设计系统，支持浅色 / 深色 / 跟随系统及 8 种语言（`en`、`zh-Hans`、`zh-Hant`、`ja`、`ko`、`es`、`fr`、`de`）。
- **多 Agent 并行编排（3 个内置引擎 + 17 个 Agent 插件）**：
  - 永久内置 3 大核心引擎：`claude`（双向 `stream-json` + 交互式 `control_request`）、`codex`（`codex app-server` JSON-RPC 2.0）、`antigravity`（池化 `agy acp`）。
  - 覆盖 14 个声明式 `acp_spec` 引擎（Cursor、Copilot、Cline、Qwen、Kiro、OpenCode、Hermes、Grok、Kimi、DSH、Droid、OhMyPi、CodeBuddy、MiMoCode）与 3 个 Sidecar 引擎（Pi、ZCode、[通用 API](plugins/agent-universal/README.md)）。
- [**任务编排**](docs/zh-CN/agent-workflows.md) 支持可复用模板、依赖图、优先级排队、后台执行和断点续跑。可查看节点耗时与预算，逐个审查和合并 Git 工作树。可在桌面、iOS 和 Android 创建工作流，通过已配对设备或控制台暂停、恢复和取消，打开节点会话处理审批。也可从命令行运行[三节点示例](docs/examples/parallel-review.json)。
- **Git Worktree 隔离与跨 Worktree 冲突预警**：每个会话独立工作树与分支，内置 `Unified / Split` Diff 审查、GitHub PR & CI GraphQL 状态追踪，以及零上下文 Hunk 级跨 Worktree 修改重叠预警。
- **纯 Go 原生图表与公式渲染**：内置 `internal/diagram`，零浏览器依赖直接将 8 种 Mermaid 图表、Graphviz DOT、LaTeX 数学公式与 ASCII 盒线图渲染为原生矢量 SVG。
- **macOS 后台保活 Worker**：关闭、重启或应用内热更新桌面端时，普通 Agent 会话通过 LaunchAgent 后台 Worker（Unix Socket + JSONL 事件日志）无损续接。
- **安全加固的远程同步与插件平台**：
  - 支持 `mycode` 桌面内嵌同步、无头 `mycode-serve`、`mycode relay` 中继出站隧道（`WSS + yamux`）与直接 APNs 推送。
  - 完整 Ed25519 签名（覆盖规范化 Manifest 与归档全部文件 `files_sha256`）、`wazero` 32 MiB Wasm 沙箱 + SSRF 防护、Sidecar 进程组隔离、AES-256-GCM 静态插件密钥加密、30 秒升级探活失败自动回滚，以及能力令牌鉴权的回环 Hook 服务。

## 🗺️ 架构全景

```mermaid
flowchart LR
    subgraph Local["宿主机 MyCode"]
        UI["MyCode Desktop (MyGo GPU + 四向分屏 + libghostty-vt)"]
        BG["macOS Background Worker (mycode.sock)"]
        SRV["无头 mycode-serve (:8420 REST + SSE)"]
        AG["Agent Registry (3 核心 + ACP 池 + Sidecar 桥)"]
        PH["PluginHost (L0 / Wasm / Sidecar / acp_spec / ui_patch)"]
        HK["Loopback Hook Server (能力令牌鉴权)"]
        WT["Git Worktree + 冲突重叠检测"]
    end

    MOBILE["MyCode App (iOS / Android)"] -- "LAN / Tailscale REST + SSE" --> SRV
    SRV <-- "出站 WSS + yamux" --> RELAY["mycode-server 中继控制面"]
    MOBILE -- "HTTPS /h/hostID/api/v1/*" --> RELAY
    UI <--> BG
    UI --- CORE["core.Workspace · Task / Run / Step"]
    SRV --- CORE
    CORE --- DB["SQLite 工作区 + JSON 镜像"]
    CORE --- AG
    AG --- HK
    UI --- PH
    SRV --- PH
    CORE --- WT
```

桌面端和独立服务共享工作区规则，同一配置目录只允许一个写入宿主。首次保存会自动迁移原有 JSON。升级前请阅读[迁移与回退指南](docs/zh-CN/workspace-upgrade.md)。候选构建、分批验证和回滚步骤见[发布演练](docs/zh-CN/staged-rollout.md)与[生产发布和真实用户灰度](docs/zh-CN/production-rollout.md)。性能基准和长期维护约定见[第十阶段说明](docs/zh-CN/performance-maintainability.md)。另见[工作区服务与执行边界](docs/zh-CN/workspace-services.md)、[稳定性验收与性能实测](docs/zh-CN/acceptance-performance.md)、[任务执行模型](docs/execution-model.md)和[跨端协议](contracts/README.md)。

## 🚀 快速开始

### 环境要求

- Go `1.27+`（全程 `CGO_ENABLED=0`，无需 C 编译器）
- 系统已安装 `git`（PR 集成需安装并登录 `gh`）
- 选择 [通用 API](plugins/agent-universal/README.md) 并配置模型服务，或安装所选 Agent 的本地 CLI

### 编译与运行

```bash
# 直接启动桌面工作台
CGO_ENABLED=0 go run .

# 编译桌面端与无头服务端二进制
make build
make build-serve

# 启动无头远程服务（接入自建中继见 docs/zh-CN/relay-setup.md）
./bin/mycode-serve --addr 127.0.0.1:8420 --repo ~/code/your-project

# 打包 macOS MyCode.app（自动缓存校验 libghostty-vt 与官方插件目录）
make app-mac

# 运行全量架构门禁、静态检查、单元/无头 UI 测试与插件测试
CGO_ENABLED=0 go test -count=1 ./tools/archcheck/...
make vet
make test
make test-plugins
```

> [!TIP]
> 远程连接与中继/Tailscale 配置详见 [自建中转指南](docs/zh-CN/relay-setup.md) 与 [Tailscale 接入指南](docs/zh-CN/tailscale-setup.md)（英文版见 [docs/en/](docs/en/)）。

## 🧩 插件平台与官方插件

`plugins/` 内置 **40 个**第一方插件，支持 L1 `wasm`（`wazero` 32 MiB 内存上限）、L2 `sidecar`（按需懒启动 + 崩溃退避）、零二进制 `acp_spec` 与声明式 `ui_patch`，界面严格通过 **32 原语 Arc SDUI** 渲染且 7 大安全界面不可被覆写：

| 分类 | 插件 | 运行时 | 能力说明 |
| :--- | :--- | :---: | :--- |
| **安全守卫** | `tool-guard-wasm` | `wasm` (`fail_closed`) | 在 `pre_tool_use` / `pre_prompt` 拦截高危 Shell/Git/SQL 与密钥泄露 |
| **工作流与设备扩展** | `step-usage`, `context-window`, `live-tasks`, `file-explorer`, `mcp-hub`, `prompt-library`, `quota-monitor`, `model-catalog`, `workspace-insights`, `scheduled-tasks`, `agent-bots`, `notify-bots`, `im-channels`, `linear-tracker`, `mobile-sync`, `ssh-remote`, `device-mirror`, `browser-use`, `computer-use-macos` | `sidecar` | 顶部状态栏 Token/速度/费用明细、上下文窗口拆解、实时任务监控、文件树、MCP 配置扫描、提示词库、配额与模型目录、仓库洞察、定时任务、IM/机器人渠道、`@issue:` 追踪、移动端同步、SSH 远程开发、设备镜像、浏览器与 macOS 电脑控制 |
| **远程桌面** | [`remote-view`](plugins/remote-view/README.md) | `sidecar` | 已配对的手机直接选窗、查看或点击。支持整屏、应用排除、直连和 TURN 中继 |
| **工作流模板** | `workflow-templates` | `sidecar` | 浏览、编辑和导入多 Agent 工作流模板 |
| **界面定制** | `ui-customize` | `sidecar` | 可视化界面定制中心：强调色主题、品牌文案、侧栏分区显隐/重命名与欢迎页快捷提示词定制 |
| **通用 API** | [agent-universal](plugins/agent-universal/README.md) | `sidecar` | 配置 API 地址后搜索、收藏并切换模型，支持工具审批与会话续接 |
| **Agent 生态** | 14 个 `agent-*` (`cursor`, `copilot`, `cline`, `opencode`, `hermes`, `grok`, `kimi`, `qwen`, `kiro`, `droid`, `dsh`, `ohmypi`, `codebuddy`, `mimocode`) + `agent-pi`, `agent-zcode` | `acp_spec` / `sidecar` | 按需安装长尾 AI Coding Agent |

```bash
# 生成 Ed25519 插件签名密钥并打包签名官方 .mcpkg 目录
make plugin-keygen
make plugins
```

### 浏览器操作卡片

对话会自动合并同一标签页的连续浏览器操作。点击卡片标题展开或收起，点击截图在桌面右侧放大，或在手机上全屏查看。第三方工具需返回结构化的内嵌图片才能显示画面。只返回文字或文件路径时，卡片显示操作状态。

启用第一方自动截图时，请使用本版本的 `browser-use` 插件，开启无头 Chromium，按需允许目标站点，并带 `MYCODE_WITH_BROWSER=1` 启动 MyCode 后新建 Agent 会话。手动配置 MCP 时可使用 `mycode mcp --with-browser`。默认不注入浏览器控制工具，计划和只读模式也不会自动注入。

- 使用 `browser_open` 打开会话专用标签页，再通过 `browser_snapshot` 获取元素编号。`browser_click`、`browser_scroll` 和 `browser_navigate` 会在操作后请求新截图，`browser_screenshot` 可手动刷新。
- 检测到敏感输入、密码框等情况时暂停预览。第三方工具的敏感信息检测依赖其上报的内容，处理私密页面时请避免请求截图。
- 截图以 JPEG 保存在 MyCode 数据目录下的 `browser-frames/`，长边最多 1280 像素，缓存上限为 512 张或 128 MiB。已配对的手机按消息读取。截图被清理后仍可查看操作状态。

## 📁 目录结构

```text
mycode/
├── main.go                 # 桌面工作台入口、子命令路由与窗口生命周期
├── tray.go                 # 300px 原生菜单栏毛玻璃浮窗
├── terminal.go             # libghostty-vt 离线缓存与 Windows 内嵌 DLL 释放
├── cmd/mycode-serve/       # 零 GUI 依赖无头守护 / 中继 / 插件管理 CLI
├── internal/
│   ├── agent/              # 19 个本地 CLI Agent 适配、ACP 会话池与鉴权 Hook 服务
│   ├── components/         # 领域无关纯 Go Arc UI 组件库与内嵌 Inter 字体
│   ├── config/             # 配置类型、JSON 兼容与设置导入导出
│   ├── contract/           # 零三方依赖插件与 Arc SDUI 协议契约
│   ├── core/               # 无头核心引擎、5000 条环形 EventBus、时间线与 LCS Diff
│   ├── diagram/            # 纯 Go Mermaid / DOT / LaTeX / ASCII 矢量渲染器
│   ├── git/                # Worktree 生命周期、跨工作树冲突检测与 PR GraphQL
│   ├── i18n/               # 8 语种嵌入式 ARB/ICU 词典
│   ├── mcp/                # 内置 stdio JSON-RPC 2.0 MCP 服务与跨 Agent 委派工具
│   ├── pluginhost/         # 多运行时插件宿主、Ed25519 载荷校验与 AES-256-GCM 密钥箱
│   ├── process/            # 跨平台进程/Shell 工具、自启动与防休眠抑制器
│   ├── remote/             # REST + SSE 协议、Relay 隧道、APNs 与 macOS 后台 Worker
│   ├── storage/            # SQLite 事务、宿主锁、旧版迁移和 JSON 镜像
│   ├── ui/                 # 信号驱动原生界面、四向分屏与 Arc SDUI 渲染器
│   ├── updater/            # GitHub Releases SemVer + SHA-256 原子自更新
│   └── voice/              # 纯 Go 语音听写抽象与 macOS mycode-speech-helper 桥接
├── contracts/              # 工作区 OpenAPI、SSE、SDUI 与三端兼容性测试数据
├── plugins/                # 第一方官方插件源码
├── sdk/plugin-go/          # 零依赖 Go 插件开发 SDK 与合规测试套件
├── tools/                  # AST 架构边界检查 (archcheck) 与 .mcpkg 打包签名器 (pluginpack)
├── docs/                   # 中英文 Relay / Tailscale 配置文档
└── scripts/                # macOS / Windows / 插件打包脚本
```

## 🛡️ 核心架构与工程约束

由 `tools/archcheck` 在编译/测试期通过 Go AST 静态强制执行：

1. **全仓 `CGO_ENABLED=0`**：严禁 `import "C"` 及 CGO 依赖。
2. **契约层纯标准库**：`internal/contract/**` 零外部依赖。
3. **单向依赖边界**：`internal/components` 严禁引用业务领域；`internal/core`、`internal/agent`、`internal/pluginhost` 严禁依赖 GUI 层。
4. **插件与远程安全**：远程 `/api/v1/plugins/install` 强制 Ed25519 载荷签名校验、禁用任意 `local_path` 且默认零权限授予；`/api/v1/pair` 内置每 IP 限流；`?token=` 仅限 SSE 端点。

## 🌐 MyCode 全家桶

| 仓库 | 定位 |
| :--- | :--- |
| **[wfu-work/mycode](https://github.com/wfu-work/mycode)**（本仓库） | 桌面端 GPU 工作台、无头 `mycode-serve` 与客户端插件平台 |
| **[wfu-work/mycode-server](https://github.com/wfu-work/mycode-server)** | 自托管中继控制面、内嵌 WebGL 2 WASM 网页控制台与原生 macOS Server App |
| **[wfu-work/mycode-app](https://github.com/wfu-work/mycode-app)** | 原生 iOS（SwiftUI + Live Activity）与 Android（Jetpack Compose）移动端 |

## 📄 开源协议

基于 [MIT License](LICENSE) 开源。
