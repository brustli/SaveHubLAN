package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const autoBackupPrefix = "SaveHubLAN_AutoBackup_"

// BackupItem represents a single server-side full-Vault ZIP snapshot on disk.
type BackupItem struct {
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
	GameCount int       `json:"game_count,omitempty"`
}

// BackupStatusResponse is returned by GET /api/backup/status.
type BackupStatusResponse struct {
	Enabled       bool         `json:"enabled"`
	Dir           string       `json:"dir"`
	IntervalHours int          `json:"interval_hours"`
	KeepCount     int          `json:"keep_count"`
	Running       bool         `json:"running"`
	LastRunAt     *time.Time   `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time   `json:"next_run_at,omitempty"`
	LastError     string       `json:"last_error,omitempty"`
	Snapshots     []BackupItem `json:"snapshots"`
}

// StartBackgroundLoops starts server-managed background tasks (such as scheduled Vault backups).
func (s *Server) StartBackgroundLoops(ctx context.Context) {
	go s.runBackupScheduler(ctx)
}

func (s *Server) notifyBackupConfigChanged() {
	select {
	case s.backupWakeCh <- struct{}{}:
	default:
	}
}

func (s *Server) runBackupScheduler(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	checkAndRun := func() {
		cfg := s.snapshotConfig()
		if !cfg.Backup.Enabled {
			return
		}
		interval := time.Duration(cfg.Backup.IntervalHours) * time.Hour
		if interval < time.Hour {
			interval = time.Hour
		}
		lastAt := s.latestBackupTime(cfg.Backup.Dir)
		if !lastAt.IsZero() && time.Since(lastAt) < interval {
			return
		}
		item, err := s.RunBackupNow("schedule")
		if err != nil {
			log.Printf("[backup] scheduled Vault snapshot failed: %v", err)
			return
		}
		log.Printf("[backup] scheduled Vault snapshot created: %s (%d bytes, %d games)",
			item.Filename, item.Size, item.GameCount)
	}

	// Small initial delay so startup settles before running any overdue scheduled backup.
	select {
	case <-ctx.Done():
		return
	case <-time.After(15 * time.Second):
		checkAndRun()
	case <-s.backupWakeCh:
		checkAndRun()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkAndRun()
		case <-s.backupWakeCh:
			checkAndRun()
		}
	}
}

func (s *Server) latestBackupTime(dir string) time.Time {
	s.mu.RLock()
	last := s.lastBackupAt
	s.mu.RUnlock()
	if !last.IsZero() {
		return last
	}
	items := listBackupSnapshots(dir)
	if len(items) > 0 {
		return items[0].CreatedAt
	}
	return time.Time{}
}

// RunBackupNow writes an atomic full-Vault ZIP snapshot to cfg.Backup.Dir and prunes excess old files.
func (s *Server) RunBackupNow(trigger string) (BackupItem, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()

	s.mu.Lock()
	s.backupRunning = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.backupRunning = false
		s.mu.Unlock()
	}()

	cfg := s.snapshotConfig()
	dir := strings.TrimSpace(cfg.Backup.Dir)
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.vault.RootDir()), "backups")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.setBackupError(err)
		return BackupItem{}, fmt.Errorf("create backup directory: %w", err)
	}

	now := time.Now()
	filename := fmt.Sprintf("%s%s.zip", autoBackupPrefix, now.Format("20060102_150405"))
	dstPath := filepath.Join(dir, filename)
	tmpPath := dstPath + ".tmp"

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		s.setBackupError(err)
		return BackupItem{}, err
	}
	gameCount, exportErr := s.vault.ExportAll(f)
	closeErr := f.Close()
	if exportErr != nil {
		_ = os.Remove(tmpPath)
		s.setBackupError(exportErr)
		return BackupItem{}, exportErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		s.setBackupError(closeErr)
		return BackupItem{}, closeErr
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		s.setBackupError(err)
		return BackupItem{}, err
	}

	st, _ := os.Stat(dstPath)
	size := int64(0)
	if st != nil {
		size = st.Size()
	}

	keep := cfg.Backup.KeepCount
	if keep < 1 {
		keep = 7
	}
	pruneOldBackups(dir, keep)

	finished := time.Now().UTC()
	s.mu.Lock()
	s.lastBackupAt = finished
	s.lastBackupErr = ""
	s.mu.Unlock()

	item := BackupItem{
		Filename:  filename,
		Size:      size,
		CreatedAt: finished,
		GameCount: gameCount,
	}
	s.recordActivity(ActivityEvent{
		Category: "backup",
		Action:   "backup_created",
		Device:   defaultString(cfg.DeviceName, "pc"),
		Route:    "local",
		Bytes:    size,
		Detail:   fmt.Sprintf("%s|%d|%s", filename, gameCount, trigger),
	})
	if s.hub != nil {
		s.hub.Broadcast("backup_completed", item)
	}
	return item, nil
}

func (s *Server) setBackupError(err error) {
	s.mu.Lock()
	s.lastBackupErr = err.Error()
	s.mu.Unlock()
}

func listBackupSnapshots(dir string) []BackupItem {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []BackupItem{}
	}
	items := make([]BackupItem, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".zip") || strings.HasSuffix(name, ".tmp") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		items = append(items, BackupItem{
			Filename:  name,
			Size:      info.Size(),
			CreatedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	return items
}

func pruneOldBackups(dir string, keep int) {
	items := listBackupSnapshots(dir)
	autoItems := make([]BackupItem, 0, len(items))
	for _, it := range items {
		if strings.HasPrefix(it.Filename, autoBackupPrefix) {
			autoItems = append(autoItems, it)
		}
	}
	if len(autoItems) <= keep {
		return
	}
	for _, old := range autoItems[keep:] {
		_ = os.Remove(filepath.Join(dir, old.Filename))
	}
}

func (s *Server) buildBackupStatus() BackupStatusResponse {
	cfg := s.snapshotConfig()
	dir := strings.TrimSpace(cfg.Backup.Dir)
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.vault.RootDir()), "backups")
	}
	snaps := listBackupSnapshots(dir)

	s.mu.RLock()
	running := s.backupRunning
	lastRun := s.lastBackupAt
	lastErr := s.lastBackupErr
	s.mu.RUnlock()

	if lastRun.IsZero() && len(snaps) > 0 {
		lastRun = snaps[0].CreatedAt
	}

	resp := BackupStatusResponse{
		Enabled:       cfg.Backup.Enabled,
		Dir:           dir,
		IntervalHours: cfg.Backup.IntervalHours,
		KeepCount:     cfg.Backup.KeepCount,
		Running:       running,
		LastError:     lastErr,
		Snapshots:     snaps,
	}
	if !lastRun.IsZero() {
		t := lastRun
		resp.LastRunAt = &t
	}
	if cfg.Backup.Enabled {
		interval := time.Duration(cfg.Backup.IntervalHours) * time.Hour
		if interval < time.Hour {
			interval = time.Hour
		}
		var next time.Time
		if lastRun.IsZero() {
			next = time.Now().UTC().Add(time.Minute)
		} else {
			next = lastRun.Add(interval)
		}
		resp.NextRunAt = &next
	}
	return resp
}

func (s *Server) handleGetBackupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildBackupStatus())
}

func (s *Server) handleRunBackupNow(w http.ResponseWriter, r *http.Request) {
	item, err := s.RunBackupNow("manual")
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "BACKUP_FAILED", "创建全库备份失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"snapshot": item,
		"status":   s.buildBackupStatus(),
	})
}

func (s *Server) resolveBackupSnapshotPath(filename string) (string, error) {
	clean := filepath.Base(strings.TrimSpace(filename))
	if clean == "" || clean == "." || clean == ".." || clean != filename || !strings.HasSuffix(strings.ToLower(clean), ".zip") {
		return "", fmt.Errorf("非法的备份文件名")
	}
	cfg := s.snapshotConfig()
	dir := strings.TrimSpace(cfg.Backup.Dir)
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.vault.RootDir()), "backups")
	}
	full := filepath.Join(dir, clean)
	st, err := os.Stat(full)
	if err != nil || st.IsDir() {
		return "", os.ErrNotExist
	}
	return full, nil
}

func (s *Server) handleDownloadBackupSnapshot(w http.ResponseWriter, r *http.Request) {
	fname := r.PathValue("filename")
	full, err := s.resolveBackupSnapshotPath(fname)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "BACKUP_NOT_FOUND", "未找到该备份快照")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filepath.Base(full)))
	http.ServeFile(w, r, full)
}

func (s *Server) handleDeleteBackupSnapshot(w http.ResponseWriter, r *http.Request) {
	fname := r.PathValue("filename")
	full, err := s.resolveBackupSnapshotPath(fname)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "BACKUP_NOT_FOUND", "未找到该备份快照")
		return
	}
	if err := os.Remove(full); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "DELETE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"status":  s.buildBackupStatus(),
	})
}
