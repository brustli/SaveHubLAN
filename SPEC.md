# SaveHub LAN — Switch 模拟器三端局域网云存档系统规格文档（最终定稿）

> 本文档基于三轮需求梳理与 Android 端 Eden 实机导出存档包（`ASTRAL CHAIN 保存数据 - 2026-12-27 12_23.zip`）实测结果收口定稿，作为后续分阶段开发的唯一权威规格。

---

## 1. 系统定位、角色划分与网络拓扑

### 1.1 核心定位
面向**单人单账号**玩家打造的 Switch 模拟器（V1 专注 **Eden**）局域网私有云存档系统，采用**单中心星型拓扑（Client-Server）**：

```text
                      [ Android 手机 (Eden) ]
                     (浏览器 PWA 访问 Web UI)
                      ↑ 下载含<TitleID>/的ZIP  ↓ 一键上传手机导出ZIP
                      │                       │
[ Steam Deck (Eden) ] ◄─── HTTP / SSE ────► [ Windows PC (单中心服务端) ]
(Go 后台 Agent)       │                     ├── Windows 系统托盘常驻 (开机自启/状态提示)
├── EmuDeck + SRM     │                     ├── Central Vault (主存档库 + 10份历史 + 冲突隔离)
│   游戏模式原生直启   │                     ├── Local Watcher (可选：PC 未装 Eden 时纯云端模式)
├── 进程锁防写坏档     │                     ├── 内嵌移动端优先 Web UI + REST API + 二维码
└── 唤醒快连 + 可选    │                     ├── 智能过滤虚拟网卡的局域网 IP 探测 + 可选 mDNS
    启动前同步包装器   │                     └── 托管 Deck 一键安装脚本 (/install-deck.sh)
```

### 1.2 三端定位明确
1. **Windows PC（`savehub-server.exe`）**：
   - 局域网唯一可信存档中心（Vault）与 Web 服务宿主，以 **Windows 系统托盘图标**常驻运行。
   - **支持无模拟器纯云端模式**：即使 PC 未安装 Eden，服务端也安静、稳定地作为三端云存档存储中心运行；若后续安装 Eden（标准版或便携版），可无缝启用 PC 本机自动双向同步。
2. **Steam Deck（`savehub-agent`）**：
   - 使用 **Eden Linux AppImage + EmuDeck + Steam ROM Manager (SRM)** 直接嵌入 Steam Deck **游戏模式**启动 Switch 游戏（全程无需切桌面模式，三端同属 Eden，存档 100% 原生互通）。
   - `savehub-agent` 以 `systemd --user` 后台常驻，在游戏模式与桌面模式下全程静默工作；通过 PC 托管的一行局域网 `curl` 命令即可完成安装与自启配置。
3. **Android 手机（Eden）**：
   - 通过手机浏览器访问 PC Web UI（支持 PWA「添加到主屏幕」），完成一键导入/导出存档 ZIP、冲突比对裁决、历史回滚与全量备份。

### 1.3 技术选型（零外部依赖、纯 Go 交叉编译）
* **服务端与代理**：**Go 1.22+**，全链路 **`CGO_ENABLED=0`**，单代码库直接编译：
  - `windows/amd64`：`savehub-server.exe`（纯 Go Win32 系统托盘，无黑框、无外部 DLL 依赖）
  - `linux/amd64`：`savehub-agent`（单文件无依赖静态二进制，供 Steam Deck 直接拉取运行）
