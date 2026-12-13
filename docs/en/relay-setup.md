# MyCode Self-Hosted Relay Setup Guide

English | [简体中文](../zh-CN/relay-setup.md)

Keep **MyCode running locally on your own computer** (all repositories, Git worktrees, and CLI agents stay on your machine) while connecting **MyCode Mobile** from anywhere over standard HTTPS — **no Tailscale or mobile VPN required** (useful when iOS/Android VPN slots are already occupied by another app or when corporate networks block WireGuard).

```mermaid
flowchart LR
    phone["MyCode Mobile<br/>(4G/5G or any Wi-Fi, no VPN)"] -- "HTTPS REST + SSE" --> relay["Public VPS<br/>mycode-serve relay"]
    host["Your Computer<br/>MyCode Desktop / mycode-serve"] -- "Outbound WSS + yamux reverse tunnel" --> relay
```

> [!NOTE]
> The relay server is **stateless** — it stores no repositories, transcripts, or mobile device tokens. All business logic and pairing authentication remain on your local computer; the relay only forwards `/h/<hostID>/api/v1/*` HTTP/SSE traffic over your host's outbound tunnel.

---

## 1. Run `mycode-serve relay` on a Public VPS

Download or build the standalone `mycode-serve` binary (pure Go, zero GUI or CGO dependencies):

```sh
# Generate a strong shared secret for authenticating your host tunnel
export MYCODE_RELAY_SECRET="mycode_relay_$(openssl rand -hex 16)"
echo "$MYCODE_RELAY_SECRET"

# Start the relay server (bind loopback 8421 behind Caddy or Nginx for HTTPS)
mycode-serve relay \
  --addr 127.0.0.1:8421 \
  --public-url https://mycode.example.com \
  --secret "$MYCODE_RELAY_SECRET"
```

### Option A: Behind Caddy (Recommended — Automatic HTTPS + Native WebSocket/SSE)

`/etc/caddy/Caddyfile`:

```caddyfile
mycode.example.com {
    reverse_proxy 127.0.0.1:8421 {
        flush_interval -1
    }
}
```

### Option B: Behind Nginx

> [!IMPORTANT]
> Disable `proxy_buffering` and forward WebSocket `Upgrade`/`Connection` headers so SSE frames stream without buffering and host tunnels can upgrade cleanly.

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

### systemd Service Example

`/etc/systemd/system/mycode-relay.service`:

```ini
[Unit]
Description=MyCode Relay Server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment=MYCODE_RELAY_SECRET=replace-with-your-secret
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

## 2. Connect Your Computer to the Relay

### From MyCode Desktop

1. Open **Settings → Remote & Mobile → Mobile LAN sync** and make sure sync is turned on.
2. Turn on **Self-hosted relay** below it.
3. Enter your relay URL (e.g. `https://mycode.example.com`) and secret (`MYCODE_RELAY_SECRET`), then click **Connect**.
4. Once the status indicator turns green (**Connected**), the advertised pairing URL switches to `https://mycode.example.com/h/<hostID>`.
5. Click **Show QR** and scan it from MyCode Mobile — your phone can now connect over 4G/5G or any Wi-Fi without turning on a VPN.

> [!TIP]
> You can switch between **Relay**, **Tailscale**, and **LAN** anytime in Settings or the QR modal without rotating your pairing code. The relay secret is stored separately in a `0600` `relay-secret` file and is never written into `preferences.json`.

### From Headless `mycode-serve`

```sh
mycode-serve \
  --addr 127.0.0.1:8420 \
  --relay https://mycode.example.com \
  --relay-secret "$MYCODE_RELAY_SECRET" \
  --repo ~/code/my-project
```

On first connection, MyCode generates and persists a stable high-entropy `RelayHostID` so restarts keep the same `/h/<hostID>` URL and paired phones never need to re-scan.

---

## 3. Security Model

- **Tunnel registration auth:** Only hosts presenting the matching `MYCODE_RELAY_SECRET` can register a tunnel on `/tunnel/register`.
- **Per-device API auth:** Every `/api/v1/*` request from your phone is still authenticated on your local computer by `AuthStore` (one-time pairing code + per-device revocable Bearer token). Unauthenticated requests receive `401 Unauthorized`.
- **High-entropy host path:** Each host receives a 64-bit random `<hostID>` so public URLs cannot be enumerated.
- **Transport encryption:** Always serve the relay over HTTPS/WSS in production (via Caddy/Nginx or `--tls-cert`/`--tls-key`).
