package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config configures the Steam Deck savehub-agent daemon.
type Config struct {
	ServerURL         string `json:"server_url"`
	FallbackServerURL string `json:"fallback_server_url"`
	AuthToken         string `json:"auth_token"`
	DeviceName        string `json:"device_name"`
	NANDRoot          string `json:"nand_root"`
	UserID            string `json:"user_id"`
	StateDir          string `json:"state_dir"`
	DebounceSec       int    `json:"debounce_sec"`
	HeartbeatSec      int    `json:"heartbeat_sec"`
	MaxLocalBackups   int    `json:"max_local_backups"`
	IPCSocket         string `json:"ipc_socket"`
}

// ConfiguredURLs returns deduplicated non-empty server endpoints in priority order.
func (c Config) ConfiguredURLs() []string {
	var out []string
	if u := strings.TrimRight(strings.TrimSpace(c.ServerURL), "/"); u != "" {
		out = append(out, u)
	}
	if fb := strings.TrimRight(strings.TrimSpace(c.FallbackServerURL), "/"); fb != "" {
		if len(out) == 0 || out[0] != fb {
			out = append(out, fb)
		}
	}
	return out
}

// DefaultConfig returns sensible SteamOS defaults rooted under the user's home directory
// (completely under /home/deck so SteamOS immutable updates never erase it).
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/home/deck"
	}
	return Config{
		ServerURL:       "http://savehub.local:8765",
		AuthToken:       "",
		DeviceName:      "steam-deck",
		NANDRoot:        "",
		UserID:          "",
		StateDir:        filepath.Join(home, ".local", "share", "savehub-agent"),
		DebounceSec:     3,
		HeartbeatSec:    30,
		MaxLocalBackups: 5,
		IPCSocket:       "/tmp/savehub-agent.sock",
	}
}

// LoadConfig loads ~/.config/savehub-agent/config.yaml (supporting YAML or JSON).
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, fmt.Errorf("parse JSON agent config: %w", err)
		}
	} else {
		if err := parseAgentYAML(trimmed, &cfg); err != nil {
			return cfg, fmt.Errorf("parse YAML agent config: %w", err)
		}
	}

	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	cfg.FallbackServerURL = strings.TrimRight(strings.TrimSpace(cfg.FallbackServerURL), "/")
	if cfg.DeviceName == "" {
		cfg.DeviceName = "steam-deck"
	}
	if cfg.DebounceSec <= 0 {
		cfg.DebounceSec = 3
	}
	if cfg.HeartbeatSec <= 0 {
		cfg.HeartbeatSec = 30
	}
	if cfg.MaxLocalBackups <= 0 {
		cfg.MaxLocalBackups = 5
	}
	if cfg.StateDir == "" {
		cfg.StateDir = DefaultConfig().StateDir
	}
	if cfg.IPCSocket == "" {
		cfg.IPCSocket = "/tmp/savehub-agent.sock"
	}
	return cfg, nil
}

func parseAgentYAML(text string, cfg *Config) error {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := stripComment(sc.Text())
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:colon])
		val := unquote(strings.TrimSpace(trimmed[colon+1:]))

		switch key {
		case "server_url":
			cfg.ServerURL = val
		case "fallback_server_url":
			cfg.FallbackServerURL = val
		case "auth_token":
			cfg.AuthToken = val
		case "device_name":
			cfg.DeviceName = val
		case "nand_root":
			cfg.NANDRoot = expandHome(val)
		case "user_id":
			cfg.UserID = val
		case "state_dir":
			cfg.StateDir = expandHome(val)
		case "debounce_sec":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.DebounceSec = n
			}
		case "heartbeat_sec":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.HeartbeatSec = n
			}
		case "max_local_backups":
			if n, err := strconv.Atoi(val); err == nil {
				cfg.MaxLocalBackups = n
			}
		case "ipc_socket":
			cfg.IPCSocket = val
		}
	}
	return sc.Err()
}

func stripComment(s string) string {
	inS, inD := false, false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inD {
				inS = !inS
			}
		case '"':
			if !inS {
				inD = !inD
			}
		case '#':
			if !inS && !inD {
				return s[:i]
			}
		}
	}
	return s
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		if s[0] == '"' {
			if u, err := strconv.Unquote(s); err == nil {
				return u
			}
		}
		return s[1 : len(s)-1]
	}
	return s
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