* **元数据存储**：文件系统 + 原子写入 JSON（临时文件写入 + `fsync` + 原子重命名），零数据库依赖，排错与手工恢复直观可靠。
* **Web 前端**：Go `//go:embed` 内嵌原生 HTML + 轻量 CSS + 原生 ES6 JS（零前端构建依赖，加载极速），移动端优先响应式卡片布局 + PWA Manifest。
* **网络与 VPN 代理兼容设计**：
  - **静态局域网 IP 为主**（固定端口默认 `8765`）：PC 开启规则模式代理（Clash/Mihomo/v2rayN 等）不影响局域网静态 IP 入站访问。
  - **智能物理网卡探测 + 扫码直连**：服务端自动枚举本机真实局域网 IPv4 地址，**显式过滤**回环地址、APIPA（`169.254.x.x`）及常见 VPN/TUN/虚拟网卡（`198.18.0.0/15`、`Wintun`、`Clash`、`Meta`、`sing-box`、`TAP`、`Hyper-V/vEthernet`、`VMware`、`VirtualBox`），在托盘菜单与网页直接展示可访问 URL 与二维码。
  - **mDNS（`savehub.local`）作为可选兜底**：可在 `config.yaml` 开关（默认开启但仅绑定过滤后的物理局域网网卡，防止 TUN 虚拟网卡污染广播）。
  - **访问安全**：局域网默认免密，在 `config.yaml` 预留可选 `auth_token` 字段（配置非空值后自动开启 Cookie/Bearer Token 鉴权，方便未来扩展至 Tailscale/ZeroTier 组网）。

---

## 2. 目录结构、扩展模型与实测存档规范

### 2.1 多平台适配器抽象（V1 专注 Eden）
数据存储与 API 严格按 `platform / title_id` 两级命名空间隔离，代码层抽象 `EmulatorAdapter` 接口：
* **V1 内置 `eden` 适配器**（单用户模式，各端自动探测或锁定唯一活跃的 32 位十六进制 `<UserID>`，跨设备通过 16 位大写 `<TitleID>` 自动映射）。
* **后续扩展**：无需改动 Vault 主结构与协议即可新增 `ryujinx`/`kenji-nx` 或自定义 PC 目录适配器。

### 2.2 路径探测规则（兼容大小写与多安装方式）
* **Windows PC（本地同步可选）**：
  - `local_sync.mode`：`auto`（默认）| `enabled` | `disabled`
  - `auto` 模式下依次探测：`config.yaml` 手动指定的 `nand_root` → `%APPDATA%\eden\nand` → 同级/自定义便携版路径；若均不存在，自动进入**纯云端存储模式**（状态显示「未检测到本地 Eden，纯云端模式运行」，不报错、不弹窗）。
* **Steam Deck（`savehub-agent`）**：
  - 兼容 Linux 路径大小写与 EmuDeck 软链接，按优先级自动探测：
    1. `config.yaml` 显式配置的 `nand_root`
    2. `/home/deck/.local/share/eden/nand`
    3. `/home/deck/.local/share/Eden/nand`
    4. EmuDeck 路径及软链接解析：`/home/deck/Emulation/saves/eden`、`/run/media/mmcblk0p1/Emulation/saves/eden`
    5. Flatpak 回退：`/home/deck/.var/app/*/data/[Ee]den/nand`
  - 在 `<nand_root>/user/save/0000000000000000/` 下定位用户存档目录（排除全零 `0000000000000000` 系统设备目录，取唯一或最近活跃的 32 位 `<UserID>` 并自动写入本地状态锁定；也可在配置显式指定 `user_id`）。

### 2.3 PC 服务端运行目录与 Vault 结构
Vault 默认位于程序同级 `data/vault`（可在 `config.yaml` 自由修改至任意盘符，如 `D:\SaveHubVault`）：

```text
SaveHubLAN/
├── savehub-server.exe               # PC 服务端主程序（托盘常驻）
├── config.yaml                      # 主配置文件（端口、vault_dir、mDNS、Token、本地同步设置）
└── data/
    ├── logs/                        # 按天/体积滚动的运行日志
    ├── agent-bin/
    │   └── savehub-agent            # 供 Steam Deck 局域网一键拉取的 linux/amd64 二进制
    └── vault/
        ├── titledb.json             # 离线中英文 Switch TitleID 字典（内置基线 + 支持在线刷新）
        ├── registry.json            # 已纳管游戏索引
        └── eden/
            └── 01007300020FA000/    # 16位大写十六进制 TitleID
                ├── meta.json        # 游戏元信息（名称、版本、哈希、文件统计、设备、时间、状态）
                ├── latest.zip       # 规范化平铺存档包（无外层 TitleID 目录，Store 无压缩直存）
                ├── history/         # 滚动历史快照（默认保留最近 10 份）
                │   └── 20261227_143005_steam-deck_rev3.zip
                └── conflicts/       # 冲突隔离区（双端冲突绝不静默覆盖）
                    ├── 20261227_161022_android.zip
                    └── 20261227_161022_android.json
```

