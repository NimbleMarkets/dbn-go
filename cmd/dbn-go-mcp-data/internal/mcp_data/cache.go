// Copyright (c) 2025 Neomantra Corp

package mcp_data

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/file"
	"github.com/relvacode/iso8601"
	"nimbleterminal.dev/ntduckbox"
)

// safeNameChars matches the characters allowed in dataset names (e.g. XNAS.ITCH)
// and schema names (e.g. ohlcv-1d): alphanumeric, dot, hyphen, and underscore.
var safeNameChars = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// isSafeName reports whether name is a valid dataset or schema name that is
// safe to use as a cache directory name. "." and ".." pass the character
// check but are directory references, not names, so they are rejected.
func isSafeName(name string) bool {
	return name != "." && name != ".." && safeNameChars.MatchString(name)
}

// cacheRelSchemaDir returns dir relative to cacheDir if dir is {cacheDir}/{dataset}/{schema}.
func cacheRelSchemaDir(dir string, cacheDir string) (string, bool) {
	rel, err := filepath.Rel(cacheDir, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || !isSafeName(parts[0]) || !isSafeName(parts[1]) {
		return "", false
	}
	return rel, true
}

// cacheRelFilePath returns filePath relative to cacheDir if it is a file directly
// inside {cacheDir}/{dataset}/{schema}.
func cacheRelFilePath(filePath string, cacheDir string) (string, bool) {
	rel, err := filepath.Rel(cacheDir, filePath)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 || !isSafeName(parts[0]) || !isSafeName(parts[1]) || parts[2] == "" || parts[2] == "." || parts[2] == ".." {
		return "", false
	}
	return rel, true
}

// isRealSchemaDirInRoot reports whether relSchemaDir ({dataset}/{schema}) and its
// parent {dataset} are real directories (not symlinks) within root.
func isRealSchemaDirInRoot(root *os.Root, relSchemaDir string) bool {
	datasetDir := filepath.Dir(relSchemaDir)
	if info, err := root.Lstat(datasetDir); err != nil || !info.IsDir() {
		return false
	}
	if info, err := root.Lstat(relSchemaDir); err != nil || !info.IsDir() {
		return false
	}
	return true
}

// sqlLiteral escapes a string for use as a SQL string literal,
// preventing SQL injection via embedded single quotes.
func sqlLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// cacheParquetOptions is how the cache writes its Parquet files. The files of
// a schema are read as one table, so each has the columns of DBN version 3
// whatever version its download was in; file.ParquetGroupNodeForDbnSchema is
// their schema.
var cacheParquetOptions = []file.ParquetOption{file.ParquetUpgradeToV3()}

// schemaSupportsParquet returns true if the schema can be converted to parquet.
func schemaSupportsParquet(schema dbn.Schema) bool {
	return file.ParquetGroupNodeForDbnSchema(schema) != nil
}

// normalizeDateForFilename strips hyphens and colons from date strings for filesystem-safe names.
// e.g. "2024-01-15" -> "20240115", "2024-01-15T09:30:00Z" -> "20240115T093000Z"
func normalizeDateForFilename(s string) string {
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, ":", "")
	return s
}

// cacheParquetPath returns the parquet file path for a cache entry.
// Format: {symbols}__{stype_in}__{stype_out}__{start}__{end}.parquet
// If the filename exceeds 200 chars, symbols are truncated and a hash suffix is added.
//
// symbols, start and end are caller-supplied text, so they are encoded with
// file.SafePathComponent: the result is always a single file name directly
// under {cacheDir}/{dataset}/{schema}. dataset and schema must already be
// validated names.
func (s *Server) cacheParquetPath(dataset, schema, symbols, stypeIn, stypeOut, start, end string) string {
	return filepath.Join(s.cacheDir, dataset, schema, cacheFilename(symbols, stypeIn, stypeOut, start, end, false))
}

// legacy selects the filename encoding used through v0.11.0. Callers must check
// that a legacy filename is a single path component before accessing it.
func cacheFilename(symbols, stypeIn, stypeOut, start, end string, legacy bool) string {
	startNorm, endNorm := normalizeDateForFilename(start), normalizeDateForFilename(end)
	rawSymbols := symbols
	if !legacy {
		symbols = file.SafePathComponent(symbols)
		startNorm = file.SafePathComponent(startNorm)
		endNorm = file.SafePathComponent(endNorm)
	}

	// Build filename: {symbols}__{stype_in}__{stype_out}__{start}__{end}
	name := fmt.Sprintf("%s__%s__%s__%s__%s", symbols, stypeIn, stypeOut, startNorm, endNorm)

	const maxLen = 200
	if len(name)+len(".parquet") > maxLen {
		// Truncate symbols and append hash
		h := sha256.Sum256([]byte(rawSymbols + "|" + stypeIn + "|" + stypeOut + "|" + start + "|" + end))
		hash8 := fmt.Sprintf("%x", h[:4])
		suffix := fmt.Sprintf("__%s__%s__%s__%s__%s", stypeIn, stypeOut, startNorm, endNorm, hash8)
		// Count how many symbols we can fit
		symParts := strings.Split(symbols, ",")
		budget := maxLen - len(suffix) - len(".parquet")
		var truncSymbols string
		for i := range symParts {
			candidate := strings.Join(symParts[:i+1], ",")
			extra := fmt.Sprintf("+%dmore", len(symParts)-i-1)
			if len(candidate)+len(extra) > budget && i > 0 {
				truncSymbols = strings.Join(symParts[:i], ",") + fmt.Sprintf("+%dmore", len(symParts)-i)
				break
			}
		}
		if truncSymbols == "" {
			truncSymbols = symParts[0]
			if len(symParts) > 1 {
				truncSymbols += fmt.Sprintf("+%dmore", len(symParts)-1)
			}
		}
		name = truncSymbols + suffix
	}

	return name + ".parquet"
}

