package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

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
