# Steam Deck 从零配置 Eden 模拟器（游戏模式直启）+ SaveHub LAN 完整中文指南

这份指南面向**全新未装模拟器、还没传游戏**的 Steam Deck，按顺序一步步带你完成：
1. 提前准备好需要传到 Steam Deck 的文件，以及如何从 Windows PC 高速传到 Steam Deck；
2. 下载安装 **Eden Linux AppImage**，配置 `prod.keys`、固件、游戏本体与更新/DLC、手柄与画面优化；
3. **选择你喜欢的启动方式**（二选一，**均完全支持 SaveHub 自动云存档同步**）：
   * **极简模式（免装 EmuDeck / 免 SRM，新手最省事）**：桌面模式直接双击 `Eden.AppImage` 开玩，或右键一次「添加到 Steam」就能在游戏模式打开 Eden 选游戏玩；
   * **进阶美化模式（可选 EmuDeck + Steam ROM Manager）**：把每个 Switch 游戏变成带高清封面的独立 Steam 卡片，留在游戏模式单卡直启；
4. 一行局域网命令安装并启用 **`savehub-agent`**，打通三端自动同步（含可选防抢跑启动包装器）。

---

## 第 0 步：先准备好素材 & 开启高速无线传文件（PC → Steam Deck）

### 需要提前准备的文件（放在你电脑上）
1. **Eden Linux 安装包**：前往官网 https://eden-emu.dev （或官方仓库 https://git.eden-emu.dev Releases 页面），下载最新的 Linux **`.AppImage`** 文件（如有带 `steamdeck` 或 `amd64/x86_64` 标识的优先选 `steamdeck` / `standard` x86_64 版本）。
2. **Switch 系统必需文件**（与你手机端 Eden 用的相同，直接复用即可）：
   - `prod.keys`（建议最新版，如 19.x / 20.x，与固件版本匹配）
   - Switch 系统固件压缩包（`Firmware *.zip`）
3. **游戏文件**：
   - 本体（`.nsp` 或 `.xci`，如《异界锁链》本体）
   - 补丁/DLC（如有，**注意不要和本体混放进扫描目录**，下面会说明）

### 把文件从 Windows 电脑高速传到 Steam Deck（两种最省事方式）
先在 Steam Deck 上按 **`STEAM` 键 → 电源 → 切换至桌面模式**，连接和电脑同一个 Wi-Fi。

* **方式 A：局域网 SSH/SFTP 传输（推荐，速度快、适合几个 GB 的大游戏，且你电脑已装 Xftp）**
  1. 在 Steam Deck 桌面左下角开始菜单 → 系统 → 打开 **Konsole** 终端。
  2. 如果从未设过 `deck` 账号密码，先设一个简单密码（输入时屏幕不显示字符，输两遍回车）：
     ```bash
     passwd
     ```
  3. 开启 SteamOS 的 SSH 服务并查看 Steam Deck 局域网 IP：
     ```bash
     sudo systemctl enable --now sshd
     hostname -I
     ```
  4. 在 Windows 电脑打开 **Xftp**（或 WinSCP / FileZilla），协议选 **SFTP**，主机填上面看到的 Deck IP，端口 `22`，用户名 `deck`，密码填刚设的密码，连上后直接拖文件即可！
* **方式 B：零命令无线互传（LocalSend）**
  * 在 Steam Deck 桌面打开 **Discover 应用商店** 搜 `LocalSend` 安装，Windows 电脑也装一个 LocalSend，同 Wi-Fi 直接点选互传。
* **方式 C：直接用 Type-C U 盘拷贝**。

---

## 第 1 步：安装并配置 Eden 模拟器

### 1. 放置 Eden.AppImage 并赋予执行权限
在 Steam Deck 桌面模式，将下载好的 `.AppImage` 放到 `/home/deck/Applications/`，统一重命名为 **`Eden.AppImage`**（方便后面 SRM 引用和升级替换），然后在 Konsole 执行：

```bash
mkdir -p ~/Applications
chmod +x ~/Applications/Eden.AppImage
```

*(提示：以后 Eden 出新版本时，只需要把新 `.AppImage` 覆盖重命名为 `~/Applications/Eden.AppImage` 并 `chmod +x` 即可，存档与配置完全不动！)*

