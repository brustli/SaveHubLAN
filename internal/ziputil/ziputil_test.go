package ziputil

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"savehub/internal/hash"
	"savehub/internal/model"
)

func TestSanitizeAndroidEdenTitleIDWrapperAndRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	srcZip := filepath.Join(tmp, "android_export.zip")
	mtime := time.Date(2026, 12, 27, 12, 23, 10, 0, time.UTC)

	// Mirrors verified real Android Eden export structure.
	writeZip(t, srcZip, []zipSpec{
		{name: "01007300020fa000/SlotData_0.dat", data: []byte("slot0-data"), method: zip.Deflate, mtime: mtime},
		{name: "01007300020fa000/GameData.dat", data: []byte("main-game-data-binary"), method: zip.Deflate, mtime: mtime},
		{name: "01007300020fa000/SlotData_1.dat", data: []byte("slot1-data"), method: zip.Deflate, mtime: mtime},
	})

	canonicalZip := filepath.Join(tmp, "canonical.zip")
	res, err := SanitizeZipFile(srcZip, canonicalZip, SanitizeOptions{})
	if err != nil {
		t.Fatalf("SanitizeZipFile failed: %v", err)
	}
	if res.DetectedTitleID != "01007300020FA000" {
		t.Fatalf("expected detected TitleID 01007300020FA000, got %q", res.DetectedTitleID)
	}
	if res.WrapperType != WrapperTitleID {
		t.Fatalf("expected wrapper %q, got %q", WrapperTitleID, res.WrapperType)
	}
	if res.FileCount != 3 {
		t.Fatalf("expected 3 files, got %d", res.FileCount)
	}

	// Verify canonical zip uses zip.Store and stripped paths.
	zr, err := zip.OpenReader(canonicalZip)
	if err != nil {
		t.Fatal(err)
	}
	for _, zf := range zr.File {
		if zf.Method != zip.Store {
			t.Errorf("expected zip.Store for %s, got method %d", zf.Name, zf.Method)
		}
		if zf.Name[0] == '0' {
			t.Errorf("expected TitleID prefix stripped, got %s", zf.Name)
		}
	}
	zr.Close()

	// Stream download as eden_android format and verify TitleID prefix is restored
	// AND uses zip.Deflate (required for Android java.util.zip.ZipInputStream compatibility!).
	var androidBuf bytes.Buffer
	if err := StreamDownloadZip(canonicalZip, model.FormatEdenAndroid, "01007300020FA000", &androidBuf); err != nil {
		t.Fatalf("StreamDownloadZip failed: %v", err)
	}
	rawAndroid := androidBuf.Bytes()
	if len(rawAndroid) < 10 {
		t.Fatalf("android zip too short")
	}
	// Verify Local File Header method == Deflate (8) so Android ZipInputStream never rejects EXT descriptor.
	localFlags := uint16(rawAndroid[6]) | uint16(rawAndroid[7])<<8
	localMethod := uint16(rawAndroid[8]) | uint16(rawAndroid[9])<<8
	if localMethod == zip.Store && (localFlags&0x0008) != 0 {
		t.Fatalf("Android ZipInputStream incompatible header: STORED with EXT descriptor (flags=0x%04x)", localFlags)
	}
	if localMethod != zip.Deflate {
		t.Fatalf("expected zip.Deflate (8) for eden_android download, got %d", localMethod)
	}
	reDownloaded := filepath.Join(tmp, "redownloaded_android.zip")
	if err := os.WriteFile(reDownloaded, rawAndroid, 0o644); err != nil {
		t.Fatal(err)
	}

	// Re-sanitizing the downloaded Android ZIP must produce the exact same TitleID and content_hash.
	res2, err := SanitizeZipFile(reDownloaded, filepath.Join(tmp, "canonical2.zip"), SanitizeOptions{
		ExpectedTitleID: "01007300020FA000",
	})
	if err != nil {
		t.Fatalf("re-sanitize failed: %v", err)
	}
	if res2.DetectedTitleID != "01007300020FA000" || res2.ContentHash != res.ContentHash {
		t.Fatalf("round-trip mismatch: got tid=%s hash=%s, want hash=%s", res2.DetectedTitleID, res2.ContentHash, res.ContentHash)
	}

	// FormatFlat stream must ALSO use Deflate (not bit-3 Store) so Android ZipInputStream reads full bytes.
	var flatBuf bytes.Buffer
	if err := StreamDownloadZip(canonicalZip, model.FormatFlat, "01007300020FA000", &flatBuf); err != nil {
		t.Fatalf("StreamDownloadZip flat failed: %v", err)
	}
	flatReader, err := zip.NewReader(bytes.NewReader(flatBuf.Bytes()), int64(flatBuf.Len()))
	if err != nil {
		t.Fatalf("invalid flat zip output: %v", err)
	}
	for _, f := range flatReader.File {
		if f.Method != zip.Deflate {
			t.Fatalf("expected Deflate method for flat entry %q (Android ZipInputStream safety), got %d", f.Name, f.Method)
		}
	}
}

func TestSanitizeNANDPathWrapper(t *testing.T) {
	tmp := t.TempDir()
	srcZip := filepath.Join(tmp, "nand_export.zip")
	writeZip(t, srcZip, []zipSpec{
		{name: "nand/user/save/0000000000000000/11223344556677889900AABBCCDDEEFF/0100F2C0115B6000/slot_00/progress.sav", data: []byte("totk-progress")},
		{name: "nand/user/save/0000000000000000/11223344556677889900AABBCCDDEEFF/0100F2C0115B6000/caption.jpg", data: []byte("jpg-bytes")},
	})

	res, err := SanitizeZipFile(srcZip, filepath.Join(tmp, "out.zip"), SanitizeOptions{})
	if err != nil {
		t.Fatalf("SanitizeZipFile NAND failed: %v", err)
	}
	if res.DetectedTitleID != "0100F2C0115B6000" || res.WrapperType != WrapperNANDPath {
		t.Fatalf("unexpected NAND detection: tid=%s wrapper=%s", res.DetectedTitleID, res.WrapperType)
	}
	if res.Files[0].Path != "caption.jpg" || res.Files[1].Path != "slot_00/progress.sav" {
		t.Fatalf("unexpected stripped paths: %+v", res.Files)
	}
}

