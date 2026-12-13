# MyCode × Tailscale: Setup Guide

English | [简体中文](../zh-CN/tailscale-setup.md)

Use Tailscale to connect MyCode on your computer (macOS / Linux / Windows) and your phone over a private network. Whether your phone is on 4G/5G, office Wi-Fi, or a café network, it can connect to MyCode just as if it were on your home Wi-Fi—streaming live agent output, approving commands, and reviewing PRs.

```mermaid
flowchart LR
    phone["MyCode Mobile<br/>(Tailscale signed in)"] -- "WireGuard encrypted tunnel" --> ts(("Tailscale<br/>tailnet"))
    ts --> host["MyCode on your host<br/>0.0.0.0:8420"]
    host -. "Optional: tailscale serve<br/>https://machine.xxx.ts.net" .-> ts
```

> [!NOTE]
> MyCode does not embed Tailscale. Instead, it invokes the `tailscale` CLI already installed on your machine to detect your tailnet address. No public IP, port forwarding, or router changes are needed.

---

## 0. Prerequisites

| Item | Details |
| :--- | :--- |
| Tailscale account | The free personal plan is sufficient (supports Google, Apple, GitHub, and Microsoft sign-in) |
| Computer | Running MyCode Desktop or headless `mycode serve` |
| Phone | MyCode Mobile installed (iOS / Android) |

---

## 1. Install and sign in to Tailscale on your computer

**macOS (choose one)**

- Install **Tailscale** from the Mac App Store; or
- Download the standalone installer from <https://tailscale.com/download/mac>; or
- Run `brew install --cask tailscale`

Once installed, click the Tailscale icon in the menu bar, choose **Log in**, and finish signing in in your browser.

**Linux**

```sh
curl -fsSL https://tailscale.com/install.sh | sh
sudo tailscale up
```

**Windows**: Download and install from <https://tailscale.com/download/windows>, then sign in from the system tray icon.

**Verify** (in a terminal):

```sh
tailscale status      # Lists this machine and does not show "Logged out"
tailscale ip -4       # Prints a 100.x.y.z address
```

> [!TIP]
> The Mac App Store build of Tailscale does not add `tailscale` to your `PATH` automatically. MyCode checks `/Applications/Tailscale.app/Contents/MacOS/Tailscale` automatically, so no extra setup is required. If you also want to run `tailscale` in your terminal, add an alias:
> `alias tailscale=/Applications/Tailscale.app/Contents/MacOS/Tailscale`

---

## 2. Install and sign in to Tailscale on your phone

1. Install **Tailscale** from the App Store or Google Play.
2. Sign in with the **same account** you used on your computer.
3. Allow Tailscale to add a VPN configuration when prompted.
4. Confirm your computer appears in the device list inside the Tailscale app.

---

## 3. Pair in MyCode (default HTTP mode, fastest)

1. Open MyCode on your computer, go to **Settings → Remote & Mobile → Mobile LAN sync**, and toggle it on.
2. Once Tailscale is detected, the address shows `http://100.x.y.z:8420`, with a **Pair via: Tailscale | LAN** selector underneath (defaulting to **Tailscale**).
   - If you see "Tailscale not detected", verify Step 1 is signed in and click **Detect again**.
3. Click **Show QR** and scan the QR code in MyCode Mobile to finish pairing.
4. Test it: turn off Wi-Fi on your phone so it uses cellular data only, and verify MyCode Mobile still receives live updates.

> [!IMPORTANT]
> If your phone was previously paired using a LAN address (`192.168.x.x`), **scan the QR code again** so the phone saves the new Tailscale address. The Tailscale address works on your home Wi-Fi too, so you only need to pair once.

The **LAN** option is for phones without Tailscale: selecting it switches the QR code back to your Wi-Fi IP while keeping the same pairing code. MyCode remembers this choice.

---

## 4. (Recommended) Upgrade to HTTPS with `tailscale serve`

Plain HTTP over Tailscale already travels inside an encrypted WireGuard tunnel, so traffic is protected. However, iOS App Transport Security is increasingly strict about cleartext HTTP. Using `tailscale serve` gives your host a real certificate at `https://machine.xxx.ts.net` for the best compatibility.

1. Open the Tailscale admin console at <https://login.tailscale.com/admin/dns>:
   - Enable **MagicDNS**;
   - Under **HTTPS Certificates**, click **Enable HTTPS**.
