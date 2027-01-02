package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"savehub/internal/eden"
	"savehub/internal/hash"
	"savehub/internal/model"
	"savehub/internal/ziputil"
)

const AgentVersion = "0.4.1"

type persistedState struct {
	Games map[string]string `json:"games"` // TitleID -> last_synced_hash
}

// Agent runs on Steam Deck (SteamOS) to automatically synchronize Eden saves with the PC Vault.
type Agent struct {
	cfg        Config
	client     *Client
	eden       *eden.Adapter
	isRunning  func() (bool, error)
	statePath  string
	backupRoot string
	hostname   string
	selfExePath string
	selfSHA256  string

	syncMu           sync.Mutex // Serializes reconcile/push/pull operations cleanly
	mu               sync.RWMutex
	lastSynced       map[string]string
	lastSeenDisk     map[string]string
	dirtySince       map[string]time.Time
	conflictedHash   map[string]string // Suppresses duplicate conflict upload spam
	pendingPull      map[string]bool
	pendingReconcile bool
	pendingUpdate    bool
	restartForUpdate bool
	restartCancel    context.CancelFunc
	edenRunning      bool
	wakeCh           chan struct{}
}

// New creates a Steam Deck Agent instance.
func New(cfg Config) *Agent {
	adp := eden.New(eden.Options{
		NANDRoot: cfg.NANDRoot,
		UserID:   cfg.UserID,
	})
	hn, _ := os.Hostname()
	exePath, exeSHA := resolveSelfBinary()
	cli := NewClientWithFallback(cfg.ServerURL, cfg.FallbackServerURL, cfg.AuthToken)
	cli.SetDeviceName(cfg.DeviceName)
	a := &Agent{
		cfg:            cfg,
		client:         cli,
		eden:           adp,
		isRunning:      adp.IsRunning,
		statePath:      filepath.Join(cfg.StateDir, "state.json"),
		backupRoot:     filepath.Join(cfg.StateDir, "local_backups"),
		hostname:       hn,
		selfExePath:    exePath,
		selfSHA256:     exeSHA,
		lastSynced:     make(map[string]string),
		lastSeenDisk:   make(map[string]string),
		dirtySince:     make(map[string]time.Time),
		conflictedHash: make(map[string]string),
		pendingPull:    make(map[string]bool),
		wakeCh:         make(chan struct{}, 4),
	}
	a.loadState()
	return a
}

// SetProcessChecker overrides Eden process detection (used in unit/integration tests).
func (a *Agent) SetProcessChecker(fn func() (bool, error)) {
	a.isRunning = fn
}

// StatusReport summarizes local Eden detection & connectivity for `savehub-agent status`.
type StatusReport struct {
	Version           string `json:"version"`
	ServerURL         string `json:"server_url"`
	FallbackServerURL string `json:"fallback_server_url,omitempty"`
	ActiveServerURL   string `json:"active_server_url,omitempty"`
	DeviceName        string `json:"device_name"`
	SaveRoot          string `json:"save_root"`
	UserID            string `json:"user_id"`
	LocalGames        int    `json:"local_games"`
	EdenRunning       bool   `json:"eden_running"`
	ServerOnline      bool   `json:"server_online"`
	BinarySHA256      string `json:"binary_sha256,omitempty"`
	UpdateAvailable   bool   `json:"update_available,omitempty"`
	Error             string `json:"error,omitempty"`
}

// ProbeStatus inspects local Eden paths and server reachability without mutating files.
func (a *Agent) ProbeStatus(ctx context.Context) StatusReport {
	rep := StatusReport{
		Version:           AgentVersion,
		ServerURL:         a.cfg.ServerURL,
		FallbackServerURL: a.cfg.FallbackServerURL,
		DeviceName:        a.cfg.DeviceName,
		BinarySHA256:      a.selfSHA256,
	}
	if sr, err := a.eden.DetectSaveRoot(); err == nil {
		rep.SaveRoot = sr
		rep.UserID = a.eden.ResolvedUserID()
		if games, gErr := a.eden.ListLocalGames(); gErr == nil {
			rep.LocalGames = len(games)
		}
	} else {
		rep.Error = err.Error()
	}
	rep.EdenRunning, _ = a.isRunning()
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if _, err := a.client.ListGames(probeCtx); err == nil {
		rep.ServerOnline = true
		rep.ActiveServerURL = a.client.ActiveURL()
		if meta, mErr := a.client.FetchAgentMeta(probeCtx); mErr == nil && meta.Available && meta.SHA256 != "" && a.selfSHA256 != "" {
			rep.UpdateAvailable = !strings.EqualFold(meta.SHA256, a.selfSHA256)
		}
	}
	return rep
}

