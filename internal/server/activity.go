package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxActivityItems = 200
	activityFileName = "activity.json"
)

// ActivityEvent represents a structured sync/backup/system event for the live Activity Feed.
type ActivityEvent struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Category string    `json:"category"` // "sync" | "conflict" | "backup" | "system"
	Action   string    `json:"action"`   // machine-readable action code for i18n rendering
	Device   string    `json:"device,omitempty"`
	Route    string    `json:"route,omitempty"`
	Platform string    `json:"platform,omitempty"`
	TitleID  string    `json:"title_id,omitempty"`
	GameName string    `json:"game_name,omitempty"`
	Revision int       `json:"revision,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

func (s *Server) activityFilePath() string {
	if s.vault == nil {
		return ""
	}
	return filepath.Join(s.vault.RootDir(), activityFileName)
}

func (s *Server) loadActivities() {
	path := s.activityFilePath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var items []ActivityEvent
	if err := json.Unmarshal(raw, &items); err == nil && len(items) > 0 {
		if len(items) > maxActivityItems {
			items = items[:maxActivityItems]
		}
		s.mu.Lock()
		s.activities = items
		s.mu.Unlock()
	}
}

func (s *Server) saveActivitiesLocked() {
	path := s.activityFilePath()
	if path == "" {
		return
	}
	raw, err := json.MarshalIndent(s.activities, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err == nil {
		if renameErr := os.Rename(tmp, path); renameErr != nil {
			_ = os.Remove(tmp)
			_ = os.WriteFile(path, raw, 0o644)
		}
	}
}

func newActivityID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) recordActivity(ev ActivityEvent) {
	if ev.ID == "" {
		ev.ID = newActivityID()
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	if ev.Category == "" {
		ev.Category = "system"
	}

	s.mu.Lock()
	// Prepend newest first so API responses are naturally newest-first.
	next := make([]ActivityEvent, 0, minInt(len(s.activities)+1, maxActivityItems))
	next = append(next, ev)
	limit := maxActivityItems - 1
	if len(s.activities) < limit {
		limit = len(s.activities)
	}
	next = append(next, s.activities[:limit]...)
	s.activities = next
	s.saveActivitiesLocked()
	s.mu.Unlock()

	if s.hub != nil {
		s.hub.Broadcast("activity", ev)
	}
}

func (s *Server) handleGetActivity(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= maxActivityItems {
			limit = n
		}
	}
	cat := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("category")))

	s.mu.RLock()
	items := make([]ActivityEvent, 0, len(s.activities))
	for _, ev := range s.activities {
		if cat != "" && cat != "all" && ev.Category != cat {
			continue
		}
		items = append(items, ev)
		if len(items) >= limit {
			break
		}
	}
	total := len(s.activities)
	s.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
	})
}

func (s *Server) handleClearActivity(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.activities = nil
	s.saveActivitiesLocked()
	s.mu.Unlock()

	if s.hub != nil {
		s.hub.Broadcast("activity_cleared", map[string]any{"cleared": true})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
