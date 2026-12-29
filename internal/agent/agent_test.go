package agent

import (
	"archive/zip"
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"savehub/internal/config"
	"savehub/internal/model"
	"savehub/internal/server"
	"savehub/internal/sse"
	"savehub/internal/vault"
)

func TestAgentEndToEndSyncProcessLockConflictAndAntiDeletion(t *testing.T) {
	// 1. Spin up real PC Vault + HTTP/SSE Server.
	pcBase := t.TempDir()
	pcCfg := config.DefaultServerConfig(pcBase)
	pcCfg.LocalSync.Mode = "disabled"

	v, err := vault.Open(vault.Config{RootDir: pcCfg.VaultDir, MaxHistory: 10})
	if err != nil {
		t.Fatal(err)
	}
	hub := sse.NewHub()
	srv := server.New(pcCfg, v, hub, nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 2. Prepare simulated Steam Deck Eden NAND directory.
	deckBase := t.TempDir()
	nandRoot := filepath.Join(deckBase, "eden", "nand")
	userDir := filepath.Join(nandRoot, "user", "save", "0000000000000000", "AABBCCDDEEFF00112233445566778899")
	astralDir := filepath.Join(userDir, "01007300020FA000")
	if err := os.MkdirAll(astralDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(astralDir, "GameData.dat"), []byte("deck-initial-rev1"), 0o644); err != nil {
		t.Fatal(err)
	}

	var edenRunning atomic.Bool
	ag := New(Config{
		ServerURL:       ts.URL,
		DeviceName:      "steam-deck",
		NANDRoot:        nandRoot,
		StateDir:        filepath.Join(deckBase, "state"),
		DebounceSec:     1,
		HeartbeatSec:    30,
		MaxLocalBackups: 5,
	})
	ag.SetProcessChecker(func() (bool, error) {
		return edenRunning.Load(), nil
	})

	ctx := context.Background()

	// 3. Startup reconcile auto-discovers 01007300020FA000 and pushes rev1 to PC Vault.
	ag.Reconcile(ctx)
	g1, err := v.GetGame(model.PlatformEden, "01007300020FA000")
	if err != nil {
		t.Fatalf("expected agent to auto-discover and push game: %v", err)
	}
	if g1.Revision != 1 || g1.DisplayName != "异界锁链" || g1.SourceDevice != "steam-deck" {
		t.Fatalf("unexpected rev1 game: %+v", g1)
	}

	// 4. Process lock test: Android uploads rev2 while Deck's Eden is RUNNING.
	edenRunning.Store(true)
	androidZip := makeTestZip(t, map[string]string{
		"01007300020FA000/GameData.dat": "android-updated-rev2",
	})
	up2, err := v.UploadFromZip(androidZip, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      "01007300020FA000",
		SourceDevice: "android",
		BaseHash:     g1.ContentHash,
	})
	if err != nil || up2.Game.Revision != 2 {
		t.Fatalf("android rev2 upload failed: %+v err=%v", up2, err)
	}

	// Reconcile & HandlePreLaunchSync MUST NOT touch local save while Eden is running!
	ag.Reconcile(ctx)
	if res := ag.HandlePreLaunchSync(ctx); res != "eden_running" {
		t.Fatalf("expected pre-launch to see eden_running, got %q", res)
	}
	diskData, _ := os.ReadFile(filepath.Join(astralDir, "GameData.dat"))
	if string(diskData) != "deck-initial-rev1" {
		t.Fatalf("process lock violated! local save modified while Eden running: %q", string(diskData))
	}

	// 5. Eden exits -> Pre-Launch or Reconcile pulls rev2 atomically and backs up rev1 locally!
	edenRunning.Store(false)
	if res := ag.HandlePreLaunchSync(ctx); res != "synced:1" {
		t.Fatalf("expected HandlePreLaunchSync to pull rev2 (synced:1), got %q", res)
	}
	diskData, _ = os.ReadFile(filepath.Join(astralDir, "GameData.dat"))
	if string(diskData) != "android-updated-rev2" {
		t.Fatalf("expected local save updated to rev2, got %q", string(diskData))
	}
	backups, err := os.ReadDir(filepath.Join(deckBase, "state", "local_backups", "01007300020FA000"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 local backup before overwrite, got %d (err=%v)", len(backups), err)
	}

	// 6. Dual-offline conflict protection: Deck edits locally AND Android pushes rev3 simultaneously.
	if err := os.WriteFile(filepath.Join(astralDir, "GameData.dat"), []byte("deck-offline-progress"), 0o644); err != nil {
		t.Fatal(err)
	}
	androidZip3 := makeTestZip(t, map[string]string{
		"01007300020FA000/GameData.dat": "android-parallel-rev3",
	})
	up3, err := v.UploadFromZip(androidZip3, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      "01007300020FA000",
		SourceDevice: "android",
		BaseHash:     up2.Game.ContentHash,
	})
	if err != nil || up3.Game.Revision != 3 {
		t.Fatalf("android rev3 upload failed: %v", err)
	}

	ag.Reconcile(ctx)
	gConf, err := v.GetGame(model.PlatformEden, "01007300020FA000")
	if err != nil {
		t.Fatal(err)
	}
	if gConf.Status != model.StatusConflict || gConf.ConflictCount != 1 {
		t.Fatalf("expected CONFLICT on dual-offline edit, got status=%s conflicts=%d", gConf.Status, gConf.ConflictCount)
	}
	// Deck's local unsynced file MUST NOT have been clobbered!
	diskData, _ = os.ReadFile(filepath.Join(astralDir, "GameData.dat"))
	if string(diskData) != "deck-offline-progress" {
		t.Fatalf("expected Deck local edit preserved during conflict, got %q", string(diskData))
	}

	// 7. Anti-deletion guard: deleting local game dir MUST NEVER wipe cloud Vault!
	if err := os.RemoveAll(astralDir); err != nil {
		t.Fatal(err)
	}
	ag.Reconcile(ctx)
	stillInVault, err := v.GetGame(model.PlatformEden, "01007300020FA000")
	if err != nil || stillInVault.Revision != 3 {
		t.Fatalf("cloud save must survive local directory deletion! got %+v err=%v", stillInVault, err)
	}

	// 8. Heartbeat reports Deck online to PC server.
	ag.sendHeartbeat(ctx)
	if !srv.DeckStatus().Online {
		t.Fatalf("expected PC server to mark Steam Deck online after heartbeat")
	}
}

