package vault

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"savehub/internal/adapter"
	"savehub/internal/hash"
	"savehub/internal/model"
	"savehub/internal/titledb"
	"savehub/internal/ziputil"
)

const (
	DefaultMaxHistory    = 10
	RegistrySchemaVer    = 1
	latestZipFilename    = "latest.zip"
	metaFilename         = "meta.json"
	registryFilename     = "registry.json"
	titledbFilename      = "titledb.json"
	historyDirName       = "history"
	conflictsDirName     = "conflicts"
)

var (
	ErrGameNotFound       = errors.New("game not found in vault")
	ErrGameAlreadyExists  = errors.New("game already exists in vault")
	ErrTitleIDNotDetected = errors.New("could not auto-detect 16-hex TitleID from zip archive")
	ErrHistoryNotFound    = errors.New("history snapshot not found")
	ErrConflictNotFound   = errors.New("conflict snapshot not found")
	ErrInvalidAction      = errors.New("invalid conflict resolution action")
	ErrNoLatestSave       = errors.New("game has no saved archive yet")

	unsafeFileCharsRe = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)
	safeDeviceCharsRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
)

// Config controls Vault directory and limits.
type Config struct {
	RootDir       string
	MaxHistory    int
	MaxUploadSize int64
}

// Vault manages all persisted saves, rolling snapshots, conflict isolation, and registry state.
type Vault struct {
	mu            sync.RWMutex
	rootDir       string
	maxHistory    int
	maxUploadSize int64
	titles        *titledb.Store
	registry      model.Registry
	now           func() time.Time
}

// Open initializes or loads a Vault at cfg.RootDir.
func Open(cfg Config) (*Vault, error) {
	if strings.TrimSpace(cfg.RootDir) == "" {
		return nil, errors.New("vault root directory is required")
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = DefaultMaxHistory
	}
	if cfg.MaxUploadSize <= 0 {
		cfg.MaxUploadSize = ziputil.DefaultMaxTotalBytes
	}

	if err := os.MkdirAll(cfg.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create vault root: %w", err)
	}

	tdb, err := titledb.Load(filepath.Join(cfg.RootDir, titledbFilename))
	if err != nil {
		return nil, fmt.Errorf("load titledb: %w", err)
	}

	v := &Vault{
		rootDir:       cfg.RootDir,
		maxHistory:    cfg.MaxHistory,
		maxUploadSize: cfg.MaxUploadSize,
		titles:        tdb,
		registry: model.Registry{
			Version: RegistrySchemaVer,
			Games:   make(map[string]model.RegistryEntry),
		},
		now: func() time.Time { return time.Now().UTC() },
	}

	if err := v.loadOrRebuildRegistry(); err != nil {
		return nil, err
	}
	// Backfill any existing Vault games whose DisplayName was previously just a hex TitleID.
	_, _ = v.RefreshDisplayNames()
	return v, nil
}

// RootDir returns the Vault root path.
func (v *Vault) RootDir() string {
	return v.rootDir
}

// TitleDB exposes the Vault's offline TitleDB store.
func (v *Vault) TitleDB() *titledb.Store {
	return v.titles
}

// ListGames returns games sorted by UpdatedAt descending.
func (v *Vault) ListGames(includeIgnored, includeArchived bool) ([]model.GameMeta, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	out := make([]model.GameMeta, 0, len(v.registry.Games))
	for _, entry := range v.registry.Games {
		meta, err := v.readGameMetaLocked(entry.Platform, entry.TitleID)
		if err != nil {
			continue
		}
		if !includeIgnored && meta.Ignored {
			continue
		}
		if !includeArchived && meta.Archived {
			continue
		}
		out = append(out, meta)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].TitleID < out[j].TitleID
	})
	return out, nil
}

// GetGame returns metadata for a single game.
func (v *Vault) GetGame(platform, titleID string) (model.GameMeta, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.readGameMetaLocked(p, tid)
}

// CreateGame registers a game manually (optionally with an initial uploaded ZIP file).
func (v *Vault) CreateGame(platform, titleID, customAlias, sourceDevice, initialZipPath string) (model.UploadResult, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.UploadResult{}, err
	}
	if initialZipPath != "" {
		return v.UploadFromZip(initialZipPath, model.UploadOptions{
			Platform:     p,
			TitleID:      tid,
			SourceDevice: sourceDevice,
			CustomAlias:  customAlias,
		})
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if _, err := v.readGameMetaLocked(p, tid); err == nil {
		return model.UploadResult{}, fmt.Errorf("%w: %s/%s", ErrGameAlreadyExists, p, tid)
	}

	displayName, englishName := v.resolveTitleNames(tid)
	meta := model.GameMeta{
		Platform:     p,
		TitleID:      tid,
		DisplayName:  displayName,
		EnglishName:  englishName,
		CustomAlias:  strings.TrimSpace(customAlias),
		Revision:     0,
		UpdatedAt:    v.now(),
		SourceDevice: sanitizeDevice(sourceDevice),
		Status:       model.StatusSynced,
	}
	if err := v.ensureGameDirsLocked(p, tid); err != nil {
		return model.UploadResult{}, err
	}
	if err := v.saveGameMetaLocked(meta); err != nil {
		return model.UploadResult{}, err
	}
	return model.UploadResult{
		Outcome: model.OutcomeCreated,
		Game:    meta,
	}, nil
}

