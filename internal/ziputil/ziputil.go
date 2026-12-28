package ziputil

import (
	"archive/zip"
	"compress/flate"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"savehub/internal/adapter"
	"savehub/internal/hash"
	"savehub/internal/model"
)

const (
	DefaultMaxTotalBytes int64 = 512 << 20 // 512 MiB
	DefaultMaxFiles      int   = 10000

	WrapperTitleID  = "title_id"
	WrapperNANDPath = "nand_path"
	WrapperFlat     = "flat"
)

var (
	ErrInvalidZip          = errors.New("invalid zip archive")
	ErrPathTraversal       = errors.New("path traversal detected in zip")
	ErrSymlinkNotAllowed   = errors.New("symlink entries are not allowed in zip")
	ErrTooLarge            = errors.New("archive uncompressed size exceeds limit")
	ErrTooManyFiles        = errors.New("archive file count exceeds limit")
	ErrEmptyArchive        = errors.New("archive contains no valid save files")
	ErrMultipleTitlesInZip = errors.New("archive contains multiple distinct game TitleID directories")
	ErrTitleIDMismatch     = errors.New("archive TitleID does not match target game")
	ErrDuplicateEntry      = errors.New("archive contains duplicate file paths")
	ErrHashMismatch        = errors.New("extracted content hash does not match expected hash")

	nandPathRe = regexp.MustCompile(`^(?:.*/)?0000000000000000/[0-9A-Fa-f]{32}/([0-9A-Fa-f]{16})/(.+)$`)
)

// SanitizeOptions controls validation limits and optional TitleID verification.
type SanitizeOptions struct {
	MaxTotalBytes   int64
	MaxFiles        int
	ExpectedTitleID string
}

// SanitizedArchive holds metadata produced when normalizing a ZIP or directory into canonical flat form.
type SanitizedArchive struct {
	DetectedTitleID string
	WrapperType     string
	ContentHash     string
	FileCount       int
	TotalBytes      int64
	NewestMtime     time.Time
	Files           []model.FileEntry
}

type rawZipItem struct {
	entry   *zip.File
	rawPath string
	relPath string
}

