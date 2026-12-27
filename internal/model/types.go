package model

import "time"

const (
	PlatformEden = "eden"

	StatusSynced   = "synced"
	StatusConflict = "conflict"

	FormatEdenAndroid = "eden_android"
	FormatFlat        = "flat"

	ResolveKeepCloud   = "keep_cloud"
	ResolveUseConflict = "use_conflict"

	OutcomeCreated     = "created"
	OutcomeFastForward = "fast_forward"
	OutcomeNoop        = "noop"
	OutcomeConflict    = "conflict"
)

// FileEntry describes a single file inside a canonical save archive.
type FileEntry struct {
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Mtime time.Time `json:"mtime"`
}

// GameMeta is persisted as <vault>/<platform>/<title_id>/meta.json.
type GameMeta struct {
	Platform        string      `json:"platform"`
	TitleID         string      `json:"title_id"`
	DisplayName     string      `json:"display_name"`
	EnglishName     string      `json:"english_name,omitempty"`
	CustomAlias     string      `json:"custom_alias"`
	Revision        int         `json:"revision"`
	ContentHash     string      `json:"content_hash"`
	FileCount       int         `json:"file_count"`
	TotalBytes      int64       `json:"total_bytes"`
	NewestFileMtime time.Time   `json:"newest_file_mtime"`
	Files           []FileEntry `json:"files,omitempty"`
	UpdatedAt       time.Time   `json:"updated_at"`
	SourceDevice    string      `json:"source_device"`
	Status          string      `json:"status"`
	ConflictCount   int         `json:"conflict_count"`
	Ignored         bool        `json:"ignored"`
	Archived        bool        `json:"archived"`
}

// EffectiveName returns the best human-readable title for display and filenames.
func (g GameMeta) EffectiveName() string {
	if g.CustomAlias != "" {
		return g.CustomAlias
	}
	if g.DisplayName != "" {
		return g.DisplayName
	}
	if g.EnglishName != "" {
		return g.EnglishName
	}
	return g.TitleID
}

// Key returns the unique platform/title_id identifier.
func (g GameMeta) Key() string {
	return g.Platform + "/" + g.TitleID
}

// ConflictMeta is persisted as <vault>/<platform>/<title_id>/conflicts/<id>.json.
type ConflictMeta struct {
	ID              string      `json:"id"`
	SourceDevice    string      `json:"source_device"`
	UploadedAt      time.Time   `json:"uploaded_at"`
	BaseHash        string      `json:"base_hash,omitempty"`
	ContentHash     string      `json:"content_hash"`
	FileCount       int         `json:"file_count"`
	TotalBytes      int64       `json:"total_bytes"`
	NewestFileMtime time.Time   `json:"newest_file_mtime"`
	Files           []FileEntry `json:"files,omitempty"`
	ZipFilename     string      `json:"zip_filename"`
}

// HistoryItem describes a single rolling snapshot in history/.
type HistoryItem struct {
	Filename        string      `json:"filename"`
	Revision        int         `json:"revision"`
	SourceDevice    string      `json:"source_device"`
	CreatedAt       time.Time   `json:"created_at"`
	ContentHash     string      `json:"content_hash"`
	FileCount       int         `json:"file_count"`
	TotalBytes      int64       `json:"total_bytes"`
	NewestFileMtime time.Time   `json:"newest_file_mtime"`
	Note            string      `json:"note,omitempty"`
	Files           []FileEntry `json:"files,omitempty"`
}

// HistoryResponse groups history snapshots and active conflicts for a game.
type HistoryResponse struct {
	Game      GameMeta       `json:"game"`
	History   []HistoryItem  `json:"history"`
	Conflicts []ConflictMeta `json:"conflicts"`
}

// RegistryEntry is a lightweight index entry in vault/registry.json.
type RegistryEntry struct {
	Platform     string    `json:"platform"`
	TitleID      string    `json:"title_id"`
	DisplayName  string    `json:"display_name"`
	CustomAlias  string    `json:"custom_alias,omitempty"`
	Revision     int       `json:"revision"`
	ContentHash  string    `json:"content_hash"`
	UpdatedAt    time.Time `json:"updated_at"`
	SourceDevice string    `json:"source_device"`
	Status       string    `json:"status"`
	Ignored      bool      `json:"ignored"`
	Archived     bool      `json:"archived"`
}

// Registry is persisted as vault/registry.json.
type Registry struct {
	Version   int                      `json:"version"`
	UpdatedAt time.Time                `json:"updated_at"`
	Games     map[string]RegistryEntry `json:"games"`
}

// TitleInfo represents an entry in titledb.json.
type TitleInfo struct {
	TitleID     string `json:"title_id"`
	ChineseName string `json:"cn,omitempty"`
	EnglishName string `json:"en,omitempty"`
}

// UploadOptions configures a save upload transaction.
type UploadOptions struct {
	Platform     string
	TitleID      string // Empty for auto-detection via UploadAuto
	SourceDevice string
	BaseHash     string
	Force        bool
	CustomAlias  string
}

// UploadResult is returned by Vault upload operations.
type UploadResult struct {
	Outcome         string        `json:"outcome"`
	DetectedTitleID string        `json:"detected_title_id,omitempty"`
	WrapperType     string        `json:"wrapper_type,omitempty"`
	Game            GameMeta      `json:"game"`
	Conflict        *ConflictMeta `json:"conflict,omitempty"`
}

// PatchGameOptions controls mutable metadata updates.
type PatchGameOptions struct {
	CustomAlias *string `json:"custom_alias,omitempty"`
	Ignored     *bool   `json:"ignored,omitempty"`
	Archived    *bool   `json:"archived,omitempty"`
}
