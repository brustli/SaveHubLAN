#!/usr/bin/env bash
# SaveHub LAN - Steam Deck Graphical Installer & Toolbox (Zero-CLI kdialog UI)
# Works on SteamOS Desktop Mode via double-click (.desktop) or directly from terminal.
# Features:
#   1. Install/upgrade savehub-agent using 6-digit pairing code, SHP1 string, or passwordless LAN
#   2. Configure Gaming Mode pre-launch anti-race wrapper (SRM auto-wire or no-SRM shortcut)
#   3. Install persistent boot-autostart Tailscale on SteamOS (zero-git, China-friendly 3-tier download)
#   4. Inspect live sync status, logs, and trigger manual sync-once
#   5. Cleanly uninstall savehub-agent (never touches game saves)

set -uo pipefail

TITLE="SaveHub LAN · Steam Deck 工具箱"
INITIAL_URL="${1:-}"
INSTALL_BIN="$HOME/.local/bin/savehub-agent"
CONFIG_DIR="$HOME/.config/savehub-agent"
CONFIG_FILE="$CONFIG_DIR/config.yaml"
SERVICE_DIR="$HOME/.config/systemd/user"
SERVICE_FILE="$SERVICE_DIR/savehub-agent.service"
WRAPPER_BIN="$HOME/.local/bin/eden-savehub-launch.sh"
SUDO_PASS=""

HAS_KDIALOG=0
if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] && command -v kdialog >/dev/null 2>&1; then
  HAS_KDIALOG=1
fi

ui_info() {
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --msgbox "$1"
  else
    printf '\n[INFO] %s\n' "$1"
  fi
}

ui_error() {
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --error "$1"
  else
    printf '\n[ERROR] %s\n' "$1" >&2
  fi
}

ui_yesno() {
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --yesno "$1"
    return $?
  else
    printf '\n%s [y/N]: ' "$1"
    read -r ans
    [[ "$ans" =~ ^[Yy]$ ]]
  fi
}

ui_input() {
  local prompt="$1"
  local def="${2:-}"
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --inputbox "$prompt" "$def"
  else
    printf '\n%s [%s]: ' "$prompt" "$def" >&2
    local val=""
    read -r val
    echo "${val:-$def}"
  fi
}

ui_password() {
  local prompt="$1"
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --password "$prompt"
  else
    printf '\n%s: ' "$prompt" >&2
    local val=""
    read -rs val
    echo "" >&2
    echo "$val"
  fi
}

ui_textbox() {
  local file="$1"
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --textbox "$file" 720 480
  else
    cat "$file"
  fi
}

ui_file_pick() {
  local start_dir="${1:-$HOME/Downloads}"
  local filter="${2:-*.tgz *.tar.gz|压缩包}"
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --getopenfilename "$start_dir" "$filter"
  else
    ui_input "请输入本地文件完整路径" "$start_dir"
  fi
}

ui_menu() {
  local prompt="$1"
  shift
  if [ "$HAS_KDIALOG" -eq 1 ]; then
    kdialog --title "$TITLE" --menu "$prompt" "$@"
  else
    printf '\n=== %s ===\n' "$prompt" >&2
    while [ "$#" -ge 2 ]; do
      printf '  %s) %s\n' "$1" "$2" >&2
      shift 2
    done
    printf '请选择编号 (留空退出): ' >&2
    local choice=""
    read -r choice
    echo "$choice"
  fi
}

detect_default_server_url() {
  if [ -n "$INITIAL_URL" ]; then
    echo "${INITIAL_URL%/}"
    return
  fi
  if [ -f "$CONFIG_FILE" ]; then
    local existing
    existing=$(grep -E '^[[:space:]]*server_url:' "$CONFIG_FILE" | head -n1 | sed -E 's/^[^:]+:[[:space:]]*"?([^"]*)"?.*$/\1/' | tr -d '\r')
    if [ -n "$existing" ]; then
      echo "${existing%/}"
      return
    fi
  fi
  # Quick mDNS probe (savehub.local:8765)
  local mdns_code
  mdns_code=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' --connect-timeout 2 "http://savehub.local:8765/api/health" 2>/dev/null || echo "000")
  if [ "$mdns_code" = "200" ] || [ "$mdns_code" = "401" ]; then
    echo "http://savehub.local:8765"
    return
  fi
  echo "http://192.168.0.101:8765"
}

