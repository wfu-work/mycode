# MyCode

纯 Go 原生 GPU 渲染的多 AI Coding Agent 桌面工作台（配套原生 iOS / Android 移动端），支持按 Git Worktree 并行隔离开发、Diff 审查、内嵌终端以及局域网 / Tailscale / 自托管中继远程同步。

- **应用包名 / Bundle ID**：`com.xiaoxi.mycode`
- **Go 模块名**：`mycode`
- **URL Scheme**：`mycode://`

## 本地开发与构建

### 桌面端（Pure Go, `CGO_ENABLED=0`）

```sh
# 直接运行
CGO_ENABLED=0 go run .

# 编译桌面端二进制
CGO_ENABLED=0 go build -o mycode .

# 编译无头服务端 / 中继二进制
CGO_ENABLED=0 go build -o mycode-serve ./cmd/mycode-serve

# 运行全量单元测试
CGO_ENABLED=0 go test ./...
```

### 打包脚本

- macOS：`./scripts/package-macos.sh <tag> dist`
- Windows：`./scripts/package-windows.ps1`
- iOS：`./scripts/package-ios.sh <tag> dist`
- Android：`./scripts/package-android.sh <tag> dist`

## 目录结构

```text
mycode/
├── main.go                 # 桌面端入口与窗口菜单
├── cmd/mycode-serve/       # 无头服务端与自托管中继 CLI
├── internal/
│   ├── agent/              # 本地 CLI Agent 适配、ACP、Hook 与会话管理
│   ├── components/         # 纯 Go 原生设计系统组件库
│   ├── config/             # 本地配置与偏好持久化
│   ├── core/               # 核心引擎与事件总线
│   ├── diagram/            # 纯 Go Mermaid / DOT / LaTeX 图表公式渲染
│   ├── git/                # Worktree、Diff、冲突重叠检测与 PR 集成
│   ├── i18n/               # 多语言词典
│   ├── remote/             # REST + SSE 远程协议、Relay 隧道与 APNs 推送
│   ├── ui/                 # 桌面端主界面与交互视图
│   └── updater/            # 应用更新检查与校验
├── mobile/
│   ├── ios/                # 原生 SwiftUI iOS 客户端（com.xiaoxi.mycode）
│   └── android/            # 原生 Jetpack Compose Android 客户端（com.xiaoxi.mycode）
├── docs/                   # Relay 与 Tailscale 配置指南
└── scripts/                # 多平台打包脚本
```
