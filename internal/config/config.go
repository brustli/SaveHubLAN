package config

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ServerConfig holds all configuration for savehub-server.
type ServerConfig struct {
	ListenAddr   string          `json:"listen_addr"`
	Port         int             `json:"port"`
	VaultDir     string          `json:"vault_dir"`
	LogDir       string          `json:"log_dir"`
	AgentBinDir  string          `json:"agent_bin_dir"`
	MaxHistory   int             `json:"max_history"`
	MaxUploadMB  int             `json:"max_upload_mb"`
	AuthToken    string          `json:"auth_token"`
	PublicLANURL string          `json:"public_lan_url"`
	RemoteURL    string          `json:"remote_url"`
	DeviceName   string          `json:"device_name"`
	MDNS         MDNSConfig      `json:"mdns"`
	LocalSync    LocalSyncConfig `json:"local_sync"`
	Backup       BackupConfig    `json:"backup"`
}

// BackupConfig controls built-in scheduled full-Vault ZIP snapshots (works on Windows PC & Docker/NAS).
type BackupConfig struct {
	Enabled       bool   `json:"enabled"`
	Dir           string `json:"dir"`
	IntervalHours int    `json:"interval_hours"`
	KeepCount     int    `json:"keep_count"`
}

// MDNSConfig controls optional LAN mDNS discovery (savehub.local).
type MDNSConfig struct {
	Enabled  bool   `json:"enabled"`
	Hostname string `json:"hostname"`
}

// LocalSyncConfig controls optional PC local Eden syncing.
type LocalSyncConfig struct {
	Mode        string `json:"mode"`         // "auto" | "enabled" | "disabled"
	NANDRoot    string `json:"nand_root"`    // Optional explicit Eden nand root override
	UserID      string `json:"user_id"`      // Optional explicit 32-hex Eden UserID override
	BackupDir   string `json:"backup_dir"`   // Local pre-overwrite backup dir
	MaxBackups  int    `json:"max_backups"`  // Rolling local backups per game
	DebounceSec int    `json:"debounce_sec"` // Settling debounce after Eden exits or file changes
}

// DefaultServerConfig returns safe defaults anchored under baseDir.
func DefaultServerConfig(baseDir string) ServerConfig {
	if baseDir == "" {
		baseDir = "."
	}
	return ServerConfig{
		ListenAddr:  "0.0.0.0",
		Port:        8765,
		VaultDir:    filepath.Join(baseDir, "data", "vault"),
		LogDir:      filepath.Join(baseDir, "data", "logs"),
		AgentBinDir: filepath.Join(baseDir, "data", "agent-bin"),
		MaxHistory:  10,
		MaxUploadMB: 512,
		AuthToken:   "",
		DeviceName:  "pc",
		MDNS: MDNSConfig{
			Enabled:  true,
			Hostname: "savehub.local",
		},
		LocalSync: LocalSyncConfig{
			Mode:        "auto",
			NANDRoot:    "",
			UserID:      "",
			BackupDir:   filepath.Join(baseDir, "data", "pc_local_backups"),
			MaxBackups:  5,
			DebounceSec: 3,
		},
		Backup: BackupConfig{
			Enabled:       false,
			Dir:           filepath.Join(baseDir, "data", "backups"),
			IntervalHours: 24,
			KeepCount:     7,
		},
	}
}

