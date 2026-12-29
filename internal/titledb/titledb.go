package titledb

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"savehub/internal/adapter"
	"savehub/internal/model"
)

//go:embed bundled_titledb.json
var bundledJSON []byte

const (
	// Default community Switch TitleDB feeds (Blawar titledb raw JSON).
	DefaultCNFeedURL = "https://raw.githubusercontent.com/blawar/titledb/master/HK.zh.json"
	DefaultENFeedURL = "https://raw.githubusercontent.com/blawar/titledb/master/US.en.json"
)

type diskEntry struct {
	CN string `json:"cn,omitempty"`
	EN string `json:"en,omitempty"`
}

// Store manages offline Switch TitleID -> CN/EN name resolution and optional online refresh.
type Store struct {
	mu      sync.RWMutex
	path    string
	entries map[string]diskEntry
}

// Load initializes a TitleDB store from vaultPath (bootstrapping from embedded offline data
// if the file does not yet exist, and backfilling any missing bundled entries).
func Load(vaultFilePath string) (*Store, error) {
	s := &Store{
		path:    vaultFilePath,
		entries: make(map[string]diskEntry),
	}

	if err := s.mergeCompactJSON(bundledJSON, false); err != nil {
		return nil, fmt.Errorf("load bundled titledb: %w", err)
	}

	if vaultFilePath != "" {
		raw, err := os.ReadFile(vaultFilePath)
		if err == nil {
			diskCount, mergeErr := s.mergeCompactJSONCount(raw, false)
			if mergeErr != nil {
				return nil, fmt.Errorf("parse %s: %w", vaultFilePath, mergeErr)
			}
			// Auto-upgrade on-disk titledb.json when embedded table ships new titles.
			if len(s.entries) > diskCount {
				_ = s.Save()
			}
		} else if os.IsNotExist(err) {
			if saveErr := s.Save(); saveErr != nil {
				return nil, fmt.Errorf("bootstrap %s: %w", vaultFilePath, saveErr)
			}
		} else {
			return nil, err
		}
	}

	return s, nil
}

// Count returns total indexed TitleIDs.
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}