// CacheManifest is the sidecar JSON manifest written alongside each cached parquet file.
type CacheManifest struct {
	Symbols     []string `json:"symbols"`
	StypeIn     string   `json:"stype_in"`
	StypeOut    string   `json:"stype_out"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	FetchedAt   string   `json:"fetched_at"`
	RecordCount int64    `json:"record_count"`
	Cost        float64  `json:"cost"`
	// ParquetWriterVersion is file.ParquetWriterVersion as of when the Parquet
	// file was written. Zero means v0.11.0 or earlier, which did not record it.
	ParquetWriterVersion int `json:"parquet_writer_version,omitempty"`
	// DbnSHA256 is the hex SHA-256 of the DBN file retained beside the Parquet
	// file (see dbnPath). Empty when no DBN was kept.
	DbnSHA256 string `json:"dbn_sha256,omitempty"`
	// Partial is true when Databento served only part of what was asked, and
	// Warnings are its notices about the request, which usually say why.
	Partial  bool     `json:"partial,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// dbnPath returns the path of the retained zstd DBN source for a given
// .parquet path. The Parquet file is derived from it and can be rebuilt.
func dbnPath(parquetPath string) string {
	return strings.TrimSuffix(parquetPath, ".parquet") + ".dbn.zst"
}

// manifestPath returns the .json sidecar path for a given .parquet path.
func manifestPath(parquetPath string) string {
	return strings.TrimSuffix(parquetPath, ".parquet") + ".json"
}

// writeManifest writes a sidecar JSON manifest alongside a parquet cache file.
func writeManifest(parquetPath string, m CacheManifest) error {
	m.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath(parquetPath), data, 0644)
}

