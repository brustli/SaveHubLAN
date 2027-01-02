<div align="center">

# SaveHub LAN

**零命令行 · 自托管 · 三端自动同步的 Switch 模拟器（Eden）局部云存档中心**

[![Release](https://img.shields.io/github/v/release/brustli/SaveHubLAN?label=Release&color=2563eb)](https://github.com/brustli/SaveHubLAN/releases)
[![CI](https://github.com/brustli/SaveHubLAN/actions/workflows/ci.yml/badge.svg)](https://github.com/brustli/SaveHubLAN/actions/workflows/ci.yml)
[![Docker](https://img.shields.io/badge/Docker-GHCR%20amd64%20%7C%20arm64-0db7ed?logo=docker&logoColor=white)](https://github.com/brustli/SaveHubLAN/pkgs/container/savehublan)
[![Go](https://img.shields.io/badge/Go-1.22%2B%20Zero--Dep-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT%20%2F%20GPLv3-22c55e)](LICENSE)

**简体中文** | [English](README_EN.md) | [更新日志 (Changelog)](CHANGELOG.md)

</div>

---

**SaveHub LAN** 专为 **Windows PC（或 Docker NAS）+ Steam Deck / Linux + Android 手机/掌机** 玩家打造，让你无需购买付费云盘、不依赖第三方服务器，即可像 Steam Cloud 一样无缝续玩 Switch 模拟器（V1 专注 **Eden**）存档：

* **在家局域网毫秒级直连**，**出门配合免费个人版 Tailscale 自动切换加密隧道**；
* **零命令行开箱即用**：Windows 双击运行 + 一键放行防火墙、Docker 一条命令部署、Android 扫码/6 位码配对、Steam Deck 双击图形向导安装；
* **绝不默默吞档/坏档**：进程锁防写坏、确定性内容哈希校验、10 份滚动历史快照、冲突并排裁决且败选版自动留底。

```text
                       [ Android 手机 / 掌机 ]
        ├─ 方案 A：Eden SaveHub 原生共存版 APK（进游戏自动拉取 / 退游戏自动上传 / 离线零阻塞）
        └─ 方案 B：浏览器 PWA（一键收发 ZIP / 冲突并排裁决 / 历史快照下载与回滚）
                                 │
                                 ▼ HTTP / REST / SSE（局域网直连 + Tailscale 自动切换）
[ Steam Deck / Linux (Eden) ] ◄──────────────────────► [ Windows PC / Docker NAS (唯一存档中心) ]
 (Go 后台 Agent + 图形工具箱)                           ├── Windows 系统托盘（开机自启 / UAC 一键防火墙）
 ├── 双击 .desktop 图形化安装与配对                     ├── 或 Docker NAS 7×24h（amd64/arm64，约 18MB）
 ├── /proc 进程锁 + 休眠唤醒快连                        ├── Central Vault（主档 + 10 份历史 + 冲突隔离）
 ├── 可选 pre-launch 启动前防抢跑                       ├── 网页可视化设置 + 扫码/6 位码配对
 └── 免 Git 持久化开机自启 Tailscale                    └── 26,600+ 全区离线 Switch TitleDB
```

---

## 界面预览

| 中文主控台（多设备路由面板 + 冲突横幅 + 游戏卡片） | 实时同步流水抽屉 & 中/英一键切换 |
| :---: | :---: |
| ![SaveHub LAN 中文主控台](docs/images/dashboard-zh.png) | ![实时同步流水抽屉](docs/images/activity-drawer.png) |

<details>
<summary>点击展开：二维码 + 6 位临时配对码弹窗</summary>

![设备配对与扫码直连弹窗](docs/images/pairing-modal.png)

</details>

---

## 核心亮点

### 1. 零命令行部署、多设备可观测与远程升级
* **多设备在线面板 + 实时同步流水 + 网页中/英双语（v0.4.1）**：
  * 主控台实时展示 **PC / NAS、Steam Deck、Android** 的在线状态、代理版本与当前连接路由（`本机` / `LAN 局域网` / `Tailscale 外网`）；
  * 顶部一键展开 **实时同步流水抽屉**（持久化保留最近 200 条同步、冲突、备份与升级事件，支持按分类筛选）；
  * 网页顶栏支持 **简体中文 / English 一键无缝切换**。
* **Steam Deck 代理一键远程自更新（v0.4.1）**：PC / NAS 升级后，多设备面板与设置页自动检测 Deck 代理版本差异，一键推送远程静默更新（校验 ELF 头与 SHA-256，Eden 运行中自动延后至退游戏后原子替换并由 `systemd` 自动拉起）。
* **服务端内置定时全库 ZIP 自动备份（v0.4.1）**：在网页 **⚙ 设置** 可直接开启定时自动全库灾备与滚动保留（Windows PC 与 Docker NAS 通用，免写外部脚本），并支持一键下载历史全库快照。
* **Windows PC 免编译开箱即用**：下载解压双击 `savehub-server.exe`，右下角托盘勾选 **开机自动启动**，点击 **一键配置 Windows 防火墙**（或网页 **⚙ 设置** 一键放行，弹窗点「是」自动放行局域网与 Tailscale `100.64.0.0/10`）。
* **Docker / NAS 7×24 小时常驻**：提供多架构官方镜像 `ghcr.io/brustli/savehublan:latest`（`linux/amd64` + `linux/arm64`，约 18 MB，内置 Steam Deck 代理二进制），适配群晖、飞牛 fnOS、极空间、Unraid、树莓派，详见 [docs/DOCKER_NAS_GUIDE.md](docs/DOCKER_NAS_GUIDE.md)。
* **统一配对通道（二维码 + 6 位限时配对码）**：网页右上角一键生成 `savehub://pair` 二维码（同时封装局域网主地址、Tailscale 外网地址与令牌）和 **6 位限时配对码**（5 分钟有效、最多 5 次、防爆破锁定）。
* **Steam Deck 双击图形工具箱**：浏览器下载 `SaveHub-Deck-Toolbox.desktop` 双击运行，通过 SteamOS 原生 `kdialog` 图形弹窗一键完成 **6 位码装代理 + SRM/免 SRM 防抢跑包装器 + 免 Git 持久化开机自启 Tailscale 安装（内置直连 / 局域网代理 / 离线包三层国内网络兜底）**。

### 2. 三端无感同步 + 在家/出门双地址自动切换
* **Android 原生同步（`Eden SaveHub` 共存版 APK）**：
  * 通过幂等脚本 [eden-android/apply_savehub.py](eden-android/apply_savehub.py) 仅在 Kotlin 前端生命周期注入同步钩子，零侵入 C++ 核心、无后台被杀问题，独立包名（`dev.eden.eden_emulator.savehub`）与官方 Eden 和平共存；
  * **进游戏前自动拉取**（离线/外网不可达 Fail-Open 零阻塞）、**退游戏后异步自动上传**、**打开首页静默补传离线进度**；
  * 内置**纯离线扫码**（免 Google Play 服务，适配国内安卓机）、**6 位配对码**（适配无摄像头安卓掌机如 Odin / Retroid）、`SHP1` 配对串粘贴及系统相机 `savehub://pair` 深链唤起；
  * 内置 [.github/workflows/build-eden-android.yml](.github/workflows/build-eden-android.yml)，可在 GitHub Actions 一键云端跟随上游 Eden 升级编译并签名发布。
* **Steam Deck / Linux 后台守护（`savehub-agent`）**：
  * 全部安装于 `/home/deck/`，SteamOS 大版本升级不丢失；支持休眠唤醒 Wall-Clock 跃迁检测、SSE 断线重连与 60 秒兜底对账；
  * 可选 `pre-launch` 启动前防抢跑包装器（最多等待 5 秒拉取云端最新档，离线 <200ms 放行）。
* **双地址并发择优（局域网 + Tailscale）**：
  * Android 与 Steam Deck 均支持同时保存 **局域网主地址** + **Tailscale 备用地址**；在家照常开手机/电脑代理也能毫秒级走局域网，出门连上免费个人版 Tailscale 自动切加密隧道，全程免手动改 IP。

### 3. 防坏档、防冲突与全区中文游戏库
* **绝对进程锁**：Eden 运行期间禁止覆写本地存档（Windows Win32 API / Linux `/proc`），退出防抖落盘后自动同步。
* **跨端逐字节一致的内容哈希**：忽略 ZIP 时间戳、压缩算法与系统垃圾文件，Go 服务端与 Android Kotlin 端采用完全一致的目录 SHA-256 哈希；下载流采用 `Deflate (BestSpeed)` 100% 兼容手机 Eden。
* **安全防呆策略**：空目录/删档**绝不清空云端**；首次存量不一致或双端离线冲突一律隔离进 `conflicts/`，网页端并排对比裁决，败选版本自动转存 `history/`（滚动保留 10 份，支持单条快照下载与一键回滚）。
* **26,600+ 全区 Switch 离线游戏名库**：内置 [internal/titledb/bundled_titledb.json](internal/titledb/bundled_titledb.json) 与精选简中覆写 [internal/titledb/cn_overrides.json](internal/titledb/cn_overrides.json)，彻底告别 `0100...` 十六进制代码，支持网页一键在线更新。

---

## 3 分钟零命令行快速开始

### 第一步：启动存档中心（Windows PC 或 Docker NAS 二选一）

#### 方式 A：Windows PC 免编译开箱即用（推荐个人玩家）
1. 前往 [Releases](https://github.com/brustli/SaveHubLAN/releases) 下载最新 **`SaveHubLAN-windows-amd64.zip`** 并解压（如 `D:\SaveHubLAN`）；
2. 双击运行 **`savehub-server.exe`**（首次启动自动生成 `config.yaml` 和 `data\vault`），右键右下角托盘勾选 **「开机自动启动」**；
3. 点击托盘菜单 **「一键配置 Windows 防火墙」**（或在浏览器打开 `http://127.0.0.1:8765` → **⚙ 设置 → 一键放行局域网 + Tailscale**），弹窗点 **「是」** 即可。

#### 方式 B：Docker / NAS 7×24 小时部署（推荐有群晖/飞牛/树莓派的玩家）
```bash
docker compose up -d
```
或直接拉取官方多架构镜像 `ghcr.io/brustli/savehublan:latest`（自动适配 `x86_64` 与 `ARM64`），打开 `http://<NAS局域网IP>:8765` 即可在网页 **⚙ 设置** 中可视化配齐地址与令牌。图形化部署详见 [docs/DOCKER_NAS_GUIDE.md](docs/DOCKER_NAS_GUIDE.md)。

#### 方式 C：源码自行编译（需 Go 1.22+，零外部依赖）
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

---

### 第二步：接入 Android 手机 / 安卓掌机（10 秒扫码配对）
1. 前往 [Releases](https://github.com/brustli/SaveHubLAN/releases) 下载最新 **`Eden-SaveHub-standard-*.apk`** 安装到手机（与官方 Eden 独立共存）；
2. 在 PC/NAS 网页右上角点开 **「二维码」** 弹窗；
3. 打开手机 **`Eden SaveHub`** → **设置 → SaveHub LAN 云存档** → 点击 **「📷 扫码一键配对」** 扫一下屏幕二维码（无摄像头掌机可点 **「🔑 6 位码 / 粘贴配对」** 输入 6 位数字），自动填完双地址与令牌并测通；
4. 点击 **「立即全量同步」** 完成首轮建档，之后进出游戏即全程自动同步。

> **暂不装魔改 APK 也能用**：直接在手机浏览器打开 `http://<PC或NAS局域网IP>:8765`，使用内置移动优先 PWA 网页手动一键下载/上传 ZIP、管理冲突与回滚历史。

---

### 第三步：接入 Steam Deck（双击图形向导，零命令行）
1. 在 PC/NAS 网页右上角点开 **「二维码」** 记下当前 **6 位配对码**；
2. 切到 Steam Deck **桌面模式**，浏览器打开 `http://<PC或NAS局域网IP>:8765` → **⚙ 设置 → ⬇ 下载双击安装器 (.desktop)**；
3. 在文件管理器双击 **`SaveHub-Deck-Toolbox.desktop`**，按图形弹窗依次点击：
   * **「1. 安装/更新后台同步代理」** → 填入 6 位配对码，自动装好 `systemd --user` 常驻服务；
   * **「2. 配置启动前防抢跑同步」** → 支持 **免 SRM 桌面直启** 或 **Steam ROM Manager 独立封面模式**；
   * **「3. 安装/配置 Tailscale 外网直连（可选）」** → 免 Git 持久化装进 `/opt/tailscale` 并自动开启开机自启，弹出二维码用手机扫一下登录即完成外网打通。
4. 完整 Steam Deck 新手配置与装游戏教程见：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)。

> 命令行老手也可继续在 Konsole 一行安装：`curl --noproxy '*' -sSL http://<PC局域网IP>:8765/install-deck.sh | bash`

---

## 日常运维与进阶功能

* **外网漫游（Tailscale 免费个人版小贴士）**：
  * Tailscale 免费 Personal 方案支持最多 3 名用户、100 台设备，绝大多数场景走 P2P 点对点直连不限速、不收流量费；
  * 建议在 [Tailscale 设备管理台](https://login.tailscale.com/admin/machines) 对常驻设备点击 `... → Disable key expiry`，避免 180 天后密钥过期掉线；
  * 在 PC/NAS 网页 **⚙ 设置** 点击 **「自动检测 Tailscale IP」** 一键填入外网备用地址并保存，客户端扫码即可同时带走双地址。
* **跟随上游 Eden 升级 Android APK**：
  * Fork 本仓库后，在 **Settings → Secrets → Actions** 配置持久化签名密钥（`EDEN_KEYSTORE_B64`、`EDEN_KEYSTORE_PASS`、`EDEN_KEY_ALIAS`）；
  * 前往 **Actions → `Build Eden Android (SaveHub Edition)` → `Run workflow`**，选择风味（`standard` / `legacy` / `optimized`）即可云端自动编译并发布新 Release，手机直接覆盖安装保留全部存档与配置。
* **Vault 异地定时备份（防单机硬盘损坏）**：
  ```powershell
  # 增量备份至 OneDrive / 移动硬盘 / NAS
  powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubVault"

  # 注册每日 23:30 自动 ZIP 快照（保留最近 14 份，免管理员权限）
  powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubZips" -ZipSnapshot -KeepSnapshots 14 -RegisterDailyTask -TaskTime "23:30"
  ```
* **向 Steam Deck 一键推送新游戏 ROM**：
  ```powershell
  powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\your-game.xci" -DeckHost "steamdeck.local"
  ```

---

## 多模拟器扩展路线（Roadmap）

Vault 目录与 REST API 已按 `vault/<platform>/<title_id>/` 两级命名空间与 [internal/adapter/](internal/adapter/) 接口解耦，未来接入更多模拟器无需改动核心引擎：

* **Ryujinx / Kenji-NX**：新增 `kenji-nx` 适配器，映射 `bis/user/save/<save_id>/0` 与 TitleID 关联表；
* **RetroArch / PPSSPP / PCSX2 (ARMSX2) / Azahar (3DS)**：复用确定性目录哈希、滚动历史、冲突隔离与 Web UI 卡片；
* **PC 独立游戏自定义存档目录**：通过自定义路径映射实现 PC 与 Steam Deck 间的非 Steam 游戏云同步。

---

## 仓库目录结构

```text
SaveHubLAN/
├── cmd/
│   ├── savehub-server/                 # Windows 托盘 / Linux 无头 / Docker 服务端入口
│   └── savehub-agent/                  # Steam Deck / Linux 后台守护与 pre-launch 入口
├── internal/                           # 同步核心、Vault、哈希、ZIP 清洗、QR 引擎、防火墙、内嵌 Web UI
├── eden-android/                       # Android Eden 原生同步注入脚本与 Kotlin 模块 (GPL-3.0-or-later)
├── .github/workflows/
│   ├── release.yml                     # 标签自动发版（Windows/Linux/Deck 二进制 + 多架构 Docker 镜像）
│   └── build-eden-android.yml          # 云端自动构建签名版 Eden SaveHub APK（含 ccache 缓存）
├── Dockerfile & docker-compose.yml     # 7×24h 多架构容器化部署
├── scripts/                            # 本地编译、防火墙、TitleDB 更新、Vault 备份、ROM 推送脚本
├── docs/
│   ├── STEAM_DECK_EDEN_GUIDE.md        # Steam Deck 完整新手部署与游戏入库指南
│   └── DOCKER_NAS_GUIDE.md             # 群晖 / 飞牛 fnOS / 极空间 / 树莓派 Docker 部署指南
├── SPEC.md                             # 系统架构与接口设计规格书
├── LICENSE                             # 核心代码 MIT 许可证
└── eden-android/LICENSE                # Android 集成模块 GPL-3.0-or-later 许可证
```

---

## 开源许可与免责声明

* **双重许可**（详见 [NOTICE](NOTICE)）：
  * 核心 Go 服务端、Steam Deck 代理、内嵌 Web UI、Docker 打包与工具脚本（`eden-android/` 以外全部代码）采用 **[MIT License](LICENSE)** 开源；
  * `eden-android/` 下的 Kotlin 同步模块与注入脚本采用 **[GNU GPL v3.0 or later](eden-android/LICENSE)** 开源，以完全兼容上游 Eden / yuzu Android 许可证。
* **免责声明**：
  * 本项目仅提供用户自有存档文件的局域网/私网同步工具，**不包含、不分发、也不提供**任何受版权保护的游戏镜像（ROM / NSP / XCI）、解密密钥（`prod.keys` / `title.keys`）或任天堂固件；
  * 请确保仅在合法拥有正版游戏并遵守当地法律法规的前提下使用相关模拟器与本工具；
  * Nintendo Switch 为任天堂株式会社注册商标，本项目与 Nintendo、Eden 或 Valve 无任何官方关联。
