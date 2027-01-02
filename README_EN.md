<div align="center">

# SaveHub LAN

**Zero-CLI, Self-Hosted Cloud Save Sync Hub for Switch Emulators (Eden) across Windows PC / Docker NAS, Steam Deck, and Android**

[![Release](https://img.shields.io/github/v/release/brustli/SaveHubLAN?label=Release&color=2563eb)](https://github.com/brustli/SaveHubLAN/releases)
[![CI](https://github.com/brustli/SaveHubLAN/actions/workflows/ci.yml/badge.svg)](https://github.com/brustli/SaveHubLAN/actions/workflows/ci.yml)
[![Docker](https://img.shields.io/badge/Docker-GHCR%20amd64%20%7C%20arm64-0db7ed?logo=docker&logoColor=white)](https://github.com/brustli/SaveHubLAN/pkgs/container/savehublan)
[![Go](https://img.shields.io/badge/Go-1.22%2B%20Zero--Dep-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT%20%2F%20GPLv3-22c55e)](LICENSE)

[简体中文](README.md) | **English** | [Changelog](CHANGELOG.md)

</div>

---

**SaveHub LAN** is a lightweight, zero-dependency personal cloud save hub built for players juggling **Windows PC (or a 24/7 Docker NAS) + Steam Deck / Linux + Android phones/handhelds**. Pick up your Switch emulator (**Eden**) progress on any device without paid cloud subscriptions or third-party servers:

* **Millisecond LAN sync at home**, plus **automatic Tailscale failover** when traveling — no manual IP switching;
* **Zero-CLI setup for everyone**: double-click Windows server + 1-click UAC firewall setup, single-command multi-arch Docker image, Android QR / 6-digit pairing, and a double-clickable Steam Deck GUI toolbox (`kdialog`);
* **Corruption-proof & conflict-safe**: OS process locks while playing, deterministic directory SHA-256 hashing across Go & Kotlin, 10 rolling snapshots per game, and side-by-side conflict resolution that never silently overwrites saves.

```text
                       [ Android Phone / Handheld ]
        ├─ Option A: Eden SaveHub Co-exist APK (auto pull on launch / auto push on exit / offline fail-open)
        └─ Option B: Mobile-first Web PWA (1-tap ZIP download/upload / conflict resolver / snapshot rollback)
                                 │
                                 ▼ HTTP / REST / SSE (LAN + Tailscale Auto-Failover)
[ Steam Deck / Linux (Eden) ] ◄──────────────────────► [ Windows PC / Docker NAS (Single Vault Hub) ]
 (Go Daemon + GUI Toolbox)                              ├── Windows System Tray (Auto-start / 1-click UAC Firewall)
 ├── Double-click .desktop kdialog installer            ├── or 24/7 Docker NAS (amd64/arm64, ~18 MB)
 ├── /proc process lock + sleep/wake fast reconnect     ├── Central Vault (latest + 10 history + conflicts)
 ├── Optional pre-launch anti-race wrapper              ├── Visual Web Settings + QR / 6-Digit Pairing
 └── Persistent boot-autostart Tailscale installer      └── Bundled 26,600+ Multi-Region Switch TitleDB
```

---

## Screenshots

| English Dashboard (Multi-Device Strip + Conflict Alert + Cards) | Live Sync Activity Drawer (Real-Time SSE Feed) |
| :---: | :---: |
| ![SaveHub LAN Dashboard](docs/images/dashboard-en.png) | ![Live Sync Activity Drawer](docs/images/activity-drawer.png) |

<details>
<summary>Expand: QR Code & 6-Digit Temporary Pairing Modal</summary>

![Device Pairing Modal](docs/images/pairing-modal.png)

</details>

---

## Key Features

### 1. Zero-CLI Onboarding, Multi-Device Observability & Remote Updates
* **Multi-Device Status Strip, Live Activity Feed & Bilingual Web UI (v0.4.1)**:
  * Live cards for **PC / NAS**, **Steam Deck**, and **Android** displaying online/playing indicators, version tags, and active route (`Local` / `LAN` / `Tailscale`);
  * Slide-over **Live Sync Activity Drawer** persisting the last 200 sync, conflict, backup, and update events with real-time SSE streaming and category filters;
  * Instant 1-click **English / 中文** Web UI language switcher.
* **1-Click Remote Steam Deck Agent Self-Update (v0.4.1)**: Detects outdated Deck agents automatically and pushes verified updates (ELF + SHA-256 check, defers safely while Eden is running, atomic binary swap + automatic `systemd --user` restart).
* **Built-In Scheduled Full-Vault Backups (v0.4.1)**: Configure automatic rolling ZIP snapshots right from **⚙ Settings** — works identically on Windows PC and 24/7 Docker/NAS deployments with zero external scripts.
* **Plug-and-Play Windows Server**: Download `SaveHubLAN-windows-amd64.zip`, extract, and double-click `savehub-server.exe`. Enable **Launch at Startup** and click **Configure Windows Firewall** right from the system tray (or Web UI **⚙ Settings**) to open LAN + Tailscale (`100.64.0.0/10`) access with a single UAC prompt.
* **24/7 Multi-Arch Docker / NAS Image**: Official `ghcr.io/brustli/savehublan:latest` (`linux/amd64` + `linux/arm64`, ~18 MB, with the Linux Steam Deck agent pre-bundled). Ideal for Synology, fnOS, Unraid, Raspberry Pi, or any home server — see [docs/DOCKER_NAS_GUIDE.md](docs/DOCKER_NAS_GUIDE.md).
* **QR Code + 6-Digit Pairing Code**: Click the **QR Code** button in the Web UI to generate a `savehub://pair` QR (carrying LAN URL, remote Tailscale URL, and auth token) alongside a **6-digit time-limited pairing code** (5-minute TTL, max 5 claims, brute-force lockout).
* **Steam Deck Double-Click Graphical Toolbox**: Download `SaveHub-Deck-Toolbox.desktop` directly from the Web UI and double-click it in Desktop Mode. A native `kdialog` wizard handles **6-digit agent pairing, pre-launch wrapper setup (with or without Steam ROM Manager), and persistent SteamOS Tailscale installation** — zero terminal typing required.

### 2. Seamless 3-Platform Sync & Dual-Endpoint Auto-Failover
* **Native Android Sync (`Eden SaveHub` Co-exist APK)**:
  * Zero-invasive C++ core — [eden-android/apply_savehub.py](eden-android/apply_savehub.py) injects lightweight Kotlin lifecycle hooks only, completely avoiding Android background-kill issues;
  * Uses an independent application ID (`dev.eden.eden_emulator.savehub`) so it installs cleanly side-by-side with official Eden;
  * **Auto-pull before launching a game** (offline fail-open so launching never blocks), **auto-push on exit**, and **background offline-progress catch-up** when reopening the app;
  * Built-in **100% offline QR scanner** (no Google Play Services needed), **6-digit pairing code** (great for camera-less Android handhelds like Odin / Retroid), `SHP1` clipboard paste, and `savehub://pair` deep links;
  * Includes [.github/workflows/build-eden-android.yml](.github/workflows/build-eden-android.yml) to cloud-build and sign fresh APKs whenever upstream Eden updates.
* **Steam Deck / Linux Background Agent (`savehub-agent`)**:
  * Installed exclusively under `/home/deck/` so SteamOS updates never wipe it; features sleep/wake wall-clock jump detection, SSE auto-reconnect, and 60-second safety reconciliation;
  * Optional `pre-launch` wrapper waits up to 5 seconds for cloud pulls before starting Eden (passes through in <200 ms when offline).
* **Concurrent Dual-URL Failover (LAN + Tailscale)**:
  * Both Android and Steam Deck store your **LAN URL** and **Tailscale remote URL** simultaneously — hitting fast local LAN at home (even when system proxies are active) and failing over smoothly to Tailscale when away.

### 3. Data Integrity, Conflict Safety & Offline TitleDB
* **Process-Lock Guard**: Never writes to local save directories while Eden is running (Win32 process API on Windows, `/proc` scan on Linux).
* **Deterministic Directory SHA-256**: Identical file-tree hashing in both Go and Kotlin (ignoring ZIP timestamps, compression flags, and OS junk files); downloads stream with `Deflate (BestSpeed)` for 100% Android compatibility.
* **Never Silently Overwrite**: Empty local directories never wipe cloud saves. Offline divergence is isolated into `conflicts/` for side-by-side Web UI resolution, and the superseded version is archived into `history/` (10 rolling snapshots per game with 1-click download or rollback).
* **26,600+ Multi-Region Switch TitleDB**: Bundled offline ([internal/titledb/bundled_titledb.json](internal/titledb/bundled_titledb.json)) with 1-click online refresh so games always show readable names instead of raw 16-hex Title IDs.

---

## 3-Minute Quick Start

### Step 1: Start the Save Hub (Windows PC or Docker NAS)

#### Option A: Windows PC Plug-and-Play (No Compilation)
1. Download **`SaveHubLAN-windows-amd64.zip`** from [Releases](https://github.com/brustli/SaveHubLAN/releases) and extract it (e.g., `D:\SaveHubLAN`).
2. Double-click **`savehub-server.exe`** (auto-generates `config.yaml` and `data\vault`). Right-click the tray icon and check **Launch at Startup**.
3. Click **Configure Windows Firewall** in the tray menu (or open `http://127.0.0.1:8765` → **⚙ Settings** → **Allow LAN + Tailscale**) and accept the UAC prompt.

#### Option B: 24/7 Docker / NAS Deployment
```bash
docker compose up -d
```
Or pull `ghcr.io/brustli/savehublan:latest` (`linux/amd64` + `linux/arm64`), then visit `http://<NAS-LAN-IP>:8765` to configure URLs and auth token visually under **⚙ Settings**.

#### Option C: Build from Source (Go 1.22+, Zero External Dependencies)
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

---

### Step 2: Pair Your Android Phone or Handheld
1. Download and install the latest **`Eden-SaveHub-standard-*.apk`** from [Releases](https://github.com/brustli/SaveHubLAN/releases).
2. Open the **QR Code** modal in your PC/NAS Web UI.
3. In **`Eden SaveHub`**, go to **Settings → SaveHub LAN Cloud Saves** → tap **Scan QR to Pair** (or **6-Digit Code / Paste** on handhelds without a camera) — URLs and token populate and verify automatically.
4. Tap **Sync All Now** for the initial handshake. From then on, launching and exiting games syncs automatically.

> **Prefer not to install a custom APK?** Simply open `http://<SERVER-LAN-IP>:8765` in your phone's browser to use the mobile-first Web PWA for manual ZIP transfer, conflict resolution, and snapshot rollbacks.

---

### Step 3: Pair Your Steam Deck (Double-Click GUI Wizard)
1. Open the **QR Code** modal in the PC/NAS Web UI and note the **6-digit pairing code**.
2. In Steam Deck **Desktop Mode**, browse to `http://<SERVER-LAN-IP>:8765` → **⚙ Settings → Download Deck Installer (.desktop)**.
3. Double-click **`SaveHub-Deck-Toolbox.desktop`** and use the `kdialog` menu to:
   * Install/update `savehub-agent` with your 6-digit code;
   * Configure the `pre-launch` sync wrapper (works both with Steam ROM Manager and direct Desktop Mode launching);
   * Optionally install persistent boot-autostart **Tailscale** (`/opt/tailscale` + `/etc/atomic-update.conf.d/tailscale.conf`) for away-from-home syncing.

> CLI users can still run `curl --noproxy '*' -sSL http://<SERVER-LAN-IP>:8765/install-deck.sh | bash` in Konsole.

---

## Multi-Emulator Roadmap

Vault storage (`vault/<platform>/<title_id>/`) and [internal/adapter/](internal/adapter/) are already decoupled by platform namespace:

* **Ryujinx / Kenji-NX**: Add a `kenji-nx` adapter mapping `bis/user/save/<save_id>/0` to Title IDs;
* **RetroArch / PPSSPP / PCSX2 (ARMSX2) / Azahar (3DS)**: Reuse deterministic tree hashing, rolling snapshots, conflict resolution, and the Web UI;
* **Non-Steam PC Games**: Custom directory mappings for syncing standalone PC games between Windows and Steam Deck.

---

## Repository Layout

```text
SaveHubLAN/
├── cmd/
│   ├── savehub-server/                 # Windows tray / Linux headless / Docker hub server
│   └── savehub-agent/                  # Steam Deck / Linux background daemon & pre-launch CLI
├── internal/                           # Sync engine, Vault, hashing, ZIP sanitizer, QR, firewall, Web UI
├── eden-android/                       # Eden Android Kotlin sync overlay & patch script (GPL-3.0-or-later)
├── .github/workflows/
│   ├── release.yml                     # Automated multi-platform Release & GHCR multi-arch Docker builds
│   └── build-eden-android.yml          # Cloud APK build workflow with ccache & persistent signing
├── Dockerfile & docker-compose.yml     # 24/7 multi-arch container deployment
├── scripts/                            # Build, firewall, TitleDB updater, Vault backup & Deck ROM push scripts
├── docs/                               # Steam Deck & Docker/NAS step-by-step guides
├── SPEC.md                             # Detailed system & API specification
├── LICENSE                             # MIT License for core Go/Web/Docker code
└── eden-android/LICENSE                # GPL-3.0-or-later License for Android overlay
```

---

## License & Legal Disclaimer

* **Dual Licensing** (see [NOTICE](NOTICE)):
  * Core Go server, Steam Deck agent, embedded Web UI, Docker packaging, and helper scripts (everything outside `eden-android/`) are licensed under the **[MIT License](LICENSE)**.
  * Kotlin sources and injection scripts inside `eden-android/` are licensed under the **[GNU GPL v3.0 or later](eden-android/LICENSE)** for compatibility with upstream Eden / yuzu Android.
* **Disclaimer**:
  * SaveHub LAN is strictly a self-hosted **save-file synchronization utility**. This repository contains **NO** copyrighted game images (ROMs / NSP / XCI), encryption keys (`prod.keys` / `title.keys`), or Nintendo Switch system firmware.
  * Users are solely responsible for legally owning and dumping their own games and complying with all applicable laws.
  * *Nintendo Switch* is a trademark of Nintendo Co., Ltd. This project is not affiliated with or endorsed by Nintendo, Eden, or Valve.
