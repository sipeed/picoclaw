# Fix `whatsapp_native` (405 Client Outdated) & Android Termux + 9Router Multi-Channel Setup

## Summary of Changes & Why They Matter

This fork/branch makes two targeted improvements so **PicoClaw** runs reliably with **WhatsApp Native (`whatsmeow`)** and **9Router** on resource-constrained ARM64 Android devices (tested on Android 7 `aarch64`):

### 1. Fix WhatsApp Native `Client outdated (405)` Error (`go.mod`, `go.sum`)
- **Problem:** Upstream `go.mod` pinned `go.mau.fi/whatsmeow` to `v0.0.0-20260219150138-7ae702b1eed4` (client version `2.3000.1033703022`), which WhatsApp WebSocket servers reject during handshake with:
  ```text
  [WhatsApp ERROR] Client outdated (405) connect failure (client version: 2.3000.1033703022)
  ```
- **Fix:**
  - Upgraded `go.mau.fi/whatsmeow` to `v0.0.0-20261209130540-c9d56b97bb4c` (and toolchain directive `go 1.25.13` → `go 1.26.0`).
  - Upgraded `maunium.net/go/mautrix` (`v0.27.0` → `v0.33.0`) to stay compatible with `go.mau.fi/util` (`v0.9.8` → `v0.11.1`), preventing `dbutil.UpgradeTable` compile errors in Matrix store packages.
- **Result:** Native QR pairing and persistent WhatsApp WebSocket sessions connect cleanly without an external Node.js bridge.

### 2. Document `whatsapp_native` Channel Routing & Android Termux + 9Router Deployment
- **Why it matters:**
  - `pkg/channels/manager.go` checks `channelType == "whatsapp"` for `BridgeURL != ""` and `channelType == "whatsapp_native" && settings.UseNative` for native `whatsmeow`. Using `"type": "whatsapp"` without `bridge_url` causes `No channels enabled` even when `"enabled": true` is set.
  - Prebuilt binaries without `-tags whatsapp_native` fall back to `whatsapp_native_stub.go`. Cross-compiling from a workstation with `-tags "goolm,stdjson,whatsapp_native"` produces a single static ARM64 binary (~74 MB stripped) that runs cleanly inside `termux-chroot`.
  - Documents real-world Termux/Android 7 edge cases: dead `dl.bintray.com` repos, `termux-chroot` quote splitting, USB port forwarding without colliding with local workstation services (`20129 -> 20128`), self-chat (`Message Yourself` / `@lid`) `allow_from` discovery, and concurrent WhatsApp + Telegram channels.

---

## Architecture

```text
[Workstation (Linux)] --USB ADB (8022, 20129)--> [Android Termux (aarch64)]
   - Cross-compiles PicoClaw (whatsapp_native)       - 9Router (:20128) in tmux
   - SSH management & 9Router web UI (:20129)        - PicoClaw Gateway in tmux + termux-chroot
                                                     - Channels: WhatsApp Native + Telegram
```

---

## 1. Prerequisites

- **Workstation (Linux):** `adb` (Android Platform Tools), `go` (`>= 1.26.0`, or `GOTOOLCHAIN=auto`)
- **Android Device:** ARM64 (`uname -m` → `aarch64`), **USB Debugging** enabled, **Termux** installed

---

## 2. Termux Setup & SSH over USB

### A. Remove dead legacy repos (if on older Android 7 Termux builds)
If `pkg update` fails with `404 Not Found` on `dl.bintray.com`:
```bash
rm -f $PREFIX/etc/apt/sources.list.d/*.list
pkg update
```

### B. Install packages & start SSH
```bash
pkg install -y openssh tmux proot wget tar nodejs
passwd          # set SSH password
whoami          # note username, e.g. <TERMUX_USER>
sshd            # listens on port 8022
```

### C. Connect from workstation via USB
```bash
adb devices
adb forward tcp:8022 tcp:8022
ssh -p 8022 <TERMUX_USER>@localhost
```

*(Optional)* Auto-start `sshd` when Termux opens:
```bash
echo 'pgrep -x sshd >/dev/null || sshd' >> ~/.bashrc
```

---

## 3. Run 9Router on Termux

Inside Termux SSH:
```bash
npm install -g 9router
tmux new -s 9router
9router
```
Detach without stopping: press **`Ctrl+B`**, release, then **`D`**.

