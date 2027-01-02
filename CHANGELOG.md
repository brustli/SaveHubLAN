# Changelog

All notable changes to **SaveHub LAN** are documented in this file.

## [v0.4.1] - 2027-01-02

### Added
- **Multi-Device Status Panel**: Live device cards in Web UI displaying Windows PC / Docker NAS hub, Steam Deck daemon, and recently active Android clients with online/playing dots, version badges, and active route pills (`Local` / `LAN` / `Tailscale`).
- **Live Sync Activity Feed Drawer**: Persistent 200-entry ring buffer (`activity.json`) streaming real-time sync, conflict, backup, pairing, and agent-update events via SSE with category filtering (`All`, `Sync`, `Conflicts`, `Backups`, `System`).
- **Web UI Bilingual Toggle (简体中文 / English)**: Instant 1-click language switch (`i18n.js`) persisted in `localStorage` with automatic browser locale detection.
- **Built-In Scheduled Full-Vault Backups**: Server-side atomic ZIP snapshot scheduler (`backup.*` in `config.yaml` & `SAVEHUB_BACKUP_*` env vars) with rolling retention pruning, 1-click immediate snapshot creation, and browser download/delete management — works identically on Windows PC and Docker NAS.
- **Steam Deck Agent 1-Click Remote Self-Update**:
  - New `GET /api/agent/meta` (cached SHA-256) and `POST /api/agent/trigger-update` endpoints;
  - Agent verifies Linux ELF header + exact SHA-256, defers automatically if Eden is running, performs an atomic binary swap, and restarts cleanly under `systemd --user` (`Restart=always`);
  - Also available manually via `savehub-agent self-update`.
- **GitHub Open-Source Polish**: Separated `NOTICE` from canonical MIT `LICENSE` (restoring official GitHub MIT badge detection), added PR/push `ci.yml` (`go test -race`, `go vet`, cross-compile smoke check, shell/JS/Python lint), cleaned up `release.yml`, added bilingual Issue templates, and embedded real Web UI screenshots in README.

## [v0.4.0] - 2026-12-31

### Added
- **Zero-CLI Server Onboarding**: Visual Web UI settings (`public_lan_url`, `remote_url` with Tailscale auto-detection, `auth_token` generator), unified `savehub://pair` QR codes (ISO V1–V9) + 6-digit temporary pairing codes, and 1-click Windows UAC firewall setup.
- **Multi-Arch Docker / NAS Image**: Automated `linux/amd64` + `linux/arm64` container builds (`ghcr.io/brustli/savehublan:latest`, ~18 MB) with bundled Steam Deck agent and full NAS deployment guide.
- **Android `Eden SaveHub` Offline QR & 6-Digit Pairing**: Pure offline QR scanner (no Google Play Services required), 6-digit pairing code claim, `SHP1` clipboard paste, and `savehub://pair` deep-link support.
- **Steam Deck Graphical Toolbox (`SaveHub-Deck-Toolbox.desktop`)**: Native `kdialog` GUI wizard for 6-digit agent pairing, SRM / direct pre-launch wrapper setup, and persistent boot-autostart Tailscale installation on SteamOS.
- **Dual-License Open-Source Release**: MIT core + GPL-3.0-or-later `eden-android/` overlay, bilingual `README.md` / `README_EN.md`, and automated tag release pipeline.

## [v0.3.0] - 2026-12-28

### Added
- **Dual-Endpoint Auto-Failover (LAN + Tailscale)** on both Android `Eden SaveHub` and Steam Deck `savehub-agent`.
- **26,600+ Multi-Region Offline Switch TitleDB** with Chinese name propagation and custom overrides.
- **Steam Deck `pre-launch` Anti-Race Wrapper**, single history snapshot downloads, Windows autostart fix, Vault backup & Deck ROM push helper scripts.

## [v0.2.0] - 2026-12-27

### Added
- **Native Android Sync (`Eden SaveHub`)**: Zero-invasive Kotlin lifecycle hooks (auto-pull on launch, auto-push on exit, offline catch-up) + cloud GitHub Actions APK build workflow.
- **Steam Deck `savehub-agent` Daemon**: `systemd --user` background sync with `/proc` Eden process lock, sleep/wake wall-clock detection, and SSE auto-reconnect.

## [v0.1.0] - 2026-12-27

### Added
- Initial **SaveHub LAN** single-hub architecture: deterministic directory SHA-256 hashing, ZIP sanitization, rolling 10-snapshot Vault, side-by-side conflict resolution, PC Windows System Tray server, and mobile-first Web PWA.
