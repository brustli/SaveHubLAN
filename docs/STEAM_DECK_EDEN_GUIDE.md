# Steam Deck 游戏模式整合 Eden + SaveHub LAN 完整中文指南

本指南帮助你一次性完成：
1. 在 Steam Deck 上用 **EmuDeck + Steam ROM Manager** 把 **Eden（Switch 模拟器）** 无缝嵌入 **Steam 游戏模式**（以后全程不用切桌面模式，像正版 Steam 游戏一样点封面直接开玩，支持按游戏单独配帧率/TDP/手柄布局）；
2. 用 **一行局域网命令** 安装并启用 `savehub-agent` 后台守护进程（退出游戏自动上传、休眠唤醒 1～3 秒自动拉取、SteamOS 系统更新不丢失）；
3. （可选）配置 `savehub-agent pre-launch` 启动前防抢跑包装器。

---

## 第一部分：Steam Deck 桌面模式配置 Eden + EmuDeck + Steam ROM Manager

### 1. 下载 Eden Linux AppImage
1. 在 Steam Deck 按 `Steam` 键 → 电源 → **切换至桌面模式**。
2. 前往 Eden 官方发布页下载最新的 Linux **`Eden*.AppImage`**（建议标准 `x86_64` / Steam Deck 优化版）。
3. 将文件放进固定目录：`/home/deck/Applications/Eden.AppImage`（方便管理和引用）。
4. 右键该文件 → 属性 → 权限 → 勾选 **允许作为程序执行**（或终端执行 `chmod +x ~/Applications/Eden.AppImage`）。

### 2. 放置 Switch 密钥与固件
1. 先双击运行一次 `Eden.AppImage` 让它初始化默认配置目录 `~/.local/share/eden/`（或 `~/.local/share/Eden/`）。
2. 在 Eden 菜单中配置合法导出的 `prod.keys`（放到 `~/.local/share/eden/keys/`）与 Switch 固件（通过菜单 `工具 → 安装固件` 导入）。
3. 确认你的 Switch 游戏文件（`.nsp` / `.xci`）统一放在一个目录，例如 EmuDeck 默认目录：
   - 内置 SSD：`~/Emulation/roms/switch/`
   - TF 卡：`/run/media/mmcblk0p1/Emulation/roms/switch/`
4. 建议在桌面模式先用 Eden 启动任意一款游戏（例如《异界锁链》）并存一次档，确保 `<32位UserID>` 目录已经自动生成。

### 3. 安装 EmuDeck 并通过 Steam ROM Manager 嵌入游戏模式
1. 打开桌面浏览器访问 https://www.emudeck.com 下载并运行 EmuDeck 安装器（选择 Easy 或 Custom 模式，记住 ROM 位置选内置 SSD 还是 TF 卡）。
2. 打开 EmuDeck 内的 **Steam ROM Manager (SRM)**（点击弹出提示确认关闭 Steam 以免冲突）。
3. 在 SRM 左侧 **Parsers（解析器）** 中：
   - 如果已有内置的 **Nintendo Switch - Eden** 解析器，直接启用并确认 `Executable` 指向 `/home/deck/Applications/Eden.AppImage`、`ROMs Directory` 指向你的 `roms/switch` 目录。
   - 如果当前版本 SRM 只有 Yuzu/Citron 模板，可以点右上角复制一个解析器改名为 `Nintendo Switch - Eden`，关键参数填：
     - **Executable**：`/home/deck/Applications/Eden.AppImage`
     - **Command line arguments**：`-f -g "${filePath}"`
     - **ROMs directory**：`/home/deck/Emulation/roms/switch`（或你的 TF 卡路径）
     - **User's glob**：`${title}@(.nsp|.NSP|.xci|.XCI|.nca|.NCA)`
4. 点击 **Preview → Parse** 扫描游戏与自动匹配封面海报，确认无误后点击 **Save to Steam**。
5. 切回 **Steam 游戏模式**：你的 Switch 游戏现在已经全部以带封面的独立卡片出现在「非 Steam 游戏」分类中，手柄点一下即可全屏直启 Eden！

---

## 第二部分：一行命令安装 `savehub-agent`（后台自动双向同步）