// LoadOrCreateServerConfig reads config.yaml (or JSON) at cfgPath, creating a documented default if absent.
func LoadOrCreateServerConfig(cfgPath, baseDir string) (ServerConfig, error) {
	cfg := DefaultServerConfig(baseDir)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			ApplyEnvOverrides(&cfg, baseDir)
			if writeErr := SaveServerConfigYAML(cfgPath, cfg); writeErr != nil {
				return cfg, fmt.Errorf("create default config: %w", writeErr)
			}
			return cfg, nil
		}
		return cfg, err
	}

	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("parse JSON config %s: %w", cfgPath, err)
		}
	} else {
		if err := parseSimpleYAML(trimmed, &cfg); err != nil {
			return cfg, fmt.Errorf("parse YAML config %s: %w", cfgPath, err)
		}
	}

	ApplyEnvOverrides(&cfg, baseDir)

	// Normalize relative paths against baseDir.
	cfg.VaultDir = resolvePath(baseDir, cfg.VaultDir)
	cfg.LogDir = resolvePath(baseDir, cfg.LogDir)
	cfg.AgentBinDir = resolvePath(baseDir, cfg.AgentBinDir)
	cfg.LocalSync.BackupDir = resolvePath(baseDir, cfg.LocalSync.BackupDir)
	cfg.Backup.Dir = resolvePath(baseDir, cfg.Backup.Dir)
	if cfg.Backup.Dir == "" {
		cfg.Backup.Dir = filepath.Join(baseDir, "data", "backups")
	}
	if cfg.Backup.IntervalHours <= 0 {
		cfg.Backup.IntervalHours = 24
	}
	if cfg.Backup.KeepCount <= 0 {
		cfg.Backup.KeepCount = 7
	}
	cfg.PublicLANURL = strings.TrimRight(strings.TrimSpace(cfg.PublicLANURL), "/")
	cfg.RemoteURL = strings.TrimRight(strings.TrimSpace(cfg.RemoteURL), "/")
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = 8765
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = 10
	}
	if cfg.MaxUploadMB <= 0 {
		cfg.MaxUploadMB = 512
	}
	if cfg.LocalSync.Mode == "" {
		cfg.LocalSync.Mode = "auto"
	}
	if cfg.LocalSync.DebounceSec <= 0 {
		cfg.LocalSync.DebounceSec = 3
	}
	if cfg.LocalSync.MaxBackups <= 0 {
		cfg.LocalSync.MaxBackups = 5
	}
	if cfg.MDNS.Hostname == "" {
		cfg.MDNS.Hostname = "savehub.local"
	}
	if cfg.DeviceName == "" {
		cfg.DeviceName = "pc"
	}
	return cfg, nil
}