// writeManifestInRoot writes a sidecar JSON manifest rooted at root.
func writeManifestInRoot(root *os.Root, relParquetPath string, m CacheManifest) error {
	if m.FetchedAt == "" {
		m.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicCacheWrite(root, manifestPath(relParquetPath), 0644, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// readManifest reads a sidecar JSON manifest for a parquet cache file.
// Returns nil if the manifest does not exist or cannot be parsed.
func readManifest(parquetPath string) *CacheManifest {
	data, err := os.ReadFile(manifestPath(parquetPath))
	if err != nil {
		return nil
	}
	var m CacheManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	return &m
}

// readManifestInRoot reads a sidecar JSON manifest rooted at root.
func readManifestInRoot(root *os.Root, relParquetPath string) *CacheManifest {
	data, err := root.ReadFile(manifestPath(relParquetPath))
	if err != nil {
		return nil
	}
	var m CacheManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	return &m
}

// writeCacheParquet writes sourceFile as Parquet to parquetPath using filesystem
// operations rooted at s.cacheDir, refusing to follow symlinks outside the cache.
func (s *Server) writeCacheParquet(sourceFile string, forceZstdInput bool, parquetPath string, newEntry *CacheManifest) error {
	relParquet, ok := cacheRelFilePath(parquetPath, s.cacheDir)
	if !ok {
		return fmt.Errorf("refusing to write cache file outside cache dir: %s", parquetPath)
	}
	if err := os.MkdirAll(s.cacheDir, 0755); err != nil {
		return fmt.Errorf("failed to create cache dir: %w", err)
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return fmt.Errorf("failed to open cache root: %w", err)
	}
	defer root.Close()

	relSchemaDir := filepath.Dir(relParquet)
	if err := root.MkdirAll(relSchemaDir, 0755); err != nil {
		return fmt.Errorf("failed to create schema cache dir: %w", err)
	}
	if !isRealSchemaDirInRoot(root, relSchemaDir) {
		return fmt.Errorf("refusing to write through symlinked cache directory: %s", relSchemaDir)
	}
	replacing := false // a data file is already at the path
	if info, err := root.Lstat(relParquet); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular cache file: %s", relParquet)
		}
		replacing = true
	}

	setAside := "" // where the unverified file that was at the path now is
	err = atomicCacheWrite(root, relParquet, 0666, func(w io.Writer) error {
		if err := file.WriteDbnFileToParquetWriter(sourceFile, forceZstdInput, w, cacheParquetOptions...); err != nil {
			return err
		}
		switch {
		case newEntry == nil:
			return nil
		case replacing:
			// Nothing verifies the file at the path: several queries can
			// share a file name, so it may be another query's only copy.
			// It is kept, out of the views, not overwritten.
			var err error
			setAside, err = setAsideUnverified(root, relParquet)
			return err
		default:
			// Publish the identity before the new parquet becomes visible. An
			// interrupted fetch can leave a sidecar, which lookups ignore without data.
			return writeManifestInRoot(root, relParquet, *newEntry)
		}
	})
	if err != nil {
		if setAside != "" {
			// The replacement failed, so put the old file back as it was.
			_ = renameCacheFile(root, setAside, relParquet)
		}
		return err
	}
	if setAside == "" {
		return nil
	}
	// A manifest written before the new data was in place would vouch for the
	// old data if the replacement failed, so it is written only now.
	return writeManifestInRoot(root, relParquet, *newEntry)
}

// setAsideUnverified renames the Parquet file at path, inside root, so that
// its name ends in unverifiedSuffix, and returns the new path. The file is
// kept but no longer matches the views' "*.parquet". An earlier file that was
// set aside under the same name is not replaced.
func setAsideUnverified(root *os.Root, path string) (string, error) {
	for n := 1; n <= maxSetAside; n++ {
		aside := path + unverifiedSuffix
		if n > 1 {
			aside += "-" + strconv.Itoa(n)
		}
		if _, err := root.Lstat(aside); errors.Is(err, os.ErrNotExist) {
			return aside, renameCacheFile(root, path, aside)
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("too many files set aside for %q", path)
}

// maxSetAside is the highest number setAsideUnverified appends to a name.
const maxSetAside = 1000

// isSetAsideName reports whether name is one that setAsideUnverified
// generates: "x.parquet.unverified", or that followed by "-2" up to
// "-1000". The last occurrence of the suffix is the one that counts, since a
// symbol can contain it. Other files that merely contain the suffix are not
// the cache's.
func isSetAsideName(name string) bool {
	const marker = ".parquet" + unverifiedSuffix
	i := strings.LastIndex(name, marker)
	if i <= 0 {
		return false
	}
	rest := name[i+len(marker):]
	if rest == "" {
		return true
	}
	digits, ok := strings.CutPrefix(rest, "-")
	if !ok {
		return false
	}
	n, err := strconv.Atoi(digits)
	// Itoa rules out forms the writer never produces, such as "02" and "+2".
	return err == nil && n >= 2 && n <= maxSetAside && strconv.Itoa(n) == digits
}

// writeCacheDbn keeps a copy of the zstd DBN in sourceFile beside parquetPath
// (see dbnPath) and returns its hex SHA-256. The Parquet file is a conversion
// of this data, so keeping it lets a later Parquet writer rebuild the cache
// entry without fetching, and paying for, the data again.
func (s *Server) writeCacheDbn(sourceFile string, parquetPath string) (string, error) {
	relParquet, ok := cacheRelFilePath(parquetPath, s.cacheDir)
	if !ok {
		return "", fmt.Errorf("refusing to write cache file outside cache dir: %s", parquetPath)
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return "", fmt.Errorf("failed to open cache root: %w", err)
	}
	defer root.Close()

	if relSchemaDir := filepath.Dir(relParquet); !isRealSchemaDirInRoot(root, relSchemaDir) {
		return "", fmt.Errorf("refusing to write through symlinked cache directory: %s", relSchemaDir)
	}
	relDbn := dbnPath(relParquet)
	if info, err := root.Lstat(relDbn); err == nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("refusing to overwrite non-regular cache file: %s", relDbn)
	}

	src, err := os.Open(sourceFile)
	if err != nil {
		return "", err
	}
	defer src.Close()

	h := sha256.New()
	err = atomicCacheWrite(root, relDbn, 0666, func(w io.Writer) error {
		_, err := io.Copy(io.MultiWriter(w, h), src)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// rebuildStaleParquet rewrites every cached Parquet file whose manifest names
// a different file.ParquetWriterVersion, converting again from the DBN kept
// beside it. Entries without a retained DBN (all of those from v0.11.0) are
// left as they are. Failures are logged and leave the existing file in place.
func (s *Server) rebuildStaleParquet() {
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return
	}
	defer root.Close()

	datasets, _ := readDirInRoot(root, ".")
	for _, ds := range datasets {
		if !ds.IsDir() || !isSafeName(ds.Name()) {
			continue
		}
		schemas, _ := readDirInRoot(root, ds.Name())
		for _, sc := range schemas {
			relDir := filepath.Join(ds.Name(), sc.Name())
			if !sc.IsDir() || !isSafeName(sc.Name()) || !isRealSchemaDirInRoot(root, relDir) {
				continue
			}
			files, _ := readDirInRoot(root, relDir)
			for _, f := range files {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".parquet") {
					continue
				}
				relParquet := filepath.Join(relDir, f.Name())
				m := readManifestInRoot(root, relParquet)
				if m == nil || m.ParquetWriterVersion == file.ParquetWriterVersion || m.DbnSHA256 == "" {
					continue
				}
				err := rebuildParquetFromDbn(root, relParquet, *m)
				if s.Logger == nil {
					continue
				}
				if err != nil {
					s.Logger.Warn("failed to rebuild stale cache parquet", "file", relParquet, "error", err)
				} else {
					s.Logger.Info("rebuilt stale cache parquet from retained DBN", "file", relParquet,
						"from_version", m.ParquetWriterVersion, "to_version", file.ParquetWriterVersion)
				}
			}
		}
	}
}

// rebuildParquetFromDbn replaces relParquet with a fresh conversion of its
// retained DBN, provided that DBN still has the hash recorded in m.
func rebuildParquetFromDbn(root *os.Root, relParquet string, m CacheManifest) error {
	if info, err := root.Lstat(relParquet); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular cache file: %s", relParquet)
	}
	relDbn := dbnPath(relParquet)
	if info, err := root.Lstat(relDbn); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("no retained DBN at %s", relDbn)
	}
	src, err := root.Open(relDbn)
	if err != nil {
		return err
	}
	defer src.Close()

	// Check the hash before converting: a truncated or mismatched DBN must
	// not replace a Parquet file that is still good.
	h := sha256.New()
	if _, err := io.Copy(h, src); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != m.DbnSHA256 {
		return fmt.Errorf("retained DBN %s does not match its manifest hash", relDbn)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}

	err = atomicCacheWrite(root, relParquet, 0666, func(w io.Writer) error {
		return file.WriteDbnReaderToParquetWriter(src, true, w, cacheParquetOptions...)
	})
	if err != nil {
		return err
	}
	m.ParquetWriterVersion = file.ParquetWriterVersion
	return writeManifestInRoot(root, relParquet, m)
}

func atomicCacheWrite(root *os.Root, dst string, perm os.FileMode, write func(io.Writer) error) error {
	tmp := filepath.Join(filepath.Dir(dst), ".cache-"+rand.Text()+".tmp")
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	writeErr := write(f)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return renameCacheFile(root, tmp, dst)
}

// renameCacheFile moves a finished temporary file into place. It is a
// variable so that tests can make the move fail.
var renameCacheFile = (*os.Root).Rename

// unverifiedSuffix is appended to the name of a Parquet file that is set
// aside because nothing shows which query wrote it. The name no longer ends
// in ".parquet", so the file is kept on disk but left out of the views.
const unverifiedSuffix = ".unverified"

// writeCacheManifest writes a sidecar JSON manifest for parquetPath using
// filesystem operations rooted at s.cacheDir.
func (s *Server) writeCacheManifest(parquetPath string, m CacheManifest) error {
	relParquet, ok := cacheRelFilePath(parquetPath, s.cacheDir)
	if !ok {
		return fmt.Errorf("refusing to write manifest outside cache dir: %s", parquetPath)
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return fmt.Errorf("failed to open cache root: %w", err)
	}
	defer root.Close()

	relSchemaDir := filepath.Dir(relParquet)
	if !isRealSchemaDirInRoot(root, relSchemaDir) {
		return fmt.Errorf("refusing to write manifest through symlinked cache directory: %s", relSchemaDir)
	}
	relManifest := manifestPath(relParquet)
	if info, err := root.Lstat(relManifest); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular manifest file: %s", relManifest)
	}
	return writeManifestInRoot(root, relParquet, m)
}

