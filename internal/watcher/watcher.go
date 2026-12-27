package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"savehub/internal/config"
	"savehub/internal/eden"
	"savehub/internal/hash"
	"savehub/internal/model"
	"savehub/internal/sse"
	"savehub/internal/vault"
	"savehub/internal/ziputil"
)

// Status describes the PC local Eden watcher's live state for Web UI and Windows Tray.
type Status struct {
	Mode         string    `json:"mode"`          // "vault_only" | "watching" | "paused" | "eden_running"
	Installed    bool      `json:"installed"`
	Paused       bool      `json:"paused"`
	EdenRunning  bool      `json:"eden_running"`
	SaveRoot     string    `json:"save_root,omitempty"`
	UserID       string    `json:"user_id,omitempty"`
	PendingPulls int       `json:"pending_pulls"`
	LastSyncAt   time.Time `json:"last_sync_at,omitempty"`
	Message      string    `json:"message"`
}

type localState struct {
	Games map[string]string `json:"games"` // TitleID -> last_synced_hash
}

// LocalWatcher optionally syncs a Windows PC's local Eden directory with the local Vault.
// If Eden is not installed on PC (or local_sync.mode == "disabled"), it stays gracefully
// in pure Vault-Only Mode with zero errors.
type LocalWatcher struct {
	cfg        config.LocalSyncConfig
	deviceName string
	vault      *vault.Vault
	hub        *sse.Hub
	eden       *eden.Adapter
	statePath  string

	mu            sync.RWMutex
	installed     bool
	saveRoot      string
	paused        bool
	edenRunning   bool
	pendingPull   map[string]bool
	lastHashes    map[string]string
	lastSeenDisk  map[string]string
	dirtySince    map[string]time.Time
	lastSyncAt    time.Time
	onStatusHooks []func(Status)
	triggerPull   chan string
}

// New creates a LocalWatcher for the PC server.
func New(cfg config.LocalSyncConfig, deviceName string, v *vault.Vault, hub *sse.Hub, statePath string) *LocalWatcher {
	w := &LocalWatcher{
		cfg:          cfg,
		deviceName:   deviceName,
		vault:        v,
		hub:          hub,
		eden:         eden.New(eden.Options{NANDRoot: cfg.NANDRoot, UserID: cfg.UserID}),
		statePath:    statePath,
		pendingPull:  make(map[string]bool),
		lastHashes:   make(map[string]string),
		lastSeenDisk: make(map[string]string),
		dirtySince:   make(map[string]time.Time),
		triggerPull:  make(chan string, 32),
	}
	w.loadState()
	w.probeEden()
	return w
}

// OnStatusChange registers a callback invoked whenever watcher state changes (used by Tray).
func (w *LocalWatcher) OnStatusChange(fn func(Status)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.onStatusHooks = append(w.onStatusHooks, fn)
}

// Status returns a snapshot of the PC local sync state.
func (w *LocalWatcher) Status() Status {
	w.mu.RLock()
	defer w.mu.RUnlock()

	if w.cfg.Mode == "disabled" || !w.installed {
		msg := "纯云端存储中心模式（未检测到 PC 本地 Eden）"
		if w.cfg.Mode == "disabled" {
			msg = "纯云端存储中心模式（已关闭本机同步）"
		}
		return Status{
			Mode:      "vault_only",
			Installed: false,
			Message:   msg,
		}
	}

	mode := "watching"
	msg := "监控中"
	if w.paused {
		mode = "paused"
		msg = "已暂停本机同步"
	} else if w.edenRunning {
		mode = "eden_running"
		msg = "Eden 运行中（进程锁已开启，暂停写入）"
	}
	return Status{
		Mode:         mode,
		Installed:    true,
		Paused:       w.paused,
		EdenRunning:  w.edenRunning,
		SaveRoot:     w.saveRoot,
		UserID:       w.eden.ResolvedUserID(),
		PendingPulls: len(w.pendingPull),
		LastSyncAt:   w.lastSyncAt,
		Message:      msg,
	}
}