// Run starts the full Steam Deck background daemon: IPC listener, wake detector,
// heartbeat loop, SSE pull listener, and Eden process-lock / exit-to-push monitor.
func (a *Agent) Run(ctx context.Context) error {
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	a.mu.Lock()
	a.restartCancel = runCancel
	a.restartForUpdate = false
	a.mu.Unlock()

	log.Printf("=== SaveHub LAN Agent %s starting (server=%s, device=%s) ===",
		AgentVersion, a.cfg.ServerURL, a.cfg.DeviceName)

	if sr, err := a.eden.DetectSaveRoot(); err == nil {
		log.Printf("[agent] detected Eden save root: %s (UserID=%s)", sr, a.eden.ResolvedUserID())
	} else {
		log.Printf("[agent] Eden save root not ready yet (%v); will keep probing automatically", err)
	}

	// Start local UNIX socket IPC for optional SRM `pre-launch` sync wrapper.
	stopIPC := startIPCServer(runCtx, a.cfg.IPCSocket, func(reqCtx context.Context) string {
		return a.HandlePreLaunchSync(reqCtx)
	})
	defer stopIPC()

	// Initial heartbeat + full startup reconcile.
	a.sendHeartbeat(runCtx)
	a.Reconcile(runCtx)

	var wg sync.WaitGroup
	wg.Add(4)

	go func() {
		defer wg.Done()
		a.runWakeDetector(runCtx)
	}()
	go func() {
		defer wg.Done()
		a.runHeartbeatLoop(runCtx)
	}()
	go func() {
		defer wg.Done()
		a.runSSELoop(runCtx)
	}()
	go func() {
		defer wg.Done()
		a.runProcessAndDiskLoop(runCtx)
	}()

	<-runCtx.Done()
	wg.Wait()

	a.mu.RLock()
	restarting := a.restartForUpdate
	a.mu.RUnlock()
	if restarting {
		return ErrRestartForUpdate
	}
	return nil
}

// HandlePreLaunchSync performs a fast bounded pull before launching Eden via optional SRM wrapper.
// If PC is unreachable or Eden is already up to date, returns immediately (near 0ms delay).
func (a *Agent) HandlePreLaunchSync(ctx context.Context) string {
	running, _ := a.isRunning()
	if running {
		return "eden_running"
	}
	// Fast reachability & pull within caller's bounded timeout (e.g. 5s).
	checkCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
	defer cancel()

	remoteGames, err := a.client.ListGames(checkCtx)
	if err != nil {
		return "offline"
	}

	a.syncMu.Lock()
	defer a.syncMu.Unlock()

	pulled := 0
	for _, rg := range remoteGames {
		if rg.Platform != model.PlatformEden || rg.Ignored || rg.Archived || rg.Status != model.StatusSynced || rg.Revision == 0 {
			continue
		}
		if a.pullGameLocked(checkCtx, rg) {
			pulled++
		}
	}
	if pulled > 0 {
		return fmt.Sprintf("synced:%d", pulled)
	}
	return "ok"
}

