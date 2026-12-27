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