// normalizedQuery orders the symbols and fills the default output symbology
// omitted by older manifests.
func (m CacheManifest) normalizedQuery() CacheManifest {
	m.Symbols = slices.Sorted(slices.Values(m.Symbols))
	if m.StypeOut == "" {
		m.StypeOut = dbn.SType_InstrumentId.String()
	}
	return m
}

func (m CacheManifest) sameQuery(other CacheManifest) bool {
	return m.StypeIn == other.StypeIn && m.StypeOut == other.StypeOut &&
		sameInstant(m.Start, other.Start) && sameInstant(m.End, other.End) && slices.Equal(m.Symbols, other.Symbols)
}

// sameInstant reports whether two start or end strings name the same time.
// Different spellings of one instant, such as the offsets "+01:00" and
// "+0100", can map to the same cache file name.
func sameInstant(a, b string) bool {
	if a == b {
		return true
	}
	ta, errA := iso8601.ParseString(a)
	tb, errB := iso8601.ParseString(b)
	return errA == nil && errB == nil && ta.Equal(tb)
}

func (m CacheManifest) filename(legacy bool) string {
	return cacheFilename(strings.Join(m.Symbols, ","), m.StypeIn, m.StypeOut, m.Start, m.End, legacy)
}

// errUnverifiedEntry marks a cache file whose manifest is missing or
// incomplete, so the query that produced it is unknown.
var errUnverifiedEntry = errors.New("cannot verify query identity")

// verifiesQuery reports whether the manifest, which may be nil, records the
// query that produced its file.
func (m *CacheManifest) verifiesQuery() bool {
	return m != nil && len(m.Symbols) > 0 && m.StypeIn != "" && m.Start != "" && m.End != ""
}

// entryManifest distinguishes a missing data file from one whose ownership
// cannot be verified (errUnverifiedEntry). Never report the latter as a hit,
// and replace it only when the caller explicitly forces a refetch.
func entryManifest(root *os.Root, path string) (*CacheManifest, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("non-regular cache entry %q", path)
	}
	m := readManifestInRoot(root, path)
	if !m.verifiesQuery() {
		return nil, fmt.Errorf("%w for cache entry %q: missing or invalid manifest", errUnverifiedEntry, path)
	}
	q := m.normalizedQuery()
	return &q, nil
}

// promoteLegacy moves a verified legacy file to its encoded name. If another
// literal percent-encoded symbol occupies that name, move its file first.
func promoteLegacy(root *os.Root, src string, owner CacheManifest, moving map[string]bool) error {
	dst := owner.filename(false)
	if !filepath.IsLocal(dst) || filepath.Base(dst) != dst || src != owner.filename(true) || src == dst || moving[src] {
		return fmt.Errorf("conflicting cache entry at %q", src)
	}
	moving[src] = true
	existing, err := entryManifest(root, dst)
	if err != nil {
		return err
	}
	if existing != nil && !owner.sameQuery(*existing) {
		if err := promoteLegacy(root, dst, *existing, moving); err != nil {
			return err
		}
		existing = nil
	}
	if existing == nil {
		// Publish the identity before moving the data. A failed rename leaves
		// the original pair available for retry.
		if err := writeManifestInRoot(root, dst, owner); err != nil {
			return err
		}
		if err := root.Rename(src, dst); err != nil {
			return err
		}
		// Legacy entries have no retained DBN; move one along if it exists.
		_ = root.Rename(dbnPath(src), dbnPath(dst))
	} else {
		if err := root.Remove(src); err != nil {
			return err
		}
		_ = root.Remove(dbnPath(src))
	}
	return root.Remove(manifestPath(src))
}