func TestAgentDualURLFailover(t *testing.T) {
	// Allocate a guaranteed-closed local TCP port as the unreachable primary LAN URL.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	// Spin up a live fallback server (simulating Tailscale endpoint).
	pcBase := t.TempDir()
	pcCfg := config.DefaultServerConfig(pcBase)
	pcCfg.LocalSync.Mode = "disabled"
	pcCfg.AuthToken = "dual-url-secret"

	v, err := vault.Open(vault.Config{RootDir: pcCfg.VaultDir, MaxHistory: 10})
	if err != nil {
		t.Fatal(err)
	}
	hub := sse.NewHub()
	srv := server.New(pcCfg, v, hub, nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	deckBase := t.TempDir()
	nandRoot := filepath.Join(deckBase, "eden", "nand")
	userDir := filepath.Join(nandRoot, "user", "save", "0000000000000000", "11223344556677889900AABBCCDDEEFF")
	gameDir := filepath.Join(userDir, "01007300020FA000")
	if err := os.MkdirAll(gameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "GameData.dat"), []byte("deck-travel-save"), 0o644); err != nil {
		t.Fatal(err)
	}

	ag := New(Config{
		ServerURL:         deadURL,
		FallbackServerURL: ts.URL,
		AuthToken:         "dual-url-secret",
		DeviceName:        "steam-deck",
		NANDRoot:          nandRoot,
		StateDir:          filepath.Join(deckBase, "state"),
		DebounceSec:       1,
		HeartbeatSec:      30,
		MaxLocalBackups:   5,
	})
	ag.SetProcessChecker(func() (bool, error) { return false, nil })

	ctx := context.Background()
	rep := ag.ProbeStatus(ctx)
	if !rep.ServerOnline || rep.ActiveServerURL != ts.URL {
		t.Fatalf("expected ProbeStatus to fail over to %s, got online=%v active=%q", ts.URL, rep.ServerOnline, rep.ActiveServerURL)
	}

	ag.Reconcile(ctx)
	g, err := v.GetGame(model.PlatformEden, "01007300020FA000")
	if err != nil || g.Revision != 1 || g.SourceDevice != "steam-deck" {
		t.Fatalf("expected Reconcile over fallback URL to upload rev1, got g=%+v err=%v", g, err)
	}

	ag.sendHeartbeat(ctx)
	if !srv.DeckStatus().Online {
		t.Fatalf("expected heartbeat over fallback URL to mark Steam Deck online")
	}
}

func makeTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     name,
			Method:   zip.Store,
			Modified: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}