// SaveServerConfigYAML writes a clean, commented config.yaml file.
func SaveServerConfigYAML(cfgPath string, cfg ServerConfig) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# SaveHub LAN PC 服务端配置文件\n")
	b.WriteString("# 修改后重启 savehub-server.exe 生效\n\n")
	fmt.Fprintf(&b, "listen_addr: %q\n", cfg.ListenAddr)
	fmt.Fprintf(&b, "port: %d\n", cfg.Port)
	b.WriteString("# Vault 主存档库路径（默认程序同级 data/vault，可改为任意盘符如 D:/SaveHubVault）\n")
	fmt.Fprintf(&b, "vault_dir: %q\n", filepath.ToSlash(cfg.VaultDir))
	fmt.Fprintf(&b, "log_dir: %q\n", filepath.ToSlash(cfg.LogDir))
	fmt.Fprintf(&b, "agent_bin_dir: %q\n", filepath.ToSlash(cfg.AgentBinDir))
	fmt.Fprintf(&b, "max_history: %d\n", cfg.MaxHistory)
	fmt.Fprintf(&b, "max_upload_mb: %d\n", cfg.MaxUploadMB)
	b.WriteString("# 可选访问令牌：留空表示局域网免密，填值后启用鉴权（适合接 Tailscale/ZeroTier 外网）\n")
	fmt.Fprintf(&b, "auth_token: %q\n", cfg.AuthToken)
	b.WriteString("# 可选：显式指定局域网访问地址（Docker 桥接模式或固定 IP 推荐填写，如 http://192.168.0.101:8765）\n")
	fmt.Fprintf(&b, "public_lan_url: %q\n", strings.TrimRight(strings.TrimSpace(cfg.PublicLANURL), "/"))
	b.WriteString("# 可选：外网备用地址（如 Tailscale IP: http://100.x.y.z:8765，将自动写入配对二维码与 Deck 安装脚本）\n")
	fmt.Fprintf(&b, "remote_url: %q\n", strings.TrimRight(strings.TrimSpace(cfg.RemoteURL), "/"))
	fmt.Fprintf(&b, "device_name: %q\n\n", cfg.DeviceName)

	b.WriteString("mdns:\n")
	b.WriteString("  # 可选 mDNS 局域网发现（仅绑定真实物理网卡，自动过滤 VPN/TUN 虚拟网卡）\n")
	fmt.Fprintf(&b, "  enabled: %t\n", cfg.MDNS.Enabled)
	fmt.Fprintf(&b, "  hostname: %q\n\n", cfg.MDNS.Hostname)

	b.WriteString("local_sync:\n")
	b.WriteString("  # auto: 检测到本地 Eden 自动同步，未安装则静默运行为纯云端存储中心 | enabled | disabled\n")
	fmt.Fprintf(&b, "  mode: %q\n", cfg.LocalSync.Mode)
	b.WriteString("  # 可选：手动指定 PC 端 Eden nand 目录（便携版或自定义路径时填写）\n")
	fmt.Fprintf(&b, "  nand_root: %q\n", filepath.ToSlash(cfg.LocalSync.NANDRoot))
	b.WriteString("  # 可选：手动锁定 32 位十六进制 UserID\n")
	fmt.Fprintf(&b, "  user_id: %q\n", cfg.LocalSync.UserID)
	fmt.Fprintf(&b, "  backup_dir: %q\n", filepath.ToSlash(cfg.LocalSync.BackupDir))
	fmt.Fprintf(&b, "  max_backups: %d\n", cfg.LocalSync.MaxBackups)
	fmt.Fprintf(&b, "  debounce_sec: %d\n\n", cfg.LocalSync.DebounceSec)

	b.WriteString("backup:\n")
	b.WriteString("  # 服务端内置定时全库 ZIP 灾备（Windows 与 Docker/NAS 通用，无需外部脚本）\n")
	fmt.Fprintf(&b, "  enabled: %t\n", cfg.Backup.Enabled)
	fmt.Fprintf(&b, "  dir: %q\n", filepath.ToSlash(cfg.Backup.Dir))
	fmt.Fprintf(&b, "  interval_hours: %d\n", cfg.Backup.IntervalHours)
	fmt.Fprintf(&b, "  keep_count: %d\n", cfg.Backup.KeepCount)

	// Write atomically via temp file + rename so concurrent readers or crashes never see a half-written config.
	tmpPath := cfgPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, cfgPath); err != nil {
		_ = os.Remove(tmpPath)
		return os.WriteFile(cfgPath, []byte(b.String()), 0o644)
	}
	return nil
}

// ApplyEnvOverrides applies optional SAVEHUB_* environment variables (ideal for Docker/NAS deployments).
func ApplyEnvOverrides(cfg *ServerConfig, baseDir string) {
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_LISTEN_ADDR")); v != "" {
		cfg.ListenAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_PORT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			cfg.Port = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_VAULT_DIR")); v != "" {
		cfg.VaultDir = resolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_LOG_DIR")); v != "" {
		cfg.LogDir = resolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_AGENT_BIN_DIR")); v != "" {
		cfg.AgentBinDir = resolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_MAX_HISTORY")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.MaxHistory = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_AUTH_TOKEN")); v != "" {
		cfg.AuthToken = v
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_LAN_URL")); v != "" {
		cfg.PublicLANURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_REMOTE_URL")); v != "" {
		cfg.RemoteURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_DEVICE_NAME")); v != "" {
		cfg.DeviceName = v
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_MDNS_ENABLED")); v != "" {
		cfg.MDNS.Enabled = parseBool(v, cfg.MDNS.Enabled)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_MDNS_HOSTNAME")); v != "" {
		cfg.MDNS.Hostname = v
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_LOCAL_SYNC_MODE")); v != "" {
		cfg.LocalSync.Mode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_BACKUP_ENABLED")); v != "" {
		cfg.Backup.Enabled = parseBool(v, cfg.Backup.Enabled)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_BACKUP_DIR")); v != "" {
		cfg.Backup.Dir = resolvePath(baseDir, v)
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_BACKUP_INTERVAL_HOURS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 720 {
			cfg.Backup.IntervalHours = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SAVEHUB_BACKUP_KEEP_COUNT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 90 {
			cfg.Backup.KeepCount = n
		}
	}
}

