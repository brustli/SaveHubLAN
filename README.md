# SaveHub LAN

面向 **Windows PC + Steam Deck + Android 手机** 的 Switch 模拟器（V1 专注 **Eden**）局域网局部云存档中心。

支持 **三端全自动无感同步**：Windows PC 作为局域网唯一可信存档中心（Vault）与 Web 宿主；Steam Deck 在游戏模式下通过 `systemd --user` 守护进程静默双向同步；Android 手机既可安装内嵌同步模块的 **`Eden SaveHub`** 共存版 APK 实现进游戏自动拉取、退游戏自动上传，也可随时使用浏览器 PWA 网页管理存档、比对裁决冲突与一键回滚。

```text
                [ Android 手机 ]
        ├─ 方案 A：Eden SaveHub 原生共存版 APK（进游戏自动拉取 / 退游戏自动上传 / 离线零阻塞）
        └─ 方案 B：局域网浏览器 PWA（一键收发 ZIP / 冲突并排裁决 / 历史快照回滚）
                        │
                        ▼ HTTP / REST / SSE
[ Steam Deck (Eden) ] ◄───────────────────► [ Windows PC (单中心服务端) ]
 (Go 后台 Agent)                             ├── Windows 系统托盘常驻（开机自启/状态灯）
 ├── EmuDeck + SRM 游戏模式直启               ├── Central Vault（主存档库 + 10 份历史 + 冲突隔离）
 ├── /proc 进程锁防写坏档                     ├── 可选 Local Watcher（未装 Eden 时自动纯云端模式）
 └── 唤醒快连 + 可选 pre-launch 包装器        ├── 内嵌移动端优先 Web UI + 离线 TitleDB + 二维码
                                             └── 托管 Steam Deck 局域网一键安装脚本 (/install-deck.sh)
```

---

## 核心特性

* **零命令行可视化配置与设备配对（v0.4+）**：
  * **Windows 一键放行防火墙**：系统托盘菜单与网页 **⚙ 设置** 内建防火墙状态监测与 UAC 一键放行按钮（同时放行局域网 + Tailscale `100.64.0.0/10` 端口），普通玩家无需打开 PowerShell；
  * 网页右上角 **⚙ 设置** 支持直接可视化修改局域网主地址覆写、外网备用地址（一键识别并填入本机 Tailscale IP）与 `auth_token`（支持一键生成随机强令牌），即时生效并原子持久化到 `config.yaml`；
  * 网页右上角 **二维码** 内置「客户端扫码配对（`savehub://pair` 二维码，内嵌主/备双地址与令牌）+ **6 位限时临时配对码**」双通道，同时保留手机浏览器 PWA 扫码直连；
  * **Steam Deck 双击图形化工具箱（`SaveHub-Deck-Toolbox.desktop`）**：调用 SteamOS 原生 `kdialog` 图形向导，零终端命令一键完成 **6 位配对码装代理 + SRM/免 SRM 防抢跑包装器 + 免 Git 持久化开机自启 Tailscale 安装（支持直连/局域网代理/离线包三层国内兜底）**；
  * 支持 **多架构 Docker / NAS 7×24 小时部署**（`ghcr.io/brustli/savehublan:latest`，`linux/amd64` + `linux/arm64`，约 18 MB，内置 Steam Deck 代理二进制），并配齐 GitHub Actions 自动发版（[.github/workflows/release.yml](.github/workflows/release.yml)）。