### 准备工作（在 Windows PC 上）
1. 在 PC 上运行过 `scripts\build.ps1`（会自动把 `linux/amd64` 版的 `savehub-agent` 放到 `data\agent-bin\savehub-agent`）。
2. 运行过一次 `scripts\setup-firewall.ps1` 放行局域网 TCP `8765` 端口。
3. 启动 PC 端的 `savehub-server.exe`，在系统托盘或网页右上角 **⚙ 设置** 中复制「Steam Deck 局域网一行安装命令」。

### 在 Steam Deck 桌面模式执行安装
打开 **Konsole** 终端，粘贴执行从 PC 网页复制的命令（示例）：

```bash
curl -sSL http://192.168.0.101:8765/install-deck.sh | bash
```

脚本会自动完成以下全部工作（所有文件全部落在 `/home/deck/` 下，**SteamOS 系统升级绝不会清除**）：
- 下载静态二进制至 `~/.local/bin/savehub-agent`
- 生成配置文件 `~/.config/savehub-agent/config.yaml`（已自动填好 PC 局域网地址）
- 注册并立即启动 `systemd --user` 后台服务 `savehub-agent.service`

### 立刻验证是否正常工作
在 Konsole 中执行：

```bash
~/.local/bin/savehub-agent status
```

你会看到类似 JSON 输出：
```json
{
  "version": "0.3.0-m3",
  "server_url": "http://192.168.0.101:8765",
  "device_name": "steam-deck",
  "save_root": "/home/deck/.local/share/eden/nand/user/save/0000000000000000/...",
  "user_id": "AABBCC...",
  "local_games": 3,
  "eden_running": false,
  "server_online": true
}
```

只要 `server_online: true` 且 `save_root` 识别成功，回到 PC 或手机网页刷新一下，顶部就会立刻亮起绿灯 **`Deck: 在线`**！

> 如果你使用自定义/便携路径导致 `save_root` 未自动识别，编辑 `~/.config/savehub-agent/config.yaml` 填上 `nand_root` 后执行 `systemctl --user restart savehub-agent` 即可。

---

## 第三部分（可选）：配置 SRM 启动前防抢跑包装器

平时后台 `savehub-agent` 会在 Steam Deck 休眠唤醒连上 Wi-Fi 后的 **1～3 秒内**自动拉取 PC/手机的新存档。
如果你习惯**刚点亮屏幕、Wi-Fi 刚连上就 0.5 秒点开游戏**，可以在 Steam ROM Manager 中启用我们的轻量防抢跑包装器：

- 把 SRM 的 **Executable** 改为：`/home/deck/.local/bin/savehub-agent`
- 把 **Command line arguments** 改为：
  ```text
  pre-launch --timeout 5s -- /home/deck/Applications/Eden.AppImage -f -g "${filePath}"
  ```

**工作原理**：
- **出门在外（离线）**：200ms 内发现 PC 不可达，**几乎 0 延迟直接启动 Eden**。
- **在家已是最新档**：<50ms 完成校验，直接启动 Eden。
- **刚连 Wi-Fi 且云端有新档**：最多等待 5 秒等新档原子落盘完成，随后通过 Linux `exec` 原生替换为 Eden 进程（Steam 游戏模式叠加层、帧率限制和「退出游戏」按钮 100% 原生工作，无任何额外常驻壳进程）。

---

## 第四部分：常用排错命令

```bash
# 查看后台实时同步日志
journalctl --user -u savehub-agent -f

# 检查服务运行状态
systemctl --user status savehub-agent

# 修改 config.yaml 后重启代理
systemctl --user restart savehub-agent

# 手动立刻触发一次全量同步对账
~/.local/bin/savehub-agent sync-once
```

### 常见注意事项
1. **PC 开代理（VPN 规则模式）**：局域网静态 IP（如 `192.168.0.101`）不受影响；若路由器未给 PC 绑定固定局域网 IP，建议在路由器 DHCP 静态分配里绑定一下，避免重启路由后 IP 变动。
2. **双端离线冲突安全保障**：出门在外用 Steam Deck 玩完，回家前又在手机上传了不同进度——重新连网后 `savehub-agent` 绝不会覆盖你的本地进度，而是提交给 PC 端隔离进 `conflicts/`，打开手机或 PC 网页并排核对文件数/大小/时间后一键二选一即可（被舍弃的一方也会自动存进 `history/` 留底）。
3. **Android 手机免翻根目录技巧**：在手机 Chrome（132+）点击 SaveHub 网页顶部「📂 绑定固定目录」，按页面 10 秒指引开启后即可永久锁定 `Download/EdenSaves`，以后下载直写该目录、上传直接扫描列表！
