package server

import (
	_ "embed"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

//go:embed deck_toolbox.sh
var deckToolboxScript []byte

func (s *Server) handleInstallDeckScript(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	baseURL := s.resolveRequestBaseURL(r)
	if cfg.PublicLANURL != "" {
		baseURL = cfg.PublicLANURL
	}
	tokenLine := ""
	curlAuth := ""
	if cfg.AuthToken != "" {
		tokenLine = fmt.Sprintf("auth_token: %q", cfg.AuthToken)
		curlAuth = fmt.Sprintf(` -H "Authorization: Bearer %s"`, cfg.AuthToken)
	} else {
		tokenLine = `auth_token: ""`
	}

	script := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail

SERVER_URL=%q
INSTALL_BIN="$HOME/.local/bin/savehub-agent"
CONFIG_DIR="$HOME/.config/savehub-agent"
CONFIG_FILE="$CONFIG_DIR/config.yaml"
SERVICE_DIR="$HOME/.config/systemd/user"
SERVICE_FILE="$SERVICE_DIR/savehub-agent.service"

echo "==> Installing SaveHub LAN Steam Deck Agent..."
echo "    Server: $SERVER_URL"

mkdir -p "$HOME/.local/bin" "$CONFIG_DIR" "$SERVICE_DIR"

echo "==> Downloading savehub-agent (linux/amd64)..."
curl --noproxy '*' -fSL%s "$SERVER_URL/downloads/savehub-agent" -o "$INSTALL_BIN.tmp"
chmod +x "$INSTALL_BIN.tmp"
mv -f "$INSTALL_BIN.tmp" "$INSTALL_BIN"

if [ ! -f "$CONFIG_FILE" ]; then
  cat > "$CONFIG_FILE" <<'EOF'
# SaveHub LAN Steam Deck Agent 配置文件
server_url: %q
# 可选备用外网地址（例如 Tailscale IP: "http://100.x.y.z:8765"，在家自动走主地址，出门自动切换）
fallback_server_url: %q
%s
device_name: "steam-deck"
# 留空自动探测 (~/.local/share/[Ee]den/nand 与 EmuDeck 路径)，也可手动填写
nand_root: ""
# 留空自动锁定唯一活跃 32 位 UserID
user_id: ""
debounce_sec: 3
heartbeat_sec: 30
max_local_backups: 5
ipc_socket: "/tmp/savehub-agent.sock"
EOF
  echo "==> Created default config at $CONFIG_FILE"
else
  echo "==> Keeping existing config at $CONFIG_FILE"
fi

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

echo "==> Enabling and starting systemd --user service..."
systemctl --user daemon-reload
systemctl --user enable --now savehub-agent.service
systemctl --user status savehub-agent.service --no-pager || true

echo ""
echo "============================================================"
echo " SaveHub LAN Agent 已安装并设为开机/游戏模式后台自启！"
echo " 查看实时日志: journalctl --user -u savehub-agent -f"
echo " 可选 SRM 防抢跑包装器用法:"
echo "   $INSTALL_BIN pre-launch --timeout 5s -- <原启动命令>"
echo "============================================================"
`, baseURL, curlAuth, baseURL, cfg.RemoteURL, tokenLine)

	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="install-deck.sh"`)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleDownloadDeckAgent(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	binPath := filepath.Join(cfg.AgentBinDir, "savehub-agent")
	st, err := os.Stat(binPath)
	if err != nil || st.IsDir() {
		writeAPIError(w, http.StatusNotFound, "AGENT_BINARY_MISSING",
			"未找到 Linux Steam Deck 代理程序 (data/agent-bin/savehub-agent)，请先在 PC 上运行 scripts/build.ps1 编译。")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="savehub-agent"`)
	http.ServeFile(w, r, binPath)
}

// handleDownloadDeckToolboxScript serves the zero-CLI kdialog Steam Deck graphical installer & toolbox.
// Contains no secrets/tokens so Steam Deck can download it cleanly before pairing with a 6-digit code.
func (s *Server) handleDownloadDeckToolboxScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="savehub-deck-toolbox.sh"`)
	_, _ = w.Write(deckToolboxScript)
}

// handleDownloadDeckDesktopLauncher serves a double-clickable SteamOS .desktop file that pulls
// and runs the graphical kdialog toolbox from this server (zero Konsole typing required).
func (s *Server) handleDownloadDeckDesktopLauncher(w http.ResponseWriter, r *http.Request) {
	cfg := s.snapshotConfig()
	baseURL := s.resolveRequestBaseURL(r)
	if cfg.PublicLANURL != "" {
		baseURL = cfg.PublicLANURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	desktop := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=SaveHub LAN Steam Deck 工具箱
Comment=零命令行一键配对 SaveHub 同步代理、SRM 防抢跑与 Tailscale 外网通道
Icon=network-server
Terminal=false
Categories=Utility;Game;
Exec=bash -c 'if curl --noproxy "*" -fsSL "%s/downloads/savehub-deck-toolbox.sh" -o /tmp/savehub-deck-toolbox.sh; then chmod +x /tmp/savehub-deck-toolbox.sh && exec /tmp/savehub-deck-toolbox.sh "%s"; else kdialog --title "SaveHub LAN" --error "无法连接服务端 %s，请确认 PC/NAS 服务端已启动且在同一局域网。"; fi'
`, baseURL, baseURL, baseURL)

	w.Header().Set("Content-Type", "application/x-desktop; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="SaveHub-Deck-Toolbox.desktop"`)
	_, _ = w.Write([]byte(desktop))
}

func (s *Server) resolveRequestBaseURL(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if host != "" && !strings.HasPrefix(host, "127.0.0.1") && !strings.HasPrefix(host, "localhost") {
		return "http://" + host
	}
	if primary := s.PrimaryLANURL(); primary != "" {
		return primary
	}
	return fmt.Sprintf("http://127.0.0.1:%d", s.snapshotConfig().Port)
}
