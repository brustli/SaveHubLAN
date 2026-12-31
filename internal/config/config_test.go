package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerConfigCreateAndReloadYAML(t *testing.T) {
	base := t.TempDir()
	cfgPath := filepath.Join(base, "config.yaml")

	cfg, err := LoadOrCreateServerConfig(cfgPath, base)
	if err != nil {
		t.Fatalf("LoadOrCreateServerConfig create failed: %v", err)
	}
	if cfg.Port != 8765 || cfg.MaxHistory != 10 || cfg.LocalSync.Mode != "auto" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config.yaml to be written: %v", err)
	}

	custom := `
# Custom comment
port: 9001
vault_dir: "D:/CustomVault"
auth_token: "secret-123"
mdns:
  enabled: false
  hostname: "myhub.local"
local_sync:
  mode: "disabled"
  debounce_sec: 5
`
	if err := os.WriteFile(cfgPath, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadOrCreateServerConfig(cfgPath, base)
	if err != nil {
		t.Fatalf("reload custom YAML failed: %v", err)
	}
	if reloaded.Port != 9001 || reloaded.AuthToken != "secret-123" || reloaded.MDNS.Enabled ||
		reloaded.MDNS.Hostname != "myhub.local" || reloaded.LocalSync.Mode != "disabled" || reloaded.LocalSync.DebounceSec != 5 {
		t.Fatalf("unexpected reloaded config: %+v", reloaded)
	}

	// Test public_lan_url / remote_url round-trip & SAVEHUB_* Docker env overrides.
	reloaded.PublicLANURL = "http://192.168.0.50:8765/"
	reloaded.RemoteURL = "http://100.78.105.103:8765/"
	if err := SaveServerConfigYAML(cfgPath, reloaded); err != nil {
		t.Fatalf("SaveServerConfigYAML failed: %v", err)
	}
	reloaded2, err := LoadOrCreateServerConfig(cfgPath, base)
	if err != nil {
		t.Fatalf("reload2 failed: %v", err)
	}
	if reloaded2.PublicLANURL != "http://192.168.0.50:8765" || reloaded2.RemoteURL != "http://100.78.105.103:8765" {
		t.Fatalf("unexpected URLs after round-trip: lan=%q remote=%q", reloaded2.PublicLANURL, reloaded2.RemoteURL)
	}

	t.Setenv("SAVEHUB_LAN_URL", "http://192.168.1.99:8765/")
	t.Setenv("SAVEHUB_REMOTE_URL", "http://100.64.1.2:8765/")
	t.Setenv("SAVEHUB_LOCAL_SYNC_MODE", "disabled")
	reloaded3, err := LoadOrCreateServerConfig(cfgPath, base)
	if err != nil {
		t.Fatalf("reload3 with env failed: %v", err)
	}
	if reloaded3.PublicLANURL != "http://192.168.1.99:8765" || reloaded3.RemoteURL != "http://100.64.1.2:8765" || reloaded3.LocalSync.Mode != "disabled" {
		t.Fatalf("env overrides did not apply: %+v", reloaded3)
	}
}