normalize_url() {
  local u="$1"
  u="$(echo "$u" | sed -E 's/^[[:space:]]+|[[:space:]]+$//g; s#/+$##')"
  if [ -n "$u" ] && [[ ! "$u" =~ ^https?:// ]]; then
    u="http://$u"
  fi
  echo "$u"
}

run_sudo() {
  if sudo -n true 2>/dev/null; then
    sudo "$@"
  else
    printf '%s\n' "$SUDO_PASS" | sudo -S "$@"
  fi
}

ensure_sudo_password() {
  if sudo -n true 2>/dev/null; then
    return 0
  fi

  # Check if the SteamOS 'deck' user has never configured a password yet.
  local pw_status
  pw_status=$(passwd -S "$USER" 2>/dev/null | awk '{print $2}' || echo "")
  if [ "$pw_status" = "NP" ] || [ "$pw_status" = "L" ]; then
    if ! ui_yesno "检测到你的 Steam Deck 账号 ($USER) 尚未设置管理员密码（sudo 必需）。\n\n是否现在通过弹窗设置一个简单密码？\n（仅本机使用，设置完即可继续安装 Tailscale 开机自启服务）"; then
      return 1
    fi
    local p1 p2
    p1=$(ui_password "请设置新的 $USER 管理员密码（建议好记的数字或字母）") || return 1
    [ -z "$p1" ] && { ui_error "密码不能为空"; return 1; }
    p2=$(ui_password "请再次输入确认新密码") || return 1
    if [ "$p1" != "$p2" ]; then
      ui_error "两次输入的密码不一致，请重试。"
      return 1
    fi
    if ! printf '%s\n%s\n' "$p1" "$p1" | passwd >/dev/null 2>&1; then
      ui_error "自动设置密码失败，请打开 Konsole 手动执行一次 passwd 设置密码后再回来点此项。"
      return 1
    fi
    SUDO_PASS="$p1"
    if printf '%s\n' "$SUDO_PASS" | sudo -S -v >/dev/null 2>&1; then
      return 0
    fi
  fi

  local tries=0
  while [ "$tries" -lt 2 ]; do
    SUDO_PASS=$(ui_password "请输入 Steam Deck ($USER) 的管理员密码（用于注册开机自启系统服务）") || return 1
    if printf '%s\n' "$SUDO_PASS" | sudo -S -v >/dev/null 2>&1; then
      return 0
    fi
    tries=$((tries + 1))
    ui_error "管理员密码不正确，请重试（$tries/2）。"
  done
  return 1
}

action_install_agent() {
  local def_url server_url
  def_url="$(detect_default_server_url)"
  server_url=$(ui_input "请输入 PC / NAS 服务端局域网地址（例如 http://192.168.0.101:8765）：" "$def_url") || return 0
  server_url="$(normalize_url "$server_url")"
  if [ -z "$server_url" ]; then
    ui_error "服务端地址不能为空。"
    return 0
  fi

  local http_code
  http_code=$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' --connect-timeout 5 "$server_url/api/health" 2>/dev/null || echo "000")
  if [ "$http_code" = "000" ]; then
    ui_error "无法连接到服务端：\n$server_url\n\n请检查：\n1. PC / NAS 端的 SaveHub 服务端已启动\n2. Steam Deck 与服务端在同一局域网\n3. Windows 防火墙已放行 8765 端口（可在 PC 网页 ⚙ 设置里点「一键放行防火墙」）"
    return 0
  fi

  local auth_token="" remote_url=""
  if [ "$http_code" = "401" ]; then
    local pair_input
    pair_input=$(ui_input "服务端已开启访问令牌保护。\n\n请打开 PC/NAS 网页右上角「二维码」→ 点击「生成 6 位配对码」，输入 6 位数字：\n（也支持直接粘贴 SHP1 配对串、savehub://pair 链接或原始 auth_token）" "") || return 0
    if [ -z "$pair_input" ]; then
      ui_error "未输入配对码或令牌，已取消安装。"
      return 0
    fi

    local parsed_out
    parsed_out=$(python3 - "$server_url" "$pair_input" <<'PY'
import base64, json, re, sys, urllib.error, urllib.parse, urllib.request

server_url = sys.argv[1].rstrip("/")
raw = sys.argv[2].strip()

def emit(lan, remote, tok):
    print(json.dumps({"lan": lan, "remote": remote, "token": tok}))

# 1. savehub://pair?...
if raw.lower().startswith("savehub://"):
    u = urllib.parse.urlparse(raw)
    qs = urllib.parse.parse_qs(u.query)
    emit(qs.get("lan", [server_url])[0], qs.get("remote", [""])[0], qs.get("token", [""])[0])
    sys.exit(0)

# 2. SHP1.<base64url>
if raw.upper().startswith("SHP1."):
    b64 = raw[5:].strip()
    b64 += "=" * (-len(b64) % 4)
    obj = json.loads(base64.urlsafe_b64decode(b64.encode()).decode("utf-8"))
    emit(obj.get("lan", server_url), obj.get("remote", ""), obj.get("token", ""))
    sys.exit(0)

# 3. 6-digit pairing code -> POST /api/pairing/claim (bypass proxy)
digits = re.sub(r"\D+", "", raw)
if len(digits) == 6 and len(re.sub(r"[\s\-]+", "", raw)) == 6:
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    req = urllib.request.Request(
        server_url + "/api/pairing/claim",
        data=json.dumps({"code": digits}).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with opener.open(req, timeout=8) as resp:
            obj = json.loads(resp.read().decode("utf-8"))
            emit(obj.get("lan_url") or server_url, obj.get("remote_url", ""), obj.get("auth_token", ""))
            sys.exit(0)
    except urllib.error.HTTPError as e:
        body = e.read().decode("utf-8", errors="ignore")
        msg = body
        try:
            msg = json.loads(body).get("error", body)
        except Exception:
            pass
        sys.stderr.write(f"配对码校验失败 (HTTP {e.code})：{msg}\n")
        sys.exit(2)
    except Exception as e:
        sys.stderr.write(f"请求配对接口失败：{e}\n")
        sys.exit(2)

# 4. Treat as raw auth_token & fetch remote_url from /api/health
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
req = urllib.request.Request(
    server_url + "/api/health",
    headers={"Authorization": f"Bearer {raw}"},
    method="GET",
)
try:
    with opener.open(req, timeout=8) as resp:
        obj = json.loads(resp.read().decode("utf-8"))
        emit(server_url, obj.get("remote_url", ""), raw)
except Exception as e:
    sys.stderr.write(f"令牌验证失败：{e}\n")
    sys.exit(2)
PY
    )
    if [ $? -ne 0 ] || [ -z "$parsed_out" ]; then
      ui_error "配对失败：请检查 6 位配对码是否已过期，或重新在 PC/NAS 网页生成后再试。"
      return 0
    fi
    server_url=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("lan","").rstrip("/"))' "$parsed_out")
    remote_url=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("remote","").rstrip("/"))' "$parsed_out")
    auth_token=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("token",""))' "$parsed_out")
  else
    # Passwordless LAN server: read optional remote_url from /api/health
    remote_url=$(curl --noproxy '*' -fsS --connect-timeout 5 "$server_url/api/health" 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin).get("remote_url","").rstrip("/"))' 2>/dev/null || echo "")
  fi

  mkdir -p "$HOME/.local/bin" "$CONFIG_DIR" "$SERVICE_DIR"

  local curl_args=(--noproxy '*' -fSL --connect-timeout 8)
  if [ -n "$auth_token" ]; then
    curl_args+=(-H "Authorization: Bearer $auth_token")
  fi

  if ! curl "${curl_args[@]}" "$server_url/downloads/savehub-agent" -o "$INSTALL_BIN.tmp"; then
    rm -f "$INSTALL_BIN.tmp"
    ui_error "下载 savehub-agent 程序失败。\n请确认 PC 服务端目录已存在 data/agent-bin/savehub-agent（或使用官方 Release / Docker 镜像）。"
    return 0
  fi
  chmod +x "$INSTALL_BIN.tmp"
  systemctl --user stop savehub-agent.service 2>/dev/null || true
  mv -f "$INSTALL_BIN.tmp" "$INSTALL_BIN"

  # Write or update config.yaml cleanly (preserving custom nand_root/user_id if already present)
  python3 - "$CONFIG_FILE" "$server_url" "$remote_url" "$auth_token" <<'PY'