// UploadAuto detects the 16-hex TitleID from an Android Eden (or NAND-wrapped) ZIP
// and creates or updates the game automatically.
func (v *Vault) UploadAuto(srcZipPath string, opts model.UploadOptions) (model.UploadResult, error) {
	if opts.Platform == "" {
		opts.Platform = model.PlatformEden
	}
	opts.TitleID = ""
	return v.UploadFromZip(srcZipPath, opts)
}

// UploadFromZip sanitizes srcZipPath and commits it into the Vault under fast-forward,
// idempotent noop, or conflict-isolation semantics.
func (v *Vault) UploadFromZip(srcZipPath string, opts model.UploadOptions) (model.UploadResult, error) {
	platform := opts.Platform
	if platform == "" {
		platform = model.PlatformEden
	}
	p, err := adapter.NormalizePlatform(platform)
	if err != nil {
		return model.UploadResult{}, err
	}

	expectedTID := ""
	if strings.TrimSpace(opts.TitleID) != "" {
		expectedTID, err = adapter.NormalizeTitleID(opts.TitleID)
		if err != nil {
			return model.UploadResult{}, err
		}
	}

	// Sanitize and hash outside the Vault write lock to keep lock hold times minimal.
	tmpCanonical := filepath.Join(v.rootDir, ".upload-"+randomHex(8)+".zip")
	defer os.Remove(tmpCanonical)

	sanitized, err := ziputil.SanitizeZipFile(srcZipPath, tmpCanonical, ziputil.SanitizeOptions{
		MaxTotalBytes:   v.maxUploadSize,
		ExpectedTitleID: expectedTID,
	})
	if err != nil {
		return model.UploadResult{}, err
	}

	targetTID := expectedTID
	if targetTID == "" {
		if sanitized.DetectedTitleID == "" {
			return model.UploadResult{}, ErrTitleIDNotDetected
		}
		targetTID = sanitized.DetectedTitleID
	}

	sourceDev := sanitizeDevice(opts.SourceDevice)
	baseHash := strings.TrimSpace(opts.BaseHash)

	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.ensureGameDirsLocked(p, targetTID); err != nil {
		return model.UploadResult{}, err
	}

	now := v.now()
	existing, existErr := v.readGameMetaLocked(p, targetTID)
	gameExists := existErr == nil
	if existErr != nil && !errors.Is(existErr, ErrGameNotFound) {
		return model.UploadResult{}, existErr
	}

	// Case 1: New game or placeholder game with revision 0 (no prior save zip).
	if !gameExists || existing.Revision == 0 || existing.ContentHash == "" {
		displayName, englishName := v.resolveTitleNames(targetTID)
		customAlias := strings.TrimSpace(opts.CustomAlias)
		if gameExists && customAlias == "" {
			customAlias = existing.CustomAlias
		}
		if err := moveFileAtomic(tmpCanonical, v.latestZipPath(p, targetTID)); err != nil {
			return model.UploadResult{}, err
		}
		meta := model.GameMeta{
			Platform:        p,
			TitleID:         targetTID,
			DisplayName:     displayName,
			EnglishName:     englishName,
			CustomAlias:     customAlias,
			Revision:        1,
			ContentHash:     sanitized.ContentHash,
			FileCount:       sanitized.FileCount,
			TotalBytes:      sanitized.TotalBytes,
			NewestFileMtime: sanitized.NewestMtime,
			Files:           sanitized.Files,
			UpdatedAt:       now,
			SourceDevice:    sourceDev,
			Status:          model.StatusSynced,
			ConflictCount:   0,
		}
		if err := v.saveGameMetaLocked(meta); err != nil {
			return model.UploadResult{}, err
		}
		return model.UploadResult{
			Outcome:         model.OutcomeCreated,
			DetectedTitleID: sanitized.DetectedTitleID,
			WrapperType:     sanitized.WrapperType,
			Game:            meta,
		}, nil
	}

	// Case 2: Identical content already stored -> idempotent no-op.
	if sanitized.ContentHash == existing.ContentHash {
		return model.UploadResult{
			Outcome:         model.OutcomeNoop,
			DetectedTitleID: sanitized.DetectedTitleID,
			WrapperType:     sanitized.WrapperType,
			Game:            existing,
		}, nil
	}

	// Case 3: Fast-forward (base_hash matches current Vault content_hash) OR explicit force overwrite.
	if baseHash == existing.ContentHash || opts.Force {
		note := "replaced_by_upload"
		if opts.Force && baseHash != existing.ContentHash {
			note = "force_overwrite"
		}
		if err := v.archiveLatestToHistoryLocked(existing, note); err != nil {
			return model.UploadResult{}, err
		}
		if err := moveFileAtomic(tmpCanonical, v.latestZipPath(p, targetTID)); err != nil {
			return model.UploadResult{}, err
		}
		existing.Revision++
		existing.ContentHash = sanitized.ContentHash
		existing.FileCount = sanitized.FileCount
		existing.TotalBytes = sanitized.TotalBytes
		existing.NewestFileMtime = sanitized.NewestMtime
		existing.Files = sanitized.Files
		existing.UpdatedAt = now
		existing.SourceDevice = sourceDev
		// If archived previously and user uploads a fresh save, reactivate automatically.
		existing.Archived = false
		if existing.ConflictCount == 0 {
			existing.Status = model.StatusSynced
		}
		if err := v.saveGameMetaLocked(existing); err != nil {
			return model.UploadResult{}, err
		}
		return model.UploadResult{
			Outcome:         model.OutcomeFastForward,
			DetectedTitleID: sanitized.DetectedTitleID,
			WrapperType:     sanitized.WrapperType,
			Game:            existing,
		}, nil
	}

	// Case 4: Conflict! (Dual offline edits OR first-time bootstrap mismatch with empty base_hash).
	// Deduplicate if an identical conflict content_hash is already isolated.
	conflicts, _ := v.listConflictsLocked(p, targetTID)
	for _, c := range conflicts {
		if c.ContentHash == sanitized.ContentHash {
			c.UploadedAt = now
			c.SourceDevice = sourceDev
			if err := writeJSONAtomic(v.conflictMetaPath(p, targetTID, c.ID), c); err != nil {
				return model.UploadResult{}, err
			}
			existing.Status = model.StatusConflict
			existing.ConflictCount = len(conflicts)
			_ = v.saveGameMetaLocked(existing)
			cCopy := c
			return model.UploadResult{
				Outcome:         model.OutcomeConflict,
				DetectedTitleID: sanitized.DetectedTitleID,
				WrapperType:     sanitized.WrapperType,
				Game:            existing,
				Conflict:        &cCopy,
			}, nil
		}
	}

	conflictID := fmt.Sprintf("%s_%s_%s", now.Format("20060102_150405"), sourceDev, randomHex(2))
	conflictZipName := conflictID + ".zip"
	if err := moveFileAtomic(tmpCanonical, filepath.Join(v.conflictsDir(p, targetTID), conflictZipName)); err != nil {
		return model.UploadResult{}, err
	}

	cMeta := model.ConflictMeta{
		ID:              conflictID,
		SourceDevice:    sourceDev,
		UploadedAt:      now,
		BaseHash:        baseHash,
		ContentHash:     sanitized.ContentHash,
		FileCount:       sanitized.FileCount,
		TotalBytes:      sanitized.TotalBytes,
		NewestFileMtime: sanitized.NewestMtime,
		Files:           sanitized.Files,
		ZipFilename:     conflictZipName,
	}
	if err := writeJSONAtomic(v.conflictMetaPath(p, targetTID, conflictID), cMeta); err != nil {
		return model.UploadResult{}, err
	}

	existing.Status = model.StatusConflict
	existing.ConflictCount = len(conflicts) + 1
	if err := v.saveGameMetaLocked(existing); err != nil {
		return model.UploadResult{}, err
	}

	return model.UploadResult{
		Outcome:         model.OutcomeConflict,
		DetectedTitleID: sanitized.DetectedTitleID,
		WrapperType:     sanitized.WrapperType,
		Game:            existing,
		Conflict:        &cMeta,
	}, nil
}

