# MyCode × Tailscale：从零接入指南

[English](../en/tailscale-setup.md) | 简体中文

用 Tailscale 把 MyCode 桌面端（Mac / Linux / Windows）和手机组成一个私有网络。手机在 4G/5G、公司 Wi-Fi、咖啡馆网络下，都能像在家里同一个 Wi-Fi 下一样连上 MyCode，看 Agent 实时输出、审批命令、提交 PR。

```mermaid
flowchart LR
    phone["手机 MyCode App<br/>(Tailscale 已登录)"] -- "WireGuard 加密隧道" --> ts(("Tailscale<br/>tailnet"))
    ts --> host["电脑上的 MyCode<br/>0.0.0.0:8420"]
    host -. "可选：tailscale serve<br/>https://机器名.xxx.ts.net" .-> ts
```

> [!NOTE]
> MyCode 不内置 Tailscale，而是调用你电脑上已经装好的 `tailscale` 命令来识别 tailnet 地址。全程不需要公网 IP，不需要端口转发，也不需要开放路由器。

---

## 0. 准备

| 项目 | 说明 |
| :--- | :--- |
| Tailscale 账号 | 免费个人版就够用（支持 Google / Apple / GitHub / Microsoft 账号登录） |
| 电脑 | 运行 MyCode 桌面版，或用 `mycode serve` 跑无界面后台 |
| 手机 | 装好 MyCode Mobile（iOS / Android） |

---

## 1. 电脑安装并登录 Tailscale

**macOS（任选一种）**

- Mac App Store 搜索 “Tailscale” 安装；或
- 从 <https://tailscale.com/download/mac> 下载独立安装包；或
- `brew install --cask tailscale`

装好后在菜单栏点 Tailscale 图标，选 **Log in**，在浏览器里完成登录。

**Linux**

```sh
curl -fsSL https://tailscale.com/install.sh | sh
sudo tailscale up
```

**Windows**：从 <https://tailscale.com/download/windows> 安装，然后在托盘图标里登录。

**验证**（终端执行）：

```sh
tailscale status      # 能列出本机，且没有显示 "Logged out"
tailscale ip -4       # 输出一个 100.x.y.z 地址
```

> [!TIP]
> macOS 上 App Store 版不会自动把 `tailscale` 命令加到 PATH 里，MyCode 会自动去 `/Applications/Tailscale.app/Contents/MacOS/Tailscale` 找，你不用做任何设置。如果想在终端里也用 `tailscale` 命令，可以加一个别名：
> `alias tailscale=/Applications/Tailscale.app/Contents/MacOS/Tailscale`

---

## 2. 手机安装并登录 Tailscale

1. 在 App Store / Google Play 安装 **Tailscale**。
2. 用**和电脑相同的账号**登录。
3. 系统询问时，允许它添加 VPN 配置。
4. 在 Tailscale App 的设备列表里能看到你的电脑，就说明这一步完成了。

---

## 3. 在 MyCode 里配对（默认 HTTP 方式，最快）

1. 电脑上打开 MyCode，进入 **设置 → 远程与手机 → 手机端局域网实时同步**，把开关打开。
2. 检测到 Tailscale 后，地址栏会显示 `http://100.x.y.z:8420`，下方出现 **配对方式：Tailscale | 局域网** 切换。默认选 Tailscale。
   - 如果显示的是 “未检测到 Tailscale”，先确认第 1 步已经登录，再点 **重新检测**。
3. 点 **显示二维码**，在手机 MyCode App 里扫码完成配对。
4. 测试：把手机的 Wi-Fi 关掉，只用蜂窝数据，看 MyCode 能不能继续收到实时更新。

> [!IMPORTANT]
> 如果手机之前是用局域网地址（`192.168.x.x`）配对的，需要**重新扫一次码**，手机才会记住新的 Tailscale 地址。Tailscale 地址在家里的 Wi-Fi 下同样能用，所以只要配对一次就行。

“局域网” 选项留给没装 Tailscale 的手机：选它以后二维码会换回 Wi-Fi 地址，配对码不变。这个选择会被记住。

---

## 4. （推荐）升级到 HTTPS：`tailscale serve`

HTTP 走的已经是 WireGuard 加密隧道，安全性没问题。但 iOS 的 App Transport Security 对明文 HTTP 越来越严格。改用 `tailscale serve` 后，你会拿到一个带正式证书的 `https://机器名.xxx.ts.net` 地址，兼容性最好。

1. 打开 Tailscale 管理后台 <https://login.tailscale.com/admin/dns>：
   - 开启 **MagicDNS**；
   - 在 **HTTPS Certificates** 一栏点 **Enable HTTPS**。
