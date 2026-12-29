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

* **纯 Go 零外部依赖（`CGO_ENABLED=0`）**：一套代码直接交叉编译 Windows 托盘服务端（`savehub-server.exe`）与 SteamOS 后台代理（`savehub-agent`）。
* **内置 26,600+ 全区 Switch 离线游戏名映射库**：内嵌 [internal/titledb/bundled_titledb.json](internal/titledb/bundled_titledb.json)（合并 CN/HK/US/GB/JP 全区 26,600+ 款基础游戏 + 4,380+ 中文名 + 跨区中文传播 + 精选简中覆写 [internal/titledb/cn_overrides.json](internal/titledb/cn_overrides.json)），服务端启动时自动升级本地字典并回填未命名游戏；可随时通过 `python scripts/update-titledb.py` 或网页「在线更新 TitleDB」同步社区最新游戏。
* **Android 原生无感同步（`eden-android/` + GitHub Actions 云端构建）**：
  * 零侵入 C++ 核心，通过幂等脚本 [eden-android/apply_savehub.py](eden-android/apply_savehub.py) 仅在 Kotlin 前端生命周期注入同步钩子，完全规避安卓杀后台问题；
  * **进游戏前自动拉取**（`NativeEmulation` 线程，离线/外网 Fail-Open 零阻塞放行）、**退游戏后异步自动上传**、**打开 App 首页自动静默补传离线进度**；
  * **双地址并发自动切换（局域网 + Tailscale）**：支持同时配置主地址（如 `http://192.168.0.101:8765`）与备用地址（如 Tailscale `http://100.x.y.z:8765`），并发探测择优直连——在家不开 Tailscale（可照常开手机代理）毫秒级走局域网，在外开 Tailscale 自动走外网加密隧道，无需手动切换 IP；
  * 支持独立共存包名 **`Eden SaveHub`**（`dev.eden.eden_emulator.savehub`），与官方 Eden 并存互不覆盖；
  * 内置 [.github/workflows/build-eden-android.yml](.github/workflows/build-eden-android.yml)，云端自动拉取上游 Eden 源码、注入同步模块、使用持久化 Release 密钥签名并发布至 GitHub Releases（已启用 `ccache` / CPM / Gradle 缓存加速）。
* **实机验证的防坏档与防冲突机制**：
  * 确定性目录内容 SHA-256 哈希（忽略 ZIP 压缩方式、顺序、时间戳与系统垃圾文件），Go 服务端与 Android Kotlin 端算法逐字节对齐；
  * 下载流（`format=eden_android` 与 `format=flat`）统一采用 `Deflate (BestSpeed)` 流式下发，100% 兼容 Android `ZipInputStream` / `ZipFile` 并显著压缩局域网传输体积；
  * Eden 运行期间**绝对进程锁**（Windows Win32 API / Linux `/proc`），退出自动防抖上传、解压校验哈希后原子替换 + 本地滚动备份；
  * 本地空目录/删档**绝不清空云端**；首次存量不一致或双端离线冲突一律隔离至 `conflicts/`，网页并排对比裁决且败选版自动留底进 `history/`（滚动保留 10 份）；
  * 兼容 PC 规则模式 VPN（智能过滤 Clash/Wintun/VMware/UU 加速器等虚拟网卡），内置纯 Go 离线 SVG 二维码与可选物理网卡 mDNS，预留可选 `auth_token` 鉴权（方便配合 Tailscale/ZeroTier 扩展至外网）；
  * 移动端 Web UI 保留浏览器 `localStorage` 版本追踪、多文件批量导入以及 Chrome 固定目录直读直写（File System Access API + IndexedDB）。

---

## 快速开始

### 1. 一键编译 PC 服务端与 Steam Deck 代理
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```
编译产物：
* `dist\savehub-server.exe`（Windows 系统托盘服务端）
* `dist\savehub-agent`（Steam Deck `linux/amd64` 代理，并自动同步至 `data\agent-bin\savehub-agent` 供局域网一键安装）

### 2. 放行 Windows 局域网防火墙（仅首次；如需 Tailscale 外网访问请追加 `-IncludeTailscale`）
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\setup-firewall.ps1 -IncludeTailscale
```
> `-IncludeTailscale` 仅额外放行 Tailscale 私有加密网段（`100.64.0.0/10`）访问 TCP `8765`，不会向公共 Wi-Fi 暴露端口；开启外网接入时建议同时在 `config.yaml` 配置强 `auth_token`。

### 3. 启动 Windows PC 服务端
双击运行 `dist\savehub-server.exe`（首次运行自动在同级生成 `config.yaml` 与 `data\vault`）。右键右下角系统托盘图标可打开管理页、复制局域网地址、勾选开机自启或直达 Vault 目录。

### 4. 部署 Steam Deck 后台代理与游戏模式集成
在 Steam Deck 桌面模式终端执行 PC 网页端「设置」里展示的一键命令（跳过系统代理，确保走内网直连）：
```bash
curl --noproxy '*' -sSL http://<PC局域网IP>:8765/install-deck.sh | bash
```
完整从零配置 Eden AppImage + Steam ROM Manager + `savehub-agent` 指南见：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)。

### 5. 安装或升级 Android 原生同步版（`Eden SaveHub`）
1. 前往仓库 [Releases](https://github.com/brustli/SaveHubLAN/releases) 下载最新 `Eden-SaveHub-standard-*.apk` 安装到手机（与官方 Eden 共存）；
2. 打开 **`Eden SaveHub`** → **设置 → SaveHub LAN 云存档** → 确认 PC 局域网地址 → 点击 **「测试连接」** 与 **「立即全量同步」**，之后进出游戏即全程自动同步；
3. **未来跟随上游 Eden 升级**：进入仓库 **Actions → `Build Eden Android (SaveHub Edition)` → `Run workflow`**，选择构建风味（`standard` / `legacy` / `optimized`）即可云端自动构建并发布新 Release，手机直接覆盖安装并完整保留本地数据（需预先在仓库 Secrets 配置持久化签名密钥 `EDEN_KEYSTORE_B64`、`EDEN_KEYSTORE_PASS`、`EDEN_KEY_ALIAS`）。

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
│   └── build-eden-android.yml       # GitHub Actions 云端编译与 Release 发布工作流
├── scripts/                         # Windows 编译与防火墙脚本
├── docs/STEAM_DECK_EDEN_GUIDE.md    # Steam Deck 完整配置与部署指南
└── SPEC.md                          # 完整需求与架构规格文档
```

---

## 文档索引
* 完整需求与架构规格：[SPEC.md](SPEC.md)
* Steam Deck 完整部署指南：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)