### 2. 首次启动并安装密钥（`prod.keys`）与固件
1. 在文件管理器 Dolphin 里双击 `~/Applications/Eden.AppImage` 启动 Eden（或在 Konsole 运行 `~/Applications/Eden.AppImage`）。
2. **安装 `prod.keys`**：
   - 在 Eden 顶部菜单点 **文件（File）→ 打开 Eden 目录（Open Eden Folder）**，会自动打开 `~/.local/share/eden/`（部分版本首字母大写为 `Eden`）。
   - 进入里面的 `keys/` 文件夹，把 `prod.keys` 粘贴进去。
3. **安装系统固件**：
   - 回到 Eden 菜单：**工具（Tools）→ 安装固件（Install Firmware）→ 从 ZIP 安装（From a ZIP file）**，选中你的固件 `.zip`，等待提示安装成功。
   - 关掉 Eden 再重新打开一次，确保没有提示缺密钥。

### 3. 放置游戏 ROM、安装更新与 DLC（避坑重点！）
提前规划好目录（与 EmuDeck 默认规范一致，省去后面挪文件）：
* **放内置 SSD**：`/home/deck/Emulation/roms/switch/`
* **放 TF 卡**（推荐，省本体空间）：`/run/media/deck/<你的TF卡名>/Emulation/roms/switch/`（老版本 SteamOS 为 `/run/media/mmcblk0p1/Emulation/roms/switch/`）

> **⚠️ 避坑提醒（更新补丁 & DLC 不要留在 `roms/switch/` 里）**
> 1. 只把 **游戏本体（Base Game `.nsp`/`.xci`）** 放进 `Emulation/roms/switch/`。
> 2. 游戏的 **升级补丁（Update）和 DLC** 先放进一个临时目录（例如 `~/Downloads/switch_updates/`），在 Eden 菜单点 **文件 → 安装文件至 NAND（Install Files to NAND）** 勾选安装。
> 3. 安装完毕后可以把临时目录里的补丁/DLC 删掉——否则后面 Steam ROM Manager 会把补丁也当成单独游戏扫进 Steam 库里导致重复卡片！

### 4. 配置 Steam Deck 手柄与推荐画面参数
在 Eden 主界面点击 **模拟（Emulation）→ 设置（Configure）**：
* **游戏列表**：在主界面双击添加你的 `Emulation/roms/switch/` 目录，确认能看到《异界锁链》等游戏（并检查版本列显示已打上最新补丁）。
* **控制（Controls）**：
  - 玩家 1 → 勾选连接控制器 → 设备选择 **Steam Virtual Gamepad**（桌面模式下可能显示为 `Steam Deck` 或 `Xbox 360`），控制器类型选 **Pro Controller**（或掌机模式）。
  - *小贴士*：如果在桌面模式下手柄映射按键不响应，可以先跳过，进一次游戏模式再映射，或者先安装下面第 2 步的 EmuDeck（它自带现成的 Steam Deck 手柄模板）。
* **图形（Graphics）**：
  - API：**Vulkan**
  - 分辨率：**1x（720p/1080p）**，重度 3D 游戏（如王国之泪/异度神剑）可切 **0.75x** 保流畅
  - 缩放滤镜：**AMD FidelityFX FSR**（锐化约 50%～70%）
  - 窗口适配：16:9 或 16:10（Steam Deck 原生屏 16:10）
* **系统（System）**：语言选 **简体中文**，地区选 **亚洲/香港或中国**，底部可切换 **手持模式（Handheld）**（720p 更省电更流畅）或 **底座模式（Docked）**（1080p 画面更清晰）。

### 5. 首测进游戏并生成存档目录
在 Eden 里双击启动一款游戏（例如《异界锁链》），进入标题界面或过完开场存一次档，然后**正常关闭 Eden**。
这一步会自动在 `~/.local/share/eden/nand/user/save/0000000000000000/` 下创建你专属的 **32 位 UserID 文件夹**，为后面的 SaveHub 自动同步做好准备。

---

## 第 2 步：选择游戏启动方式（免 SRM 极简模式 vs 进阶 SRM 独立封面）

