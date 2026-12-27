package eden

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"savehub/internal/adapter"
	"savehub/internal/model"
)

var (
	ErrEdenNotFound   = errors.New("eden NAND directory not found")
	ErrUserIDNotFound = errors.New("eden save user profile directory not found")
)

// Options configures Eden path discovery on Windows PC or SteamOS.
type Options struct {
	NANDRoot string
	UserID   string
}

// Adapter implements adapter.EmulatorAdapter for the Eden Switch emulator.
type Adapter struct {
	opts       Options
	resolvedID string
}

// New creates an Eden emulator adapter.
func New(opts Options) *Adapter {
	return &Adapter{opts: opts}
}

// Platform returns "eden".
func (a *Adapter) Platform() string {
	return model.PlatformEden
}

// DetectNANDRoot probes OS-specific Eden NAND roots (handling Windows standard/portable
// and SteamOS case-sensitive ~/.local/share/[Ee]den, EmuDeck symlinks, and Flatpak).
func (a *Adapter) DetectNANDRoot() (string, error) {
	if p := strings.TrimSpace(a.opts.NANDRoot); p != "" {
		resolved := resolveNANDCandidate(p)
		if resolved != "" {
			return resolved, nil
		}
		return "", fmt.Errorf("%w: configured path %q does not exist", ErrEdenNotFound, p)
	}

	candidates := candidateNANDPaths()
	for _, c := range candidates {
		if resolved := resolveNANDCandidate(c); resolved != "" {
			return resolved, nil
		}
	}
	return "", ErrEdenNotFound
}

// DetectSaveRoot returns the active single-player <nand>/user/save/0000000000000000/<32-hex UserID> directory.
func (a *Adapter) DetectSaveRoot() (string, error) {
	nandRoot, err := a.DetectNANDRoot()
	if err != nil {
		return "", err
	}

	accountRoot := filepath.Join(nandRoot, "user", "save", adapter.ZeroAccountDir)
	if st, err := os.Stat(accountRoot); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: missing %s", ErrUserIDNotFound, accountRoot)
	}

	if uid := strings.TrimSpace(a.opts.UserID); uid != "" {
		if !adapter.IsValidUserID(uid) {
			return "", fmt.Errorf("configured user_id %q is not a valid 32-hex UserID", uid)
		}
		// Match case-insensitively on Linux if directory casing differs.
		if exact := findMatchingSubdir(accountRoot, uid); exact != "" {
			a.resolvedID = filepath.Base(exact)
			return exact, nil
		}
		target := filepath.Join(accountRoot, strings.ToUpper(uid))
		if err := os.MkdirAll(target, 0o755); err != nil {
			return "", err
		}
		a.resolvedID = strings.ToUpper(uid)
		return target, nil
	}

	// If already resolved earlier during this process lifetime, keep it pinned.
	if a.resolvedID != "" {
		p := filepath.Join(accountRoot, a.resolvedID)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p, nil
		}
	}

	entries, err := os.ReadDir(accountRoot)
	if err != nil {
		return "", err
	}

	type uidCandidate struct {
		name  string
		path  string
		mtime time.Time
		games int
	}
	var found []uidCandidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !adapter.IsValidUserID(name) {
			continue
		}
		if strings.EqualFold(name, adapter.DeviceSaveUserID) {
			continue
		}
		full := filepath.Join(accountRoot, name)
		fi, _ := e.Info()
		mt := time.Time{}
		if fi != nil {
			mt = fi.ModTime()
		}
		games := countValidGameDirs(full)
		if latest := newestSubdirMtime(full); latest.After(mt) {
			mt = latest
		}
		found = append(found, uidCandidate{name: name, path: full, mtime: mt, games: games})
	}

	if len(found) == 0 {
		return "", fmt.Errorf("%w in %s", ErrUserIDNotFound, accountRoot)
	}

	sort.Slice(found, func(i, j int) bool {
		if found[i].games != found[j].games {
			return found[i].games > found[j].games
		}
		return found[i].mtime.After(found[j].mtime)
	})

	a.resolvedID = found[0].name
	return found[0].path, nil
}

// ResolvedUserID returns the currently pinned 32-hex UserID if detected.
func (a *Adapter) ResolvedUserID() string {
	return a.resolvedID
}

