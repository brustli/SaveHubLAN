package qr

import (
	"strings"
	"testing"
)

func TestQRGenerateSVG(t *testing.T) {
	urls := []string{
		"http://192.168.1.10:8765",
		"http://192.168.100.234:8765/?token=abcdef123456",
		"http://savehub.local:8765",
	}
	for _, u := range urls {
		svg, err := GenerateSVG(u)
		if err != nil {
			t.Fatalf("GenerateSVG(%q) failed: %v", u, err)
		}
		if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") {
			t.Fatalf("invalid SVG wrapper for %q", u)
		}
		if !strings.Contains(svg, `<path fill="#0f172a"`) {
			t.Fatalf("SVG missing module path for %q", u)
		}
	}

	if _, err := GenerateSVG(""); err == nil {
		t.Fatalf("expected error on empty QR text")
	}
}

func TestQRHighVersionPairingPayloadsAndVersionBits(t *testing.T) {
	// Verify ISO/IEC 18004 Annex D version info codewords for V7, V8, V9.
	wantBits := map[int]int{
		7: 0x07C94,
		8: 0x085BC,
		9: 0x09A99,
	}
	for ver, want := range wantBits {
		if got := versionInfoBits(ver); got != want {
			t.Fatalf("versionInfoBits(%d) = 0x%05X, want 0x%05X", ver, got, want)
		}
	}

	// Test real SaveHub pairing URIs spanning V7 (122B), V8 (152B), and V9 (180B).
	cases := []struct {
		name     string
		text     string
		wantSize int
	}{
		{
			name:     "V7_pairing_uri",
			text:     "savehub://pair?lan=http://192.168.0.101:8765&remote=http://100.78.105.103:8765&token=sh-FNAX8-V7QVH-JJGBN-PYNCQ",
			wantSize: 45,
		},
		{
			name:     "V8_long_domain_pairing",
			text:     "savehub://pair?lan=http://192.168.100.200:8765&remote=https://savehub-home.example-nas.ts.net:8765&token=sh-FNAX8-V7QVH-JJGBN-PYNCQ&name=nas",
			wantSize: 49,
		},
		{
			name:     "V9_max_180_bytes",
			text:     strings.Repeat("A", 180),
			wantSize: 53,
		},
	}

	for _, tc := range cases {
		grid, err := Encode(tc.text)
		if err != nil {
			t.Fatalf("%s: Encode failed: %v", tc.name, err)
		}
		if len(grid) != tc.wantSize {
			t.Fatalf("%s: got matrix size %d, want %d", tc.name, len(grid), tc.wantSize)
		}
		// Ensure center alignment pattern on timing row (e.g. (22,6) for V7) was drawn (dark center).
		mid := (6 + (tc.wantSize - 7)) / 2
		if !grid[6][mid] || !grid[mid][6] {
			t.Fatalf("%s: expected alignment centers at (6,%d) and (%d,6) to be dark", tc.name, mid, mid)
		}
		svg, err := GenerateSVG(tc.text)
		if err != nil || !strings.HasPrefix(svg, "<svg ") {
			t.Fatalf("%s: GenerateSVG failed: %v", tc.name, err)
		}
	}

	if _, err := Encode(strings.Repeat("X", 181)); err == nil {
		t.Fatalf("expected error for payload > 180 bytes")
	}
}