> **核心说明**：SaveHub 后台代理监控的是 Eden 进程与本地存档目录，**完全不依赖 EmuDeck 或 Steam ROM Manager（SRM）**。无论你选择哪种启动方式，三端自动同步均 100% 正常工作！

### 方案 A：免 SRM 极简模式（新手推荐，30 秒搞定）
如果你不想折腾 EmuDeck、SRM 解析器或给 ROM 改英文名配封面：
* **桌面直开**：直接在桌面模式双击 `~/Applications/Eden.AppImage` 启动玩游戏，关闭 Eden 后 3 秒内自动上传存档；
* **1 次右键进游戏模式（最省心）**：在 Dolphin 文件管理器里**右键** `~/Applications/Eden.AppImage`（如已装第 4 步防抢跑脚本则右键 `~/.local/bin/eden-savehub-launch.sh`）→ 选择 **「添加到 Steam（Add to Steam）」**。切回**游戏模式 → 非 Steam 游戏**就能直接打开 Eden 选游戏玩，退出同样自动同步！

### 方案 B（进阶可选）：安装 EmuDeck + Steam ROM Manager（每款游戏独立封面卡片）

1. 在 Steam Deck 桌面浏览器访问 https://www.emudeck.com ，点击 **Download** 下载 `EmuDeck.desktop` 到桌面，双击运行。
2. 安装向导选项建议：
   - 模式选 **Custom Mode**（或 Easy Mode）；
   - 存储位置选你放 ROM 的 **Internal（内置 SSD）** 或 **SD Card（TF 卡）**；
   - 模拟器勾选页：如果你只玩 Switch 且自己已经放好 `Eden.AppImage`，可以只装 **Steam ROM Manager**（其他复古模拟器按需取消勾选即可，加快安装速度）。
3. EmuDeck 装完后，点击左侧 **Steam ROM Manager**（弹出“是否关闭 Steam”选 **Yes**）。
4. **配置 Eden 解析器（Parser）**：
   - 先看列表里是否已经有 **`Nintendo Switch - Eden`**，有的话点开确认路径正确即可。
   - **如果列表里没看到 Eden（非常常见）**：
     1. 点击 SRM 顶部/右上角 **Settings（设置）**，将 **Theme（主题）** 从 `EmuDeck` 切换为 **`Classic`**（解锁完整自定义解析器编辑器）；
     2. 左侧点 **Create Parser / Add Parser**，Preset 选一个 Switch 模板（如 `Nintendo Switch - Yuzu` 或 `Citron`）并修改：
        - **Configuration title**：`Nintendo Switch - Eden`
        - **Steam category**：`${Nintendo Switch}`
        - **Executable**：`/home/deck/Applications/Eden.AppImage`
        - **Command line arguments**：`-f -g "${filePath}"`
        - **ROMs directory**：选你的 `Emulation/roms/switch` 目录
        - **User's glob**：`${title}@(.nsp|.NSP|.xci|.XCI|.nca|.NCA)`
     3. 点底部 **Save** 保存（可以把主题再切回 EmuDeck）。
5. 回到 **Add Games / Preview** 页面：
   - 只开启 **`Nintendo Switch - Eden`** 开关；
   - 点 **Parse**，SRM 会自动联网给每款 Switch 游戏匹配精美封面、横幅和图标（不满意封面可以点卡片左右箭头切换）；
   - 点 **Save to Steam**，等待右上角提示 `Done adding/removing entries`。
6. 关闭 SRM，双击桌面 **`Return to Gaming Mode`** 返回游戏模式：
   - 进入 **游戏库 → 非 Steam 游戏**（或 `Nintendo Switch` 收藏夹），就能看到带封面的 Switch 游戏！
   - 按 `STEAM` 键 → 游戏运行中点 **退出游戏** 即可优雅关闭 Eden（同时自动触发我们的后台同步）。

---

## 第 3 步：零命令行图形化安装 SaveHub LAN 后台代理（推荐）