// lookupCacheEntry touches only the requested filename and its precise legacy
// counterpart. The caller holds s.mu while moving pairs or publishing a fetch.
//
// A file at either name without a usable manifest normally fails the lookup
// with errUnverifiedEntry. When replaceUnverified is set (a forced refetch),
// such a file is reported as a miss instead, so the caller overwrites the
// requested name; an unverified file at the legacy name is left untouched.
//
// Once the requested name holds a verified entry, an unverified file at the
// legacy name no longer fails the lookup. It is set aside (see
// setAsideUnverified) so that the views do not count its rows as well.
//
// The reverse case needs no refetch either: when the legacy name holds a
// verified entry for the query, an unverified file at the requested name is
// set aside and the verified entry is moved to the requested name.
func (s *Server) lookupCacheEntry(path string, want CacheManifest, replaceUnverified bool) (os.FileInfo, error) {
	rel, ok := cacheRelFilePath(path, s.cacheDir)
	if !ok {
		return nil, fmt.Errorf("invalid cache path %q", path)
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir := filepath.Dir(rel)
	schema, err := root.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer schema.Close()
	if !isRealSchemaDirInRoot(root, dir) {
		return nil, fmt.Errorf("refusing symlinked cache directory %q", dir)
	}
	// A view can name the directory's files one by one, so the views are
	// rebuilt after a file is renamed, even if the renaming then failed.
	moved := false
	defer func() {
		if moved {
			_ = s.refreshViews()
		}
	}()
	name := filepath.Base(rel)
	existing, err := entryManifest(schema, name)
	// An unverified file at the requested name does not end the lookup yet:
	// a verified entry for the query may sit at its legacy name.
	var unverified error
	if errors.Is(err, errUnverifiedEntry) {
		unverified, existing, err = err, nil, nil
	}
	if err != nil {
		return nil, err
	}
	if existing != nil && !want.sameQuery(*existing) {
		moved = true
		if err := promoteLegacy(schema, name, *existing, make(map[string]bool)); err != nil {
			return nil, err
		}
		existing = nil
	}

	legacy := want.filename(true)
	if legacy != name && filepath.IsLocal(legacy) && filepath.Base(legacy) == legacy {
		// A literal legacy name may belong to a different already-encoded
		// query. Only migrate a candidate with a matching sidecar.
		owner, err := entryManifest(schema, legacy)
		if errors.Is(err, errUnverifiedEntry) && (existing != nil || replaceUnverified) {
			// The requested name holds, or is about to get, the verified
			// entry, so the unverified file does not decide this lookup.
			if existing != nil {
				// The file may be an old copy of this query's data, which the
				// view would then count twice. Its name does not prove that:
				// several queries can share a legacy name. So it is kept, out
				// of the views, not deleted.
				moved = true
				aside, err := setAsideUnverified(schema, legacy)
				if err != nil {
					return nil, err
				}
				if s.Logger != nil {
					s.Logger.Warn("set aside unverified cache file", "file", legacy, "as", aside)
				}
			}
			owner, err = nil, nil
		}
		if err != nil {
			if unverified != nil && errors.Is(err, errUnverifiedEntry) {
				err = unverified // report the requested name, not the legacy one
			}
			return nil, err
		}
		if owner != nil && want.sameQuery(*owner) {
			moved = true
			if unverified != nil {
				// The verified entry takes the requested name. The unverified
				// file there is kept, out of the views. promoteLegacy would
				// otherwise stop at it, even for a forced fetch.
				aside, err := setAsideUnverified(schema, name)
				if err != nil {
					return nil, err
				}
				if s.Logger != nil {
					s.Logger.Warn("set aside unverified cache file", "file", name, "as", aside)
				}
				unverified = nil
			}
			if err := promoteLegacy(schema, legacy, *owner, make(map[string]bool)); err != nil {
				return nil, err
			}
			existing = owner
		}
	}
	if unverified != nil && !replaceUnverified {
		return nil, unverified
	}
	if existing == nil {
		return nil, nil
	}
	return schema.Stat(name)
}

const (
	defaultQueryRows = 10_000
	maxQueryRows     = 100_000
	maxQueryChars    = 10_000_000
)

// InitCache opens an in-memory ntduckbox.DB and registers views for any existing cached parquet files.
func (s *Server) InitCache() error {
	if err := os.MkdirAll(s.cacheDir, 0755); err != nil {
		return fmt.Errorf("failed to create cache dir: %w", err)
	}
	absCacheDir, err := filepath.Abs(s.cacheDir)
	if err != nil {
		return fmt.Errorf("failed to resolve cache dir: %w", err)
	}
	if evalDir, err := filepath.EvalSymlinks(absCacheDir); err == nil {
		absCacheDir = evalDir
	}
	s.cacheDir = absCacheDir

	box, err := ntduckbox.Open(ntduckbox.Options{
		Path:         ":memory:",
		AllowedDirs:  []string{s.cacheDir},
		MaxRows:      maxQueryRows,
		MaxChars:     maxQueryChars,
		QueryTimeout: 30 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("failed to open ntduckbox: %w", err)
	}
	s.box = box
	s.queryGate = make(chan struct{}, 1)

	s.rebuildStaleParquet()
	return s.refreshViews()
}

// defaultQueryWait bounds how long a query_cache call waits for an in-flight
// query to finish before telling the caller to retry.
const defaultQueryWait = 5 * time.Second

// acquireQuery takes the query gate or returns a busy error after queryWait.
// The caller must call releaseQuery on success.
func (s *Server) acquireQuery(ctx context.Context) error {
	wait := s.queryWait
	if wait <= 0 {
		wait = defaultQueryWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case s.queryGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("another query_cache call is still running (waited %s); retry shortly, or simplify the other query", wait)
	}
}

func (s *Server) releaseQuery() { <-s.queryGate }

// Close closes the ntduckbox DuckDB connection.
func (s *Server) Close() error {
	if s.box != nil {
		err := s.box.Close()
		s.box = nil
		return err
	}
	return nil
}

// refreshViews scans CacheDir for {dataset}/{schema}/*.parquet directories
// and updates the managed views in ntduckbox.DB.
//
// The views are replaced in one transaction, so a single directory that DuckDB
// cannot bind (a corrupt or foreign .parquet file, say) would otherwise leave
// the server with no views at all. Such directories are identified, logged,
// reported by list_cache and describe_cache, and left out.
func (s *Server) refreshViews() error {
	if s.box == nil {
		return nil
	}
	ctx := context.Background()
	raw, broken := s.scanRawViews()
	if s.Logger != nil {
		for viewName, reason := range broken {
			s.Logger.Warn("skipping unreadable cache view", "view", viewName, "error", reason)
		}
	}

	err := s.box.SetAllViews(ctx, s.viewSet(raw))
	if err != nil {
		probed := len(raw)
		for viewName, v := range raw {
			_, schema, _ := strings.Cut(viewName, "/")
			probe := aliasSelectSQL("("+v.selectSQL()+")", schema) + " LIMIT 0"
			if _, probeErr := s.box.Query(ctx, probe); probeErr != nil {
				reason, _, _ := strings.Cut(strings.TrimSpace(probeErr.Error()), "\n")
				broken[viewName] = reason
				delete(raw, viewName)
				if s.Logger != nil {
					s.Logger.Warn("skipping unreadable cache view", "view", viewName, "error", reason)
				}
			}
		}
		// Set the views again only if the probes found one to leave out.
		if len(raw) < probed {
			err = s.box.SetAllViews(ctx, s.viewSet(raw))
		}
	}
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("failed to refresh cache views", "error", err)
		}
		return err
	}

	s.viewErrMu.Lock()
	s.viewErrs = broken
	s.viewErrMu.Unlock()
	return nil
}