// Lookup resolves a 16-hex TitleID into CN/EN display names.
func (s *Store) Lookup(titleID string) (model.TitleInfo, bool) {
	norm, err := adapter.NormalizeTitleID(titleID)
	if err != nil {
		return model.TitleInfo{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[norm]
	if !ok {
		return model.TitleInfo{}, false
	}
	return model.TitleInfo{
		TitleID:     norm,
		ChineseName: e.CN,
		EnglishName: e.EN,
	}, true
}

// Search performs case-insensitive search across TitleID, ChineseName, and EnglishName.
func (s *Store) Search(query string, limit int) []model.TitleInfo {
	if limit <= 0 {
		limit = 20
	}
	q := strings.ToLower(strings.TrimSpace(query))

	s.mu.RLock()
	defer s.mu.RUnlock()

	type scored struct {
		info  model.TitleInfo
		score int
	}
	results := make([]scored, 0, limit)
	for tid, e := range s.entries {
		if q == "" {
			results = append(results, scored{
				info:  model.TitleInfo{TitleID: tid, ChineseName: e.CN, EnglishName: e.EN},
				score: 10,
			})
			continue
		}
		tidLower := strings.ToLower(tid)
		cnLower := strings.ToLower(e.CN)
		enLower := strings.ToLower(e.EN)

		score := 0
		switch {
		case tidLower == q:
			score = 100
		case strings.HasPrefix(tidLower, q):
			score = 80
		case cnLower == q || enLower == q:
			score = 95
		case strings.HasPrefix(cnLower, q) || strings.HasPrefix(enLower, q):
			score = 70
		case strings.Contains(cnLower, q) || strings.Contains(enLower, q) || strings.Contains(tidLower, q):
			score = 50
		}
		if score > 0 {
			// Slightly prefer titles with a Chinese name so major localized games surface first.
			if e.CN != "" {
				score += 5
			}
			results = append(results, scored{
				info:  model.TitleInfo{TitleID: tid, ChineseName: e.CN, EnglishName: e.EN},
				score: score,
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		return results[i].info.TitleID < results[j].info.TitleID
	})

	if len(results) > limit {
		results = results[:limit]
	}
	out := make([]model.TitleInfo, len(results))
	for i, r := range results {
		out[i] = r.info
	}
	return out
}

// MergeBlawarFeeds parses raw Blawar titledb JSON payloads (CN/HK and US/EN) and merges them.
// Each Blawar JSON maps NsuID or TitleID -> {"id": "0100...", "name": "..."}.
func (s *Store) MergeBlawarFeeds(cnJSON, enJSON []byte) (int, error) {
	type blawarItem struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	parseFeed := func(raw []byte) (map[string]string, error) {
		if len(raw) == 0 {
			return nil, nil
		}
		var rawMap map[string]blawarItem
		if err := json.Unmarshal(raw, &rawMap); err != nil {
			return nil, err
		}
		out := make(map[string]string, len(rawMap))
		for k, item := range rawMap {
			id := item.ID
			if id == "" {
				id = k
			}
			norm, err := adapter.NormalizeTitleID(id)
			if err != nil || !strings.HasSuffix(norm, "000") {
				continue
			}
			name := strings.TrimSpace(item.Name)
			if name == "" {
				continue
			}
			out[norm] = name
		}
		return out, nil
	}

	cnNames, err := parseFeed(cnJSON)
	if err != nil {
		return 0, fmt.Errorf("parse CN titledb feed: %w", err)
	}
	enNames, err := parseFeed(enJSON)
	if err != nil {
		return 0, fmt.Errorf("parse EN titledb feed: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	updated := 0
	for tid, name := range cnNames {
		cur := s.entries[tid]
		if cur.CN != name {
			cur.CN = name
			s.entries[tid] = cur
			updated++
		}
	}
	for tid, name := range enNames {
		cur := s.entries[tid]
		if cur.EN != name {
			cur.EN = name
			s.entries[tid] = cur
			updated++
		}
	}
	return updated, nil
}

// RefreshFromURLs fetches CN and EN Blawar feeds over HTTP, merges them, and persists titledb.json.
func (s *Store) RefreshFromURLs(ctx context.Context, client *http.Client, cnURL, enURL string) (int, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if cnURL == "" {
		cnURL = DefaultCNFeedURL
	}
	if enURL == "" {
		enURL = DefaultENFeedURL
	}

	fetch := func(url string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET %s returned HTTP %d", url, resp.StatusCode)
		}
		// Cap feed download to 64 MiB for safety.
		return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	}

	var cnRaw, enRaw []byte
	var cnErr, enErr error
	cnRaw, cnErr = fetch(cnURL)
	enRaw, enErr = fetch(enURL)
	if cnErr != nil && enErr != nil {
		return 0, fmt.Errorf("both titledb feeds failed: cn=%v; en=%v", cnErr, enErr)
	}

	updated, err := s.MergeBlawarFeeds(cnRaw, enRaw)
	if err != nil {
		return 0, err
	}
	if err := s.Save(); err != nil {
		return updated, err
	}
	return updated, nil
}

// Save atomically persists the current TitleDB table to disk.
func (s *Store) Save() error {
	s.mu.RLock()
	if s.path == "" {
		s.mu.RUnlock()
		return nil
	}
	snapshot := make(map[string]diskEntry, len(s.entries))
	for k, v := range s.entries {
		snapshot[k] = v
	}
	target := s.path
	s.mu.RUnlock()

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	tmp := target + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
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
	return os.Rename(tmp, target)
}

func (s *Store) mergeCompactJSON(raw []byte, overwrite bool) error {
	_, err := s.mergeCompactJSONCount(raw, overwrite)
	return err
}

func (s *Store) mergeCompactJSONCount(raw []byte, overwrite bool) (int, error) {
	var parsed map[string]diskEntry
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0, err
	}
	valid := 0
	for tid, e := range parsed {
		norm, err := adapter.NormalizeTitleID(tid)
		if err != nil {
			continue
		}
		valid++
		cur, exists := s.entries[norm]
		if !exists || overwrite {
			if e.CN != "" {
				cur.CN = e.CN
			}
			if e.EN != "" {
				cur.EN = e.EN
			}
			s.entries[norm] = cur
		} else {
			// Fill any missing language fields without clobbering curated bundled values.
			if cur.CN == "" && e.CN != "" {
				cur.CN = e.CN
			}
			if cur.EN == "" && e.EN != "" {
				cur.EN = e.EN
			}
			s.entries[norm] = cur
		}
	}
	return valid, nil
}
