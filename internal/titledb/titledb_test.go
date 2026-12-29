package titledb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTitleDBBootstrapLookupSearchAndMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titledb.json")
	store, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected titledb.json to be bootstrapped on disk: %v", err)
	}
	if store.Count() < 20000 {
		t.Fatalf("expected comprehensive bundled titledb entries >= 20000, got %d", store.Count())
	}

	// Lookup Astral Chain case-insensitively.
	info, ok := store.Lookup("01007300020fa000")
	if !ok {
		t.Fatalf("expected 01007300020FA000 in bundled titledb")
	}
	if info.ChineseName != "异界锁链" || info.EnglishName != "ASTRAL CHAIN" {
		t.Fatalf("unexpected Astral Chain entry: %+v", info)
	}

	// Search by Chinese, English, and TitleID prefix.
	cnHits := store.Search("塞尔达", 10)
	if len(cnHits) < 2 {
		t.Fatalf("expected multiple Zelda matches, got %d", len(cnHits))
	}
	enHits := store.Search("astral", 10)
	if len(enHits) == 0 || enHits[0].TitleID != "01007300020FA000" {
		t.Fatalf("expected Astral Chain first for 'astral', got %+v", enHits)
	}

	// Merge Blawar feed JSON format (base game TitleID ending in 000).
	cnFeed := []byte(`{"1":{"id":"0100AABBCCDDE000","name":"测试新游戏"}}`)
	enFeed := []byte(`{"1":{"id":"0100AABBCCDDE000","name":"Test New Game"}}`)
	updated, err := store.MergeBlawarFeeds(cnFeed, enFeed)
	if err != nil {
		t.Fatalf("MergeBlawarFeeds failed: %v", err)
	}
	if updated != 2 {
		t.Fatalf("expected 2 field updates, got %d", updated)
	}
	if err := store.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	got, ok := reloaded.Lookup("0100AABBCCDDE000")
	if !ok || got.ChineseName != "测试新游戏" || got.EnglishName != "Test New Game" {
		t.Fatalf("unexpected reloaded merged entry: %+v (ok=%v)", got, ok)
	}
}