### 方式 A：双击图形化工具箱（推荐，全程点弹窗，零终端命令！）
1. 在 Steam Deck 桌面模式打开浏览器，访问 `http://<PC或NAS局域网IP>:8765`；
2. 点击右上角 **⚙ 设置** → 点击 **「⬇ 下载双击安装器 (.desktop)」**，下载 `SaveHub-Deck-Toolbox.desktop`；
3. 在文件管理器（Dolphin）里**双击 `SaveHub-Deck-Toolbox.desktop`**（弹安全提示点「继续/执行」），弹出 **SaveHub LAN Steam Deck 工具箱**：
   * 选 **第 1 项「🚀 一键安装 / 升级 SaveHub 后台代理」** → 若服务端开启了令牌保护，只需输入 PC 网页「二维码」里生成的 **6 位临时配对码**，工具箱会自动写入局域网主地址 + 外网备用地址 + 令牌并启用 `systemd --user` 后台自启！
   * 选 **第 2 项「🛡 配置启动前防抢跑同步」** → 一键生成 `eden-savehub-launch.sh` 并自动对接 SRM（或免 SRM 直接右键加进 Steam）；
   * 选 **第 3 项「🌐 安装外网同步通道（Tailscale 持久化开机自启）」** → 自动检查 `deck` 密码、**无需 `git` / `github.com`**、支持直连 / 局域网代理 / 本地离线包三层下载，自动写入 `/opt/tailscale` 与 SteamOS 更新保留白名单，并弹窗展示扫码登录二维码！

### 方式 B（极客 / SSH 备选）：Konsole 一行终端命令
在 Steam Deck 桌面模式打开 Konsole 粘贴 PC 网页 ⚙ 设置折叠栏里的安装命令：

```bash
curl --noproxy '*' -sSL http://192.168.0.101:8765/install-deck.sh | bash
```

脚本会自动将静态程序装到 `~/.local/bin/savehub-agent`、写入 `~/.config/savehub-agent/config.yaml` 并启用 `systemd --user` 后台服务。**所有文件都在 `/home/deck/` 下，SteamOS 系统升级不会丢失，游戏模式全程静默运行。**

### 验证连接状态
在 Konsole 执行：

```bash
~/.local/bin/savehub-agent status
```

确认输出中：
- `"server_online": true`
- `"save_root"` 正确指向你的 Eden `<32位UserID>` 目录

回到 PC 或手机的 SaveHub 网页，顶部徽章会立刻亮绿灯 **`Deck: 在线`**！

> 若 `save_root` 未自动识别，编辑 `~/.config/savehub-agent/config.yaml` 手动填上 `nand_root`（例如 `"/home/deck/.local/share/eden/nand"`），然后执行 `systemctl --user restart savehub-agent`。

---

## 第 4 步：配置 SRM 启动前防抢跑包装器（推荐）

后台 `savehub-agent` 在 Steam Deck 休眠唤醒连上 Wi-Fi 后 **1～3 秒内**就会自动拉取新档。为了确保你唤醒掌机后秒点开游戏也**绝不抢跑读旧档**，推荐使用统一启动脚本 `/home/deck/.local/bin/eden-savehub-launch.sh`：

```bash
cat <<'EOF' > ~/.local/bin/eden-savehub-launch.sh
#!/usr/bin/env bash
exec /home/deck/.local/bin/savehub-agent pre-launch --timeout 5s -- /home/deck/Applications/Eden.AppImage "$@"
EOF
chmod +x ~/.local/bin/eden-savehub-launch.sh
```

然后将 SRM 解析器 `Nintendo Switch - Eden` 中的 **Executable** 指向 `/home/deck/.local/bin/eden-savehub-launch.sh`（命令行参数保持 `--fullscreen "${filePath}"` 不变），点击 **Save to Steam** 即可让所有已入库和未来新加的游戏全部自动具备启动前同步保护：

* 在外离线时：<200ms 快速超时放行，直接启动 Eden，零卡顿；
* 在家/连网有新档时：最多等待 5 秒等后台拉取完最新存档，再通过 Linux `exec` 原生启动 Eden。

---

## 第 5 步：日常新增 Switch 游戏并加入 Steam 游戏模式

之后每当你想往 Steam Deck 传新 Switch 游戏并在游戏模式直接游玩，只需两步（全程约 1～2 分钟）：

### 1. 从 Windows PC 传 ROM 到 Steam Deck

