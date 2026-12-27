package hash

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHashDirAndZipDeterministicAcrossOrderCompressionAndJunk(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "GameData.dat"), []byte("hello-astral-chain-main"), time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	mustWriteFile(t, filepath.Join(dir, "sub", "SlotData_0.dat"), []byte("slot-zero-bytes"), time.Date(2026, 12, 27, 12, 5, 0, 0, time.UTC))
	// Junk files and empty directories must be ignored.
	mustWriteFile(t, filepath.Join(dir, ".DS_Store"), []byte("mac-junk"), time.Now())
	mustWriteFile(t, filepath.Join(dir, "Thumbs.db"), []byte("win-junk"), time.Now())
	if err := os.MkdirAll(filepath.Join(dir, "empty_sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	dirHash, dirStats, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir failed: %v", err)
	}
	if dirStats.FileCount != 2 {
		t.Fatalf("expected 2 valid files, got %d", dirStats.FileCount)
	}

	// Build a ZIP with reversed entry order, Deflate compression, different mtimes, and __MACOSX junk.
	zipPath := filepath.Join(t.TempDir(), "reversed.zip")
	createTestZip(t, zipPath, []testZipEntry{
		{name: "__MACOSX/._GameData.dat", data: []byte("junk"), method: zip.Deflate, mtime: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "sub/SlotData_0.dat", data: []byte("slot-zero-bytes"), method: zip.Deflate, mtime: time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC)},
		{name: "GameData.dat", data: []byte("hello-astral-chain-main"), method: zip.Store, mtime: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)},
	})

	zipHash, zipStats, err := HashZip(zipPath)
	if err != nil {
		t.Fatalf("HashZip failed: %v", err)
	}
	if zipStats.FileCount != 2 {
		t.Fatalf("expected 2 valid files in zip, got %d", zipStats.FileCount)
	}
	if dirHash != zipHash {
		t.Fatalf("expected identical content_hash across dir and zip:\n dir=%s\n zip=%s", dirHash, zipHash)
	}

	// Mutating one byte must change the hash.
	mustWriteFile(t, filepath.Join(dir, "GameData.dat"), []byte("hello-astral-chain-maiN"), time.Now())
	mutatedHash, _, err := HashDir(dir)
	if err != nil {
		t.Fatalf("HashDir mutated failed: %v", err)
	}
	if mutatedHash == dirHash {
		t.Fatalf("expected hash to change after 1-byte mutation")
	}
}

func TestHashDirEmptyOrJunkOnlyRejected(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, ".DS_Store"), []byte("junk"), time.Now())
	if _, _, err := HashDir(dir); !errors.Is(err, ErrEmptySave) {
		t.Fatalf("expected ErrEmptySave for junk-only dir, got %v", err)
	}
}

func TestNormalizeRelPathRejectsTraversal(t *testing.T) {
	bad := []string{
		"../secret.dat",
		"foo/../../bar",
		"/etc/passwd",
		`\Windows\System32\cmd.exe`,
		`C:\save\main.dat`,
		"bad\x00name.dat",
		"",
		".",
	}
	for _, p := range bad {
		if _, err := NormalizeRelPath(p); err == nil {
			t.Errorf("expected NormalizeRelPath(%q) to fail", p)
		}
	}

	got, err := NormalizeRelPath(`sub\nested/Slot_0.dat`)
	if err != nil || got != "sub/nested/Slot_0.dat" {
		t.Fatalf("unexpected normalize result: %q, err=%v", got, err)
	}
}

type testZipEntry struct {
	name   string
	data   []byte
	method uint16
	mtime  time.Time
}

func createTestZip(t *testing.T, dst string, entries []testZipEntry) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     e.name,
			Method:   e.method,
			Modified: e.mtime,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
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

func mustWriteFile(t *testing.T, p string, data []byte, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(p, mtime, mtime)
	}
}