import pathlib, sys

cfg_path = pathlib.Path(sys.argv[1])
lan_url, remote_url, token = sys.argv[2], sys.argv[3], sys.argv[4]

if not cfg_path.exists():
    cfg_path.write_text(f"""# SaveHub LAN Steam Deck Agent 配置文件
server_url: "{lan_url}"
# 可选备用外网地址（例如 Tailscale IP，在家自动走主地址，出门自动切换）
fallback_server_url: "{remote_url}"
auth_token: "{token}"
device_name: "steam-deck"
# 留空自动探测 (~/.local/share/[Ee]den/nand 与 EmuDeck 路径)，也可手动填写
nand_root: ""
# 留空自动锁定唯一活跃 32 位 UserID
user_id: ""
debounce_sec: 3
heartbeat_sec: 30
max_local_backups: 5
ipc_socket: "/tmp/savehub-agent.sock"
""", encoding="utf-8")
else:
    lines = cfg_path.read_text(encoding="utf-8").splitlines()
    updates = {
        "server_url": f'server_url: "{lan_url}"',
        "fallback_server_url": f'fallback_server_url: "{remote_url}"',
        "auth_token": f'auth_token: "{token}"',
    }
    seen = set()
    out = []
    for line in lines:
        s = line.strip()
        replaced = False
        for k, v in updates.items():
            if s.startswith(k + ":"):
                out.append(v)
                seen.add(k)
                replaced = True
                break
        if not replaced:
            out.append(line)
    for k, v in updates.items():
        if k not in seen:
            out.append(v)
    cfg_path.write_text("\n".join(out) + "\n", encoding="utf-8")
