# MyCode 自建中转服务器（Relay）接入指南

[English](../en/relay-setup.md) | 简体中文

如果你希望 **MyCode 继续运行在自己电脑上**（代码、Git worktree、Agent 全部留在本地），但手机在外网直连时**不想装或不想常驻 Tailscale VPN**（例如避免和 iOS/Android 上的其他 VPN 冲突，或公司网络拦截 WireGuard），可以在一台自己的公网 VPS 上部署极轻的 `mycode-serve relay` 中转服务器。

```mermaid
flowchart LR
    phone["手机 MyCode App<br/>(4G/5G/任意 Wi-Fi，免 VPN)"] -- "HTTPS REST + SSE" --> relay["公网 VPS<br/>mycode-serve relay"]
    host["你的电脑<br/>MyCode 桌面端 / mycode-serve"] -- "出站 WSS + yamux 反向隧道" --> relay
```

> [!NOTE]
> 中转服务器**无状态、不存代码、不存聊天记录、不存设备 Token**。所有业务数据和设备配对鉴权依然全部留在你的电脑本地；中转站仅负责把 `/h/<hostID>/api/v1/*` 的 HTTP/SSE 流量透传到对应电脑的出站隧道。

---

## 1. 在公网 VPS 上启动 `mycode-serve relay`

下载或编译对应平台的 `mycode-serve`（纯 Go 单二进制，零 GUI 与 CGO 依赖）：

```sh
# 建议先生成一个强随机密钥
export MYCODE_RELAY_SECRET="mycode_relay_$(openssl rand -hex 16)"
echo "$MYCODE_RELAY_SECRET"

# 启动中转服务器（监听本机 8421，交给 Caddy/Nginx 终结 HTTPS）
mycode-serve relay \
  --addr 127.0.0.1:8421 \
  --public-url https://mycode.example.com \
  --secret "$MYCODE_RELAY_SECRET"
```

### 方式 A：配合 Caddy（推荐，自动申请 HTTPS 证书 + 原生支持 WebSocket/SSE）

`/etc/caddy/Caddyfile`：

```caddyfile
mycode.example.com {
    reverse_proxy 127.0.0.1:8421 {
        flush_interval -1
    }
}
```

### 方式 B：配合 Nginx

> [!IMPORTANT]
> Nginx 必须关闭 `proxy_buffering`，并透传 WebSocket 的 `Upgrade`/`Connection` 头部，否则 SSE 流式输出会被缓冲或隧道无法握手。

```nginx
server {
    listen 443 ssl http2;
    server_name mycode.example.com;

    # ssl_certificate / ssl_certificate_key ...

    location / {
        proxy_pass http://127.0.0.1:8421;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

### systemd 常驻示例

`/etc/systemd/system/mycode-relay.service`：

```ini
[Unit]
Description=MyCode Relay Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment=MYCODE_RELAY_SECRET=替换为你的密钥
ExecStart=/usr/local/bin/mycode-serve relay --addr 127.0.0.1:8421 --public-url https://mycode.example.com
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now mycode-relay
curl https://mycode.example.com/health
```

---

## 2. 电脑端接入中转

### 桌面端 MyCode

1. 打开 **设置 → 远程与手机 → 手机端局域网实时同步**，确认同步开关已开启。
2. 打开下方的 **自建中转服务器** 开关。
3. 填入你的中转地址（如 `https://mycode.example.com`）和密钥（`MYCODE_RELAY_SECRET`），点击 **连接**。
4. 状态变为 **已连接** 后，配对地址会自动切换为 `https://mycode.example.com/h/<hostID>`。
5. 点击 **显示二维码**，用手机 MyCode App 扫码完成配对——之后手机在 4G/5G 或任何 Wi-Fi 下都能直连，无需开启 VPN。

> [!TIP]
> 你可以在设置页或二维码弹窗中随时在 **中转 / Tailscale / 局域网** 之间切换二维码地址，不需要刷新配对码。中转密钥会以 `0600` 权限单独保存在 `relay-secret` 文件中，不会写入 `preferences.json`。

### 无头命令行 `mycode-serve`

```sh
mycode-serve \
  --addr 127.0.0.1:8420 \
  --relay https://mycode.example.com \
  --relay-secret "$MYCODE_RELAY_SECRET" \
  --repo ~/code/my-project
```

首次连接会自动生成并持久化一个高熵随机 `RelayHostID`，后续重启会自动沿用同一个 `/h/<hostID>` 地址，已配对的手机无需重新扫码。

---

## 3. 安全说明

- **隧道接入鉴权**：只有持有正确 `MYCODE_RELAY_SECRET` 的电脑才能向 `/tunnel/register` 注册隧道。
- **设备业务鉴权**：手机的所有 `/api/v1/*` 请求仍由你本地电脑的 `AuthStore` 校验一次性配对码与每台设备独立的 Bearer Token，未授权请求直接返回 `401`。
- **高熵主机路径**：每个电脑的 `<hostID>` 包含 64 位随机熵，防止公网扫描器枚举。
- **HTTPS 传输加密**：建议始终在公网启用 HTTPS/WSS（通过 Caddy/Nginx 或 `--tls-cert`/`--tls-key`）。