// SetPaused pauses or resumes local PC Eden syncing (does NOT affect Web/Deck Vault access).
func (w *LocalWatcher) SetPaused(paused bool) {
	w.mu.Lock()
	w.paused = paused
	w.mu.Unlock()
	w.emitStatus()
}

// IsPaused returns whether local PC Eden syncing is paused.
func (w *LocalWatcher) IsPaused() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.paused
}

// NotifyRemoteUpdate alerts the local PC watcher that another device updated titleID.
func (w *LocalWatcher) NotifyRemoteUpdate(platform, titleID, sourceDevice string) {
	if platform != model.PlatformEden || sourceDevice == w.deviceName {
		return
	}
	w.mu.RLock()
	active := w.installed && w.cfg.Mode != "disabled"
	w.mu.RUnlock()
	if !active {
		return
	}
	select {
	case w.triggerPull <- titleID:
	default:
	}
}

// Run executes the optional local sync loop until ctx is canceled.
func (w *LocalWatcher) Run(ctx context.Context) {
	if w.cfg.Mode == "disabled" {
		log.Printf("[pc-watcher] local_sync.mode=disabled; running in pure Vault-Only Mode")
		return
	}
	if !w.installed {
		log.Printf("[pc-watcher] Eden not detected on this PC; running cleanly in pure Vault-Only Mode")
		return
	}

	log.Printf("[pc-watcher] local Eden detected at %s (UserID=%s)", w.saveRoot, w.eden.ResolvedUserID())
	w.reconcileAll()

	procTicker := time.NewTicker(2 * time.Second)
	scanTicker := time.NewTicker(3 * time.Second)
	defer procTicker.Stop()
	defer scanTicker.Stop()

	wasRunning := false
	var exitSettlingAt time.Time

	for {
		select {
		case <-ctx.Done():
			return

		case tid := <-w.triggerPull:
			if w.IsPaused() {
				continue
			}
			running, _ := w.eden.IsRunning()
			if running {
				w.mu.Lock()
				w.pendingPull[tid] = true
				w.mu.Unlock()
				w.emitStatus()
				continue
			}
			w.pullGame(tid)

		case <-procTicker.C:
			running, _ := w.eden.IsRunning()
			w.mu.Lock()
			changed := running != w.edenRunning
			w.edenRunning = running
			w.mu.Unlock()
			if changed {
				w.emitStatus()
			}

			if wasRunning && !running {
				// Eden just exited: wait debounce window before scanning/pushing & flushing pending pulls.
				exitSettlingAt = time.Now().Add(time.Duration(w.cfg.DebounceSec) * time.Second)
				log.Printf("[pc-watcher] Eden exited; scheduling sync in %ds", w.cfg.DebounceSec)
			}
			wasRunning = running

			if !running && !exitSettlingAt.IsZero() && time.Now().After(exitSettlingAt) {
				exitSettlingAt = time.Time{}
				if !w.IsPaused() {
					w.pushChangedGames()
					w.flushPendingPulls()
				}
			}

		case <-scanTicker.C:
			if w.IsPaused() {
				continue
			}
			running, _ := w.eden.IsRunning()
			if running {
				continue
			}
			w.scanAndDebouncePush()
			w.flushPendingPulls()
		}
	}
}

func (w *LocalWatcher) probeEden() {
	if w.cfg.Mode == "disabled" {
		w.installed = false
		return
	}
	saveRoot, err := w.eden.DetectSaveRoot()
	if err != nil {
		w.installed = false
		return
	}
	w.installed = true
	w.saveRoot = saveRoot
}

func (w *LocalWatcher) reconcileAll() {
	if running, _ := w.eden.IsRunning(); running {
		w.mu.Lock()
		w.edenRunning = true
		w.mu.Unlock()
		return
	}
	// Push local changes/new games first (bootstrap mismatches become CONFLICT safely).
	w.pushChangedGames()

	// Then pull any synced Vault games not yet on local PC or ahead of local PC.
	games, err := w.vault.ListGames(false, false)
	if err != nil {
		return
	}
	for _, g := range games {
		if g.Platform != model.PlatformEden || g.Status != model.StatusSynced || g.Revision == 0 {
			continue
		}
		w.pullGame(g.TitleID)
	}
}

