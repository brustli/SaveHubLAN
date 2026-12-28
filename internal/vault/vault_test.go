package vault

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"savehub/internal/hash"
	"savehub/internal/model"
	"savehub/internal/ziputil"
)

func TestVaultLifecycleConflictRollbackHistoryAndExport(t *testing.T) {
	vaultRoot := filepath.Join(t.TempDir(), "vault")
	v, err := Open(Config{RootDir: vaultRoot, MaxHistory: 3})
	if err != nil {
		t.Fatalf("Open vault failed: %v", err)
	}

	// 1. Auto-import Android Eden ZIP with <TitleID>/ wrapper.
	z1 := makeAndroidZip(t, "01007300020FA000", map[string]string{
		"GameData.dat":   "astral-rev1",
		"SlotData_0.dat": "slot0-rev1",
	})
	res1, err := v.UploadAuto(z1, model.UploadOptions{SourceDevice: "android"})
	if err != nil {
		t.Fatalf("UploadAuto failed: %v", err)
	}
	if res1.Outcome != model.OutcomeCreated || res1.Game.TitleID != "01007300020FA000" {
		t.Fatalf("unexpected UploadAuto result: %+v", res1)
	}
	if res1.Game.DisplayName != "异界锁链" || res1.Game.Revision != 1 {
		t.Fatalf("expected 异界锁链 rev1, got %+v", res1.Game)
	}

	// 2. Re-uploading identical content is an idempotent noop.
	resNoop, err := v.UploadAuto(z1, model.UploadOptions{SourceDevice: "steam-deck"})
	if err != nil || resNoop.Outcome != model.OutcomeNoop || resNoop.Game.Revision != 1 {
		t.Fatalf("expected noop rev1, got %+v err=%v", resNoop, err)
	}

	// 3. Cross-game upload mismatch must be rejected without mutating vault.
	zeldaZip := makeAndroidZip(t, "0100F2C0115B6000", map[string]string{"progress.sav": "zelda"})
	_, err = v.UploadFromZip(zeldaZip, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      "01007300020FA000",
		SourceDevice: "android",
		BaseHash:     res1.Game.ContentHash,
	})
	if !errors.Is(err, ziputil.ErrTitleIDMismatch) {
		t.Fatalf("expected ErrTitleIDMismatch, got %v", err)
	}

	// 4. First-time bootstrap / stale base_hash mismatch triggers CONFLICT instead of silent overwrite.
	zDeckConflict := makeFlatZip(t, map[string]string{
		"GameData.dat":   "astral-deck-branch",
		"SlotData_0.dat": "slot0-deck-branch",
	})
	resConf, err := v.UploadFromZip(zDeckConflict, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      "01007300020FA000",
		SourceDevice: "steam-deck",
		BaseHash:     "", // Empty base_hash simulates first-time bootstrap mismatch!
	})
	if err != nil {
		t.Fatalf("conflict upload failed: %v", err)
	}
	if resConf.Outcome != model.OutcomeConflict || resConf.Conflict == nil || resConf.Game.Status != model.StatusConflict {
		t.Fatalf("expected conflict isolation, got %+v", resConf)
	}
	if resConf.Game.Revision != 1 || resConf.Game.ContentHash != res1.Game.ContentHash {
		t.Fatalf("cloud latest must not be overwritten during conflict")
	}

	// 5. Resolve conflict by keeping cloud -> discarded conflict MUST still be archived in history/.
	resolved1, err := v.ResolveConflict(model.PlatformEden, "01007300020FA000", resConf.Conflict.ID, model.ResolveKeepCloud)
	if err != nil {
		t.Fatalf("ResolveKeepCloud failed: %v", err)
	}
	if resolved1.Status != model.StatusSynced || resolved1.ConflictCount != 0 {
		t.Fatalf("expected synced after resolve, got %+v", resolved1)
	}
	histAfterKeep, err := v.GetHistory(model.PlatformEden, "01007300020FA000")
	if err != nil || len(histAfterKeep.History) != 1 || histAfterKeep.History[0].Note != "conflict_discarded" {
		t.Fatalf("expected discarded conflict archived in history, got %+v (err=%v)", histAfterKeep.History, err)
	}

	// 6. Trigger another conflict and resolve by adopting conflict version.
	zPhoneConflict := makeAndroidZip(t, "01007300020FA000", map[string]string{
		"GameData.dat":   "astral-phone-winner",
		"SlotData_0.dat": "slot0-phone-winner",
	})
	resConf2, err := v.UploadFromZip(zPhoneConflict, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      "01007300020FA000",
		SourceDevice: "android",
		BaseHash:     "sha256:stale",
	})
	if err != nil || resConf2.Outcome != model.OutcomeConflict {
		t.Fatalf("expected second conflict, got %+v err=%v", resConf2, err)
	}
	resolved2, err := v.ResolveConflict(model.PlatformEden, "01007300020FA000", resConf2.Conflict.ID, model.ResolveUseConflict)
	if err != nil {
		t.Fatalf("ResolveUseConflict failed: %v", err)
	}
	if resolved2.Revision != 2 || resolved2.ContentHash != resConf2.Conflict.ContentHash {
		t.Fatalf("expected adopted conflict at rev2, got %+v", resolved2)
	}

	// 7. Fast-forward 5 times with MaxHistory=3 -> verify history is capped at 3.
	curHash := resolved2.ContentHash
	for i := 3; i <= 7; i++ {
		zf := makeFlatZip(t, map[string]string{
			"GameData.dat": fmt.Sprintf("astral-rev%d", i),
		})
		up, err := v.UploadFromZip(zf, model.UploadOptions{
			Platform:     model.PlatformEden,
			TitleID:      "01007300020FA000",
			SourceDevice: "steam-deck",
			BaseHash:     curHash,
		})
		if err != nil || up.Outcome != model.OutcomeFastForward || up.Game.Revision != i {
			t.Fatalf("fast-forward rev%d failed: %+v err=%v", i, up, err)
		}
		curHash = up.Game.ContentHash
		time.Sleep(5 * time.Millisecond)
	}
	hist, err := v.GetHistory(model.PlatformEden, "01007300020FA000")
	if err != nil || len(hist.History) != 3 {
		t.Fatalf("expected history pruned to 3, got %d (err=%v)", len(hist.History), err)
	}

	// 8. Rollback to oldest remaining history snapshot.
	targetSnap := hist.History[len(hist.History)-1]
	rolled, err := v.Rollback(model.PlatformEden, "01007300020FA000", targetSnap.Filename, "web-ui")
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if rolled.Revision != 8 || rolled.ContentHash != targetSnap.ContentHash {
		t.Fatalf("expected rev8 with target hash %s, got %+v", targetSnap.ContentHash, rolled)
	}

	// 9. ExportAll streams manifest.json + all active games.
	var exportBuf bytes.Buffer
	count, err := v.ExportAll(&exportBuf)
	if err != nil || count != 1 {
		t.Fatalf("ExportAll failed: count=%d err=%v", count, err)
	}
	ezr, err := zip.NewReader(bytes.NewReader(exportBuf.Bytes()), int64(exportBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	foundManifest, foundSave := false, false
	for _, zf := range ezr.File {
		if zf.Name == "manifest.json" {
			foundManifest = true
		}
		if zf.Name == "eden/01007300020FA000/GameData.dat" {
			foundSave = true
		}
	}
	if !foundManifest || !foundSave {
		t.Fatalf("ExportAll missing entries: manifest=%v save=%v", foundManifest, foundSave)
	}

	// 10. Deleting registry.json and reopening Vault must rebuild cleanly from meta.json files.
	if err := os.Remove(filepath.Join(vaultRoot, "registry.json")); err != nil {
		t.Fatal(err)
	}
	v2, err := Open(Config{RootDir: vaultRoot, MaxHistory: 3})
	if err != nil {
		t.Fatalf("reopen Vault failed: %v", err)
	}
	games, err := v2.ListGames(true, true)
	if err != nil || len(games) != 1 || games[0].Revision != 8 {
		t.Fatalf("expected rebuilt registry with 1 game at rev8, got %+v (err=%v)", games, err)
	}
}

// TestVaultRealAstralChainAndroidZip runs end-to-end verification against the user's actual
// Android Eden export archive when present in the repository root.
func TestVaultRealAstralChainAndroidZip(t *testing.T) {
	realZip := filepath.Join("..", "..", "ASTRAL CHAIN 保存数据 - 2026-12-27 12_23.zip")
	if _, err := os.Stat(realZip); os.IsNotExist(err) {
		t.Skip("real Android Eden test ZIP not present in workspace root")
	}

	tmp := t.TempDir()
	v, err := Open(Config{RootDir: filepath.Join(tmp, "vault")})
	if err != nil {
		t.Fatal(err)
	}

	// 1. One-click auto import from Android Eden export ZIP.
	res, err := v.UploadAuto(realZip, model.UploadOptions{SourceDevice: "android"})
	if err != nil {
		t.Fatalf("UploadAuto real ZIP failed: %v", err)
	}
	if res.DetectedTitleID != "01007300020FA000" {
		t.Fatalf("expected TitleID 01007300020FA000, got %q", res.DetectedTitleID)
	}
	if res.Game.DisplayName != "异界锁链" || res.Game.FileCount != 3 || res.Game.TotalBytes != 17168576 {
		t.Fatalf("unexpected real game metadata: %+v", res.Game)
	}
	dlName := SafeDownloadFilename(res.Game)
	if !strings.HasPrefix(dlName, "00_云端最新_异界锁链_rev1_") || !strings.HasSuffix(dlName, "_Android_01007300020FA000.zip") {
		t.Fatalf("unexpected download filename: %q", dlName)
	}

	// 2. Download in Android Eden format and verify <TitleID>/ wrapper + zip.Store.
	var androidOut bytes.Buffer
	if _, err := v.Download(model.PlatformEden, "01007300020FA000", model.FormatEdenAndroid, &androidOut); err != nil {
		t.Fatalf("Download eden_android failed: %v", err)
	}
	azr, err := zip.NewReader(bytes.NewReader(androidOut.Bytes()), int64(androidOut.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(azr.File) != 3 {
		t.Fatalf("expected 3 entries in Android download, got %d", len(azr.File))
	}
	wantNames := map[string]bool{
		"01007300020FA000/GameData.dat":   false,
		"01007300020FA000/SlotData_0.dat": false,
		"01007300020FA000/SlotData_1.dat": false,
	}
	for _, zf := range azr.File {
		if _, ok := wantNames[zf.Name]; !ok {
			t.Errorf("unexpected Android ZIP entry: %q", zf.Name)
		}
		if zf.Method != zip.Deflate {
			t.Errorf("expected zip.Deflate for Android ZipInputStream compatibility on %s, got %d", zf.Name, zf.Method)
		}
		wantNames[zf.Name] = true
	}

	// 3. Download in flat format (Steam Deck Agent) -> atomic extract -> verify bit-for-bit hash match!
	flatZipPath := filepath.Join(tmp, "deck_download.zip")
	flatFile, err := os.Create(flatZipPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Download(model.PlatformEden, "01007300020FA000", model.FormatFlat, flatFile); err != nil {
		_ = flatFile.Close()
		t.Fatalf("Download flat failed: %v", err)
	}
	_ = flatFile.Close()

	deckGameDir := filepath.Join(tmp, "deck_nand", "user", "save", "0000000000000000", "AABBCCDDEEFF00112233445566778899", "01007300020FA000")
	if err := ziputil.ExtractAtomically(flatZipPath, deckGameDir, filepath.Join(tmp, "deck_backups"), res.Game.ContentHash, 5); err != nil {
		t.Fatalf("Steam Deck simulated atomic extract failed: %v", err)
	}
	deckHash, deckStats, err := hash.HashDir(deckGameDir)
	if err != nil {
		t.Fatal(err)
	}
	if deckHash != res.Game.ContentHash || deckStats.TotalBytes != 17168576 {
		t.Fatalf("Steam Deck extracted hash mismatch: got %s (%d bytes), want %s", deckHash, deckStats.TotalBytes, res.Game.ContentHash)
	}
	t.Logf("VERIFIED REAL ANDROID EDEN ZIP: TitleID=%s Name=%s Files=%d Bytes=%d Hash=%s",
		res.Game.TitleID, res.Game.DisplayName, res.Game.FileCount, res.Game.TotalBytes, res.Game.ContentHash)
}

func makeAndroidZip(t *testing.T, titleID string, files map[string]string) string {
	t.Helper()
	wrapped := make(map[string]string, len(files))
	for k, v := range files {
		wrapped[titleID+"/"+k] = v
	}
	return makeFlatZip(t, wrapped)
}

func makeFlatZip(t *testing.T, files map[string]string) string {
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
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}