// viewError returns why viewName was left out of the last refresh, or "".
func (s *Server) viewError(viewName string) string {
	s.viewErrMu.Lock()
	defer s.viewErrMu.Unlock()
	return s.viewErrs[viewName]
}

// scanRawViews returns the raw view for every {dataset}/{schema} directory
// that holds Parquet files, keyed by view name.
//
// A view reads every file of its directory, and DuckDB only opens most of
// them when a query runs, so one unreadable file fails every query of the
// view without failing its creation. Such a directory gets no view; broken
// gives the reason by view name.
func (s *Server) scanRawViews() (views map[string]rawView, broken map[string]string) {
	views, broken = map[string]rawView{}, map[string]string{}
	datasets, _ := os.ReadDir(s.cacheDir)
	for _, ds := range datasets {
		if !ds.IsDir() || !isSafeName(ds.Name()) {
			continue
		}
		schemas, _ := os.ReadDir(filepath.Join(s.cacheDir, ds.Name()))
		for _, sc := range schemas {
			if !sc.IsDir() || !isSafeName(sc.Name()) {
				continue
			}
			parquetGlob := filepath.Join(s.cacheDir, ds.Name(), sc.Name(), "*.parquet")
			matches, _ := filepath.Glob(parquetGlob)
			if len(matches) == 0 {
				continue
			}
			viewName := ds.Name() + "/" + sc.Name()
			if i := slices.IndexFunc(matches, func(path string) bool { return !isParquetFile(path) }); i >= 0 {
				broken[viewName] = filepath.Base(matches[i]) + " is not a readable Parquet file"
				continue
			}
			if dup := unsettledLegacyCopy(matches); dup != "" {
				broken[viewName] = dup + " is an unverified file that may repeat the rows of a verified entry; it could not be set aside"
				continue
			}
			views[viewName] = rawViewForFiles(sc.Name(), parquetGlob, matches)
		}
	}
	return views, broken
}

// unsettledLegacyCopy looks, among the Parquet files of one directory, for a
// verified entry whose v0.11.0 file name is also present with no usable
// manifest, and returns that file's name, or "". lookupCacheEntry sets such a
// file aside; while it is still there, the view would count its rows too.
func unsettledLegacyCopy(files []string) string {
	names := make(map[string]bool, len(files))
	for _, f := range files {
		names[filepath.Base(f)] = true
	}
	if len(files) < 2 {
		return ""
	}
	for _, f := range files {
		// The legacy name comes from the manifest. The current name does not
		// show whether it differs: a long name is truncated, which can drop
		// every escaped character.
		m := readManifest(f)
		if !m.verifiesQuery() {
			continue
		}
		legacy := m.normalizedQuery().filename(true)
		if legacy == filepath.Base(f) || !names[legacy] {
			continue
		}
		if !readManifest(filepath.Join(filepath.Dir(f), legacy)).verifiesQuery() {
			return legacy
		}
	}
	return ""
}

// isParquetFile reports whether path starts and ends with the Parquet magic
// bytes. An empty file or one cut short by an interrupted write does not.
func isParquetFile(path string) bool {
	const magic = "PAR1"
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < int64(3*len(magic)) { // two magics and a footer length
		return false
	}
	var head, tail [len(magic)]byte
	if _, err := f.ReadAt(head[:], 0); err != nil {
		return false
	}
	if _, err := f.ReadAt(tail[:], info.Size()-int64(len(magic))); err != nil {
		return false
	}
	return string(head[:]) == magic && string(tail[:]) == magic
}