* **纯 Go 零外部依赖（`CGO_ENABLED=0`）**：一套代码直接交叉编译 Windows 托盘服务端（`savehub-server.exe`）、Linux 无头服务端与 SteamOS 后台代理（`savehub-agent`）。
* **内置 26,600+ 全区 Switch 离线游戏名映射库**：内嵌 [internal/titledb/bundled_titledb.json](internal/titledb/bundled_titledb.json)（合并 CN/HK/US/GB/JP 全区 26,600+ 款基础游戏 + 4,380+ 中文名 + 跨区中文传播 + 精选简中覆写 [internal/titledb/cn_overrides.json](internal/titledb/cn_overrides.json)），服务端启动时自动升级本地字典并回填未命名游戏；可随时通过 `python scripts/update-titledb.py` 或网页「在线更新 TitleDB」同步社区最新游戏。
* **Android 原生无感同步（`eden-android/` + GitHub Actions 云端构建）**：
  * 零侵入 C++ 核心，通过幂等脚本 [eden-android/apply_savehub.py](eden-android/apply_savehub.py) 仅在 Kotlin 前端生命周期注入同步钩子，完全规避安卓杀后台问题；
  * **进游戏前自动拉取**（`NativeEmulation` 线程，离线/外网 Fail-Open 零阻塞放行）、**退游戏后异步自动上传**、**打开 App 首页自动静默补传离线进度**；
  * **零手打一键配对（扫码 / 6 位配对码 / 深链）**：内置纯离线二维码扫描（不依赖 Google Play 服务，适配国内全系安卓机）、**6 位限时配对码**（适配无摄像头安卓掌机如 Odin/Retroid）、`SHP1` 配对串粘贴及系统相机 `savehub://pair` 深链唤起，扫一下 PC/NAS 网页二维码自动填完主地址、外网备用地址与访问令牌并即时测通；
  * **双地址并发自动切换（局域网 + Tailscale）**：支持同时配置主地址（如 `http://192.168.0.101:8765`）与备用地址（如 Tailscale `http://100.x.y.z:8765`），并发探测择优直连——在家不开 Tailscale（可照常开手机代理）毫秒级走局域网，在外开 Tailscale 自动走外网加密隧道，无需手动切换 IP；
  * 支持独立共存包名 **`Eden SaveHub`**（`dev.eden.eden_emulator.savehub`），与官方 Eden 并存互不覆盖；
  * 内置 [.github/workflows/build-eden-android.yml](.github/workflows/build-eden-android.yml)，云端自动拉取上游 Eden 源码、注入同步模块、使用持久化 Release 密钥签名并发布至 GitHub Releases（已启用 `ccache` / CPM / Gradle 缓存加速）。
* **Steam Deck 静默同步与外网漫游（`cmd/savehub-agent/`）**：
  * `systemd --user` 常驻后台（全部位于 `/home/deck/`，SteamOS 升级不丢失），支持休眠唤醒 Wall-Clock 跃迁检测、SSE 假死自动重连、60 秒定时兜底对账；
  * **双地址自动切换（`server_url` + `fallback_server_url`）**：在家优先走局域网直连，出门配合 Tailscale 自动切外网加密隧道；
  * **SRM 启动前防抢跑包装器（`pre-launch`）**：通过 `eden-savehub-launch.sh` 在启动 Eden 前最多等待 5 秒拉取最新云端存档，离线 <200ms 零阻塞放行。
* **实机验证的防坏档与防冲突机制**：
  * 确定性目录内容 SHA-256 哈希（忽略 ZIP 压缩方式、顺序、时间戳与系统垃圾文件），Go 服务端与 Android Kotlin 端算法逐字节对齐；
  * 下载流（`format=eden_android` 与 `format=flat`）统一采用 `Deflate (BestSpeed)` 流式下发，100% 兼容 Android `ZipInputStream` / `ZipFile` 并显著压缩局域网传输体积；
  * Eden 运行期间**绝对进程锁**（Windows Win32 API / Linux `/proc`），退出自动防抖上传、解压校验哈希后原子替换 + 本地滚动备份；
  * 本地空目录/删档**绝不清空云端**；首次存量不一致或双端离线冲突一律隔离至 `conflicts/`，网页并排对比裁决且败选版自动留底进 `history/`（滚动保留 10 份，支持 Web 端**单条历史快照一键下载或回滚**）；
  * 兼容 PC 规则模式 VPN（智能过滤 Clash/Wintun/VMware/UU 加速器等虚拟网卡），内置纯 Go 离线 SVG 二维码与可选物理网卡 mDNS，预留可选 `auth_token` 鉴权（方便配合 Tailscale/ZeroTier 扩展至外网）；
  * 移动端 Web UI 保留浏览器 `localStorage` 版本追踪、多文件批量导入以及 Chrome 固定目录直读直写（File System Access API + IndexedDB）。