Forward `9router` to your workstation (use `20129` locally if `20128` is already occupied on your workstation):
```bash
adb forward tcp:20129 tcp:20128
```
Open `http://localhost:20129`, configure your AI providers, and note `<9ROUTER_API_KEY>` and `<9ROUTER_MODEL_ID>`.

---

## 4. Cross-Compile & Deploy PicoClaw (`whatsapp_native`)

Build on your workstation:
```bash
GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -tags "goolm,stdjson,whatsapp_native" -ldflags "-s -w" \
  -o build/picoclaw-linux-arm64 ./cmd/picoclaw
```

Deploy to Termux (via `scp` or `adb push` to `/data/local/tmp` if Termux lacks `/sdcard` permission):
```bash
# Option A: scp
scp -P 8022 build/picoclaw-linux-arm64 <TERMUX_USER>@localhost:~/picoclaw/picoclaw

# Option B: adb push (no Termux storage permission required)
adb push build/picoclaw-linux-arm64 /data/local/tmp/picoclaw
adb shell "chmod 644 /data/local/tmp/picoclaw"
# Then inside Termux SSH:
mkdir -p ~/picoclaw && cp /data/local/tmp/picoclaw ~/picoclaw/picoclaw && chmod +x ~/picoclaw/picoclaw
```

---

## 5. Configure `~/.picoclaw/config.json`

Initialize config:
```bash
termux-chroot ~/picoclaw/picoclaw onboard
```

### A. Connect to local 9Router
Under `agents.defaults`:
```json
"agents": {
  "defaults": {
    "workspace": "/home/.picoclaw/workspace",
    "restrict_to_workspace": true,
    "provider": "openai",
    "model_name": "9router"
  }
}
```

Add to `model_list`:
```json
{
  "model_name": "9router",
  "provider": "openai",
  "model": "<9ROUTER_MODEL_ID>",
  "api_keys": ["<9ROUTER_API_KEY>"],
  "api_base": "http://localhost:20128/v1"
}
```

### B. Enable WhatsApp Native (`channel_list.whatsapp`)
Use `"type": "whatsapp_native"` (not `"whatsapp"`):
```json
"whatsapp": {
  "enabled": true,
  "type": "whatsapp_native",
  "reasoning_channel_id": "",
  "group_trigger": {},
  "typing": {},
  "placeholder": {
    "enabled": false
  },
  "allow_from": [
    "<COUNTRY_CODE><PHONE_NUMBER>@s.whatsapp.net"
  ],
  "settings": {
    "use_native": true,
    "session_store_path": "~/.picoclaw/workspace/whatsapp"
  }
}
```

> **Note on "Message Yourself" / Multi-Device IDs:**  
> WhatsApp may deliver self-messages with a `:0@s.whatsapp.net` device suffix or `@lid` JID. If messages are ignored, temporarily set `gateway.log_level` to `"debug"` and `"allow_from": []`, send a message, check `sender_id` in the `WhatsApp message received` log, and lock `allow_from` back to that exact ID.

### C. Enable Telegram concurrently (`channel_list.telegram`, optional)
```json
"telegram": {
  "enabled": true,
  "type": "telegram",
  "reasoning_channel_id": "",
  "group_trigger": {},
  "typing": {
    "enabled": true
  },
  "placeholder": {
    "enabled": true,
    "text": ["Thinking... 💭"]
  },
  "allow_from": [
    "<TELEGRAM_USER_ID>"
  ],
  "settings": {
    "token": "<TELEGRAM_BOT_TOKEN>",
    "media_group_delay_ms": 500,
    "use_markdown_v2": false
  }
}
```

---

## 6. Run 24/7 on Android

```bash
termux-wake-lock
tmux new -s picoclaw
termux-chroot ~/picoclaw/picoclaw gateway
```
1. Scan the terminal QR code via **WhatsApp → Linked Devices → Link a Device**.
2. Detach `tmux` with **`Ctrl+B`** then **`D`**.
3. Disable Android battery optimization for **Termux** and lock Termux in **Recent Apps**.

### Useful Commands
- **Check logs safely without attaching:** `tmux capture-pane -t picoclaw -p -S -50`
- **One-shot CLI test (avoiding `termux-chroot` quote splitting):** `termux-chroot bash -c '~/picoclaw/picoclaw agent -m "Hello"'`