PY

  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=SaveHub LAN Switch Save Sync Agent (Eden)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$INSTALL_BIN run --config $CONFIG_FILE
Restart=always
RestartSec=3
Environment=HOME=$HOME

[Install]
WantedBy=default.target
EOF

  systemctl --user daemon-reload
  systemctl --user enable --now savehub-agent.service
  sleep 2

  local status_json summary
  status_json=$("$INSTALL_BIN" status 2>&1 || true)
  summary=$(python3 - "$status_json" <<'PY'
import json, sys
try:
    d = json.loads(sys.argv[1])
    online = "✅ 在线" if d.get("server_online") else "⚠ 暂未连上"
    print(f"代理版本：{d.get('version','-')}")
    print(f"服务端连通：{online} ({d.get('active_server_url') or d.get('server_url')})")
    if d.get("fallback_server_url"):
        print(f"外网备用地址：{d.get('fallback_server_url')}")
    print(f"探测到 Eden 存档：{d.get('local_games', 0)} 款游戏")
    print(f"存档目录：{d.get('save_root') or '尚未运行过 Eden（首次进游戏后自动识别）'}")
except Exception:
    print(sys.argv[1])
PY
  )

  ui_info "🎉 SaveHub 后台同步代理已安装并设为开机/游戏模式后台自启！\n\n$summary\n\n无需任何额外操作：无论在桌面模式还是游戏模式，退出 Eden 3 秒后自动上传，连网自动拉取最新云端存档。"
}