// Download writes the game's latest save archive into w in the requested format ("eden_android" or "flat").
func (v *Vault) Download(platform, titleID, format string, w io.Writer) (model.GameMeta, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, err
	}
	v.mu.RLock()
	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		v.mu.RUnlock()
		return model.GameMeta{}, err
	}
	latestPath := v.latestZipPath(p, tid)
	if _, statErr := os.Stat(latestPath); statErr != nil {
		v.mu.RUnlock()
		return model.GameMeta{}, ErrNoLatestSave
	}
	// Stream while holding RLock so concurrent uploads cannot replace latest.zip mid-read.
	err = ziputil.StreamDownloadZip(latestPath, format, tid, w)
	v.mu.RUnlock()
	if err != nil {
		return model.GameMeta{}, err
	}
	return meta, nil
}

// GetHistory returns rolling history snapshots and active conflicts for a game.
func (v *Vault) GetHistory(platform, titleID string) (model.HistoryResponse, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.HistoryResponse{}, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		return model.HistoryResponse{}, err
	}
	history, err := v.listHistoryLocked(p, tid)
	if err != nil {
		return model.HistoryResponse{}, err
	}
	conflicts, err := v.listConflictsLocked(p, tid)
	if err != nil {
		return model.HistoryResponse{}, err
	}
	return model.HistoryResponse{
		Game:      meta,
		History:   history,
		Conflicts: conflicts,
	}, nil
}