### 2.4 单游戏元数据 `meta.json` 规范

```json
{
  "platform": "eden",
  "title_id": "01007300020FA000",
  "display_name": "异界锁链",
  "english_name": "ASTRAL CHAIN",
  "custom_alias": "",
  "revision": 4,
  "content_hash": "sha256:9f86d081884c7d659a2feaa0...",
  "file_count": 3,
  "total_bytes": 17168576,
  "newest_file_mtime": "2026-12-27T12:23:10+08:00",
  "files": [
    {"path": "GameData.dat", "size": 14404544, "mtime": "2026-12-27T12:23:10+08:00"},
    {"path": "SlotData_0.dat", "size": 1382016, "mtime": "2026-12-27T12:23:10+08:00"},
    {"path": "SlotData_1.dat", "size": 1382016, "mtime": "2026-12-27T12:23:10+08:00"}
  ],
  "updated_at": "2026-12-27T14:30:05+08:00",
  "source_device": "steam-deck",
  "status": "synced",
  "ignored": false,
  "archived": false
}
```

### 2.5 确定性目录哈希（`content_hash`）与打包压缩规范
* **确定性哈希算法**：
  - 绝不对 `.zip` 容器字节算哈希；遍历规范化后的所有常规文件（自动忽略 `.DS_Store`、`Thumbs.db`、`desktop.ini` 与空目录）。
  - 统一路径分隔符为 `/`，按 UTF-8 字节序升序排列。
  - 依次将 `strconv.Itoa(len(relPath)) + ":" + relPath + "\x00" + strconv.FormatInt(size, 10) + "\x00"` 与文件内容字节流喂入 SHA-256，输出 `sha256:<hex>`，保证 Windows / Linux / Android 上传解析三端 100% 一致。
* **ZIP 压缩策略（基于实机样本优化）**：
  - 实测手机 Eden 导出的《异界锁链》存档（17.17 MB）本身为高熵加密/已压缩数据，Deflate 压缩后体积反而微增。
  - 因此 Vault 内部 `latest.zip`、历史快照及下载流式封装默认采用 **`zip.Store`（无压缩直存）**，在保证标准 ZIP 兼容的前提下大幅降低 PC 与 Steam Deck 打包耗时和 CPU 占用。

### 2.6 Android Eden ZIP 结构实测规范与清洗策略
实测 `ASTRAL CHAIN 保存数据 - 2026-12-27 12_23.zip` 内部结构：
```text
01007300020FA000/SlotData_0.dat
01007300020FA000/GameData.dat
01007300020FA000/SlotData_1.dat
```

据此确立**双向 ZIP 清洗与封装规范**：
1. **上传校验与清洗**：
   - 安全拦截：拒绝路径穿越（`../`、绝对路径、盘符）、符号链接、空压缩包或超出单包上限（默认 512 MB，可配）的非法文件。
   - 外壳识别：
     - 若包内所有有效文件均位于单个 `^[0-9A-Fa-f]{16}$` 顶层目录下，提取该大写 `detected_title_id` 并剥离外层目录后存入 Vault 规范平铺结构。
     - 若包内包含完整 NAND 路径（`.../0000000000000000/<32位>/<16位>/...`），同样自动提取 `detected_title_id` 并剥壳。
     - 若包内直接平铺文件（无外壳），允许在指定游戏卡片上传或手动输入 TitleID 后入库。
   - **一键自动入库**：网页顶部「一键导入手机 ZIP」收到带 `<TitleID>/` 外壳的压缩包时，**无需用户输入游戏名或 TitleID**，自动提取 TitleID 并查 `titledb.json` 补全中文名；新游戏自动建档，已有游戏自动路由到对应游戏走同步/冲突检测流程。
   - **跨游戏误上传拦截**：在特定游戏卡片（如 `01007300020FA000`）点击「上传覆盖」时，若检测到压缩包内的 `detected_title_id` 与该卡片不符，服务端直接返回 `400 Bad Request` 拦截并提示具体冲突的 TitleID，杜绝误把 A 游戏存档覆盖到 B 游戏。