action_prelaunch_wrapper() {
  if [ ! -x "$INSTALL_BIN" ]; then
    ui_error "尚未安装 savehub-agent，请先执行第 1 项「一键安装 SaveHub 后台同步代理」。"
    return 0
  fi

  local eden_bin="$HOME/Applications/Eden.AppImage"
  if [ ! -x "$eden_bin" ]; then
    eden_bin=$(ui_file_pick "$HOME/Applications" "*.AppImage|Eden AppImage") || return 0
    if [ -z "$eden_bin" ] || [ ! -f "$eden_bin" ]; then
      ui_error "未选择有效的 Eden.AppImage 文件。"
      return 0
    fi
    chmod +x "$eden_bin" || true
  fi

  mkdir -p "$HOME/.local/bin"
  cat > "$WRAPPER_BIN" <<EOF
#!/usr/bin/env bash
exec "$INSTALL_BIN" pre-launch --timeout 5s -- "$eden_bin" "\$@"
EOF
  chmod +x "$WRAPPER_BIN"

  local srm_cfg="$HOME/.config/steam-rom-manager/userData/userConfigurations.json"
  local srm_note=""
  if [ -f "$srm_cfg" ]; then
    if ui_yesno "已生成防抢跑启动脚本：\n$WRAPPER_BIN\n\n检测到本机已配置 Steam ROM Manager (SRM)，是否自动将 SRM 的 Eden 解析器切换到此防抢跑脚本？\n（会自动备份原配置文件）"; then
      srm_note=$(python3 - "$srm_cfg" "$WRAPPER_BIN" <<'PY'
import json, pathlib, shutil, sys
p = pathlib.Path(sys.argv[1])
wrapper = sys.argv[2]
bak = p.with_suffix(".json.bak.savehub")
if not bak.exists():
    shutil.copy2(p, bak)
data = json.loads(p.read_text(encoding="utf-8"))
updated = []
for item in data:
    title = item.get("configTitle", "")
    exe = item.get("executable") or {}
    if "eden" in title.lower():
        exe["path"] = wrapper
        item["executable"] = exe
        updated.append(title)
if updated:
    p.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print("✅ 已自动更新 SRM 解析器：" + ", ".join(updated) + "\n下次在 SRM 点一次 Parse -> Save to Steam 即全面生效。")
else:
    print("ℹ️ 未在 SRM 里找到名称含 Eden 的解析器，请按需在 SRM 里手动将 Executable 指向该脚本。")
PY
      )
    fi
  else
    srm_note="ℹ️ 未检测到 SRM（免 SRM 极简模式同样完美支持）：\n只需在文件管理器里右键 $WRAPPER_BIN → 「添加到 Steam」，即可在游戏模式直开 Eden 且自带启动前自动拉档！"
  fi

  ui_info "✅ 启动前防抢跑包装器已就绪！\n\n脚本路径：$WRAPPER_BIN\n目标模拟器：$eden_bin\n\n$srm_note"
}

download_tailscale_tarball() {
  local out_tgz="$1"
  local proxy_url="${2:-}"
  local curl_opts=(-fsSL --connect-timeout 10 --max-time 180)
  if [ -n "$proxy_url" ]; then
    curl_opts+=(-x "$proxy_url")
  fi

  local meta tarball
  meta=$(curl "${curl_opts[@]}" "https://pkgs.tailscale.com/stable/?mode=json" 2>/dev/null) || return 1
  tarball=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1]).get("Tarballs",{}).get("amd64",""))' "$meta" 2>/dev/null) || return 1
  [ -z "$tarball" ] && return 1

  curl "${curl_opts[@]}" "https://pkgs.tailscale.com/stable/${tarball}" -o "$out_tgz" 2>/dev/null
}