// SanitizeZipFile inspects an uploaded ZIP archive, strips any supported Eden wrapper
// (<TitleID>/ or full NAND save prefix), checks for cross-game TitleID mismatches and security
// issues, writes a canonical flat zip.Store archive atomically to dstCanonicalZipPath, and computes
// its deterministic SHA-256 content_hash in a single streaming pass.
func SanitizeZipFile(srcZipPath, dstCanonicalZipPath string, opts SanitizeOptions) (*SanitizedArchive, error) {
	if opts.MaxTotalBytes <= 0 {
		opts.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = DefaultMaxFiles
	}

	zr, err := zip.OpenReader(srcZipPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}
	defer zr.Close()

	items := make([]rawZipItem, 0, len(zr.File))
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || hash.ShouldIgnorePath(zf.Name) {
			continue
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %q", ErrSymlinkNotAllowed, zf.Name)
		}
		norm, err := hash.NormalizeRelPath(zf.Name)
		if err != nil {
			return nil, fmt.Errorf("%w: %q (%v)", ErrPathTraversal, zf.Name, err)
		}
		items = append(items, rawZipItem{
			entry:   zf,
			rawPath: norm,
		})
		if len(items) > opts.MaxFiles {
			return nil, fmt.Errorf("%w: limit %d", ErrTooManyFiles, opts.MaxFiles)
		}
	}

	if len(items) == 0 {
		return nil, ErrEmptyArchive
	}

	detectedTitleID, wrapperType, err := stripWrapper(items)
	if err != nil {
		return nil, err
	}

	if opts.ExpectedTitleID != "" && detectedTitleID != "" {
		expectedUpper, normErr := adapter.NormalizeTitleID(opts.ExpectedTitleID)
		if normErr != nil {
			return nil, normErr
		}
		if detectedTitleID != expectedUpper {
			return nil, fmt.Errorf("%w: archive contains %s, expected %s", ErrTitleIDMismatch, detectedTitleID, expectedUpper)
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].relPath < items[j].relPath
	})

	seenLower := make(map[string]string, len(items))
	for _, it := range items {
		lower := strings.ToLower(it.relPath)
		if prev, exists := seenLower[lower]; exists {
			return nil, fmt.Errorf("%w: %q conflicts with %q", ErrDuplicateEntry, it.relPath, prev)
		}
		seenLower[lower] = it.relPath
	}

	if err := os.MkdirAll(filepath.Dir(dstCanonicalZipPath), 0o755); err != nil {
		return nil, err
	}

	tmpPath := dstCanonicalZipPath + ".tmp." + randomHex(6)
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	cleanupTmp := func() {
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
	}

	zw := zip.NewWriter(outFile)
	h := sha256.New()
	var totalBytes int64
	var newestMtime time.Time
	fileEntries := make([]model.FileEntry, 0, len(items))

	for _, it := range items {
		declaredSize := it.entry.UncompressedSize64
		if declaredSize > uint64(opts.MaxTotalBytes-totalBytes) {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: limit %d bytes", ErrTooLarge, opts.MaxTotalBytes)
		}

		hdr := &zip.FileHeader{
			Name:     it.relPath,
			Method:   zip.Store,
			Modified: it.entry.Modified,
		}
		ew, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, err
		}

		rc, err := it.entry.Open()
		if err != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: open %q: %v", ErrInvalidZip, it.entry.Name, err)
		}

		remaining := opts.MaxTotalBytes - totalBytes
		hash.WriteFileHeader(h, it.relPath, int64(declaredSize))
		n, copyErr := io.Copy(io.MultiWriter(ew, h), io.LimitReader(rc, remaining+1))
		closeErr := rc.Close()

		if copyErr != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: read %q: %v", ErrInvalidZip, it.entry.Name, copyErr)
		}
		if closeErr != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: verify %q: %v", ErrInvalidZip, it.entry.Name, closeErr)
		}
		if n > remaining {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: limit %d bytes", ErrTooLarge, opts.MaxTotalBytes)
		}
		if uint64(n) != declaredSize {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: entry %q declared %d bytes, actual %d", ErrInvalidZip, it.entry.Name, declaredSize, n)
		}

		totalBytes += n
		mtime := it.entry.Modified.UTC()
		if mtime.After(newestMtime) {
			newestMtime = mtime
		}
		fileEntries = append(fileEntries, model.FileEntry{
			Path:  it.relPath,
			Size:  n,
			Mtime: mtime,
		})
	}

	if err := zw.Close(); err != nil {
		cleanupTmp()
		return nil, err
	}
	if err := outFile.Sync(); err != nil {
		cleanupTmp()
		return nil, err
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := os.Rename(tmpPath, dstCanonicalZipPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	return &SanitizedArchive{
		DetectedTitleID: detectedTitleID,
		WrapperType:     wrapperType,
		ContentHash:     hash.FormatDigest(h.Sum(nil)),
		FileCount:       len(fileEntries),
		TotalBytes:      totalBytes,
		NewestMtime:     newestMtime,
		Files:           fileEntries,
	}, nil
}

func stripWrapper(items []rawZipItem) (string, string, error) {
	// 1. Check full/partial NAND path pattern: .../0000000000000000/<32-hex>/<16-hex>/<rest>
	nandMatched := 0
	nandTitles := make(map[string]struct{})
	nandStripped := make([]string, len(items))
	for i, it := range items {
		m := nandPathRe.FindStringSubmatch(it.rawPath)
		if m != nil {
			nandMatched++
			tid := strings.ToUpper(m[1])
			nandTitles[tid] = struct{}{}
			nandStripped[i] = m[2]
		}
	}
	if nandMatched == len(items) {
		if len(nandTitles) > 1 {
			return "", "", fmt.Errorf("%w: found %d titles in NAND path", ErrMultipleTitlesInZip, len(nandTitles))
		}
		var detected string
		for tid := range nandTitles {
			detected = tid
		}
		for i := range items {
			norm, err := hash.NormalizeRelPath(nandStripped[i])
			if err != nil {
				return "", "", fmt.Errorf("%w: %v", ErrPathTraversal, err)
			}
			items[i].relPath = norm
		}
		return detected, WrapperNANDPath, nil
	}

	// 2. Check top-level <16-hex TitleID>/ wrapper (verified Android Eden export format).
	titleWrappedCount := 0
	topTitles := make(map[string]struct{})
	titleStripped := make([]string, len(items))
	for i, it := range items {
		idx := strings.IndexByte(it.rawPath, '/')
		if idx > 0 {
			firstSeg := it.rawPath[:idx]
			rest := it.rawPath[idx+1:]
			if adapter.IsValidTitleID(firstSeg) && rest != "" {
				titleWrappedCount++
				topTitles[strings.ToUpper(firstSeg)] = struct{}{}
				titleStripped[i] = rest
			}
		}
	}
	if titleWrappedCount == len(items) {
		if len(topTitles) > 1 {
			return "", "", fmt.Errorf("%w: found %d distinct TitleID folders", ErrMultipleTitlesInZip, len(topTitles))
		}
		var detected string
		for tid := range topTitles {
			detected = tid
		}
		for i := range items {
			norm, err := hash.NormalizeRelPath(titleStripped[i])
			if err != nil {
				return "", "", fmt.Errorf("%w: %v", ErrPathTraversal, err)
			}
			items[i].relPath = norm
		}
		return detected, WrapperTitleID, nil
	}

	// Catch mixed archive containing multiple TitleID directories alongside stray files.
	if len(topTitles) > 1 {
		return "", "", fmt.Errorf("%w: found %d distinct TitleID folders", ErrMultipleTitlesInZip, len(topTitles))
	}

	// 3. Flat archive (no TitleID wrapper).
	for i := range items {
		items[i].relPath = items[i].rawPath
	}
	return "", WrapperFlat, nil
}

// PackDirToCanonicalZip packs a local save directory into a canonical flat zip.Store archive
// atomically at dstZipPath, returning its deterministic content_hash and file summary.
func PackDirToCanonicalZip(srcDir, dstZipPath string, maxTotalBytes int64) (*SanitizedArchive, error) {
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultMaxTotalBytes
	}
	info, err := os.Stat(srcDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a directory", srcDir)
	}

	type diskItem struct {
		relPath  string
		fullPath string
		size     int64
		mtime    time.Time
	}

	var items []diskItem
	err = filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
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
			return fmt.Errorf("%w: %q", ErrSymlinkNotAllowed, p)
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if hash.ShouldIgnorePath(rel) {
			return nil
		}
		norm, err := hash.NormalizeRelPath(rel)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		items = append(items, diskItem{
			relPath:  norm,
			fullPath: p,
			size:     fi.Size(),
			mtime:    fi.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrEmptyArchive
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].relPath < items[j].relPath
	})

	if err := os.MkdirAll(filepath.Dir(dstZipPath), 0o755); err != nil {
		return nil, err
	}
	tmpPath := dstZipPath + ".tmp." + randomHex(6)
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	cleanupTmp := func() {
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
	}

	zw := zip.NewWriter(outFile)
	h := sha256.New()
	var totalBytes int64
	var newestMtime time.Time
	entries := make([]model.FileEntry, 0, len(items))

	for _, it := range items {
		if totalBytes+it.size > maxTotalBytes {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("%w: limit %d bytes", ErrTooLarge, maxTotalBytes)
		}

		hdr := &zip.FileHeader{
			Name:     it.relPath,
			Method:   zip.Store,
			Modified: it.mtime,
		}
		ew, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, err
		}
		f, err := os.Open(it.fullPath)
		if err != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, err
		}
		hash.WriteFileHeader(h, it.relPath, it.size)
		n, copyErr := io.Copy(io.MultiWriter(ew, h), f)
		closeErr := f.Close()
		if copyErr != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, copyErr
		}
		if closeErr != nil {
			_ = zw.Close()
			cleanupTmp()
			return nil, closeErr
		}
		if n != it.size {
			_ = zw.Close()
			cleanupTmp()
			return nil, fmt.Errorf("file %q changed during read: expected %d, read %d", it.relPath, it.size, n)
		}

		totalBytes += n
		if it.mtime.After(newestMtime) {
			newestMtime = it.mtime
		}
		entries = append(entries, model.FileEntry{
			Path:  it.relPath,
			Size:  n,
			Mtime: it.mtime,
		})
	}

	if err := zw.Close(); err != nil {
		cleanupTmp()
		return nil, err
	}
	if err := outFile.Sync(); err != nil {
		cleanupTmp()
		return nil, err
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := os.Rename(tmpPath, dstZipPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	return &SanitizedArchive{
		WrapperType: WrapperFlat,
		ContentHash: hash.FormatDigest(h.Sum(nil)),
		FileCount:   len(entries),
		TotalBytes:  totalBytes,
		NewestMtime: newestMtime,
		Files:       entries,
	}, nil
}

// StreamDownloadZip writes a canonical Vault ZIP to w in the requested download format:
//   - model.FormatFlat: entries stay flat at ZIP root (for Steam Deck Agent & Eden SaveHub native client)
//   - model.FormatEdenAndroid: wraps every entry under "<TITLE_ID>/" (for manual Eden Android import)
//
// Both formats stream with Deflate (BestSpeed) rather than Go's streaming zip.Store because Go sets
// bit 3 (data descriptor) with compressedSize=0 in the local header, which breaks Java/Android
// ZipInputStream (causing either ZipException or 0-byte reads).
func StreamDownloadZip(canonicalZipPath, format, titleID string, w io.Writer) error {
	if format == "" {
		format = model.FormatFlat
	}
	if format != model.FormatFlat && format != model.FormatEdenAndroid {
		return fmt.Errorf("unsupported download format: %q", format)
	}

	prefix := ""
	if format == model.FormatEdenAndroid {
		normTID, err := adapter.NormalizeTitleID(titleID)
		if err != nil {
			return err
		}
		prefix = normTID + "/"
	}

	zr, err := zip.OpenReader(canonicalZipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	zw := zip.NewWriter(w)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, flate.BestSpeed)
	})
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || hash.ShouldIgnorePath(zf.Name) {
			continue
		}
		norm, err := hash.NormalizeRelPath(zf.Name)
		if err != nil {
			_ = zw.Close()
			return err
		}
		hdr := &zip.FileHeader{
			Name:     prefix + norm,
			Method:   zip.Deflate,
			Modified: zf.Modified,
		}
		ew, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			_ = zw.Close()
			return err
		}
		_, copyErr := io.Copy(ew, rc)
		closeErr := rc.Close()
		if copyErr != nil {
			_ = zw.Close()
			return copyErr
		}
		if closeErr != nil {
			_ = zw.Close()
			return closeErr
		}
	}
	return zw.Close()
}