// GetHistoryItem validates and returns metadata for a single history snapshot ZIP.
func (v *Vault) GetHistoryItem(platform, titleID, historyFilename string) (model.GameMeta, model.HistoryItem, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, model.HistoryItem{}, err
	}
	if historyFilename == "" || filepath.Base(historyFilename) != historyFilename || !strings.HasSuffix(strings.ToLower(historyFilename), ".zip") {
		return model.GameMeta{}, model.HistoryItem{}, ErrHistoryNotFound
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		return model.GameMeta{}, model.HistoryItem{}, err
	}
	histZipPath := filepath.Join(v.historyDir(p, tid), historyFilename)
	if _, err := os.Stat(histZipPath); err != nil {
		return model.GameMeta{}, model.HistoryItem{}, ErrHistoryNotFound
	}
	items, err := v.listHistoryLocked(p, tid)
	if err == nil {
		for _, it := range items {
			if it.Filename == historyFilename {
				return meta, it, nil
			}
		}
	}
	return meta, model.HistoryItem{Filename: historyFilename}, nil
}

// DownloadHistory writes a single history snapshot ZIP into w in the requested format ("eden_android" or "flat").
func (v *Vault) DownloadHistory(platform, titleID, historyFilename, format string, w io.Writer) (model.GameMeta, model.HistoryItem, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, model.HistoryItem{}, err
	}
	if historyFilename == "" || filepath.Base(historyFilename) != historyFilename || !strings.HasSuffix(strings.ToLower(historyFilename), ".zip") {
		return model.GameMeta{}, model.HistoryItem{}, ErrHistoryNotFound
	}
	v.mu.RLock()
	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		v.mu.RUnlock()
		return model.GameMeta{}, model.HistoryItem{}, err
	}
	histZipPath := filepath.Join(v.historyDir(p, tid), historyFilename)
	if _, statErr := os.Stat(histZipPath); statErr != nil {
		v.mu.RUnlock()
		return model.GameMeta{}, model.HistoryItem{}, ErrHistoryNotFound
	}
	var matched model.HistoryItem
	matched.Filename = historyFilename
	if items, listErr := v.listHistoryLocked(p, tid); listErr == nil {
		for _, it := range items {
			if it.Filename == historyFilename {
				matched = it
				break
			}
		}
	}
	// Stream while holding RLock so concurrent pruning cannot remove the snapshot mid-read.
	err = ziputil.StreamDownloadZip(histZipPath, format, tid, w)
	v.mu.RUnlock()
	if err != nil {
		return model.GameMeta{}, model.HistoryItem{}, err
	}
	return meta, matched, nil
}

// Rollback promotes a history snapshot back to latest.zip, first backing up the current latest.zip.
func (v *Vault) Rollback(platform, titleID, historyFilename, actorDevice string) (model.GameMeta, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, err
	}
	if filepath.Base(historyFilename) != historyFilename || !strings.HasSuffix(strings.ToLower(historyFilename), ".zip") {
		return model.GameMeta{}, ErrHistoryNotFound
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		return model.GameMeta{}, err
	}

	histZipPath := filepath.Join(v.historyDir(p, tid), historyFilename)
	if _, err := os.Stat(histZipPath); err != nil {
		return model.GameMeta{}, ErrHistoryNotFound
	}

	digest, stats, err := hash.HashZip(histZipPath)
	if err != nil {
		return model.GameMeta{}, fmt.Errorf("verify history snapshot: %w", err)
	}

	// Stage the target snapshot BEFORE archiving latest.zip so history pruning
	// cannot delete the snapshot currently being restored when rolling back to the oldest entry.
	stagedPath := v.latestZipPath(p, tid) + ".rollback." + randomHex(4)
	if err := copyFileAtomic(histZipPath, stagedPath); err != nil {
		return model.GameMeta{}, err
	}
	defer os.Remove(stagedPath)

	if meta.Revision > 0 && meta.ContentHash != "" {
		if err := v.archiveLatestToHistoryLocked(meta, "pre_rollback"); err != nil {
			return model.GameMeta{}, err
		}
	}

	if err := moveFileAtomic(stagedPath, v.latestZipPath(p, tid)); err != nil {
		return model.GameMeta{}, err
	}

	meta.Revision++
	meta.ContentHash = digest
	meta.FileCount = stats.FileCount
	meta.TotalBytes = stats.TotalBytes
	meta.NewestFileMtime = stats.NewestMtime
	meta.Files = stats.Files
	meta.UpdatedAt = v.now()
	meta.SourceDevice = sanitizeDevice(actorDevice)
	if meta.ConflictCount == 0 {
		meta.Status = model.StatusSynced
	}

	if err := v.saveGameMetaLocked(meta); err != nil {
		return model.GameMeta{}, err
	}
	return meta, nil
}

