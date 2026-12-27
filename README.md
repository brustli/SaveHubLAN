# SaveHub LAN

面向 **Windows PC + Steam Deck + Android 手机** 的 Switch 模拟器（V1 专注 **Eden**）局域网局部云存档中心。

* **纯 Go 零外部依赖（`CGO_ENABLED=0`）**：一套代码直接交叉编译 Windows 托盘服务端（`savehub-server.exe`）与 SteamOS 后台代理（`savehub-agent`）。
* **单中心星型架构**：Windows PC 作为可信 Vault 与 Web 宿主（**未装 Eden 时自动静默运行为纯云端存储中心**），Steam Deck 在游戏模式下全程后台静默双向同步，Android 手机通过局域网浏览器 PWA 一键收发 ZIP。
* **实机验证的防坏档与防呆设计**：
  - 确定性目录内容 SHA-256 哈希（忽略压缩方式、顺序、时间戳与系统垃圾文件）
  - 基于实机 Android Eden 导出结构验证的 `<TitleID>/` 自动识别建档、跨游戏误覆盖拦截、下载自动封装（`eden_android` / `flat`）与 `zip.Store` 极速直存
  - Eden 运行期间**绝对进程锁**（Windows Win32 API / Linux `/proc`），退出自动防抖上传、原子目录替换 + 本地滚动备份
  - 本地空目录/删档**绝不清空云端**；首次存量不一致或双端离线冲突一律隔离至 `conflicts/`，网页并排对比裁决且败选版自动留底进 `history/`（滚动保留 10 份）
  - 兼容 PC 规则模式 VPN（物理网卡智能过滤，排除 Clash/Wintun/VMware 等虚拟网卡），内置纯 Go 离线 SVG 二维码与可选物理网卡 mDNS
  - 移动端 Web UI 支持浏览器 `localStorage` 精准版本冲突追踪、多文件批量导入，以及 Chrome 固定目录直读直写（File System Access API + IndexedDB）

## 快速开始

### 1. 一键编译（Windows 服务端 + Steam Deck Linux 代理）
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```
编译产物：
- `dist\savehub-server.exe`（Windows 系统托盘服务端）
- `dist\savehub-agent`（Steam Deck `linux/amd64` 代理，并自动同步至 `data\agent-bin\savehub-agent` 供局域网一键安装）

### 2. 放行 Windows 局域网防火墙（仅首次）
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\setup-firewall.ps1
```

### 3. 启动 Windows PC 服务端
双击运行 `dist\savehub-server.exe`（首次运行自动在同级生成 `config.yaml` 与 `data\vault`），右键右下角托盘图标可打开管理页、复制局域网地址、开关开机自启或查看 Vault 目录。

### 4. 部署 Steam Deck 后台代理与游戏模式集成
详见完整中文实操指南：[docs/STEAM_DECK_EDEN_GUIDE.md](docs/STEAM_DECK_EDEN_GUIDE.md)。

## 规格文档
完整需求与架构设计见 [SPEC.md](SPEC.md)。