---

## 快速开始

### 1. 获取服务端（任选一种：免编译开箱即用 / Docker NAS / 源码编译）
* **方式 A：Windows PC 免编译开箱即用（推荐普通玩家）**
  前往仓库 [Releases](https://github.com/brustli/SaveHubLAN/releases) 下载 `SaveHubLAN-windows-amd64.zip`，解压后双击 `savehub-server.exe` 即可运行。
* **方式 B：NAS / 软路由 / 树莓派 Docker 7×24 小时部署**
  直接拉取 `ghcr.io/brustli/savehublan:latest`（或使用根目录 [docker-compose.yml](docker-compose.yml) 执行 `docker compose up -d`），群晖/飞牛 fnOS 图形化步骤见 [docs/DOCKER_NAS_GUIDE.md](docs/DOCKER_NAS_GUIDE.md)。
* **方式 C：自行源码编译（需 Go 1.22+）**
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```
编译产物：
* `dist\savehub-server.exe`（Windows 系统托盘服务端）
* `dist\savehub-agent`（Steam Deck `linux/amd64` 代理，并自动同步至 `data\agent-bin\savehub-agent` 供局域网一键安装）

### 2. 启动 Windows PC 服务端并一键放行防火墙（零命令行）
1. 双击运行 `savehub-server.exe`（首次运行自动在同级生成 `config.yaml` 与 `data\vault`），右下角托盘勾选 **「开机自动启动」**；
2. 点击托盘菜单 **「一键配置 Windows 防火墙」**（或在浏览器打开 `http://127.0.0.1:8765` → **⚙ 设置 → 一键放行局域网 + Tailscale**），系统弹出管理员授权点 **「是」** 即可完成（命令行用户也可继续运行 `.\scripts\setup-firewall.ps1 -IncludeTailscale`）。

### 3. 部署 Steam Deck 后台代理（双击图形化工具箱，零命令行）
在 Steam Deck 桌面模式打开浏览器访问 `http://<PC或NAS局域网IP>:8765` → **⚙ 设置 → ⬇ 下载双击安装器 (.desktop)**，双击运行后按弹窗依次点选即可完成 6 位码配对、防抢跑配置与可选持久化 Tailscale 外网通道安装（也支持 Konsole 执行 `curl --noproxy '*' -sSL http://<PC局域网IP>:8765/install-deck.sh | bash`）。
完整 Steam Deck 新手教程（含**免 SRM 极简模式**与进阶 SRM 独立封面）见：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)。

