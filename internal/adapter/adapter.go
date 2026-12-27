package adapter

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	titleIDRe  = regexp.MustCompile(`^[0-9A-Fa-f]{16}$`)
	userIDRe   = regexp.MustCompile(`^[0-9A-Fa-f]{32}$`)
	platformRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

	ErrInvalidTitleID  = errors.New("invalid 16-hex title_id")
	ErrInvalidPlatform = errors.New("invalid platform identifier")
)

const (
	// ZeroAccountDir is the standard Switch NAND save namespace container.
	ZeroAccountDir = "0000000000000000"
	// DeviceSaveUserID is the all-zero user folder reserved for Switch device saves.
	DeviceSaveUserID = "00000000000000000000000000000000"
)

// IsValidTitleID reports whether s is a 16-character hexadecimal Switch TitleID.
func IsValidTitleID(s string) bool {
	return titleIDRe.MatchString(strings.TrimSpace(s))
}

// NormalizeTitleID validates and uppercases a 16-hex TitleID.
func NormalizeTitleID(s string) (string, error) {
	trimmed := strings.TrimSpace(s)
	if !titleIDRe.MatchString(trimmed) {
		return "", fmt.Errorf("%w: %q", ErrInvalidTitleID, s)
	}
	return strings.ToUpper(trimmed), nil
}

// IsValidUserID reports whether s is a 32-character hexadecimal Eden/Switch UserID.
func IsValidUserID(s string) bool {
	return userIDRe.MatchString(strings.TrimSpace(s))
}

// IsValidPlatform validates a platform namespace key (e.g. "eden", "kenji-nx").
func IsValidPlatform(s string) bool {
	return platformRe.MatchString(strings.TrimSpace(s))
}

// NormalizePlatform validates and lowercases a platform identifier.
func NormalizePlatform(s string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(s))
	if !platformRe.MatchString(trimmed) {
		return "", fmt.Errorf("%w: %q", ErrInvalidPlatform, s)
	}
	return trimmed, nil
}

// LocalGame represents a discovered save directory on a local machine.
type LocalGame struct {
	Platform string
	TitleID  string
	DirPath  string
}

// EmulatorAdapter defines the extension contract for emulator save discovery and process locking.
// V1 implements Eden for Windows PC (optional) and SteamOS (Steam Deck).
type EmulatorAdapter interface {
	Platform() string
	DetectSaveRoot() (string, error)
	ListLocalGames() ([]LocalGame, error)
	GameDir(titleID string) (string, error)
	IsRunning() (bool, error)
}
