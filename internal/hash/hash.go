package hash

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"savehub/internal/model"
)

var (
	ErrEmptySave     = errors.New("save contains no valid files")
	ErrInvalidPath   = errors.New("invalid relative file path")
	ErrDuplicatePath = errors.New("duplicate canonical file path")
)

// SaveStats aggregates deterministic summary stats for a save bundle.
type SaveStats struct {
	FileCount   int
	TotalBytes  int64
	NewestMtime time.Time
	Files       []model.FileEntry
}

// SourceFile represents a readable canonical file entry for deterministic hashing.
type SourceFile struct {
	RelPath string
	Size    int64
	Mtime   time.Time
	Open    func() (io.ReadCloser, error)
}

// ShouldIgnorePath returns true for OS metadata clutter and directory markers.
func ShouldIgnorePath(rawPath string) bool {
	p := strings.ReplaceAll(rawPath, "\\", "/")
	p = strings.TrimSpace(p)
	if p == "" || strings.HasSuffix(p, "/") {
		return true
	}
	parts := strings.Split(p, "/")
	for _, seg := range parts {
		if strings.EqualFold(seg, "__MACOSX") {
			return true
		}
	}
	base := strings.ToLower(parts[len(parts)-1])
	if base == "" || base == ".ds_store" || base == "thumbs.db" || base == "desktop.ini" || strings.HasPrefix(base, "._") {
		return true
	}
	return false
}

// NormalizeRelPath validates a relative path against traversal and normalizes separators to "/".
func NormalizeRelPath(rawPath string) (string, error) {
	if strings.ContainsRune(rawPath, '\x00') {
		return "", fmt.Errorf("%w: null byte in %q", ErrInvalidPath, rawPath)
	}
	p := strings.ReplaceAll(rawPath, "\\", "/")
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: absolute path %q", ErrInvalidPath, rawPath)
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) {
		return "", fmt.Errorf("%w: drive path %q", ErrInvalidPath, rawPath)
	}
	segments := strings.Split(p, "/")
	cleanSegs := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("%w: path traversal in %q", ErrInvalidPath, rawPath)
		}
		cleanSegs = append(cleanSegs, seg)
	}
	if len(cleanSegs) == 0 {
		return "", fmt.Errorf("%w: empty path %q", ErrInvalidPath, rawPath)
	}
	cleaned := path.Join(cleanSegs...)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: invalid clean path %q", ErrInvalidPath, rawPath)
	}
	return cleaned, nil
}

// WriteFileHeader writes the unambiguous per-file framing into the hash writer.
// Keep this framing identical across dir hashing, zip hashing, and zip sanitization.
func WriteFileHeader(w io.Writer, relPath string, size int64) {
	fmt.Fprintf(w, "%d:%s\x00%d\x00", len(relPath), relPath, size)
}

// FormatDigest encodes a SHA-256 sum into the standard "sha256:<hex>" format.
func FormatDigest(sum []byte) string {
	return "sha256:" + hex.EncodeToString(sum)
}

// ComputeFromSources computes the deterministic SHA-256 content_hash and SaveStats.
func ComputeFromSources(files []SourceFile) (string, SaveStats, error) {
	if len(files) == 0 {
		return "", SaveStats{}, ErrEmptySave
	}

	sorted := make([]SourceFile, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].RelPath < sorted[j].RelPath
	})

	seenLower := make(map[string]string, len(sorted))
	h := sha256.New()
	stats := SaveStats{
		Files: make([]model.FileEntry, 0, len(sorted)),
	}

	for _, f := range sorted {
		lower := strings.ToLower(f.RelPath)
		if prev, exists := seenLower[lower]; exists {
			return "", SaveStats{}, fmt.Errorf("%w: %q conflicts with %q", ErrDuplicatePath, f.RelPath, prev)
		}
		seenLower[lower] = f.RelPath

		if f.Size < 0 {
			return "", SaveStats{}, fmt.Errorf("negative file size for %q", f.RelPath)
		}

		WriteFileHeader(h, f.RelPath, f.Size)
		rc, err := f.Open()
		if err != nil {
			return "", SaveStats{}, fmt.Errorf("open %q: %w", f.RelPath, err)
		}
		n, copyErr := io.Copy(h, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			return "", SaveStats{}, fmt.Errorf("read %q: %w", f.RelPath, copyErr)
		}
		if closeErr != nil {
			return "", SaveStats{}, fmt.Errorf("close %q: %w", f.RelPath, closeErr)
		}
		if n != f.Size {
			return "", SaveStats{}, fmt.Errorf("size mismatch for %q: declared %d, read %d", f.RelPath, f.Size, n)
		}

		stats.FileCount++
		stats.TotalBytes += n
		if f.Mtime.After(stats.NewestMtime) {
			stats.NewestMtime = f.Mtime
		}
		stats.Files = append(stats.Files, model.FileEntry{
			Path:  f.RelPath,
			Size:  n,
			Mtime: f.Mtime.UTC(),
		})
	}

	if !stats.NewestMtime.IsZero() {
		stats.NewestMtime = stats.NewestMtime.UTC()
	}

	return FormatDigest(h.Sum(nil)), stats, nil
}

// HashDir walks a save directory on disk and computes its deterministic content_hash.
func HashDir(dirPath string) (string, SaveStats, error) {
	info, err := os.Stat(dirPath)
	if err != nil {
		return "", SaveStats{}, err
	}
	if !info.IsDir() {
		return "", SaveStats{}, fmt.Errorf("%q is not a directory", dirPath)
	}

	var sources []SourceFile
	err = filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if strings.EqualFold(d.Name(), "__MACOSX") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in save dir: %q", p)
		}
		rel, err := filepath.Rel(dirPath, p)
		if err != nil {
			return err
		}
		if ShouldIgnorePath(rel) {
			return nil
		}
		norm, err := NormalizeRelPath(rel)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		fullPath := p
		sources = append(sources, SourceFile{
			RelPath: norm,
			Size:    fi.Size(),
			Mtime:   fi.ModTime(),
			Open: func() (io.ReadCloser, error) {
				return os.Open(fullPath)
			},
		})
		return nil
	})
	if err != nil {
		return "", SaveStats{}, err
	}
	return ComputeFromSources(sources)
}

// HashZip computes the deterministic content_hash of an already canonical (flat) ZIP archive.
func HashZip(zipPath string) (string, SaveStats, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", SaveStats{}, err
	}
	defer r.Close()

	sources := make([]SourceFile, 0, len(r.File))
	for _, zf := range r.File {
		if zf.FileInfo().IsDir() || ShouldIgnorePath(zf.Name) {
			continue
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return "", SaveStats{}, fmt.Errorf("symlink not allowed in zip: %q", zf.Name)
		}
		norm, err := NormalizeRelPath(zf.Name)
		if err != nil {
			return "", SaveStats{}, err
		}
		entry := zf
		sources = append(sources, SourceFile{
			RelPath: norm,
			Size:    int64(entry.UncompressedSize64),
			Mtime:   entry.Modified,
			Open: func() (io.ReadCloser, error) {
				return entry.Open()
			},
		})
	}
	return ComputeFromSources(sources)
}