action_install_tailscale() {
  if [ -x /opt/tailscale/tailscale ] && systemctl is-active --quiet tailscaled 2>/dev/null; then
    local ts_ip
    ts_ip=$(/opt/tailscale/tailscale ip -4 2>/dev/null | head -n1 || echo "未登录")
    local act
    act=$(ui_menu "本机已安装持久化 Tailscale（当前 IP：$ts_ip），请选择操作：" \
      "login" "重新扫码登录 / 刷新 Tailscale 连接" \
      "reinstall" "升级 / 重新安装最新静态版 Tailscale" \
      "back" "返回主菜单") || return 0
    if [ "$act" = "back" ] || [ -z "$act" ]; then
      return 0
    fi
    if [ "$act" = "login" ]; then
      ensure_sudo_password || return 0
      launch_tailscale_qr_login
      return 0
    fi
  fi

  if ! ui_yesno "即将以 SteamOS 持久化方式安装 Tailscale：\n• 零 git 依赖，不关闭系统只读锁 (steamos-readonly)\n• 自动写入 /opt/tailscale 与 SteamOS 更新保留白名单\n• 自动开启开机与游戏模式后台自启 (tailscaled)\n• 启用 --accept-dns=false 防酒店/代理 DNS 冲突\n\n是否继续？"; then
    return 0
  fi

  ensure_sudo_password || return 0

  local tmp_dir="/tmp/savehub-ts-install-$$"
  mkdir -p "$tmp_dir"
  local tgz_path="$tmp_dir/tailscale_amd64.tgz"
  local downloaded=0

  # Tier 0: Reuse an already-downloaded tailscale_*_amd64.tgz in ~/Downloads if present
  local cached_tgz
  cached_tgz=$(ls -t "$HOME"/Downloads/tailscale_*_amd64.tgz 2>/dev/null | head -n1 || true)
  if [ -n "$cached_tgz" ] && [ -f "$cached_tgz" ]; then
    if ui_yesno "检测到本地已有 Tailscale 离线包：\n$(basename "$cached_tgz")\n\n是否直接使用此安装包（秒级完成，无需重新下载）？"; then
      cp -f "$cached_tgz" "$tgz_path"
      downloaded=1
    fi
  fi

  # Tier 1: Direct download from pkgs.tailscale.com (no git / github.com required)
  if [ "$downloaded" -eq 0 ]; then
    local dbus_ref=""
    if [ "$HAS_KDIALOG" -eq 1 ] && command -v qdbus >/dev/null 2>&1; then
      dbus_ref=$(kdialog --title "$TITLE" --progressbar "正在直连下载 Tailscale 官方静态包（约 40MB），请稍候..." 0 2>/dev/null || true)
    fi
    if download_tailscale_tarball "$tgz_path" ""; then
      downloaded=1
    fi
    if [ -n "$dbus_ref" ]; then
      qdbus $dbus_ref close >/dev/null 2>&1 || true
    fi
  fi

  # Tier 2/3: China-friendly fallback (LAN proxy or local offline tarball)
  while [ "$downloaded" -eq 0 ]; do
    local mode
    mode=$(ui_menu "直连 pkgs.tailscale.com 超时或受限，请选择国内兜底方式：" \
      "proxy" "🌐 填入局域网代理地址（如 PC 上 Clash: http://192.168.0.101:7890）" \
      "local" "📦 选择本地离线包（提前从 pkgs.tailscale.com 下好的 tailscale_*_amd64.tgz）" \
      "cancel" "取消安装") || { rm -rf "$tmp_dir"; return 0; }
    case "$mode" in
      proxy)
        local p_url
        p_url=$(ui_input "请输入局域网 HTTP/SOCKS5 代理地址（例如 http://192.168.0.101:7890）：" "http://192.168.0.101:7890") || continue
        if [ -n "$p_url" ] && download_tailscale_tarball "$tgz_path" "$p_url"; then
          downloaded=1
        else
          ui_error "通过代理 $p_url 下载失败，请确认代理已开启「允许局域网连接」或改用离线包。"
        fi
        ;;
      local)
        local picked
        picked=$(ui_file_pick "$HOME/Downloads" "*.tgz *.tar.gz|Tailscale 静态压缩包") || continue
        if [ -n "$picked" ] && [ -f "$picked" ]; then
          cp -f "$picked" "$tgz_path"
          downloaded=1
        fi
        ;;
      *)
        rm -rf "$tmp_dir"
        return 0
        ;;
    esac
  done

  if ! tar -xzf "$tgz_path" -C "$tmp_dir"; then
    rm -rf "$tmp_dir"
    ui_error "解压 Tailscale 压缩包失败，请确认文件完整无损。"
    return 0
  fi

  local extracted_dir
  extracted_dir=$(find "$tmp_dir" -maxdepth 1 -type d -name 'tailscale_*' | head -n1)
  if [ -z "$extracted_dir" ] || [ ! -f "$extracted_dir/tailscaled" ] || [ ! -f "$extracted_dir/tailscale" ]; then
    rm -rf "$tmp_dir"
    ui_error "压缩包中未找到 tailscale / tailscaled 可执行文件，请下载 linux amd64 静态包。"
    return 0
  fi

  # Install persistently into /opt/tailscale + SteamOS atomic-update whitelist
  run_sudo mkdir -p /opt/tailscale /var/lib/tailscale /etc/default /etc/profile.d /etc/systemd/system /etc/atomic-update.conf.d
  run_sudo systemctl stop tailscaled.service 2>/dev/null || true
  run_sudo cp -f "$extracted_dir/tailscale" "$extracted_dir/tailscaled" /opt/tailscale/
  run_sudo chmod 755 /opt/tailscale/tailscale /opt/tailscale/tailscaled

  cat > "$tmp_dir/tailscaled.default" <<'EOF'