// ListLocalGames returns all non-empty 16-hex TitleID save directories under the detected UserID.
func (a *Adapter) ListLocalGames() ([]adapter.LocalGame, error) {
	saveRoot, err := a.DetectSaveRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(saveRoot)
	if err != nil {
		return nil, err
	}
	out := make([]adapter.LocalGame, 0)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		norm, err := adapter.NormalizeTitleID(e.Name())
		if err != nil {
			continue
		}
		full := filepath.Join(saveRoot, e.Name())
		if !dirHasValidFiles(full) {
			continue
		}
		out = append(out, adapter.LocalGame{
			Platform: model.PlatformEden,
			TitleID:  norm,
			DirPath:  full,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].TitleID < out[j].TitleID
	})
	return out, nil
}

// GameDir resolves the local directory for titleID (matching existing casing on Linux or using uppercase).
func (a *Adapter) GameDir(titleID string) (string, error) {
	norm, err := adapter.NormalizeTitleID(titleID)
	if err != nil {
		return "", err
	}
	saveRoot, err := a.DetectSaveRoot()
	if err != nil {
		return "", err
	}
	if existing := findMatchingSubdir(saveRoot, norm); existing != "" {
		return existing, nil
	}
	return filepath.Join(saveRoot, norm), nil
}

// IsRunning reports whether an Eden emulator process is currently active on this machine.
func (a *Adapter) IsRunning() (bool, error) {
	return isEdenProcessRunning()
}

func candidateNANDPaths() []string {
	var list []string
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			list = append(list, filepath.Join(appData, "eden", "nand"))
			list = append(list, filepath.Join(appData, "Eden", "nand"))
		}
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			list = append(list, filepath.Join(localAppData, "eden", "nand"))
		}
	case "linux":
		home, _ := os.UserHomeDir()
		if home == "" {
			home = "/home/deck"
		}
		list = append(list,
			filepath.Join(home, ".local", "share", "eden", "nand"),
			filepath.Join(home, ".local", "share", "Eden", "nand"),
			filepath.Join(home, "Emulation", "saves", "eden"),
			"/run/media/mmcblk0p1/Emulation/saves/eden",
		)
		// Flatpak fallback patterns.
		if matches, err := filepath.Glob(filepath.Join(home, ".var", "app", "*", "data", "eden", "nand")); err == nil {
			list = append(list, matches...)
		}
		if matches, err := filepath.Glob(filepath.Join(home, ".var", "app", "*", "data", "Eden", "nand")); err == nil {
			list = append(list, matches...)
		}
	}
	return list
}

func resolveNANDCandidate(p string) string {
	// Follow symlinks (common with EmuDeck ~/Emulation/saves/eden).
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		return ""
	}
	// If path directly contains user/save, it is already nand_root.
	if st2, err := os.Stat(filepath.Join(p, "user", "save")); err == nil && st2.IsDir() {
		return p
	}
	// If path is an Eden base dir containing nand/user/save (e.g. portable user/ or EmuDeck saves/eden).
	if st2, err := os.Stat(filepath.Join(p, "nand", "user", "save")); err == nil && st2.IsDir() {
		return filepath.Join(p, "nand")
	}
	// If EmuDeck symlinked directly to saves/ folder containing 0000000000000000:
	if st2, err := os.Stat(filepath.Join(p, adapter.ZeroAccountDir)); err == nil && st2.IsDir() {
		// Walk up if structure is .../nand/user/save.
		parent := filepath.Dir(filepath.Dir(p))
		if st3, err := os.Stat(filepath.Join(parent, "user", "save", adapter.ZeroAccountDir)); err == nil && st3.IsDir() {
			return parent
		}
	}
	return ""
}

func findMatchingSubdir(parent, wantName string) string {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() && strings.EqualFold(e.Name(), wantName) {
			return filepath.Join(parent, e.Name())
		}
	}
	return ""
}

func countValidGameDirs(userDir string) int {
	entries, err := os.ReadDir(userDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() && adapter.IsValidTitleID(e.Name()) {
			count++
		}
	}
	return count
}

func newestSubdirMtime(dir string) time.Time {
	var newest time.Time
	entries, err := os.ReadDir(dir)
	if err != nil {
		return newest
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest
}

func dirHasValidFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if name == ".ds_store" || name == "thumbs.db" || name == "desktop.ini" {
			return nil
		}
		found = true
		return filepath.SkipAll
	})
	return found
}