2. **下载按需封装**：
   - **手机网页默认下载（`?format=eden_android`）**：服务端流式动态为每个文件补回 `<TITLE_ID>/` 顶层目录（与实测手机 Eden 导出格式 100% 一致），下载文件名格式化为 `异界锁链_01007300020FA000_rev4.zip`。
   - **平铺包下载（`?format=flat`）**：供 Steam Deck Agent 直接解压落盘，同时在网页卡片「更多」菜单保留「下载平铺 ZIP」选项以备特殊版本或手工解压使用。

---

## 3. 核心同步状态机与防坏档/防误删安全策略

### 3.1 严格防呆原则
1. **进程锁（绝不运行中写入）**：
   - SteamOS 检测 `/proc` 进程名与命令行是否运行 Eden（大小写不敏感匹配 `eden`、`eden-qt`、`eden.appimage`，排除 `savehub-agent` 自身）；Windows（开启本地同步时）通过 Win32 API 检测 `eden.exe`。
   - **游戏运行期间绝对禁止向本地存档目录执行任何写入/替换**；期间收到的云端推送标记为 `pending_pull`，待进程退出后再拉取。
2. **防删档保护（本地空目录绝不清空云端）**：
   - 若本机卸载游戏或清空/删除了 `<TitleID>` 目录（有效文件数为 0），同步器**绝不向云端推送空档，也不删除云端存档**（仅记录警告日志）。
   - 云端存档的「归档」或「彻底删除」仅支持用户在 Web UI 手动确认执行。
3. **首次接入存量存档安全策略**：
   - 当 PC Vault 与 Steam Deck（或手机）首次接入，且两端均存在同一 `TitleID` 存档但 `content_hash` 不同时，因为无共同 `base_hash`，**一律判定为 `CONFLICT`**，存入 `conflicts/` 交由用户在 Web UI 对比信息后二选一，实现零静默覆盖。

### 3.2 桌面端同步流程（Steam Deck Agent & 可选 PC Local Watcher）
1. **退出即自动上传（Push）**：
   - 捕获 Eden 进程由「运行 → 退出」（+ 3 秒落盘防抖），或进程未运行时目录监听器捕获静默变更（+ 3 秒防抖）。
   - 扫描本地 `<UserID>` 下所有非空 16 位 `<TitleID>` 目录：
     - 若为本地新发现且未在云端注册的游戏，自动上传建档入库（服务端自动查 `titledb.json` 补全名称）。
     - 若 `local_hash != last_synced_hash`，携带 `base_hash = last_synced_hash` 上传至 PC Vault。
2. **闲时与唤醒自动拉取（Pull）**：
   - Steam Deck Agent 启动时全量对账一次，并维持与 PC 的 **SSE 长连接** + 30 秒心跳。
   - **休眠唤醒快连**：检测系统时钟跳变（休眠唤醒特征）与断线快速指数退避重连（上限 3 秒），确保 Steam Deck 游戏模式唤醒连上 Wi-Fi 后 **1～3 秒内**自动拉取最新云端存档。
   - 拉取落盘前执行四重校验：确认非 `ignored`/`archived`/`conflict` → 确认 Eden 未运行 → 确认本地无未提交改动（若本地也有未提交改动，则转为执行 Push 交由服务端生成 `CONFLICT`，绝不覆盖未上传进度）→ 下载校验 `X-Content-Hash` → 备份本地旧档至 `~/.local/share/savehub-agent/local_backups/<TitleID>/`（滚动保留 5 份）→ 解压至同分区临时目录 → **原子替换**到本地 `<TitleID>` 目录。