PORT="41641"
FLAGS="--state=/var/lib/tailscale/tailscaled.state --socket=/run/tailscale/tailscaled.sock"
EOF
  run_sudo cp -f "$tmp_dir/tailscaled.default" /etc/default/tailscaled

  cat > "$tmp_dir/tailscale.profile.sh" <<'EOF'
export PATH="/opt/tailscale:$PATH"
EOF
  run_sudo cp -f "$tmp_dir/tailscale.profile.sh" /etc/profile.d/tailscale.sh

  cat > "$tmp_dir/tailscaled.service" <<'EOF'
[Unit]
Description=Tailscale node agent (SaveHub persistent SteamOS install)
Documentation=https://tailscale.com/kb/
Wants=network-pre.target
After=network-pre.target NetworkManager.service systemd-resolved.service

[Service]
EnvironmentFile=/etc/default/tailscaled
ExecStartPre=/opt/tailscale/tailscaled --cleanup
ExecStart=/opt/tailscale/tailscaled --port=${PORT} $FLAGS
ExecStopPost=/opt/tailscale/tailscaled --cleanup
Restart=on-failure
RuntimeDirectory=tailscale
RuntimeDirectoryMode=0755
StateDirectory=tailscale
StateDirectoryMode=0700
CacheDirectory=tailscale
CacheDirectoryMode=0750
Type=notify

[Install]
WantedBy=multi-user.target
EOF
  run_sudo cp -f "$tmp_dir/tailscaled.service" /etc/systemd/system/tailscaled.service

  cat > "$tmp_dir/atomic-tailscale.conf" <<'EOF'
/opt/tailscale
/var/lib/tailscale
/etc/default/tailscaled
/etc/profile.d/tailscale.sh
/etc/systemd/system/tailscaled.service
/etc/systemd/system/multi-user.target.wants/tailscaled.service
EOF
  run_sudo cp -f "$tmp_dir/atomic-tailscale.conf" /etc/atomic-update.conf.d/tailscale.conf

  run_sudo systemctl daemon-reload
  run_sudo systemctl enable --now tailscaled.service
  rm -rf "$tmp_dir"

  launch_tailscale_qr_login
}