// ExtractAtomically extracts a canonical flat ZIP to a staging directory on the same parent,
// verifies its deterministic content_hash (if expectedHash != ""), backs up any existing targetDir
// to backupDir (keeping up to maxBackups), and atomically swaps the directory into place.
func ExtractAtomically(canonicalZipPath, targetDir, backupDir, expectedHash string, maxBackups int) error {
	parentDir := filepath.Dir(targetDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}

	stagingDir := filepath.Join(parentDir, ".savehub-staging-"+randomHex(6))
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return err
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	zr, err := zip.OpenReader(canonicalZipPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}
	defer zr.Close()

	extractedCount := 0
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || hash.ShouldIgnorePath(zf.Name) {
			continue
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %q", ErrSymlinkNotAllowed, zf.Name)
		}
		norm, err := hash.NormalizeRelPath(zf.Name)
		if err != nil {
			return fmt.Errorf("%w: %q", ErrPathTraversal, zf.Name)
		}
		dstPath := filepath.Join(stagingDir, filepath.FromSlash(norm))
		if !isSubPath(stagingDir, dstPath) {
			return fmt.Errorf("%w: %q escapes staging root", ErrPathTraversal, zf.Name)
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeRC := rc.Close()
		closeOut := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeRC != nil {
			return closeRC
		}
		if closeOut != nil {
			return closeOut
		}
		if !zf.Modified.IsZero() {
			_ = os.Chtimes(dstPath, zf.Modified, zf.Modified)
		}
		extractedCount++
	}

	if extractedCount == 0 {
		return ErrEmptyArchive
	}

	if expectedHash != "" {
		actualHash, _, err := hash.HashDir(stagingDir)
		if err != nil {
			return err
		}
		if actualHash != expectedHash {
			return fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, expectedHash, actualHash)
		}
	}

	// Backup existing target directory if present and non-empty.
	hadExisting := false
	if st, err := os.Stat(targetDir); err == nil && st.IsDir() {
		hadExisting = true
		if backupDir != "" {
			if err := backupDirAsZip(targetDir, backupDir, maxBackups); err != nil && !errors.Is(err, ErrEmptyArchive) {
				return fmt.Errorf("backup existing save dir: %w", err)
			}
		}
	}

	var oldDir string
	if hadExisting {
		oldDir = filepath.Join(parentDir, ".savehub-old-"+randomHex(6))
		if err := os.Rename(targetDir, oldDir); err != nil {
			return fmt.Errorf("move old save dir aside: %w", err)
		}
	}

	if err := os.Rename(stagingDir, targetDir); err != nil {
		if oldDir != "" {
			_ = os.Rename(oldDir, targetDir)
		}
		return fmt.Errorf("swap staging dir into place: %w", err)
	}
	cleanupStaging = false

	if oldDir != "" {
		_ = os.RemoveAll(oldDir)
	}
	return nil
}

func backupDirAsZip(srcDir, backupDir string, maxBackups int) error {
	if maxBackups <= 0 {
		maxBackups = 5
	}
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return err
	}
	name := time.Now().Format("20060102_150405") + "_" + randomHex(2) + ".zip"
	dst := filepath.Join(backupDir, name)
	if _, err := PackDirToCanonicalZip(srcDir, dst, DefaultMaxTotalBytes); err != nil {
		return err
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return nil
	}
	var zips []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			zips = append(zips, e.Name())
		}
	}
	sort.Strings(zips)
	for len(zips) > maxBackups {
		_ = os.Remove(filepath.Join(backupDir, zips[0]))
		zips = zips[1:]
	}
	return nil
}

func isSubPath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