2. 在电脑上执行：

   ```sh
   tailscale serve --bg 8420
   tailscale serve status   # 应显示 https://<机器名>.<tailnet>.ts.net 转发到 http://127.0.0.1:8420
   ```

3. 回到 MyCode，点 **重新检测** 或 **刷新配对码**。地址会自动变成 `https://<机器名>.<tailnet>.ts.net`，再扫码重新配对一次即可。

需要关闭时执行：

```sh
tailscale serve --https=443 off   # 或者 tailscale serve reset
```

> [!CAUTION]
> **不要**用 `tailscale funnel` 来暴露 8420 端口。Funnel 会把服务发布到公网，所有人都能访问。MyCode 只需要 `serve`（仅 tailnet 内可见）。

---

## 5. （可选）让电脑一直在线

想要随时都能从手机连上（比如家里的 Mac mini 当常驻主机）：

1. **防止休眠**：系统设置 → 电池/能耗 → 打开 “连接电源适配器时防止自动进入睡眠”，或执行 `sudo pmset -c sleep 0`。
2. **Tailscale 开机自启**：在 Tailscale 菜单里勾选 **Launch at login / Run at startup**。
3. **关闭这台机器的密钥过期**：管理后台 → Machines → 选中这台电脑 → **Disable key expiry**，避免 180 天后自动掉线。
4. **MyCode 常驻**：二选一
   - 桌面 App 一直开着；或
   - 无界面运行 `mycode serve`。它会自动优先在二维码里放 Tailscale 地址（加 `--no-tailscale` 则只用局域网地址）。可以直接用一键脚本安装并配置后台自启（支持 Linux `systemd`、macOS `launchd` 与 Windows 任务计划程序）：

     ```sh
     # macOS / Linux
     curl -fsSL https://raw.githubusercontent.com/xiaoxi/mycode/main/scripts/install-serve.sh | sh -s -- --repo ~/code/my-project
     ```

     ```powershell
     # Windows (PowerShell)
     & ([scriptblock]::Create((irm https://raw.githubusercontent.com/xiaoxi/mycode/main/scripts/install-serve.ps1))) -Repo C:\code\my-project
     ```

     也可以手动启动或生成 `launchd` 配置：

     ```sh
     mycode serve --repo ~/code/my-project
     mycode serve --print-launchd > ~/Library/LaunchAgents/com.xiaoxi.mycode.serve.plist
     launchctl load ~/Library/LaunchAgents/com.xiaoxi.mycode.serve.plist
     ```

---

## 6. （可选）加固访问权限

- **ACL**：在管理后台 → Access controls 里，只允许你自己的设备访问这台电脑的 `8420`（或 `443`）端口。示例：

  ```json
  {
    "grants": [
      { "src": ["autogroup:member"], "dst": ["autogroup:self"], "ip": ["tcp:8420", "tcp:443"] }
    ]
  }
  ```

- MyCode 自身还有一层保护：一次性配对码，10 分钟内有效；配对后每台设备用独立的 Bearer Token，本地只保存它的 SHA-256 哈希。
- 手机丢了：先退出 MyCode，然后在配对记录文件里删掉那台设备的条目，再重新打开 MyCode。文件位置：macOS 是 `~/Library/Application Support/mycode/remote-devices.json`，Linux 是 `~/.config/mycode/remote-devices.json`，Windows 是 `%AppData%\mycode\remote-devices.json`。删掉后那台手机的 Token 就会失效。

---

## 7. 常见问题排查

| 现象 | 原因 / 处理 |
| :--- | :--- |
| 设置里显示 “未检测到 Tailscale” | Tailscale 没登录或已暂停：执行 `tailscale status` 看状态，修好后点 **重新检测** |
| 二维码里还是 `192.168.x.x` | 配对方式被切到了 “局域网”，切回 Tailscale；或者 Tailscale 是在 MyCode 启动后才连上的，点 **重新检测** |
| 手机扫码后连接超时 | 手机上的 Tailscale VPN 没开；在电脑上执行 `tailscale ping <手机名>` 检查连通性；macOS 防火墙需要允许 MyCode 接收传入连接 |
| iOS 上 `http://100.x...` 连不上 | 改用第 4 步的 HTTPS（`tailscale serve`） |
| `tailscale serve` 提示 “Serve is not enabled on your tailnet” | 管理后台还没开 HTTPS Certificates，按提示打开链接启用 |
| 地址变成了 https，但手机还连旧地址 | 手机保存的是配对时的地址，重新扫码配对一次 |
| 推送通知 | APNs 推送不经过 Tailscale，与这里的配置无关 |
