# Android Termux + 9Router + WhatsApp/Telegram Setup Guide

This guide documents an end-to-end setup for running **9Router** and **PicoClaw** 24/7 on an ARM64 Android device (tested on Android 7 `aarch64`) using **Termux**, managed from a Linux workstation over **USB ADB + SSH**, with **WhatsApp Native** (`whatsmeow`) and **Telegram** multi-channel support.

> **Why this fork?**  
> `go.mod` / `go.sum` in this repository updates `go.mau.fi/whatsmeow` (and `maunium.net/go/mautrix` for `go.mau.fi/util` compatibility) so WhatsApp Native pairing does not fail with `Client outdated (405)`.

---

## 1. Prerequisites

- **Workstation (Linux / Fedora):**
  - `adb` (Android Platform Tools)
  - `go` (`>= 1.26.0`, or `GOTOOLCHAIN=auto`) for cross-compiling `picoclaw`
- **Android Device:**
  - ARM64 (`uname -m` prints `aarch64`)
  - **Developer Options → USB Debugging** enabled
  - **Termux** installed

---

## 2. Termux Setup & SSH over USB

### A. Fix legacy Termux repositories (Android 7 / older builds)
If `pkg update` fails with `404 Not Found` on `dl.bintray.com`:
```bash
rm -f $PREFIX/etc/apt/sources.list.d/*.list
pkg update
```

### B. Install required packages & start SSH
```bash
pkg install -y openssh tmux proot wget tar nodejs
passwd          # set your SSH password
whoami          # note your Termux username, e.g. <TERMUX_USER>
sshd            # listens on port 8022
```

### C. Connect from your workstation via USB
```bash
adb devices
adb forward tcp:8022 tcp:8022
ssh -p 8022 <TERMUX_USER>@localhost
```

*(Optional)* Auto-start `sshd` whenever Termux opens:
```bash
echo 'pgrep -x sshd >/dev/null || sshd' >> ~/.bashrc
```

---

## 3. Install & Run 9Router on Termux

Inside your Termux SSH session:
```bash
npm install -g 9router
tmux new -s 9router
9router
```
Detach from `tmux` without stopping `9router`: press **`Ctrl+B`**, release, then **`D`**.

### Access 9Router Dashboard from Workstation
`9router` listens on port `20128` on the phone. If port `20128` is already used on your workstation, forward a different local port (e.g. `20129`):
```bash
adb forward tcp:20129 tcp:20128
```
Open `http://localhost:20129` in your workstation browser, connect your AI providers/models, and note your API key (`<9ROUTER_API_KEY>`) and model/combo ID (`<9ROUTER_MODEL_ID>`).

---

## 4. Cross-Compile & Deploy PicoClaw (`whatsapp_native`)

The standard prebuilt release may not include the latest `whatsmeow` or `whatsapp_native` tag. Build the ARM64 binary on your workstation:

```bash
GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -tags "goolm,stdjson,whatsapp_native" -ldflags "-s -w" \
  -o build/picoclaw-linux-arm64 ./cmd/picoclaw
```

### Deploy to Termux
Option A — via `scp` (directly into Termux home):
```bash
scp -P 8022 build/picoclaw-linux-arm64 <TERMUX_USER>@localhost:~/picoclaw/picoclaw
```

Option B — via `adb push` (no Termux storage permission required):
```bash
adb push build/picoclaw-linux-arm64 /data/local/tmp/picoclaw
adb shell "chmod 644 /data/local/tmp/picoclaw"
```
Then inside Termux SSH:
```bash
mkdir -p ~/picoclaw
cp /data/local/tmp/picoclaw ~/picoclaw/picoclaw && chmod +x ~/picoclaw/picoclaw
```

---

## 5. Configure PicoClaw (`~/.picoclaw/config.json`)

Generate the initial config:
```bash
termux-chroot ~/picoclaw/picoclaw onboard
```

*(Optional)* Add a shell alias outside `termux-chroot`:
```bash
echo 'alias picoclaw="termux-chroot ~/picoclaw/picoclaw"' >> ~/.bashrc
source ~/.bashrc
```

Edit `~/.picoclaw/config.json`:

### A. Point default model to local 9Router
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

Under `model_list`, add:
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
> **Important:** `manager.go` requires `"type": "whatsapp_native"` (not `"whatsapp"`, which expects a bridge URL).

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

> **Tip for "Message Yourself" (self-talk) & multi-device IDs:**  
> WhatsApp may send your self-chat `sender_id` with a device suffix (`:0@s.whatsapp.net`) or `@lid`. If messages are silently ignored, temporarily set `"log_level": "debug"` under `gateway` and `"allow_from": []`, send a test message, read the exact `sender_id` from the `WhatsApp message received` log, and put that exact string into `allow_from`.

### C. Enable Telegram concurrently (`channel_list.telegram`, optional)
PicoClaw supports multiple channels in a single `gateway` process:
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

## 6. Run 24/7 & Keep Alive on Android

1. **Acquire Termux Wake Lock** (prevents CPU sleep when screen turns off):
   ```bash
   termux-wake-lock
   ```
2. **Start PicoClaw Gateway in `tmux`:**
   ```bash
   tmux new -s picoclaw
   termux-chroot ~/picoclaw/picoclaw gateway
   ```
3. **Pair WhatsApp:** Scan the terminal QR code via **WhatsApp → Linked Devices → Link a Device**.
4. **Detach `tmux`:** Press **`Ctrl+B`**, release, then **`D`**.
5. **Android Battery Settings:** Disable battery optimization / allow background running for **Termux**, and lock Termux in **Recent Apps** so the OS does not kill it.

---

## 7. Useful Operations

- **View recent logs without attaching:**
  ```bash
  tmux capture-pane -t picoclaw -p -S -50
  tmux capture-pane -t 9router -p -S -50
  ```
- **Attach to live logs:** `tmux attach -t picoclaw` (exit with `Ctrl+B` then `D`, not `Ctrl+C`).
- **One-shot test:** `termux-chroot bash -c '~/picoclaw/picoclaw agent -m "Hello"'`
- **Re-forward USB ports after reconnecting cable:**
  ```bash
  adb forward tcp:8022 tcp:8022
  adb forward tcp:20129 tcp:20128
  ```