3. **可选 Steam ROM Manager 启动前同步包装器（`savehub-launch`）**：
   - `savehub-agent` 监听本机轻量 UNIX Socket（`/tmp/savehub-agent.sock`）。
   - 提供可选包装命令 `savehub-agent pre-launch --timeout 5s -- <原 SRM Eden 启动命令>`：
     - 离线或 PC 不可达 → **0 毫秒延迟**直接启动游戏。
     - 云端已是最新 → **<50 毫秒**直接启动游戏。
     - 刚连 Wi-Fi 且正在拉取新档 → 最多等待 5 秒待拉取落盘完成后无缝启动 Eden。
   - 完全可选，不修改 SRM 参数时后台常驻 Agent 依然正常自动工作。

### 3.3 冲突判定、手机端版本追踪与裁决
* **快进（Fast-Forward）**：
  - Vault 尚无此游戏 → 建档 `rev1`。
  - `upload.content_hash == vault.content_hash` → 幂等成功（200 OK，无新快照）。
  - `upload.base_hash == vault.content_hash` → 将现有 `latest.zip` 移入 `history/`（超出 10 份清理最旧一份），原子更新 `latest.zip` 与 `meta.json`，`revision + 1`，SSE 广播 `game_updated`。
* **手机端精准冲突追踪**：
  - 手机浏览器每次点击「下载最新」时，自动在 `localStorage` 记录该游戏的 `{ revision, content_hash, downloaded_at }`。
  - 下次在该手机上传此游戏 ZIP 时自动携带 `base_hash`，若期间 Steam Deck/PC 产生了新进度，服务端精准触发 `409 Conflict` 并存至 `conflicts/`，绝不盲目覆盖。
  - 若手机首次上传（本地无 `localStorage` 基线）而云端已有记录，界面弹窗展示云端最新来源设备、时间与文件大小，允许用户选择「作为冲突提交并对比」或「强制覆盖云端（原云端自动进历史）」。
* **冲突裁决体验**：
  - Web UI 顶部高亮显示冲突横幅；点开对比弹窗并排展示 **云端版本 vs 冲突版本** 的：来源设备、上传时间、文件数、总大小、内部最新文件修改时间及可展开文件清单。
  - 一键选择「保留云端」或「采用冲突版」——**被舍弃的一方仍会先归档进 `history/` 留底**，随后解除冲突状态并通过 SSE 通知各端同步。

---

## 4. Windows 系统托盘与 Web UI 交互规格