// ResolveConflict resolves a conflict by keeping cloud or adopting the conflict snapshot.
// The discarded version is ALWAYS preserved in history/ before clearing the conflict.
func (v *Vault) ResolveConflict(platform, titleID, conflictID, action string) (model.GameMeta, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, err
	}
	if action != model.ResolveKeepCloud && action != model.ResolveUseConflict {
		return model.GameMeta{}, fmt.Errorf("%w: %q", ErrInvalidAction, action)
	}
	if filepath.Base(conflictID) != conflictID || conflictID == "" {
		return model.GameMeta{}, ErrConflictNotFound
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		return model.GameMeta{}, err
	}

	cMetaPath := v.conflictMetaPath(p, tid, conflictID)
	var cMeta model.ConflictMeta
	if err := readJSON(cMetaPath, &cMeta); err != nil {
		return model.GameMeta{}, ErrConflictNotFound
	}
	cZipPath := filepath.Join(v.conflictsDir(p, tid), cMeta.ZipFilename)
	if _, err := os.Stat(cZipPath); err != nil {
		return model.GameMeta{}, ErrConflictNotFound
	}

	if action == model.ResolveKeepCloud {
		// Archive discarded conflict version into history/ so nothing is ever lost.
		if err := v.archiveArbitraryToHistoryLocked(p, tid, cZipPath, model.HistoryItem{
			Revision:        meta.Revision,
			SourceDevice:    cMeta.SourceDevice,
			CreatedAt:       cMeta.UploadedAt,
			ContentHash:     cMeta.ContentHash,
			FileCount:       cMeta.FileCount,
			TotalBytes:      cMeta.TotalBytes,
			NewestFileMtime: cMeta.NewestFileMtime,
			Note:            "conflict_discarded",
			Files:           cMeta.Files,
		}); err != nil {
			return model.GameMeta{}, err
		}
	} else {
		// Adopt conflict version: archive current cloud latest into history/, promote conflict zip.
		if err := v.archiveLatestToHistoryLocked(meta, "replaced_by_conflict"); err != nil {
			return model.GameMeta{}, err
		}
		if err := copyFileAtomic(cZipPath, v.latestZipPath(p, tid)); err != nil {
			return model.GameMeta{}, err
		}
		meta.Revision++
		meta.ContentHash = cMeta.ContentHash
		meta.FileCount = cMeta.FileCount
		meta.TotalBytes = cMeta.TotalBytes
		meta.NewestFileMtime = cMeta.NewestFileMtime
		meta.Files = cMeta.Files
		meta.UpdatedAt = v.now()
		meta.SourceDevice = cMeta.SourceDevice
	}

	_ = os.Remove(cZipPath)
	_ = os.Remove(cMetaPath)

	remaining, _ := v.listConflictsLocked(p, tid)
	meta.ConflictCount = len(remaining)
	if len(remaining) == 0 {
		meta.Status = model.StatusSynced
	} else {
		meta.Status = model.StatusConflict
	}

	if err := v.saveGameMetaLocked(meta); err != nil {
		return model.GameMeta{}, err
	}
	return meta, nil
}

// PatchGame updates user-controlled metadata (custom_alias, ignored, archived).
func (v *Vault) PatchGame(platform, titleID string, opts model.PatchGameOptions) (model.GameMeta, error) {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return model.GameMeta{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	meta, err := v.readGameMetaLocked(p, tid)
	if err != nil {
		return model.GameMeta{}, err
	}
	if opts.CustomAlias != nil {
		meta.CustomAlias = strings.TrimSpace(*opts.CustomAlias)
	}
	if opts.Ignored != nil {
		meta.Ignored = *opts.Ignored
	}
	if opts.Archived != nil {
		meta.Archived = *opts.Archived
	}
	if err := v.saveGameMetaLocked(meta); err != nil {
		return model.GameMeta{}, err
	}
	return meta, nil
}

// DeleteGame permanently removes a game directory and its registry entry.
// Intended ONLY for explicit user-confirmed deletion from Web UI.
func (v *Vault) DeleteGame(platform, titleID string) error {
	p, tid, err := normalizeIDs(platform, titleID)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	if _, err := v.readGameMetaLocked(p, tid); err != nil {
		return err
	}
	if err := os.RemoveAll(v.gameDir(p, tid)); err != nil {
		return err
	}
	delete(v.registry.Games, p+"/"+tid)
	v.registry.UpdatedAt = v.now()
	return v.saveRegistryLocked()
}

// ExportAll streams a single zip.Store backup bundle containing every non-archived game's
// latest save plus a root manifest.json.
func (v *Vault) ExportAll(w io.Writer) (int, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	games := make([]model.GameMeta, 0, len(v.registry.Games))
	for _, entry := range v.registry.Games {
		meta, err := v.readGameMetaLocked(entry.Platform, entry.TitleID)
		if err != nil || meta.Archived || meta.Revision == 0 {
			continue
		}
		games = append(games, meta)
	}
	sort.Slice(games, func(i, j int) bool {
		return games[i].Key() < games[j].Key()
	})

	zw := zip.NewWriter(w)

	manifest := struct {
		ExportedAt time.Time        `json:"exported_at"`
		GameCount  int              `json:"game_count"`
		Games      []model.GameMeta `json:"games"`
	}{
		ExportedAt: v.now(),
		GameCount:  len(games),
		Games:      games,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		return 0, err
	}
	mw, err := zw.CreateHeader(&zip.FileHeader{
		Name:     "manifest.json",
		Method:   zip.Store,
		Modified: v.now(),
	})
	if err != nil {
		_ = zw.Close()
		return 0, err
	}
	if _, err := mw.Write(manifestBytes); err != nil {
		_ = zw.Close()
		return 0, err
	}

	exported := 0
	for _, g := range games {
		latestPath := v.latestZipPath(g.Platform, g.TitleID)
		zr, err := zip.OpenReader(latestPath)
		if err != nil {
			continue
		}
		folderPrefix := fmt.Sprintf("%s/%s/", g.Platform, g.TitleID)
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() || hash.ShouldIgnorePath(zf.Name) {
				continue
			}
			norm, normErr := hash.NormalizeRelPath(zf.Name)
			if normErr != nil {
				continue
			}
			ew, err := zw.CreateHeader(&zip.FileHeader{
				Name:     folderPrefix + norm,
				Method:   zip.Store,
				Modified: zf.Modified,
			})
			if err != nil {
				_ = zr.Close()
				_ = zw.Close()
				return exported, err
			}
			rc, err := zf.Open()
			if err != nil {
				_ = zr.Close()
				_ = zw.Close()
				return exported, err
			}
			_, copyErr := io.Copy(ew, rc)
			_ = rc.Close()
			if copyErr != nil {
				_ = zr.Close()
				_ = zw.Close()
				return exported, copyErr
			}
		}
		_ = zr.Close()
		exported++
	}

	if err := zw.Close(); err != nil {
		return exported, err
	}
	return exported, nil
}

