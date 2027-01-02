package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentSelfUpdateVerifiedAtomicSwap(t *testing.T) {
	tmpDir := t.TempDir()
	targetBin := filepath.Join(tmpDir, "savehub-agent")
	oldBytes := append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte("OLD"), 1024)...)
	if err := os.WriteFile(targetBin, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	newBytes := append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte("NEW"), 2048)...)
	sum := sha256.Sum256(newBytes)
	newSHA := hex.EncodeToString(sum[:])

	serveTampered := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent/meta":
			_ = json.NewEncoder(w).Encode(AgentMeta{
				Available:     true,
				ServerVersion: "0.4.1",
				Arch:          "linux/amd64",
				Size:          int64(len(newBytes)),
				SHA256:        newSHA,
			})
		case "/downloads/savehub-agent":
			if serveTampered {
				_, _ = w.Write(append([]byte{0x7f, 'E', 'L', 'F'}, bytes.Repeat([]byte("BAD"), 2048)...))
				return
			}
			_, _ = w.Write(newBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg := DefaultConfig()
	cfg.ServerURL = ts.URL
	cfg.StateDir = filepath.Join(tmpDir, "state")
	ag := New(cfg)
	ag.selfExePath = targetBin
	ag.selfSHA256, _ = computeFileSHA256(targetBin)

	// 1. Deferred when Eden is running.
	ag.SetProcessChecker(func() (bool, error) { return true, nil })
	if _, _, err := ag.SelfUpdate(context.Background(), ""); !errors.Is(err, ErrEdenRunning) {
		t.Fatalf("expected ErrEdenRunning while Eden active, got %v", err)
	}

	// 2. Rejects tampered payload without modifying targetBin.
	ag.SetProcessChecker(func() (bool, error) { return false, nil })
	serveTampered = true
	if updated, _, err := ag.selfUpdateToPath(context.Background(), targetBin, newSHA, true); err == nil || updated {
		t.Fatalf("expected SHA mismatch error on tampered binary, got updated=%v err=%v", updated, err)
	}
	gotOld, _ := os.ReadFile(targetBin)
	if !bytes.Equal(gotOld, oldBytes) {
		t.Fatalf("target binary was modified despite failed SHA check!")
	}

	// 3. Valid binary downloads, passes ELF + SHA-256 verification, and atomically replaces targetBin.
	serveTampered = false
	updated, meta, err := ag.selfUpdateToPath(context.Background(), targetBin, newSHA, true)
	if err != nil || !updated || meta.ServerVersion != "0.4.1" {
		t.Fatalf("expected successful self-update, got updated=%v meta=%+v err=%v", updated, meta, err)
	}
	gotNew, _ := os.ReadFile(targetBin)
	if !bytes.Equal(gotNew, newBytes) {
		t.Fatalf("target binary contents mismatch after swap")
	}

	// 4. Re-running self-update when already on identical SHA is a clean no-op.
	updated2, _, err := ag.selfUpdateToPath(context.Background(), targetBin, newSHA, true)
	if err != nil || updated2 {
		t.Fatalf("expected noop when already up to date, got updated=%v err=%v", updated2, err)
	}
}