// Reconcile performs a full safe bidirectional reconciliation:
// 1. Pushes any local new/changed games (never uploading empty dirs, never clobbering cloud).
// 2. Pulls any synced remote games that are newer than local (never overwriting unsynced local edits).
func (a *Agent) Reconcile(ctx context.Context) {
	running, _ := a.isRunning()
	if running {
		a.mu.Lock()
		a.pendingReconcile = true
		a.mu.Unlock()
		return
	}

	a.syncMu.Lock()
	defer a.syncMu.Unlock()

	remoteGames, err := a.client.ListGames(ctx)
	if err != nil {
		log.Printf("[agent] reconcile skipped (server unreachable): %v", err)
		return
	}
	remoteByID := make(map[string]model.GameMeta, len(remoteGames))
	for _, g := range remoteGames {
		if g.Platform == model.PlatformEden {
			remoteByID[g.TitleID] = g
		}
	}

	// Step 1: Push local new or modified saves.
	a.pushChangedLocked(ctx, remoteByID)

	// Re-fetch or use updated remoteByID to pull any remote games ahead of local.
	for _, rg := range remoteByID {
		if rg.Ignored || rg.Archived || rg.Status != model.StatusSynced || rg.Revision == 0 {
			continue
		}
		a.pullGameLocked(ctx, rg)
	}
}

func (a *Agent) runWakeDetector(ctx context.Context) {
	// Detects Steam Deck Sleep/Resume by comparing WALL CLOCK (stripping Go's monotonic
	// clock via .Round(0), because CLOCK_MONOTONIC freezes during Linux S2idle/S3 suspend!).
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	lastWall := time.Now().Round(0)

	for {
		select {
		case <-ctx.Done():
			return
		case nowRaw := <-ticker.C:
			nowWall := nowRaw.Round(0)
			delta := nowWall.Sub(lastWall)
			if delta > 5*time.Second {
				log.Printf("[agent] sleep/resume detected (wall delta=%v); triggering fast reconnect & sync", delta.Round(time.Second))
				select {
				case a.wakeCh <- struct{}{}:
				default:
				}
				go func() {
					// SteamOS Wi-Fi typically re-associates within 1-5s after wake; probe twice.
					for _, wait := range []time.Duration{1500 * time.Millisecond, 4 * time.Second} {
						select {
						case <-ctx.Done():
							return
						case <-time.After(wait):
						}
						a.sendHeartbeat(ctx)
						a.Reconcile(ctx)
					}
				}()
			}
			lastWall = nowWall
		}
	}
}

func (a *Agent) runHeartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(a.cfg.HeartbeatSec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.sendHeartbeat(ctx)
		}
	}
}

func (a *Agent) sendHeartbeat(ctx context.Context) {
	hbCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	running, _ := a.isRunning()
	saveRoot, _ := a.eden.DetectSaveRoot()
	a.mu.RLock()
	syncedCount := len(a.lastSynced)
	binSHA := a.selfSHA256
	a.mu.RUnlock()

	err := a.client.SendHeartbeat(hbCtx, HeartbeatPayload{
		DeviceName:   a.cfg.DeviceName,
		Hostname:     a.hostname,
		Version:      AgentVersion,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		ActiveURL:    a.client.ActiveURL(),
		BinarySHA256: binSHA,
		EdenRunning:  running,
		SaveRoot:     saveRoot,
		SyncedGames:  syncedCount,
	})
	if err != nil {
		// Quiet on offline Steam Deck travel; debug logged only occasionally.
		return
	}
}