// RefreshDisplayNames backfills missing DisplayName/EnglishName on existing games after a TitleDB update.
func (v *Vault) RefreshDisplayNames() (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	updated := 0
	for _, entry := range v.registry.Games {
		meta, err := v.readGameMetaLocked(entry.Platform, entry.TitleID)
		if err != nil {
			continue
		}
		cn, en := v.resolveTitleNames(meta.TitleID)
		changed := false
		if cn != "" && meta.DisplayName != cn {
			meta.DisplayName = cn
			changed = true
		}
		if en != "" && meta.EnglishName != en {
			meta.EnglishName = en
			changed = true
		}
		if changed {
			if err := v.saveGameMetaLocked(meta); err != nil {
				return updated, err
			}
			updated++
		}
	}
	return updated, nil
}

// SafeDownloadFilename formats a top-sorted, self-describing cross-platform download filename:
// "00_云端最新_异界锁链_rev4_1227-2115_Deck_01007300020FA000.zip".
func SafeDownloadFilename(meta model.GameMeta) string {
	name := strings.TrimSpace(meta.EffectiveName())
	name = unsafeFileCharsRe.ReplaceAllString(name, "_")
	name = strings.Trim(name, " ._")

	ts := meta.UpdatedAt.Local()
	if ts.IsZero() {
		ts = time.Now()
	}
	timeTag := ts.Format("0102-1504")
	devTag := shortDeviceTag(meta.SourceDevice)

	if name == "" || strings.EqualFold(name, meta.TitleID) {
		return fmt.Sprintf("00_云端最新_rev%d_%s_%s_%s.zip", meta.Revision, timeTag, devTag, meta.TitleID)
	}
	return fmt.Sprintf("00_云端最新_%s_rev%d_%s_%s_%s.zip", name, meta.Revision, timeTag, devTag, meta.TitleID)
}

// SafeHistoryDownloadFilename formats a clear download filename for a historical snapshot.
func SafeHistoryDownloadFilename(meta model.GameMeta, item model.HistoryItem) string {
	name := strings.TrimSpace(meta.EffectiveName())
	name = unsafeFileCharsRe.ReplaceAllString(name, "_")
	name = strings.Trim(name, " ._")

	ts := item.CreatedAt.Local()
	if ts.IsZero() {
		ts = time.Now()
	}
	timeTag := ts.Format("0102-1504")
	devTag := shortDeviceTag(item.SourceDevice)

	if name == "" || strings.EqualFold(name, meta.TitleID) {
		return fmt.Sprintf("历史快照_rev%d_%s_%s_%s.zip", item.Revision, timeTag, devTag, meta.TitleID)
	}
	return fmt.Sprintf("历史快照_%s_rev%d_%s_%s_%s.zip", name, item.Revision, timeTag, devTag, meta.TitleID)
}

func shortDeviceTag(dev string) string {
	d := strings.ToLower(strings.TrimSpace(dev))
	switch {
	case strings.Contains(d, "deck") || strings.Contains(d, "steamos"):
		return "Deck"
	case strings.Contains(d, "android") || strings.Contains(d, "phone"):
		return "Android"
	case d == "pc" || strings.Contains(d, "win"):
		return "PC"
	case d == "" || d == "unknown":
		return "Cloud"
	default:
		return sanitizeDevice(dev)
	}
}

// --- Internal helpers ---