### 4.1 Windows 系统托盘（`savehub-server.exe`）
* **图标与通知**：正常（绿）、同步中（蓝）、存在冲突（橙/红 + Windows 气泡提示）。
* **右键菜单**：
  - 状态行：`运行中 · http://<物理局域网IP>:8765`
  - Steam Deck 状态：`Steam Deck：在线（12 秒前）` / `离线`
  - PC 本机同步状态：`PC 本机同步：纯云端模式` / `监控中` / `Eden 运行中`
  - `打开 Web 管理页`（打开默认浏览器访问本地页）
  - `复制局域网访问地址`
  - `打开 Vault 存档目录` / `打开日志目录`
  - `暂停 / 恢复本机同步`（仅在启用本地同步时可操作）
  - `开机自动启动`（勾选切换 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`，免管理员权限）
  - `退出 SaveHub LAN`

### 4.2 移动端优先 Web UI（内嵌 PWA）
* **顶部栏**：
  - 服务在线态、Steam Deck 心跳状态、PC 本机模式徽章。
  - **主操作按钮**：`一键导入手机 ZIP`（自动识别 TitleID 建档/上传）、`局域网二维码`（PC 端扫码直开）、`设置`抽屉（在线更新 TitleDB、一键全量打包导出所有存档、显示已忽略/已归档开关、Steam Deck 一键安装命令复制）。
* **冲突置顶区**：存在任意冲突时置顶红色提醒卡，点击直达并排比对裁决弹窗。
* **游戏列表区**（按更新时间倒序，支持中/英文名与 TitleID 实时搜索）：
  - 极简高速文字卡片（不抓取封面，局域网秒开）：展示游戏名（优先 `custom_alias` → 中文名 → 英文名 → TitleID）、TitleID、最新来源设备徽章（`Steam Deck` / `Android` / `PC`）、版本号 `revN`、相对/精确时间、文件数与体积、同步状态。
  - 底部 3 个大触控按钮：**`下载最新`**（默认手机 Eden 含 `<TitleID>/` 格式）、**`上传覆盖`**、**`历史 / 回滚`**。
  - 卡片右上角 `⋯` 菜单：`编辑名称`、`下载平铺 ZIP (flat)`、`忽略自动同步`、`归档`、`彻底删除（二次确认）`。
* **离线 TitleDB 机制**：
  - 二进制内置一份精简版 Switch 中/英文 TitleID 映射表，首次启动自动释放至 `vault/titledb.json`。
  - 支持在设置里点击「在线更新 TitleDB」拉取最新社区字典并原子替换；离线环境无任何报错。

---

## 5. REST API 与局域网 Deck 安装契约

| 方法与路径 | 调用方 | 功能说明 |
| --- | --- | --- |
| `GET /api/health` | Deck / Web | 返回服务版本、真实局域网 URL 列表、PC Eden 状态、Deck 在线心跳、冲突总数 |
| `GET /api/games` | Deck / Web | 获取游戏 `meta.json` 列表（支持 `?include_ignored=true&include_archived=true`） |
| `POST /api/upload/auto` | Web | 手机端「一键导入 ZIP」：自动解析 `<TitleID>/`，新游戏自动建档，老游戏自动走上传/冲突流 |
| `POST /api/games` | Web | 手动注册新游戏（支持 TitleDB 检索或手填 TitleID，可选附带初始 ZIP） |
| `PATCH /api/games/{platform}/{title_id}` | Web | 修改 `custom_alias`、`ignored`、`archived` |
| `DELETE /api/games/{platform}/{title_id}` | Web | 手动彻底删除指定游戏云端记录（需带 `?confirm=true`） |
| `GET /api/games/{platform}/{title_id}/download` | Deck / Web | 下载存档：`?format=eden_android`（含 `<TitleID>/` 外壳）或 `?format=flat`（平铺）；响应头附带 `X-Content-Hash`、`X-Revision`、`X-Title-Id` |
| `POST /api/games/{platform}/{title_id}/upload` | Deck / Web | `multipart/form-data` 上传 ZIP（字段 `file`、`source_device`、`base_hash`、`force`）；跨游戏 TitleID 不匹配返回 `400`；版本冲突返回 `409` |
| `GET /api/games/{platform}/{title_id}/history` | Web | 获取 `history/` 快照与 `conflicts/` 冲突详情（含文件数、体积、修改时间、文件清单） |
| `POST /api/games/{platform}/{title_id}/rollback` | Web | 指定历史快照一键回滚为 `latest.zip`（同时备份当前版本并递增 revision） |
| `POST /api/games/{platform}/{title_id}/resolve-conflict` | Web | 裁决冲突（`action`: `keep_cloud` \| `use_conflict`，`conflict_id`），败选版自动归档进 `history/` |
| `GET /api/backup/export-all` | Web | 流式打包下载全部活跃游戏的最新存档（全量灾备大 ZIP） |
| `GET /api/titledb/search?q=...` | Web | 检索离线 TitleDB 中/英文名与 TitleID |
| `POST /api/titledb/refresh` | Web | 在线拉取更新 `titledb.json` |
| `POST /api/agent/heartbeat` | Deck | Steam Deck Agent 上报在线态、本机 Eden 运行态、已同步版本摘要 |
| `GET /api/events` | Deck / Web | SSE 实时事件流（`game_updated`、`conflict_detected`、`conflict_resolved`、`agent_heartbeat`、`pc_status`） |
| `GET /install-deck.sh` | Deck | 返回动态注入当前 PC 局域网地址（及可选 Token）的 Steam Deck 一键安装脚本 |
| `GET /downloads/savehub-agent` | Deck | 下发 `data/agent-bin/savehub-agent`（`linux/amd64` 二进制） |

---

## 6. 部署交付物与开发里程碑

### 6.1 最终交付物清单
1. **`savehub-server.exe`**（Windows 托盘服务端 + 内嵌 Web UI + 离线 TitleDB）
2. **`savehub-agent`**（`linux/amd64` Steam Deck 后台守护进程 + `pre-launch` 可选包装子命令）
3. **构建与运维脚本**：
   - `scripts/build.ps1`：一键交叉编译 Windows 服务端 + Linux Deck Agent（自动复制到 `data/agent-bin/` 供局域网分发）
   - `scripts/setup-firewall.ps1`：一键放行 Windows 局域网入站端口 `8765`
   - 局域网一键安装命令：`curl -sSL http://<PC_LAN_IP>:8765/install-deck.sh | bash`（自动下载 `savehub-agent` 到 `~/.local/bin/`、生成配置、启用 `systemd --user` 开机自启，文件全在 `/home/deck/` 下，SteamOS 更新不丢失）