func parseSimpleYAML(text string, cfg *ServerConfig) error {
	scanner := bufio.NewScanner(strings.NewReader(text))
	section := ""
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := scanner.Text()
		// Strip comments outside quotes.
		line := stripYAMLComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		trimmed := strings.TrimSpace(line)
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			return fmt.Errorf("line %d: expected key: value", lineNo)
		}
		key := strings.TrimSpace(trimmed[:colon])
		val := strings.TrimSpace(trimmed[colon+1:])

		if indent == 0 && val == "" {
			section = key
			continue
		}
		if indent == 0 {
			section = ""
		}

		val = unquoteYAML(val)
		fullKey := key
		if section != "" {
			fullKey = section + "." + key
		}

		switch fullKey {
		case "listen_addr":
			cfg.ListenAddr = val
		case "port":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.Port = n
			}
		case "vault_dir":
			cfg.VaultDir = val
		case "log_dir":
			cfg.LogDir = val
		case "agent_bin_dir":
			cfg.AgentBinDir = val
		case "max_history":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.MaxHistory = n
			}
		case "max_upload_mb":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.MaxUploadMB = n
			}
		case "auth_token":
			cfg.AuthToken = val
		case "public_lan_url":
			cfg.PublicLANURL = strings.TrimRight(strings.TrimSpace(val), "/")
		case "remote_url":
			cfg.RemoteURL = strings.TrimRight(strings.TrimSpace(val), "/")
		case "device_name":
			cfg.DeviceName = val
		case "mdns.enabled":
			cfg.MDNS.Enabled = parseBool(val, cfg.MDNS.Enabled)
		case "mdns.hostname":
			cfg.MDNS.Hostname = val
		case "local_sync.mode":
			cfg.LocalSync.Mode = strings.ToLower(val)
		case "local_sync.nand_root":
			cfg.LocalSync.NANDRoot = val
		case "local_sync.user_id":
			cfg.LocalSync.UserID = val
		case "local_sync.backup_dir":
			cfg.LocalSync.BackupDir = val
		case "local_sync.max_backups":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.LocalSync.MaxBackups = n
			}
		case "local_sync.debounce_sec":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.LocalSync.DebounceSec = n
			}
		case "backup.enabled":
			cfg.Backup.Enabled = parseBool(val, cfg.Backup.Enabled)
		case "backup.dir":
			cfg.Backup.Dir = val
		case "backup.interval_hours":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.Backup.IntervalHours = n
			}
		case "backup.keep_count":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.Backup.KeepCount = n
			}
		}
	}
	return scanner.Err()
}

func stripYAMLComment(line string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func unquoteYAML(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			if s[0] == '"' {
				if u, err := strconv.Unquote(s); err == nil {
					return u
				}
			}
			return s[1 : len(s)-1]
		}
	}
	return s
}

func parseBool(s string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	default:
		return fallback
	}
}

func resolvePath(baseDir, p string) string {
	if p == "" {
		return ""
	}
	cleaned := filepath.FromSlash(p)
	if filepath.IsAbs(cleaned) {
		return filepath.Clean(cleaned)
	}
	return filepath.Clean(filepath.Join(baseDir, cleaned))
}