func (v *Vault) gameDir(platform, titleID string) string {
	return filepath.Join(v.rootDir, platform, titleID)
}

func (v *Vault) metaPath(platform, titleID string) string {
	return filepath.Join(v.gameDir(platform, titleID), metaFilename)
}

func (v *Vault) latestZipPath(platform, titleID string) string {
	return filepath.Join(v.gameDir(platform, titleID), latestZipFilename)
}

func (v *Vault) historyDir(platform, titleID string) string {
	return filepath.Join(v.gameDir(platform, titleID), historyDirName)
}

func (v *Vault) conflictsDir(platform, titleID string) string {
	return filepath.Join(v.gameDir(platform, titleID), conflictsDirName)
}

func (v *Vault) conflictMetaPath(platform, titleID, conflictID string) string {
	return filepath.Join(v.conflictsDir(platform, titleID), conflictID+".json")
}

func (v *Vault) ensureGameDirsLocked(platform, titleID string) error {
	for _, dir := range []string{
		v.gameDir(platform, titleID),
		v.historyDir(platform, titleID),
		v.conflictsDir(platform, titleID),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (v *Vault) resolveTitleNames(titleID string) (string, string) {
	if info, ok := v.titles.Lookup(titleID); ok {
		if info.ChineseName != "" {
			return info.ChineseName, info.EnglishName
		}
		return info.EnglishName, info.EnglishName
	}
	return titleID, ""
}

func (v *Vault) readGameMetaLocked(platform, titleID string) (model.GameMeta, error) {
	var meta model.GameMeta
	err := readJSON(v.metaPath(platform, titleID), &meta)
	if err != nil {
		if os.IsNotExist(err) {
			return model.GameMeta{}, ErrGameNotFound
		}
		return model.GameMeta{}, err
	}
	return meta, nil
}

func (v *Vault) saveGameMetaLocked(meta model.GameMeta) error {
	if err := writeJSONAtomic(v.metaPath(meta.Platform, meta.TitleID), meta); err != nil {
		return err
	}
	v.registry.Games[meta.Key()] = model.RegistryEntry{
		Platform:     meta.Platform,
		TitleID:      meta.TitleID,
		DisplayName:  meta.DisplayName,
		CustomAlias:  meta.CustomAlias,
		Revision:     meta.Revision,
		ContentHash:  meta.ContentHash,
		UpdatedAt:    meta.UpdatedAt,
		SourceDevice: meta.SourceDevice,
		Status:       meta.Status,
		Ignored:      meta.Ignored,
		Archived:     meta.Archived,
	}
	v.registry.UpdatedAt = v.now()
	return v.saveRegistryLocked()
}

func (v *Vault) saveRegistryLocked() error {
	return writeJSONAtomic(filepath.Join(v.rootDir, registryFilename), v.registry)
}

func (v *Vault) loadOrRebuildRegistry() error {
	regPath := filepath.Join(v.rootDir, registryFilename)
	if err := readJSON(regPath, &v.registry); err == nil {
		if v.registry.Games == nil {
			v.registry.Games = make(map[string]model.RegistryEntry)
		}
		return nil
	} else if !os.IsNotExist(err) {
		// Corrupted registry: rebuild from on-disk meta.json files.
		v.registry = model.Registry{
			Version: RegistrySchemaVer,
			Games:   make(map[string]model.RegistryEntry),
		}
	}

	// Scan <vault>/<platform>/<title_id>/meta.json to rebuild registry cleanly.
	topEntries, err := os.ReadDir(v.rootDir)
	if err != nil {
		return err
	}
	for _, platDir := range topEntries {
		if !platDir.IsDir() || !adapter.IsValidPlatform(platDir.Name()) {
			continue
		}
		gameEntries, err := os.ReadDir(filepath.Join(v.rootDir, platDir.Name()))
		if err != nil {
			continue
		}
		for _, gDir := range gameEntries {
			if !gDir.IsDir() || !adapter.IsValidTitleID(gDir.Name()) {
				continue
			}
			meta, err := v.readGameMetaLocked(platDir.Name(), strings.ToUpper(gDir.Name()))
			if err != nil {
				continue
			}
			v.registry.Games[meta.Key()] = model.RegistryEntry{
				Platform:     meta.Platform,
				TitleID:      meta.TitleID,
				DisplayName:  meta.DisplayName,
				CustomAlias:  meta.CustomAlias,
				Revision:     meta.Revision,
				ContentHash:  meta.ContentHash,
				UpdatedAt:    meta.UpdatedAt,
				SourceDevice: meta.SourceDevice,
				Status:       meta.Status,
				Ignored:      meta.Ignored,
				Archived:     meta.Archived,
			}
		}
	}
	v.registry.UpdatedAt = v.now()
	return v.saveRegistryLocked()
}

func (v *Vault) archiveLatestToHistoryLocked(meta model.GameMeta, note string) error {
	latestPath := v.latestZipPath(meta.Platform, meta.TitleID)
	if _, err := os.Stat(latestPath); err != nil {
		return nil
	}
	item := model.HistoryItem{
		Revision:        meta.Revision,
		SourceDevice:    meta.SourceDevice,
		CreatedAt:       meta.UpdatedAt,
		ContentHash:     meta.ContentHash,
		FileCount:       meta.FileCount,
		TotalBytes:      meta.TotalBytes,
		NewestFileMtime: meta.NewestFileMtime,
		Note:            note,
		Files:           meta.Files,
	}
	return v.archiveArbitraryToHistoryLocked(meta.Platform, meta.TitleID, latestPath, item)
}

func (v *Vault) archiveArbitraryToHistoryLocked(platform, titleID, srcZipPath string, item model.HistoryItem) error {
	histDir := v.historyDir(platform, titleID)
	if err := os.MkdirAll(histDir, 0o755); err != nil {
		return err
	}
	ts := v.now().Format("20060102_150405.000")
	ts = strings.ReplaceAll(ts, ".", "_")
	dev := sanitizeDevice(item.SourceDevice)
	base := fmt.Sprintf("%s_%s_rev%d_%s", ts, dev, item.Revision, randomHex(2))
	zipName := base + ".zip"
	metaName := base + ".json"
	item.Filename = zipName
	if item.CreatedAt.IsZero() {
		item.CreatedAt = v.now()
	}

	if err := copyFileAtomic(srcZipPath, filepath.Join(histDir, zipName)); err != nil {
		return err
	}
	if err := writeJSONAtomic(filepath.Join(histDir, metaName), item); err != nil {
		return err
	}

	return v.pruneHistoryLocked(platform, titleID)
}

func (v *Vault) pruneHistoryLocked(platform, titleID string) error {
	histDir := v.historyDir(platform, titleID)
	entries, err := os.ReadDir(histDir)
	if err != nil {
		return nil
	}
	var zipNames []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			zipNames = append(zipNames, e.Name())
		}
	}
	sort.Strings(zipNames) // Chronological ascending due to YYYYMMDD_HHMMSS prefix
	for len(zipNames) > v.maxHistory {
		oldest := zipNames[0]
		zipNames = zipNames[1:]
		_ = os.Remove(filepath.Join(histDir, oldest))
		sidecar := strings.TrimSuffix(oldest, filepath.Ext(oldest)) + ".json"
		_ = os.Remove(filepath.Join(histDir, sidecar))
	}
	return nil
}