4. **`docs/STEAM_DECK_EDEN_GUIDE.md`**：完整的 Steam Deck **EmuDeck + Steam ROM Manager 配置 Eden 游戏模式直启** 中文实操指南（含可选 `savehub-launch` 防抢跑包装配置步骤）。
5. **`.gitignore`**：忽略个人存档 `.zip`（保护工作区测试存档不被误提交）、运行期 `data/` 与编译产物。

### 6.2 分阶段实施计划
* **Milestone 1（核心引擎与 Vault 层）**：
  - 搭建 Go 工程骨架与 `.gitignore`。
  - 实现确定性目录哈希、ZIP 清洗/跨游戏拦截/`Store` 无压缩打包、双向封装（`eden_android` 与 `flat`）、原子写入与目录替换、10 份滚动历史、冲突隔离、内置离线 TitleDB 检索。
  - 编写完整单元测试（含基于实测 `01007300020FA000` 结构的专项用例）。
* **Milestone 2（PC 服务端 + Windows 托盘 + 内嵌 Web UI）**：
  - 实现全套 REST API、SSE 事件总线、物理网卡过滤探测（抗 VPN/TUN 干扰）+ 可选 mDNS、全量导出与 Deck 一键安装托管路由。
  - 实现可选 PC 本地 Eden 同步器（未装 Eden 时优雅降级为纯云端存储中心）。
  - 实现 Windows 纯 Go 系统托盘（状态灯、快捷菜单、开机自启开关）。
  - 实现内嵌移动端优先 PWA Web UI（二维码弹窗、一键导入手机 ZIP、浏览器 `localStorage` 版本冲突追踪、并排冲突对比弹窗、历史回滚、TitleDB 在线更新）。
* **Milestone 3（Steam Deck Agent + 部署脚本 + 中文配置指南）**：
  - 实现 `savehub-agent`（多路径大小写自适应探测、`/proc` Eden 进程锁、退出自动 Push、SSE 唤醒快连 Pull + 本地滚动备份、防空目录误删）。
  - 实现可选 `savehub-agent pre-launch` SRM 启动前轻量同步包装器。
  - 产出 `scripts/build.ps1`、`scripts/setup-firewall.ps1` 与 `docs/STEAM_DECK_EDEN_GUIDE.md`。
* **Milestone 4（集成验证与联调就绪）**：
  - 跑通全部单测与端到端模拟测试，使用你的实机 [ASTRAL CHAIN 保存数据 - 2026-12-27 12_23.zip](file:///d:/post_project/Sometest/SaveHubLAN/ASTRAL%20CHAIN%20保存数据%20-%202026-12-27%2012_23.zip) 验证自动识别入库、平铺/手机双格式导出、冲突触发与裁决、跨平台交叉编译产物完整性。