func TestSanitizeSecurityAndMismatchGuards(t *testing.T) {
	tmp := t.TempDir()

	// 1. Cross-game TitleID mismatch.
	zeldaZip := filepath.Join(tmp, "zelda.zip")
	writeZip(t, zeldaZip, []zipSpec{
		{name: "0100F2C0115B6000/progress.sav", data: []byte("zelda")},
	})
	_, err := SanitizeZipFile(zeldaZip, filepath.Join(tmp, "out1.zip"), SanitizeOptions{
		ExpectedTitleID: "01007300020FA000",
	})
	if !errors.Is(err, ErrTitleIDMismatch) {
		t.Fatalf("expected ErrTitleIDMismatch, got %v", err)
	}

	// 2. Multiple TitleIDs in one archive.
	multiZip := filepath.Join(tmp, "multi.zip")
	writeZip(t, multiZip, []zipSpec{
		{name: "0100F2C0115B6000/progress.sav", data: []byte("zelda")},
		{name: "01007300020FA000/GameData.dat", data: []byte("astral")},
	})
	if _, err := SanitizeZipFile(multiZip, filepath.Join(tmp, "out2.zip"), SanitizeOptions{}); !errors.Is(err, ErrMultipleTitlesInZip) {
		t.Fatalf("expected ErrMultipleTitlesInZip, got %v", err)
	}

	// 3. Zip Slip traversal.
	evilZip := filepath.Join(tmp, "evil.zip")
	writeZip(t, evilZip, []zipSpec{
		{name: "../../evil.exe", data: []byte("boom")},
	})
	if _, err := SanitizeZipFile(evilZip, filepath.Join(tmp, "out3.zip"), SanitizeOptions{}); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal, got %v", err)
	}

	// 4. Size limit guard.
	bigZip := filepath.Join(tmp, "big.zip")
	writeZip(t, bigZip, []zipSpec{
		{name: "save.dat", data: bytes.Repeat([]byte("A"), 2048)},
	})
	if _, err := SanitizeZipFile(bigZip, filepath.Join(tmp, "out4.zip"), SanitizeOptions{MaxTotalBytes: 1024}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}

	// 5. Case-insensitive duplicate path rejection.
	dupZip := filepath.Join(tmp, "dup.zip")
	writeZip(t, dupZip, []zipSpec{
		{name: "Save.dat", data: []byte("a")},
		{name: "save.dat", data: []byte("b")},
	})
	if _, err := SanitizeZipFile(dupZip, filepath.Join(tmp, "out5.zip"), SanitizeOptions{}); !errors.Is(err, ErrDuplicateEntry) {
		t.Fatalf("expected ErrDuplicateEntry, got %v", err)
	}
}

func TestExtractAtomicallyWithBackupAndHashVerification(t *testing.T) {
	tmp := t.TempDir()
	saveDir := filepath.Join(tmp, "user", "01007300020FA000")
	backupDir := filepath.Join(tmp, "local_backups", "01007300020FA000")

	// Seed existing local save (v1).
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(saveDir, "GameData.dat"), []byte("old-local-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(saveDir, "ObsoleteSlot.dat"), []byte("should-be-removed"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pack v2 zip.
	v2Src := filepath.Join(tmp, "v2_src")
	if err := os.MkdirAll(v2Src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Src, "GameData.dat"), []byte("new-cloud-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	v2Zip := filepath.Join(tmp, "v2.zip")
	packed, err := PackDirToCanonicalZip(v2Src, v2Zip, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Bad expectedHash must fail and leave existing v1 untouched!
	if err := ExtractAtomically(v2Zip, saveDir, backupDir, "sha256:000000", 3); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}
	stillOld, _ := os.ReadFile(filepath.Join(saveDir, "GameData.dat"))
	if string(stillOld) != "old-local-v1" {
		t.Fatalf("target dir should be untouched on hash mismatch, got %q", string(stillOld))
	}

	// Valid hash must swap atomically, remove obsolete files, and create local backup of v1.
	if err := ExtractAtomically(v2Zip, saveDir, backupDir, packed.ContentHash, 3); err != nil {
		t.Fatalf("ExtractAtomically failed: %v", err)
	}
	gotHash, _, err := hash.HashDir(saveDir)
	if err != nil || gotHash != packed.ContentHash {
		t.Fatalf("extracted dir hash mismatch: got %s, want %s (err=%v)", gotHash, packed.ContentHash, err)
	}
	if _, err := os.Stat(filepath.Join(saveDir, "ObsoleteSlot.dat")); !os.IsNotExist(err) {
		t.Fatalf("expected obsolete file to be cleanly removed on atomic mirror replace")
	}
	backups, err := os.ReadDir(backupDir)
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 local backup zip, got %d (err=%v)", len(backups), err)
	}
}

type zipSpec struct {
	name   string
	data   []byte
	method uint16
	mtime  time.Time
}

func writeZip(t *testing.T, dst string, specs []zipSpec) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, s := range specs {
		m := s.method
		if m == 0 {
			m = zip.Store
		}
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     s.name,
			Method:   m,
			Modified: s.mtime,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(s.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
