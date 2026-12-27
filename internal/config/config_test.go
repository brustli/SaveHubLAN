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
}
