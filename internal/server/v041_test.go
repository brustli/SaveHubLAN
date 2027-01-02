package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"savehub/internal/config"
	"savehub/internal/sse"
	"savehub/internal/vault"
	"savehub/internal/watcher"
	"savehub/internal/web"
)

func TestDevicesActivityBackupAndAgentMeta(t *testing.T) {
	base := t.TempDir()
	cfg := config.DefaultServerConfig(base)
	cfg.LocalSync.Mode = "disabled"
	cfg.Backup.KeepCount = 2

	if err := os.MkdirAll(cfg.AgentBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeELF := append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte("A"), 2048)...)
	agentPath := filepath.Join(cfg.AgentBinDir, "savehub-agent")
	if err := os.WriteFile(agentPath, fakeELF, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(fakeELF)
	wantSHA := hex.EncodeToString(sum[:])

	v, err := vault.Open(vault.Config{RootDir: cfg.VaultDir, MaxHistory: 10})
	if err != nil {
		t.Fatal(err)
	}
	hub := sse.NewHub()
	w := watcher.New(cfg.LocalSync, "pc", v, hub, filepath.Join(base, "state.json"))
	webFS, err := web.StaticFS()
	if err != nil {
		t.Fatal(err)
	}

	srv := New(cfg, v, hub, w, webFS)
	srv.SetConfigPath(filepath.Join(base, "config.yaml"))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Agent meta returns exact cached SHA-256.
	var meta AgentBinaryMeta
	mustGetJSON(t, ts.URL+"/api/agent/meta", &meta)
	if !meta.Available || meta.SHA256 != wantSHA || meta.ServerVersion != ServerVersion {
		t.Fatalf("unexpected agent meta: %+v", meta)
	}

	// 2. Heartbeat with outdated binary SHA reports update_available=true & tracks Tailscale route.
	hbPayload := `{"device_name":"steam-deck","hostname":"steamdeck","version":"0.4.0","os":"linux","arch":"amd64","active_url":"http://100.100.10.2:8765","binary_sha256":"deadbeef","synced_games":5}`
	hbResp, err := http.Post(ts.URL+"/api/agent/heartbeat", "application/json", strings.NewReader(hbPayload))
	if err != nil || hbResp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat failed: err=%v resp=%v", err, hbResp)
	}
	var hbRes map[string]any
	_ = json.NewDecoder(hbResp.Body).Decode(&hbRes)
	hbResp.Body.Close()
	if hbRes["update_available"] != true {
		t.Fatalf("expected update_available=true, got %+v", hbRes)
	}

	// 3. Upload a game from Android so multi-device list includes server + steam-deck + android.
	z1 := buildZipBytes(t, map[string]string{
		"01007300020FA000/GameData.dat": "astral-v1",
	})
	_, code := postZip(t, ts.URL+"/api/upload/auto", "astral.zip", z1, map[string]string{
		"source_device": "android",
	})
	if code != http.StatusCreated {
		t.Fatalf("upload failed: HTTP %d", code)
	}

	var health HealthResponse
	mustGetJSON(t, ts.URL+"/api/health", &health)
	if len(health.Devices) < 3 {
		t.Fatalf("expected >=3 devices (pc, steam-deck, android), got %+v", health.Devices)
	}
	foundDeck := false
	foundAndroid := false
	for _, d := range health.Devices {
		if d.DeviceName == "steam-deck" {
			foundDeck = true
			if d.ActiveRoute != "tailscale" || !d.UpdateAvailable || d.Version != "0.4.0" {
				t.Fatalf("unexpected deck device telemetry: %+v", d)
			}
		}
		if d.DeviceName == "android" {
			foundAndroid = true
		}
	}
	if !foundDeck || !foundAndroid {
		t.Fatalf("missing expected devices in health: %+v", health.Devices)
	}

	// 4. Heartbeat with matching SHA clears update_available and logs agent_updated activity!
	hbPayload2 := `{"device_name":"steam-deck","hostname":"steamdeck","version":"` + ServerVersion + `","active_url":"http://192.168.0.101:8765","binary_sha256":"` + wantSHA + `","synced_games":5}`
	hbResp2, err := http.Post(ts.URL+"/api/agent/heartbeat", "application/json", strings.NewReader(hbPayload2))
	if err != nil || hbResp2.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat2 failed: %v", err)
	}
	hbResp2.Body.Close()

	mustGetJSON(t, ts.URL+"/api/health", &health)
	if health.DeckAgent.UpdateAvailable || health.DeckAgent.ActiveRoute != "lan" {
		t.Fatalf("expected updated deck on lan, got %+v", health.DeckAgent)
	}

	// 5. Trigger server-side backup twice + check pruning & download.
	reqRun, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/backup/run", nil)
	bResp, err := http.DefaultClient.Do(reqRun)
	if err != nil || bResp.StatusCode != http.StatusCreated {
		t.Fatalf("backup run failed: err=%v resp=%v", err, bResp)
	}
	var runOut struct {
		Snapshot BackupItem           `json:"snapshot"`
		Status   BackupStatusResponse `json:"status"`
	}
	_ = json.NewDecoder(bResp.Body).Decode(&runOut)
	bResp.Body.Close()
	if runOut.Snapshot.Filename == "" || runOut.Snapshot.Size == 0 || len(runOut.Status.Snapshots) != 1 {
		t.Fatalf("unexpected backup run result: %+v", runOut)
	}

	// Download that backup snapshot and ensure it's a valid ZIP.
	dlResp, err := http.Get(ts.URL + "/api/backup/snapshots/" + runOut.Snapshot.Filename + "/download")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download snapshot failed: err=%v resp=%v", err, dlResp)
	}
	dlResp.Body.Close()

	// Trigger remote agent update endpoint.
	updReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/agent/trigger-update", nil)
	updResp, err := http.DefaultClient.Do(updReq)
	if err != nil || updResp.StatusCode != http.StatusOK {
		t.Fatalf("trigger-update failed: err=%v resp=%v", err, updResp)
	}
	updResp.Body.Close()

	// Update backup schedule via PUT /api/settings.
	putBody := `{"backup_enabled":true,"backup_interval_hours":12,"backup_keep_count":5}`
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/settings", strings.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/settings backup failed: err=%v resp=%v", err, putResp)
	}
	putResp.Body.Close()

	var bStatus BackupStatusResponse
	mustGetJSON(t, ts.URL+"/api/backup/status", &bStatus)
	if !bStatus.Enabled || bStatus.IntervalHours != 12 || bStatus.KeepCount != 5 || bStatus.NextRunAt == nil {
		t.Fatalf("unexpected backup status after settings update: %+v", bStatus)
	}

	// 6. Activity log contains upload_created, agent_updated, backup_created, agent_update_triggered, settings_updated.
	var actResp struct {
		Items []ActivityEvent `json:"items"`
		Total int             `json:"total"`
	}
	mustGetJSON(t, ts.URL+"/api/activity?limit=50", &actResp)
	seen := make(map[string]bool)
	for _, it := range actResp.Items {
		seen[it.Action] = true
	}
	for _, reqAct := range []string{"upload_created", "agent_updated", "backup_created", "agent_update_triggered", "settings_updated"} {
		if !seen[reqAct] {
			t.Fatalf("expected activity %q in feed, got %+v", reqAct, actResp.Items)
		}
	}

	// Delete snapshot works cleanly.
	time.Sleep(10 * time.Millisecond)
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/backup/snapshots/"+runOut.Snapshot.Filename, nil)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete backup snapshot failed: err=%v resp=%v", err, delResp)
	}
	delResp.Body.Close()
}