// viewSet builds the raw views plus one alias view per raw view, all replaced
// in the same transaction.
func (s *Server) viewSet(raw map[string]rawView) ntduckbox.ViewSet {
	set := ntduckbox.ViewSet{Parquet: map[string]string{}, SQL: map[string]string{}}
	for viewName, v := range raw {
		if v.sql != "" {
			set.SQL[viewName] = v.sql
		} else {
			set.Parquet[viewName] = v.glob
		}
	}
	// Sorted so that the view losing an alias collision does not vary by run.
	for _, viewName := range slices.Sorted(maps.Keys(raw)) {
		_, schema, _ := strings.Cut(viewName, "/")
		alias := aliasViewName(viewName)
		if _, clash := set.SQL[alias]; clash {
			if s.Logger != nil {
				s.Logger.Warn("alias view name collision; skipping alias", "view", viewName, "alias", alias)
			}
			continue
		}
		set.SQL[alias] = aliasViewSQL(viewName, schema)
	}
	return set
}

// queryDuckDBOptions controls query execution and output formatting.
type queryDuckDBOptions struct {
	Format  string // "csv" (default), "markdown", "json_rows", "json_columnar"
	MaxRows int    // 0 = use default limit (10000); clamped to maxQueryRows (100000)
}

// queryDuckDB executes a SQL query via ntduckbox and returns the rendered text.
func (s *Server) queryDuckDB(userSQL string, opts queryDuckDBOptions) (string, error) {
	res, err := s.queryDuckDBResult(context.Background(), userSQL, opts)
	return res.Text, err
}

// queryDuckDBResult executes a SQL query via ntduckbox and returns the full Result (including Rows and Truncated).
func (s *Server) queryDuckDBResult(ctx context.Context, userSQL string, opts queryDuckDBOptions) (ntduckbox.Result, error) {
	if s.box == nil {
		return ntduckbox.Result{}, fmt.Errorf("cache not initialized")
	}

	format := ntduckbox.CSV
	if opts.Format != "" {
		format = ntduckbox.Format(opts.Format)
	}

	if err := s.acquireQuery(ctx); err != nil {
		return ntduckbox.Result{}, err
	}
	defer s.releaseQuery()

	res, err := s.box.QueryWith(ctx, userSQL, ntduckbox.QueryOptions{
		Format:   format,
		MaxRows:  opts.effectiveMaxRows(),
		Truncate: true,
	})
	if err != nil {
		return ntduckbox.Result{}, classifyQueryError(err)
	}
	return res, nil
}

// effectiveMaxRows returns the row cap actually sent to ntduckbox.
func (opts queryDuckDBOptions) effectiveMaxRows() int {
	if opts.MaxRows > 0 {
		return min(opts.MaxRows, maxQueryRows)
	}
	return defaultQueryRows
}

// classifyQueryError turns ntduckbox's sentinel errors into messages that tell
// the LLM what to do next. The engine itself enforces the statement type
// (single read-only SELECT-style statements), the file allowlist, and the
// locked configuration, so no host-side SQL allowlist is needed.
func classifyQueryError(err error) error {
	switch {
	case errors.Is(err, ntduckbox.ErrNotSelect):
		return fmt.Errorf("only a single read-only SELECT-style statement is allowed (SELECT, WITH ... SELECT, FROM-first, VALUES, DESCRIBE, SUMMARIZE, SHOW): %w", err)
	case errors.Is(err, ntduckbox.ErrPermission):
		return fmt.Errorf("query_cache can only read the cached views; file, extension, and settings access is disabled: %w", err)
	case errors.Is(err, ntduckbox.ErrBinder):
		return fmt.Errorf("%w (use describe_cache or list_cache to see view names and columns)", err)
	default:
		return err
	}
}