### 5. 安装或升级 Android 原生同步版（`Eden SaveHub`）
1. 前往仓库 [Releases](https://github.com/brustli/SaveHubLAN/releases) 下载最新 `Eden-SaveHub-standard-*.apk` 安装到手机（与官方 Eden 共存）；
2. 打开 **`Eden SaveHub`** → **设置 → SaveHub LAN 云存档** → 点击顶部 **「📷 扫码一键配对」** 扫描 PC/NAS 网页右上角二维码（无摄像头掌机可点 **「🔑 6 位码 / 粘贴配对」**），1 秒自动填完主/备双地址与令牌并自动测试连通，再点 **「立即全量同步」**，之后进出游戏即全程自动同步；
3. **未来跟随上游 Eden 升级**：进入仓库 **Actions → `Build Eden Android (SaveHub Edition)` → `Run workflow`**，选择构建风味（`standard` / `legacy` / `optimized`）即可云端自动构建并发布新 Release，手机直接覆盖安装并完整保留本地数据（需预先在仓库 Secrets 配置持久化签名密钥 `EDEN_KEYSTORE_B64`、`EDEN_KEYSTORE_PASS`、`EDEN_KEY_ALIAS`）。

### 6. 日常运维：Vault 异地定时备份 & Steam Deck 一键传新游戏

* **PC Vault 二次异地备份**（防止单机硬盘故障，支持增量复制、ZIP 快照与自动注册每日计划任务）：
  ```powershell
  # 增量备份到 OneDrive / 移动硬盘 / NAS 目录
  powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubVault"

  # 注册每日 23:30 自动定时快照（保留最近 14 份 ZIP，免管理员权限）
  powershell -ExecutionPolicy Bypass -File .\scripts\backup-vault.ps1 -DestDir "D:\Backups\SaveHubZips" -ZipSnapshot -KeepSnapshots 14 -RegisterDailyTask -TaskTime "23:30"
  ```
* **向 Steam Deck 一键推送新 Switch ROM**：
  ```powershell
  powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\sdtempdata\新游戏.xci"
  ```
  传完后在 Steam Deck 打开 Steam ROM Manager → `Parse` → `Save to Steam` 即可加入游戏模式（详见 [docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md) 第 5 步）。
* **Tailscale 长期运行小贴士**：在 Tailscale 管理台（https://login.tailscale.com/admin/machines ）对已接入设备点击 `... → Disable key expiry`，避免 180 天后密钥过期导致外网断连。

---

## 多模拟器扩展路线（Roadmap）

Vault 与 REST API 已按 `vault/<platform>/<title_id>/` 两级命名空间与 [internal/adapter/](internal/adapter/) 抽象隔离，未来扩展至其他模拟器无需改动核心引擎与同步协议：

* **Ryujinx / Kenji-NX**：新增 `kenji-nx` 平台适配器，映射 `bis/user/save/<save_id>/0` 与 TitleID 关联表；
* **RetroArch / PSP (PPSSPP) / PS2 (PCSX2) / 3DS (Azahar)**：按核心/游戏哈希注册平台目录，复用相同的确定性目录哈希、滚动历史、冲突隔离与 Web UI 卡片视图；
* **PC 独立游戏自定义目录**：通过配置声明 `platform: pc` 与自定义本地路径映射，实现 PC 与 Steam Deck 间的非 Steam 云存档同步。

---

## 仓库目录结构

```text
SaveHubLAN/
├── cmd/
│   ├── savehub-server/              # Windows PC 托盘服务端入口
│   └── savehub-agent/               # Steam Deck 后台守护进程与 pre-launch 入口
├── internal/                        # 核心同步引擎、Vault、哈希、ZIP 清洗、HTTP/SSE、内嵌 Web UI
├── eden-android/
│   ├── apply_savehub.py             # 上游 Eden Android 幂等注入脚本
│   └── src/org/yuzu/yuzu_emu/savehub/  # 原生 Kotlin 同步模块与 Material 3 设置弹窗
├── .github/workflows/
│   ├── build-eden-android.yml       # GitHub Actions 云端编译 Eden SaveHub APK 工作流（含 ccache 缓存）
│   └── release.yml                  # 自动构建 Windows/Linux/Deck 发布包与多架构 Docker 镜像
├── Dockerfile & docker-compose.yml  # 7x24h NAS / Linux / 树莓派容器化部署
├── scripts/                         # 编译、防火墙、TitleDB 更新、Vault 备份、Deck ROM 推送脚本
├── docs/
│   ├── STEAM_DECK_EDEN_GUIDE.md     # Steam Deck 完整配置、新游戏入库与部署指南
│   └── DOCKER_NAS_GUIDE.md          # NAS（飞牛/群晖/极空间）与 Docker 图形化部署指南
└── SPEC.md                          # 完整需求与架构规格文档
```

---

## 文档索引
* 完整需求与架构规格：[SPEC.md](SPEC.md)
* Steam Deck 完整部署指南：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)
* NAS / Docker 7×24 小时部署指南：[docs/DOCKER_NAS_GUIDE.md](docs/DOCKER_NAS_GUIDE.md)