func (a *Agent) runSSELoop(ctx context.Context) {
	backoff := 500 * time.Millisecond
	const maxBackoff = 3 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}

		sseCtx, cancelSSE := context.WithCancel(ctx)
		// Abort stale SSE TCP socket immediately on Steam Deck wake so reconnect happens in <1s!
		doneWake := make(chan struct{})
		go func() {
			select {
			case <-a.wakeCh:
				cancelSSE()
			case <-doneWake:
			case <-ctx.Done():
				cancelSSE()
			}
		}()

		err := a.client.StreamSSE(sseCtx, func(msg SSEMessage) {
			backoff = 500 * time.Millisecond
			a.handleSSEEvent(ctx, msg)
		})
		close(doneWake)
		cancelSSE()

		if ctx.Err() != nil {
			return
		}
		if err != nil {
			// Bounded fast reconnect (0.5s -> 1s -> 2s -> 3s max) for instant wake recovery.
			select {
			case <-ctx.Done():
				return
			case <-a.wakeCh:
				backoff = 500 * time.Millisecond
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (a *Agent) handleSSEEvent(ctx context.Context, msg SSEMessage) {
	switch msg.Event {
	case "connected":
		log.Printf("[agent] SSE connected to %s; running reconciliation", a.client.ActiveURL())
		go a.sendHeartbeat(ctx)
		go a.Reconcile(ctx)

	case "game_updated", "conflict_resolved":
		var envelope struct {
			Data model.GameMeta `json:"data"`
		}
		if err := json.Unmarshal([]byte(msg.Data), &envelope); err != nil {
			return
		}
		g := envelope.Data
		if g.Platform != model.PlatformEden || g.TitleID == "" {
			return
		}
		if g.SourceDevice == a.cfg.DeviceName && msg.Event == "game_updated" {
			return
		}
		// Clear conflict dedup cache when user resolves conflict in Web UI.
		if msg.Event == "conflict_resolved" {
			a.mu.Lock()
			delete(a.conflictedHash, g.TitleID)
			a.mu.Unlock()
		}

		running, _ := a.isRunning()
		if running {
			a.mu.Lock()
			a.pendingPull[g.TitleID] = true
			a.mu.Unlock()
			log.Printf("[agent] queued pending pull for %s (Eden currently running)", g.TitleID)
			return
		}
		go func() {
			a.syncMu.Lock()
			defer a.syncMu.Unlock()
			a.pullGameLocked(ctx, g)
		}()

	case "agent_update_requested":
		var envelope struct {
			Data struct {
				ServerVersion string `json:"server_version"`
				SHA256        string `json:"sha256"`
			} `json:"data"`
		}
		_ = json.Unmarshal([]byte(msg.Data), &envelope)
		log.Printf("[agent] received remote self-update request (target=%s)", envelope.Data.ServerVersion)
		go a.performRemoteUpdate(ctx, envelope.Data.SHA256)
	}
}

func (a *Agent) runProcessAndDiskLoop(ctx context.Context) {
	procTicker := time.NewTicker(2 * time.Second)
	scanTicker := time.NewTicker(3 * time.Second)
	periodicTicker := time.NewTicker(60 * time.Second)
	defer procTicker.Stop()
	defer scanTicker.Stop()
	defer periodicTicker.Stop()

	wasRunning := false
	var exitSyncAt time.Time

	for {
		select {
		case <-ctx.Done():
			return

		case <-procTicker.C:
			running, _ := a.isRunning()
			a.mu.Lock()
			changed := running != a.edenRunning
			a.edenRunning = running
			a.mu.Unlock()
			if changed {
				go a.sendHeartbeat(ctx)
			}

			if wasRunning && !running {
				exitSyncAt = time.Now().Add(time.Duration(a.cfg.DebounceSec) * time.Second)
				log.Printf("[agent] Eden exited; scheduling automatic push & pending pulls in %ds", a.cfg.DebounceSec)
			}
			wasRunning = running

			if !running && !exitSyncAt.IsZero() && time.Now().After(exitSyncAt) {
				exitSyncAt = time.Time{}
				a.Reconcile(ctx)
				a.flushPendingPulls(ctx)
				a.mu.RLock()
				needUpd := a.pendingUpdate
				a.mu.RUnlock()
				if needUpd {
					go a.performRemoteUpdate(ctx, "")
				}
			}

		case <-scanTicker.C:
			running, _ := a.isRunning()
			if running {
				continue
			}
			a.scanIdleChanges(ctx)
			a.flushPendingPulls(ctx)

		case <-periodicTicker.C:
			running, _ := a.isRunning()
			if running {
				continue
			}
			// Safety net: periodic idle reconcile catches any missed SSE event or post-restart gap.
			a.Reconcile(ctx)
		}
	}
}

func (a *Agent) scanIdleChanges(ctx context.Context) {
	games, err := a.eden.ListLocalGames()
	if err != nil || len(games) == 0 {
		return
	}
	now := time.Now()
	debounce := time.Duration(a.cfg.DebounceSec) * time.Second
	var readyIDs []string

	for _, lg := range games {
		h, _, err := hash.HashDir(lg.DirPath)
		if err != nil {
			continue
		}
		a.mu.Lock()
		lastSynced := a.lastSynced[lg.TitleID]
		prevDisk := a.lastSeenDisk[lg.TitleID]
		confHash := a.conflictedHash[lg.TitleID]
		if h == lastSynced || h == confHash {
			delete(a.dirtySince, lg.TitleID)
			a.lastSeenDisk[lg.TitleID] = h
			a.mu.Unlock()
			continue
		}
		if h != prevDisk {
			a.lastSeenDisk[lg.TitleID] = h
			a.dirtySince[lg.TitleID] = now
			a.mu.Unlock()
			continue
		}
		since, ok := a.dirtySince[lg.TitleID]
		if !ok {
			a.dirtySince[lg.TitleID] = now
			a.mu.Unlock()
			continue
		}
		a.mu.Unlock()

		if now.Sub(since) >= debounce {
			readyIDs = append(readyIDs, lg.TitleID)
		}
	}

	if len(readyIDs) > 0 {
		a.Reconcile(ctx)
	}
}

func (a *Agent) flushPendingPulls(ctx context.Context) {
	a.mu.Lock()
	if len(a.pendingPull) == 0 && !a.pendingReconcile {
		a.mu.Unlock()
		return
	}
	a.pendingPull = make(map[string]bool)
	a.pendingReconcile = false
	a.mu.Unlock()
	a.Reconcile(ctx)
}

func (a *Agent) pushChangedLocked(ctx context.Context, remoteByID map[string]model.GameMeta) {
	localGames, err := a.eden.ListLocalGames()
	if err != nil {
		return
	}
	for _, lg := range localGames {
		if rg, ok := remoteByID[lg.TitleID]; ok && (rg.Ignored || rg.Archived) {
			continue
		}
		localHash, _, err := hash.HashDir(lg.DirPath)
		if err != nil {
			// Empty/junk-only dir -> NEVER upload or wipe cloud!
			continue
		}
		a.mu.RLock()
		lastSynced := a.lastSynced[lg.TitleID]
		confHash := a.conflictedHash[lg.TitleID]
		a.mu.RUnlock()

		if localHash == lastSynced || localHash == confHash {
			continue
		}
		a.pushSingleLocked(ctx, lg.TitleID, lg.DirPath, localHash, lastSynced, remoteByID)
	}
}

func (a *Agent) pushSingleLocked(ctx context.Context, titleID, dirPath, localHash, baseHash string, remoteByID map[string]model.GameMeta) {
	// Re-check Eden process right before packing.
	if running, _ := a.isRunning(); running {
		return
	}
	tmpZip := filepath.Join(os.TempDir(), fmt.Sprintf("savehub-deck-push-%s.zip", titleID))
	defer os.Remove(tmpZip)

	if _, err := ziputil.PackDirToCanonicalZip(dirPath, tmpZip, 0); err != nil {
		if !errors.Is(err, ziputil.ErrEmptyArchive) {
			log.Printf("[agent] pack %s failed: %v", titleID, err)
		}
		return
	}

	res, code, err := a.client.UploadGame(ctx, model.PlatformEden, titleID, tmpZip, a.cfg.DeviceName, baseHash)
	if err != nil {
		log.Printf("[agent] upload %s failed: %v", titleID, err)
		return
	}

	if code == http.StatusConflict || res.Outcome == model.OutcomeConflict {
		a.mu.Lock()
		a.conflictedHash[titleID] = localHash
		delete(a.dirtySince, titleID)
		a.mu.Unlock()
		if remoteByID != nil && res.Game.TitleID != "" {
			remoteByID[titleID] = res.Game
		}
		log.Printf("[agent] CONFLICT detected for %s (%s); isolated on PC server for Web UI resolution",
			titleID, res.Game.EffectiveName())
		return
	}

	a.mu.Lock()
	a.lastSynced[titleID] = res.Game.ContentHash
	a.lastSeenDisk[titleID] = res.Game.ContentHash
	delete(a.dirtySince, titleID)
	delete(a.conflictedHash, titleID)
	a.saveStateLocked()
	a.mu.Unlock()

	if remoteByID != nil && res.Game.TitleID != "" {
		remoteByID[titleID] = res.Game
	}
	if res.Outcome != model.OutcomeNoop {
		log.Printf("[agent] pushed %s (%s) -> rev%d", titleID, res.Game.EffectiveName(), res.Game.Revision)
	}
}

func (a *Agent) pullGameLocked(ctx context.Context, rg model.GameMeta) bool {
	if rg.Ignored || rg.Archived || rg.Status != model.StatusSynced || rg.Revision == 0 || rg.ContentHash == "" {
		return false
	}
	if running, _ := a.isRunning(); running {
		a.mu.Lock()
		a.pendingPull[rg.TitleID] = true
		a.mu.Unlock()
		return false
	}

	targetDir, err := a.eden.GameDir(rg.TitleID)
	if err != nil {
		return false
	}

	a.mu.RLock()
	lastSynced := a.lastSynced[rg.TitleID]
	a.mu.RUnlock()

	// Inspect local directory BEFORE pulling so uncommitted local progress is NEVER overwritten!
	localHash, _, localErr := hash.HashDir(targetDir)
	if localErr == nil {
		if localHash == rg.ContentHash {
			if lastSynced != rg.ContentHash {
				a.mu.Lock()
				a.lastSynced[rg.TitleID] = rg.ContentHash
				a.lastSeenDisk[rg.TitleID] = rg.ContentHash
				a.saveStateLocked()
				a.mu.Unlock()
			}
			return false
		}
		if localHash != lastSynced {
			// Local has uncommitted changes (or first-time bootstrap mismatch) -> push so Vault records CONFLICT!
			log.Printf("[agent] local uncommitted save detected for %s before pull; pushing to Vault for conflict isolation", rg.TitleID)
			a.pushSingleLocked(ctx, rg.TitleID, targetDir, localHash, lastSynced, nil)
			return false
		}
	}

	tmpZip := filepath.Join(os.TempDir(), fmt.Sprintf("savehub-deck-pull-%s.zip", rg.TitleID))
	defer os.Remove(tmpZip)

	dlHash, dlRev, err := a.client.DownloadGameFlat(ctx, rg.Platform, rg.TitleID, tmpZip)
	if err != nil {
		log.Printf("[agent] download %s failed: %v", rg.TitleID, err)
		return false
	}
	expectedHash := dlHash
	if expectedHash == "" {
		expectedHash = rg.ContentHash
	}

	// Re-check process lock immediately before atomic directory swap!
	if running, _ := a.isRunning(); running {
		a.mu.Lock()
		a.pendingPull[rg.TitleID] = true
		a.mu.Unlock()
		return false
	}

	backupDir := filepath.Join(a.backupRoot, rg.TitleID)
	if err := ziputil.ExtractAtomically(tmpZip, targetDir, backupDir, expectedHash, a.cfg.MaxLocalBackups); err != nil {
		log.Printf("[agent] atomic extract %s failed: %v", rg.TitleID, err)
		return false
	}

	a.mu.Lock()
	a.lastSynced[rg.TitleID] = expectedHash
	a.lastSeenDisk[rg.TitleID] = expectedHash
	delete(a.dirtySince, rg.TitleID)
	delete(a.conflictedHash, rg.TitleID)
	a.saveStateLocked()
	a.mu.Unlock()

	log.Printf("[agent] pulled %s (%s) rev%d -> %s", rg.TitleID, rg.EffectiveName(), dlRev, targetDir)
	return true
}

func (a *Agent) loadState() {
	raw, err := os.ReadFile(a.statePath)
	if err != nil {
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err == nil && st.Games != nil {
		a.lastSynced = st.Games
	}
}

func (a *Agent) saveStateLocked() {
	if a.statePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(a.statePath), 0o755)
	raw, err := json.MarshalIndent(persistedState{Games: a.lastSynced}, "", "  ")
	if err != nil {
		return
	}
	tmp := a.statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err == nil {
		_ = os.Rename(tmp, a.statePath)
	}
}