launch_tailscale_qr_login() {
  if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] && command -v konsole >/dev/null 2>&1; then
    ui_info "Tailscale 后台服务已设为开机自启！\n\n接下来会弹出终端显示登录二维码，请用手机扫码登录你与 PC 相同的 Tailscale 账号。\n（登录成功后建议在 Tailscale 网页后台给 Steam Deck 点 Disable key expiry 防半年过期）"
    konsole --hold -e bash -c '
      echo "=== 正在生成 Tailscale 登录二维码（已自动关闭 MagicDNS 防国内/酒店 DNS 冲突）==="
      sudo /opt/tailscale/tailscale up --accept-dns=false --operator="'"$USER"'" --qr
      echo ""
      echo "✅ Tailscale 登录完成！当前 Steam Deck Tailscale IP："
      /opt/tailscale/tailscale ip -4 || true
      echo ""
      echo "提示：可关闭此窗口。SaveHub 代理会在出门连手机热点时自动切换至外网备用地址同步！"
    '
  else
    run_sudo /opt/tailscale/tailscale up --accept-dns=false --operator="$USER" --qr
    local ip4
    ip4=$(/opt/tailscale/tailscale ip -4 2>/dev/null | head -n1 || echo "")
    ui_info "✅ Tailscale 已安装并启用开机自启！\n当前 Tailscale IP：${ip4:-待登录}"
  fi
}

action_status_and_sync() {
  local tmp_report="/tmp/savehub-status-$$.txt"
  {
    echo "================ SaveHub LAN 代理状态 ================"
    if [ -x "$INSTALL_BIN" ]; then
      echo "Systemd 服务：$(systemctl --user is-active savehub-agent.service 2>/dev/null || echo inactive)"
      echo ""
      "$INSTALL_BIN" status 2>&1 || true
    else
      echo "尚未安装 savehub-agent。"
    fi
    echo ""
    echo "================ Tailscale 外网通道 ================"
    if [ -x /opt/tailscale/tailscale ]; then
      echo "Tailscaled 服务：$(systemctl is-active tailscaled.service 2>/dev/null || echo inactive)"
      echo "Tailscale IPv4：$(/opt/tailscale/tailscale ip -4 2>/dev/null | head -n1 || echo 未登录)"
    else
      echo "未安装（仅局域网同步；需要出门同步可在主菜单选第 3 项安装）"
    fi
    echo ""
    echo "================ 最近 30 行同步日志 ================"
    journalctl --user -u savehub-agent.service -n 30 --no-pager 2>/dev/null || echo "(暂无日志)"
  } > "$tmp_report"

  ui_textbox "$tmp_report"
  rm -f "$tmp_report"

  if [ -x "$INSTALL_BIN" ] && ui_yesno "是否立即手动触发一次全量同步对账 (sync-once)？"; then
    "$INSTALL_BIN" sync-once >/tmp/savehub-synconce-$$.log 2>&1 || true
    ui_textbox "/tmp/savehub-synconce-$$.log"
    rm -f "/tmp/savehub-synconce-$$.log"
  fi
}

action_uninstall() {
  if ! ui_yesno "确定要卸载 SaveHub LAN 后台同步代理吗？\n\n（安全保证：仅移除代理程序与后台服务，绝不会删除你任何游戏存档或 Eden 模拟器！）"; then
    return 0
  fi
  systemctl --user disable --now savehub-agent.service 2>/dev/null || true
  rm -f "$SERVICE_FILE" "$INSTALL_BIN" "$WRAPPER_BIN"
  systemctl --user daemon-reload 2>/dev/null || true
  ui_info "已卸载 SaveHub 后台代理（配置文件 $CONFIG_FILE 与全部游戏存档均已保留）。"
}

main() {
  while true; do
    local choice
    choice=$(ui_menu "请选择要执行的操作（全程图形化引导，零命令行）：" \
      "1" "🚀 一键安装 / 升级 SaveHub 后台代理（6 位配对码 / 免密）" \
      "2" "🛡 配置启动前防抢跑同步（SRM 自动对接 / 免 SRM 脚本）" \
      "3" "🌐 安装外网同步通道（Tailscale 持久化开机自启，免 Git）" \
      "4" "📊 查看实时同步状态、日志与手动同步" \
      "5" "🗑 卸载 SaveHub 后台代理（保留全部存档）") || break

    case "$choice" in
      1) action_install_agent ;;
      2) action_prelaunch_wrapper ;;
      3) action_install_tailscale ;;
      4) action_status_and_sync ;;
      5) action_uninstall ;;
      *) break ;;
    esac
  done
}

main "$@"