func (w *LocalWatcher) scanAndDebouncePush() {
	games, err := w.eden.ListLocalGames()
	if err != nil {
		return
	}
	now := time.Now()
	debounce := time.Duration(w.cfg.DebounceSec) * time.Second

	for _, lg := range games {
		if meta, err := w.vault.GetGame(lg.Platform, lg.TitleID); err == nil && (meta.Ignored || meta.Archived) {
			continue
		}
		h, _, err := hash.HashDir(lg.DirPath)
		if err != nil {
			continue
		}
		w.mu.Lock()
		lastSynced := w.lastHashes[lg.TitleID]
		prevDisk := w.lastSeenDisk[lg.TitleID]
		if h == lastSynced {
			delete(w.dirtySince, lg.TitleID)
			w.lastSeenDisk[lg.TitleID] = h
			w.mu.Unlock()
			continue
		}
		if h != prevDisk {
			w.lastSeenDisk[lg.TitleID] = h
			w.dirtySince[lg.TitleID] = now
			w.mu.Unlock()
			continue
		}
		since, ok := w.dirtySince[lg.TitleID]
		if !ok {
			w.dirtySince[lg.TitleID] = now
			w.mu.Unlock()
			continue
		}
		w.mu.Unlock()

		if now.Sub(since) >= debounce {
			w.pushSingleGame(lg.TitleID, lg.DirPath, lastSynced)
		}
	}
}

func (w *LocalWatcher) pushChangedGames() {
	games, err := w.eden.ListLocalGames()
	if err != nil {
		return
	}
	for _, lg := range games {
		if meta, err := w.vault.GetGame(lg.Platform, lg.TitleID); err == nil && (meta.Ignored || meta.Archived) {
			continue
		}
		h, _, err := hash.HashDir(lg.DirPath)
		if err != nil {
			continue
		}
		w.mu.RLock()
		lastSynced := w.lastHashes[lg.TitleID]
		w.mu.RUnlock()
		if h == lastSynced {
			continue
		}
		w.pushSingleGame(lg.TitleID, lg.DirPath, lastSynced)
	}
}

func (w *LocalWatcher) pushSingleGame(titleID, dirPath, baseHash string) {
	tmpZip := filepath.Join(os.TempDir(), "savehub-pc-push-"+titleID+".zip")
	defer os.Remove(tmpZip)

	if _, err := ziputil.PackDirToCanonicalZip(dirPath, tmpZip, 0); err != nil {
		if !errors.Is(err, ziputil.ErrEmptyArchive) {
			log.Printf("[pc-watcher] pack %s failed: %v", titleID, err)
		}
		return
	}

	res, err := w.vault.UploadFromZip(tmpZip, model.UploadOptions{
		Platform:     model.PlatformEden,
		TitleID:      titleID,
		SourceDevice: w.deviceName,
		BaseHash:     baseHash,
	})
	if err != nil {
		log.Printf("[pc-watcher] upload %s failed: %v", titleID, err)
		return
	}

	switch res.Outcome {
	case model.OutcomeCreated, model.OutcomeFastForward, model.OutcomeNoop:
		w.mu.Lock()
		w.lastHashes[titleID] = res.Game.ContentHash
		w.lastSeenDisk[titleID] = res.Game.ContentHash
		delete(w.dirtySince, titleID)
		w.lastSyncAt = time.Now().UTC()
		w.saveStateLocked()
		w.mu.Unlock()
		if res.Outcome != model.OutcomeNoop {
			log.Printf("[pc-watcher] pushed %s (%s) rev%d", titleID, res.Game.EffectiveName(), res.Game.Revision)
			w.hub.Broadcast("game_updated", res.Game)
		}
	case model.OutcomeConflict:
		w.mu.Lock()
		delete(w.dirtySince, titleID)
		w.mu.Unlock()
		log.Printf("[pc-watcher] conflict detected for %s; awaiting user resolution in Web UI", titleID)
		w.hub.Broadcast("conflict_detected", map[string]any{
			"game":     res.Game,
			"conflict": res.Conflict,
		})
	}
}