// CacheFileInfo describes a single cached parquet file and its manifest metadata.
type CacheFileInfo struct {
	Filename    string   `json:"filename"`
	Symbols     []string `json:"symbols,omitempty"`
	StypeIn     string   `json:"stype_in,omitempty"`
	StypeOut    string   `json:"stype_out,omitempty"`
	Start       string   `json:"start,omitempty"`
	End         string   `json:"end,omitempty"`
	FetchedAt   string   `json:"fetched_at,omitempty"`
	RecordCount int64    `json:"record_count,omitempty"`
	Cost        float64  `json:"cost,omitempty"`
	SizeBytes   int64    `json:"size_bytes"`
	// DbnSizeBytes is the size of the retained DBN source, zero when none is kept.
	DbnSizeBytes         int64 `json:"dbn_size_bytes,omitempty"`
	ParquetWriterVersion int   `json:"parquet_writer_version,omitempty"`
	// Partial is true when Databento served only part of what was asked, and
	// Warnings are its notices about the request, which usually say why.
	Partial  bool     `json:"partial,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// CacheEntry describes a cached dataset/schema in the cache directory.
type CacheEntry struct {
	ViewName  string          `json:"view_name"`  // Raw view, e.g. "XNAS.ITCH/trades" (double-quote it in SQL; nanosecond timestamps)
	AliasView string          `json:"alias_view"` // Plain-identifier alias, e.g. xnas_itch_trades (TIMESTAMPTZ timestamps)
	Dataset   string          `json:"dataset"`
	Schema    string          `json:"schema"`
	Files     []CacheFileInfo `json:"files"`
	TotalSize int64           `json:"total_size_bytes"` // Parquet files plus retained DBN files
	// ViewError is set when the views for this entry could not be created; it
	// cannot be queried until the offending file is fixed or cleared.
	ViewError string `json:"view_error,omitempty"`
}

// listCacheEntries scans the cache directory and returns information about cached data.
func (s *Server) listCacheEntries() []CacheEntry {
	var entries []CacheEntry

	datasets, _ := os.ReadDir(s.cacheDir)
	for _, ds := range datasets {
		if !ds.IsDir() || !isSafeName(ds.Name()) {
			continue
		}
		schemas, _ := os.ReadDir(filepath.Join(s.cacheDir, ds.Name()))
		for _, sc := range schemas {
			if !sc.IsDir() || !isSafeName(sc.Name()) {
				continue
			}
			parquetGlob := filepath.Join(s.cacheDir, ds.Name(), sc.Name(), "*.parquet")
			matches, _ := filepath.Glob(parquetGlob)
			if len(matches) == 0 {
				continue
			}
			var totalSize int64
			var files []CacheFileInfo
			for _, m := range matches {
				var fileSize int64
				if info, err := os.Stat(m); err == nil {
					fileSize = info.Size()
				}
				totalSize += fileSize

				fi := CacheFileInfo{
					Filename:  filepath.Base(m),
					SizeBytes: fileSize,
				}
				if info, err := os.Lstat(dbnPath(m)); err == nil && info.Mode().IsRegular() {
					fi.DbnSizeBytes = info.Size()
					totalSize += info.Size()
				}
				if manifest := readManifest(m); manifest != nil {
					fi.Symbols = manifest.Symbols
					fi.StypeIn = manifest.StypeIn
					fi.StypeOut = manifest.StypeOut
					fi.Start = manifest.Start
					fi.End = manifest.End
					fi.FetchedAt = manifest.FetchedAt
					fi.RecordCount = manifest.RecordCount
					fi.Cost = manifest.Cost
					fi.ParquetWriterVersion = manifest.ParquetWriterVersion
					fi.Partial = manifest.Partial
					fi.Warnings = manifest.Warnings
				}
				files = append(files, fi)
			}
			viewName := ds.Name() + "/" + sc.Name()
			entries = append(entries, CacheEntry{
				ViewName:  viewName,
				AliasView: aliasViewName(viewName),
				Dataset:   ds.Name(),
				Schema:    sc.Name(),
				Files:     files,
				TotalSize: totalSize,
				ViewError: s.viewError(viewName),
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ViewName < entries[j].ViewName
	})
	return entries
}

// readDirInRoot reads the directory entries of relDir within root.
func readDirInRoot(root *os.Root, relDir string) ([]os.DirEntry, error) {
	f, err := root.Open(relDir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// clearCache removes cached parquet files matching the optional dataset and schema filters.
// Caller must hold s.mu.
func (s *Server) clearCache(dataset, schema string) int {
	if (dataset != "" && !isSafeName(dataset)) || (schema != "" && !isSafeName(schema)) {
		return 0
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return 0
	}
	defer root.Close()

	removed := 0

	if dataset != "" && schema != "" {
		removed += removeCacheFilesInRoot(root, filepath.Join(dataset, schema))
	} else if dataset != "" {
		if info, err := root.Lstat(dataset); err == nil && info.IsDir() {
			schemas, _ := readDirInRoot(root, dataset)
			for _, sc := range schemas {
				if sc.IsDir() && isSafeName(sc.Name()) {
					removed += removeCacheFilesInRoot(root, filepath.Join(dataset, sc.Name()))
				}
			}
		}
	} else if schema != "" {
		datasets, _ := readDirInRoot(root, ".")
		for _, ds := range datasets {
			if !ds.IsDir() || !isSafeName(ds.Name()) {
				continue
			}
			removed += removeCacheFilesInRoot(root, filepath.Join(ds.Name(), schema))
		}
	} else {
		datasets, _ := readDirInRoot(root, ".")
		for _, ds := range datasets {
			if !ds.IsDir() || !isSafeName(ds.Name()) {
				continue
			}
			schemas, _ := readDirInRoot(root, ds.Name())
			for _, sc := range schemas {
				if sc.IsDir() && isSafeName(sc.Name()) {
					removed += removeCacheFilesInRoot(root, filepath.Join(ds.Name(), sc.Name()))
				}
			}
		}
	}

	s.refreshViews()
	return removed
}

// removeCacheFiles removes all .parquet, .json sidecar and retained .dbn.zst files in a directory
// and cleans up empty parent directories, stopping at (and never removing) boundDir.
// It does nothing unless dir is a {dataset}/{schema} directory directly under boundDir.
func removeCacheFiles(dir string, boundDir string) int {
	relDir, ok := cacheRelSchemaDir(dir, boundDir)
	if !ok {
		return 0
	}
	root, err := os.OpenRoot(boundDir)
	if err != nil {
		return 0
	}
	defer root.Close()
	return removeCacheFilesInRoot(root, relDir)
}

func removeCacheFilesInRoot(root *os.Root, relDir string) int {
	parts := strings.Split(relDir, string(filepath.Separator))
	if len(parts) != 2 || !isSafeName(parts[0]) || !isSafeName(parts[1]) {
		return 0
	}
	if !isRealSchemaDirInRoot(root, relDir) {
		return 0
	}
	entries, err := readDirInRoot(root, relDir)
	if err != nil {
		return 0
	}

	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".parquet") {
			relFile := filepath.Join(relDir, name)
			if err := root.Remove(relFile); err == nil {
				removed++
			}
			_ = root.Remove(manifestPath(relFile))
			_ = root.Remove(dbnPath(relFile))
		} else if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".dbn.zst") || isSetAsideName(name) {
			_ = root.Remove(filepath.Join(relDir, name))
		}
	}

	// Remove empty {dataset}/{schema} and {dataset} directories within root.
	for _, d := range []string{relDir, filepath.Dir(relDir)} {
		rem, err := readDirInRoot(root, d)
		if err != nil || len(rem) > 0 {
			break
		}
		if err := root.Remove(d); err != nil {
			break
		}
	}
	return removed
}