2. Run on your computer:

   ```sh
   tailscale serve --bg 8420
   tailscale serve status   # Should show https://<machine>.<tailnet>.ts.net proxying to http://127.0.0.1:8420
   ```

3. Back in MyCode, click **Detect again** or **New code**. The address automatically switches to `https://<machine>.<tailnet>.ts.net`. Scan the QR code again to update your phone.

To turn it off later:

```sh
tailscale serve --https=443 off   # or: tailscale serve reset
```

> [!CAUTION]
> **Do not** use `tailscale funnel` to expose port `8420`. Funnel publishes the service to the public internet where anyone can reach it. MyCode only needs `serve` (accessible inside your tailnet only).

---

## 5. (Optional) Keep your host always online

To reach MyCode from your phone anytime (for example, on an always-on Mac mini at home):

1. **Prevent sleep**: System Settings → Battery / Energy → enable "Prevent automatic sleeping on power adapter when the display is off", or run `sudo pmset -c sleep 0`.
2. **Start Tailscale at login**: Enable **Launch at login / Run at startup** in the Tailscale menu.
3. **Disable key expiry for this machine**: Admin console → Machines → select this host → **Disable key expiry**, so it does not disconnect automatically after 180 days.
4. **Keep MyCode running**: choose one
   - Leave MyCode Desktop open; or
   - Run headless `mycode serve`. It automatically prefers your Tailscale address in the pairing QR code (pass `--no-tailscale` to advertise LAN only). You can install and register it as a background service with the one-click script (supports Linux `systemd`, macOS `launchd`, and Windows Scheduled Task):

     ```sh
     # macOS / Linux
     curl -fsSL https://raw.githubusercontent.com/xiaoxi/mycode/main/scripts/install-serve.sh | sh -s -- --repo ~/code/my-project
     ```

     ```powershell
     # Windows (PowerShell)
     & ([scriptblock]::Create((irm https://raw.githubusercontent.com/xiaoxi/mycode/main/scripts/install-serve.ps1))) -Repo C:\code\my-project
     ```

     Or launch it manually / generate a `launchd` plist:

     ```sh
     mycode serve --repo ~/code/my-project
     mycode serve --print-launchd > ~/Library/LaunchAgents/com.xiaoxi.mycode.serve.plist
     launchctl load ~/Library/LaunchAgents/com.xiaoxi.mycode.serve.plist
     ```

---

## 6. (Optional) Harden access

- **ACLs**: In the admin console → Access controls, restrict access to port `8420` (or `443`) on this host to your own devices. Example:

  ```json
  {
    "grants": [
      { "src": ["autogroup:member"], "dst": ["autogroup:self"], "ip": ["tcp:8420", "tcp:443"] }
    ]
  }
  ```

- MyCode adds its own protection layer: one-time pairing codes expire after 10 minutes, and each paired device receives its own bearer token stored locally as a SHA-256 hash only.
- Lost phone: quit MyCode, remove that device's entry from `remote-devices.json`, and relaunch MyCode. File locations:
  - macOS: `~/Library/Application Support/mycode/remote-devices.json`
  - Linux: `~/.config/mycode/remote-devices.json`
  - Windows: `%AppData%\mycode\remote-devices.json`

  Removing the entry immediately invalidates that phone's token.

---

## 7. Troubleshooting

| Symptom | Cause / Fix |
| :--- | :--- |
| Settings shows "Tailscale not detected" | Tailscale is signed out or paused: run `tailscale status` to check, fix it, then click **Detect again** |
| QR code still shows `192.168.x.x` | **Pair via** is set to **LAN** (switch back to **Tailscale**), or Tailscale connected after MyCode started (click **Detect again**) |
| Connection times out after scanning QR | Tailscale VPN is turned off on the phone; run `tailscale ping <phone-name>` from your computer to verify connectivity; on macOS, ensure the firewall allows incoming connections for MyCode |
| `http://100.x...` cannot connect on iOS | Switch to HTTPS with `tailscale serve` (Step 4) |
| `tailscale serve` says "Serve is not enabled on your tailnet" | HTTPS Certificates is not enabled yet in the admin console; follow the link printed by the CLI to enable it |
| URL switched to HTTPS, but the phone still uses the old URL | The phone caches the URL from when it was paired; scan the QR code again |
| Push notifications | APNs push notifications do not go through Tailscale and are unaffected by this setup |