func (w *LocalWatcher) flushPendingPulls() {
	w.mu.Lock()
	if len(w.pendingPull) == 0 {
		w.mu.Unlock()
		return
	}
	ids := make([]string, 0, len(w.pendingPull))
	for id := range w.pendingPull {
		ids = append(ids, id)
	}
	w.pendingPull = make(map[string]bool)
	w.mu.Unlock()

	for _, id := range ids {
		w.pullGame(id)
	}
	w.emitStatus()
}

func (w *LocalWatcher) pullGame(titleID string) {
	if running, _ := w.eden.IsRunning(); running {
		w.mu.Lock()
		w.pendingPull[titleID] = true
		w.mu.Unlock()
		return
	}

	meta, err := w.vault.GetGame(model.PlatformEden, titleID)
	if err != nil || meta.Ignored || meta.Archived || meta.Status != model.StatusSynced || meta.Revision == 0 {
		return
	}

	targetDir, err := w.eden.GameDir(titleID)
	if err != nil {
		return
	}

	// Check local state first: NEVER overwrite uncommitted local progress!
	localHash, _, localErr := hash.HashDir(targetDir)
	w.mu.RLock()
	lastSynced := w.lastHashes[titleID]
	w.mu.RUnlock()

	if localErr == nil {
		if localHash == meta.ContentHash {
			w.mu.Lock()
			w.lastHashes[titleID] = meta.ContentHash
			w.lastSeenDisk[titleID] = meta.ContentHash
			w.saveStateLocked()
			w.mu.Unlock()
			return
		}
		if localHash != lastSynced {
			// Local has unsynced edits! Push to Vault so it records a CONFLICT safely.
			w.pushSingleGame(titleID, targetDir, lastSynced)
			return
		}
	}

	tmpZip := filepath.Join(os.TempDir(), "savehub-pc-pull-"+titleID+".zip")
	defer os.Remove(tmpZip)
	f, err := os.Create(tmpZip)
	if err != nil {
		return
	}
	if _, err := w.vault.Download(model.PlatformEden, titleID, model.FormatFlat, f); err != nil {
		_ = f.Close()
		return
	}
	_ = f.Close()

	backupDir := filepath.Join(w.cfg.BackupDir, titleID)
	if err := ziputil.ExtractAtomically(tmpZip, targetDir, backupDir, meta.ContentHash, w.cfg.MaxBackups); err != nil {
		log.Printf("[pc-watcher] pull extract %s failed: %v", titleID, err)
		return
	}

	w.mu.Lock()
	w.lastHashes[titleID] = meta.ContentHash
	w.lastSeenDisk[titleID] = meta.ContentHash
	w.lastSyncAt = time.Now().UTC()
	w.saveStateLocked()
	w.mu.Unlock()
	log.Printf("[pc-watcher] pulled %s (%s) rev%d to local PC Eden", titleID, meta.EffectiveName(), meta.Revision)
}

func (w *LocalWatcher) emitStatus() {
	st := w.Status()
	w.hub.Broadcast("pc_status", st)
	w.mu.RLock()
	hooks := append([]func(Status){}, w.onStatusHooks...)
	w.mu.RUnlock()
	for _, fn := range hooks {
		fn(st)
	}
}

func (w *LocalWatcher) loadState() {
	if w.statePath == "" {
		return
	}
	raw, err := os.ReadFile(w.statePath)
	if err != nil {
		return
	}
	var st localState
	if err := json.Unmarshal(raw, &st); err == nil && st.Games != nil {
		w.lastHashes = st.Games
	}
}

func (w *LocalWatcher) saveStateLocked() {
	if w.statePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(w.statePath), 0o755)
	raw, err := json.MarshalIndent(localState{Games: w.lastHashes}, "", "  ")
	if err != nil {
		return
	}
	tmp := w.statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err == nil {
		_ = os.Rename(tmp, w.statePath)
	}
}