func (v *Vault) listHistoryLocked(platform, titleID string) ([]model.HistoryItem, error) {
	histDir := v.historyDir(platform, titleID)
	entries, err := os.ReadDir(histDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []model.HistoryItem{}, nil
		}
		return nil, err
	}

	items := make([]model.HistoryItem, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			continue
		}
		sidecar := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())) + ".json"
		var item model.HistoryItem
		if err := readJSON(filepath.Join(histDir, sidecar), &item); err == nil {
			item.Filename = e.Name()
			items = append(items, item)
			continue
		}
		// Fallback if a zip was placed manually in history/ without a JSON sidecar.
		fullZip := filepath.Join(histDir, e.Name())
		digest, stats, hashErr := hash.HashZip(fullZip)
		fi, _ := e.Info()
		created := time.Time{}
		if fi != nil {
			created = fi.ModTime().UTC()
		}
		item = model.HistoryItem{
			Filename:  e.Name(),
			CreatedAt: created,
		}
		if hashErr == nil {
			item.ContentHash = digest
			item.FileCount = stats.FileCount
			item.TotalBytes = stats.TotalBytes
			item.NewestFileMtime = stats.NewestMtime
			item.Files = stats.Files
		}
		items = append(items, item)
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].Filename > items[j].Filename
	})
	return items, nil
}

func (v *Vault) listConflictsLocked(platform, titleID string) ([]model.ConflictMeta, error) {
	cDir := v.conflictsDir(platform, titleID)
	entries, err := os.ReadDir(cDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []model.ConflictMeta{}, nil
		}
		return nil, err
	}

	out := make([]model.ConflictMeta, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		var cm model.ConflictMeta
		if err := readJSON(filepath.Join(cDir, e.Name()), &cm); err == nil {
			out = append(out, cm)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UploadedAt.After(out[j].UploadedAt)
	})
	return out, nil
}

func normalizeIDs(platform, titleID string) (string, string, error) {
	p, err := adapter.NormalizePlatform(platform)
	if err != nil {
		return "", "", err
	}
	tid, err := adapter.NormalizeTitleID(titleID)
	if err != nil {
		return "", "", err
	}
	return p, tid, nil
}

func sanitizeDevice(dev string) string {
	d := strings.TrimSpace(strings.ToLower(dev))
	d = safeDeviceCharsRe.ReplaceAllString(d, "-")
	d = strings.Trim(d, "-_")
	if d == "" {
		return "unknown"
	}
	return d
}

func readJSON(path string, dst any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func writeJSONAtomic(path string, val any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(val, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + randomHex(4)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func copyFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp." + randomHex(4)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func moveFileAtomic(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFileAtomic(src, dst); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
