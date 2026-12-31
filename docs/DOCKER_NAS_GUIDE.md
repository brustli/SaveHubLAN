# Docker / NAS（群晖 / 飞牛 fnOS / 绿联 / 极空间 / 树莓派）7×24 小时部署指南

如果你希望家里电脑关机时，手机和 Steam Deck 也能随时通过局域网或 Tailscale 自动同步云存档，强烈推荐把 SaveHub LAN 服务端部署在常开的 NAS、软路由或迷你主机上。

镜像体积仅约 **18 MB**，静态运行内存通常不到 **20 MB**，已原生支持 **`linux/amd64`（x86）** 与 **`linux/arm64`（树莓派 / ARM NAS）** 双架构，且已内置 Steam Deck 代理二进制（部署完即可直接向 Steam Deck 下发一键安装脚本）。

---

## 方式一：NAS 图形化面板部署（零命令行，30 秒搞定）

适用于 **飞牛 fnOS / 群晖 Container Manager / 绿联 / 极空间 / 威联通** 等带 Docker 界面的系统：

1. **拉取镜像**：在 NAS 的 Docker 镜像管理里搜索或手动拉取：
   ```text
   ghcr.io/brustli/savehublan:latest
   ```
2. **创建容器，只需填 2 项**：
   * **端口映射**：本地端口 `8765` → 容器端口 `8765`（TCP）
   * **文件夹挂载（存储空间）**：NAS 本地新建一个目录（如 `/docker/savehub/data`）→ 挂载到容器路径 **`/app/data`**
   * **环境变量（可选）**：`TZ = Asia/Shanghai`
   * **重启策略**：选择 **`总是重启` / `unless-stopped`**
3. **启动后浏览器可视化配置（无需进容器改文件！）**：
   * 浏览器打开 `http://<你的NAS局域网IP>:8765`；
   * 点击右上角 **⚙ 设置**，在「网络地址与安全设置」里：
     1. **局域网主地址覆写**：填入 `http://<你的NAS局域网IP>:8765`（让 Docker 桥接模式生成的二维码和 Deck 安装命令指向真实宿主机 IP）；
     2. **外网备用地址（选填）**：若 NAS 装了 Tailscale，填入 `http://<NAS的Tailscale IP>:8765`；
     3. **访问令牌 `auth_token`**：点 **「🎲 随机强令牌」**；
     4. 点 **「💾 保存设置」**，配置会自动持久保存到你挂载的 `/app/data/config.yaml` 中！
4. **手机与 Steam Deck 配对**：
   * 点网页右上角 **二维码图标**，即可展示包含主/备双地址与令牌的配对二维码，或点击生成 **6 位临时配对码（5 分钟有效）** 给客户端一键配对。

---

## 方式二：Docker Compose 一键部署（Linux / 树莓派 / 飞牛 Compose）

新建空目录，保存仓库根目录的 [docker-compose.yml](../docker-compose.yml) 后执行：

```bash
docker compose up -d
```

查看运行状态与日志：

```bash
docker compose ps
docker compose logs -f savehub-lan
```

---

## 挂载目录说明

挂载 `/app/data` 后，宿主机 `./data/` 下自动生成的结构清晰直观，备份整个目录即可保留全部配置与存档：

```text
data/
├── config.yaml        # 网页设置自动落盘的配置文件
├── vault/             # 全部游戏最新存档、10 份滚动历史快照、冲突隔离区与 TitleDB
└── logs/              # 服务端运行日志
```