* **方式 A：一键命令行传输（推荐，免输密码 + 自动查空间 + 自动防重复）**
  在 PC 的 SaveHubLAN 仓库目录运行：
  ```powershell
  # 传单个游戏本体或整合版 XCI（如 1G+1U）：直接传进 SRM 扫描目录 /home/deck/Applications/switchgames/
  powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\sdtempdata\大神绝景版*.xci"

  # 一次传多个游戏
  powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path ".\sdtempdata\*.xci"

  # 如果有单独的升级补丁（Update）或 DLC .nsp，务必加 -UpdateOrDLC 传到临时目录，避免 SRM 扫出重复卡片
  powershell -ExecutionPolicy Bypass -File .\scripts\push-rom-to-deck.ps1 -Path "D:\Switch\某游戏_UPD.nsp" -UpdateOrDLC
  ```
* **方式 B：图形化 Xftp 拖拽**
  SFTP 连上 Steam Deck，将游戏本体（`.xci` / `.nsp`）拖入 `/home/deck/Applications/switchgames/`；独立补丁/DLC 拖入 `/home/deck/Downloads/switch_updates/`。

> **独立补丁/DLC 安装提醒**：若传了单独的 Update/DLC `.nsp`，需先在桌面模式打开 Eden → **文件（File）→ 安装文件至 NAND（Install Files to NAND）** 选它安装，装完后删掉临时文件即可；如果是已整合补丁的 `1G+1U` XCI 包，则无需此步。

### 2. 在 Steam ROM Manager 刷新入库（3 次点击）

1. Steam Deck 切到**桌面模式**，打开 **Steam ROM Manager**（弹窗提示关闭 Steam 时选 **Yes**）；
2. 点击左侧 **Preview → Parse**，SRM 会自动扫描 `/home/deck/Applications/switchgames/` 并抓取新游戏的高清封面（不满意封面可点卡片左右箭头切换）；
3. 点击 **Save to Steam**，等右上角提示 `Done adding/removing entries` 后关闭 SRM，双击桌面 **Return to Gaming Mode** 返回游戏模式即可开玩！

> **三端存档互通小贴士**：
> * 确认手机端和 Steam Deck 装的是**同一版本/区服（相同 16 位 TitleID）**的 ROM，且升级补丁/DLC 版本尽量一致（避免高版本存档在低版本游戏中无法读取）；
> * 存档同步**无需任何额外配置**：`savehub-agent` 与 PC 服务端会自动按 TitleID 识别新游戏并全自动同步。

---

## 第 6 步（可选）：Steam Deck 双地址自动切换与外网漫游（Tailscale）

`savehub-agent`（`0.4.0+`）支持同时配置局域网主地址与 Tailscale 备用地址（`~/.config/savehub-agent/config.yaml`）：

```yaml
server_url: "http://192.168.0.101:8765"
fallback_server_url: "http://100.78.105.103:8765"
```

* 在家连自家 Wi-Fi 时：优先直连 `server_url`（局域网毫秒级低延迟）；
* 外出连手机热点/酒店 Wi-Fi 时：若 Steam Deck 也登录了同一 Tailscale 账号，代理会自动无缝切换到 `fallback_server_url` 完成双向云存档同步！
* **SteamOS 持久化安装 Tailscale**：由于 SteamOS 系统盘更新会重置 `/usr`，推荐使用社区持久化脚本 `tailscale-deck`（https://github.com/tailscale-dev/deck-tailscale ），并在 Tailscale 网页后台（https://login.tailscale.com/admin/machines ）对 PC、手机、Deck 三台设备点 `... → Disable key expiry`，防止 180 天后密钥过期掉线。

---

## 常用排错命令（Steam Deck Konsole）

```bash
# 查看实时同步日志
journalctl --user -u savehub-agent -f

# 查看后台服务状态
systemctl --user status savehub-agent

# 重启同步代理（改完 config.yaml 后使用）
systemctl --user restart savehub-agent

# 手动立刻触发一次同步对账
~/.local/bin/savehub-agent sync-once

# 查看代理当前生效的后端地址与各游戏状态
~/.local/bin/savehub-agent status
```
