package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrRestartForUpdate signals main() to exit 0 cleanly so systemd (Restart=always) boots the new binary.
	ErrRestartForUpdate = errors.New("agent binary replaced; restarting")
	// ErrEdenRunning indicates self-update is deferred until Eden exits.
	ErrEdenRunning = errors.New("eden is currently running; deferring agent self-update")
)

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func resolveSelfBinary() (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	sha, _ := computeFileSHA256(exe)
	return exe, sha
}

// SelfUpdate checks GET /api/agent/meta, downloads the new binary if SHA-256 differs,
// verifies integrity (SHA-256 + ELF header on Linux), and atomically swaps the current executable.
func (a *Agent) SelfUpdate(ctx context.Context, expectedSHA string) (bool, AgentMeta, error) {
	if running, _ := a.isRunning(); running {
		return false, AgentMeta{}, ErrEdenRunning
	}
	targetPath := a.selfExePath
	if targetPath == "" {
		targetPath, _ = resolveSelfBinary()
	}
	if targetPath == "" {
		return false, AgentMeta{}, errors.New("unable to resolve current executable path")
	}
	return a.selfUpdateToPath(ctx, targetPath, expectedSHA, runtime.GOOS == "linux")
}

// selfUpdateToPath performs the verified atomic binary swap onto targetPath (used in tests and production).
func (a *Agent) selfUpdateToPath(ctx context.Context, targetPath, expectedSHA string, requireELF bool) (bool, AgentMeta, error) {
	meta, err := a.client.FetchAgentMeta(ctx)
	if err != nil {
		return false, AgentMeta{}, fmt.Errorf("fetch agent meta: %w", err)
	}
	if !meta.Available || meta.SHA256 == "" {
		return false, meta, errors.New("server does not host a Linux savehub-agent binary")
	}
	if expectedSHA != "" && !strings.EqualFold(strings.TrimSpace(expectedSHA), meta.SHA256) {
		log.Printf("[agent] update notice SHA (%s) differs from latest server SHA (%s); using latest server binary",
			expectedSHA[:minInt(12, len(expectedSHA))], meta.SHA256[:minInt(12, len(meta.SHA256))])
	}

	curSHA := a.selfSHA256
	if curSHA == "" {
		curSHA, _ = computeFileSHA256(targetPath)
	}
	if curSHA != "" && strings.EqualFold(curSHA, meta.SHA256) {
		return false, meta, nil
	}

	tmpPath := targetPath + ".new.tmp"
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)

	if err := a.client.DownloadAgentBinary(ctx, tmpPath); err != nil {
		return false, meta, fmt.Errorf("download agent binary: %w", err)
	}

	st, err := os.Stat(tmpPath)
	if err != nil {
		return false, meta, err
	}
	if st.Size() < 1024 {
		return false, meta, fmt.Errorf("downloaded binary too small (%d bytes)", st.Size())
	}

	if requireELF {
		f, err := os.Open(tmpPath)
		if err != nil {
			return false, meta, err
		}
		var magic [4]byte
		_, rErr := io.ReadFull(f, magic[:])
		_ = f.Close()
		if rErr != nil || !bytes.Equal(magic[:], []byte{0x7f, 'E', 'L', 'F'}) {
			return false, meta, errors.New("downloaded binary is not a valid Linux ELF executable")
		}
	}

	gotSHA, err := computeFileSHA256(tmpPath)
	if err != nil {
		return false, meta, err
	}
	if !strings.EqualFold(gotSHA, meta.SHA256) {
		return false, meta, fmt.Errorf("SHA-256 mismatch: expected=%s got=%s", meta.SHA256, gotSHA)
	}

	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return false, meta, fmt.Errorf("chmod new binary: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return false, meta, fmt.Errorf("atomic replace %s: %w", targetPath, err)
	}

	a.mu.Lock()
	a.selfSHA256 = gotSHA
	a.mu.Unlock()
	return true, meta, nil
}

func (a *Agent) performRemoteUpdate(ctx context.Context, expectedSHA string) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()

	if running, _ := a.isRunning(); running {
		a.mu.Lock()
		a.pendingUpdate = true
		a.mu.Unlock()
		log.Printf("[agent] Eden is running; deferred remote self-update until game exits")
		return
	}

	updCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	updated, meta, err := a.SelfUpdate(updCtx, expectedSHA)
	if err != nil {
		if errors.Is(err, ErrEdenRunning) {
			a.mu.Lock()
			a.pendingUpdate = true
			a.mu.Unlock()
			return
		}
		log.Printf("[agent] remote self-update failed: %v", err)
		return
	}
	a.mu.Lock()
	a.pendingUpdate = false
	a.mu.Unlock()

	if !updated {
		log.Printf("[agent] already running latest binary (sha256=%s)", meta.SHA256[:minInt(12, len(meta.SHA256))])
		return
	}

	log.Printf("[agent] self-update succeeded (-> %s, sha256=%s); restarting via systemd...",
		meta.ServerVersion, meta.SHA256[:minInt(12, len(meta.SHA256))])
	a.mu.Lock()
	a.restartForUpdate = true
	cancelRun := a.restartCancel
	a.mu.Unlock()
	if cancelRun != nil {
		cancelRun()
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
