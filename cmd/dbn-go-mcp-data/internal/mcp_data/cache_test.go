// Copyright (c) 2025 Neomantra Corp

package mcp_data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/file"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/duckdb/duckdb-go/v2"
	"github.com/mark3labs/mcp-go/mcp"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	cacheDir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	return &Server{
		Server:   mcp_meta.NewServer("", logger),
		cacheDir: cacheDir,
	}
}

func TestNormalizeDateForFilename(t *testing.T) {
	tests := []struct {
		input, want string
	}{
		{"2024-01-15", "20240115"},
		{"2024-01-15T09:30:00Z", "20240115T093000Z"},
		{"2024-12-31", "20241231"},
		{"no-dashes", "nodashes"},
	}
	for _, tt := range tests {
		got := normalizeDateForFilename(tt.input)
		if got != tt.want {
			t.Errorf("normalizeDateForFilename(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestCacheParquetPath_Simple(t *testing.T) {
	s := testServer(t)
	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1d", "AAPL", "raw_symbol", "instrument_id", "2024-01-15", "2024-01-16")

	// Should be under cacheDir/dataset/schema/
	if !strings.HasPrefix(path, s.cacheDir) {
		t.Errorf("path %q does not start with cacheDir %q", path, s.cacheDir)
	}

	dir := filepath.Dir(path)
	wantDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	if dir != wantDir {
		t.Errorf("dir = %q, want %q", dir, wantDir)
	}

	base := filepath.Base(path)
	if !strings.HasSuffix(base, ".parquet") {
		t.Errorf("base %q does not end with .parquet", base)
	}

	// Should contain the symbol, stype_in, stype_out, and normalized dates
	if !strings.Contains(base, "AAPL") {
		t.Errorf("base %q does not contain AAPL", base)
	}
	if !strings.Contains(base, "raw_symbol") {
		t.Errorf("base %q does not contain raw_symbol", base)
	}
	if !strings.Contains(base, "instrument_id") {
		t.Errorf("base %q does not contain instrument_id", base)
	}
	if !strings.Contains(base, "20240115") {
		t.Errorf("base %q does not contain 20240115", base)
	}
	if !strings.Contains(base, "20240116") {
		t.Errorf("base %q does not contain 20240116", base)
	}
}

func TestCacheParquetPath_MultiSymbol(t *testing.T) {
	s := testServer(t)
	path := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL,MSFT,TSLA", "raw_symbol", "instrument_id", "2024-01-01", "2024-01-31")
	base := filepath.Base(path)

	if !strings.Contains(base, "AAPL,MSFT,TSLA") {
		t.Errorf("base %q does not contain all symbols", base)
	}
}

func TestCacheParquetPath_SymbolOrderNormalized(t *testing.T) {
	s := testServer(t)
	// The handler sorts symbols before calling cacheParquetPath, so same sorted input = same path
	path1 := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL,MSFT,TSLA", "raw_symbol", "instrument_id", "2024-01-01", "2024-01-31")
	path2 := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL,MSFT,TSLA", "raw_symbol", "instrument_id", "2024-01-01", "2024-01-31")
	if path1 != path2 {
		t.Errorf("same inputs produced different paths:\n  %q\n  %q", path1, path2)
	}
}

func TestCacheParquetPath_DifferentStypeInProducesDifferentPath(t *testing.T) {
	s := testServer(t)
	path1 := s.cacheParquetPath("GLBX.MDP3", "trades", "ES.c.0", "raw_symbol", "instrument_id", "2024-01-01", "2024-01-31")
	path2 := s.cacheParquetPath("GLBX.MDP3", "trades", "ES.c.0", "continuous", "instrument_id", "2024-01-01", "2024-01-31")
	if path1 == path2 {
		t.Error("different stype_in should produce different paths")
	}
}

func TestCacheParquetPath_DifferentStypeOutProducesDifferentPath(t *testing.T) {
	s := testServer(t)
	path1 := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL", "raw_symbol", "instrument_id", "2024-01-01", "2024-01-31")
	path2 := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL", "raw_symbol", "raw_symbol", "2024-01-01", "2024-01-31")
	if path1 == path2 {
		t.Error("different stype_out should produce different paths")
	}
}

func TestCacheParquetPath_Truncation(t *testing.T) {
	s := testServer(t)

	// Build 60 symbols to exceed the 200 char limit
	var symbols []string
	for i := 0; i < 60; i++ {
		symbols = append(symbols, "SYMB"+strings.Repeat("X", 3))
	}
	symbolsStr := strings.Join(symbols, ",")

	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1d", symbolsStr, "raw_symbol", "instrument_id", "2024-01-01", "2024-12-31")
	base := filepath.Base(path)

	if len(base) > 200+len(".parquet") {
		t.Errorf("truncated filename too long: %d chars: %q", len(base), base)
	}
	if !strings.Contains(base, "more") {
		t.Errorf("truncated filename should contain 'more': %q", base)
	}
	if !strings.HasSuffix(base, ".parquet") {
		t.Errorf("truncated filename should end with .parquet: %q", base)
	}
}

func TestCacheParquetPath_TruncationDeterministic(t *testing.T) {
	s := testServer(t)

	var symbols []string
	for i := 0; i < 60; i++ {
		symbols = append(symbols, "SYMB"+strings.Repeat("X", 3))
	}
	symbolsStr := strings.Join(symbols, ",")

	path1 := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1d", symbolsStr, "raw_symbol", "instrument_id", "2024-01-01", "2024-12-31")
	path2 := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1d", symbolsStr, "raw_symbol", "instrument_id", "2024-01-01", "2024-12-31")
	if path1 != path2 {
		t.Error("truncated paths should be deterministic")
	}
}

func TestManifestPath(t *testing.T) {
	got := manifestPath("/cache/XNAS.ITCH/ohlcv-1d/AAPL__raw_symbol__instrument_id__20240101__20240131.parquet")
	want := "/cache/XNAS.ITCH/ohlcv-1d/AAPL__raw_symbol__instrument_id__20240101__20240131.json"
	if got != want {
		t.Errorf("manifestPath() = %q, want %q", got, want)
	}
}

func TestWriteReadManifest(t *testing.T) {
	dir := t.TempDir()
	parquetPath := filepath.Join(dir, "test.parquet")

	original := CacheManifest{
		Symbols:     []string{"AAPL", "TSLA"},
		StypeIn:     "raw_symbol",
		StypeOut:    "instrument_id",
		Start:       "2024-01-01",
		End:         "2024-01-31",
		RecordCount: 1234,
		Cost:        0.05,
	}

	if err := writeManifest(parquetPath, original); err != nil {
		t.Fatalf("writeManifest failed: %v", err)
	}

	// Verify file exists
	jsonPath := manifestPath(parquetPath)
	if _, err := os.Stat(jsonPath); err != nil {
		t.Fatalf("manifest file does not exist: %v", err)
	}

	// Verify it's valid JSON
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("failed to read manifest: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}

	// Read it back
	got := readManifest(parquetPath)
	if got == nil {
		t.Fatal("readManifest returned nil")
	}

	if len(got.Symbols) != 2 || got.Symbols[0] != "AAPL" || got.Symbols[1] != "TSLA" {
		t.Errorf("Symbols = %v, want [AAPL TSLA]", got.Symbols)
	}
	if got.StypeIn != "raw_symbol" {
		t.Errorf("StypeIn = %q, want raw_symbol", got.StypeIn)
	}
	if got.StypeOut != "instrument_id" {
		t.Errorf("StypeOut = %q, want instrument_id", got.StypeOut)
	}
	if got.Start != "2024-01-01" {
		t.Errorf("Start = %q, want 2024-01-01", got.Start)
	}
	if got.End != "2024-01-31" {
		t.Errorf("End = %q, want 2024-01-31", got.End)
	}
	if got.RecordCount != 1234 {
		t.Errorf("RecordCount = %d, want 1234", got.RecordCount)
	}
	if got.Cost != 0.05 {
		t.Errorf("Cost = %f, want 0.05", got.Cost)
	}
	if got.FetchedAt == "" {
		t.Error("FetchedAt should be set by writeManifest")
	}
}

func TestReadManifest_Missing(t *testing.T) {
	got := readManifest("/nonexistent/path/test.parquet")
	if got != nil {
		t.Error("readManifest should return nil for missing file")
	}
}

func TestReadManifest_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "test.json")
	os.WriteFile(jsonPath, []byte("not json"), 0644)

	got := readManifest(filepath.Join(dir, "test.parquet"))
	if got != nil {
		t.Error("readManifest should return nil for invalid JSON")
	}
}

func TestRemoveCacheFiles(t *testing.T) {
	dir := t.TempDir()
	boundDir := dir

	// Create a subdirectory structure
	subDir := filepath.Join(dir, "XNAS.ITCH", "ohlcv-1d")
	os.MkdirAll(subDir, 0755)

	// Create parquet and json files
	os.WriteFile(filepath.Join(subDir, "AAPL__raw_symbol__instrument_id__20240101__20240131.parquet"), []byte("data"), 0644)
	os.WriteFile(filepath.Join(subDir, "AAPL__raw_symbol__instrument_id__20240101__20240131.json"), []byte("{}"), 0644)
	os.WriteFile(filepath.Join(subDir, "orphan.json"), []byte("{}"), 0644)

	removed := removeCacheFiles(subDir, boundDir)

	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}

	// All files should be gone
	entries, _ := os.ReadDir(subDir)
	// subDir should have been cleaned up (empty dir removal)
	if _, err := os.Stat(subDir); err == nil {
		if len(entries) > 0 {
			t.Errorf("directory should be empty or removed, has %d entries", len(entries))
		}
	}
}

func TestRemoveCacheFiles_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "XNAS.ITCH", "ohlcv-1d")
	os.MkdirAll(subDir, 0755)

	removed := removeCacheFiles(subDir, dir)
	if removed != 0 {
		t.Errorf("removed = %d, want 0", removed)
	}

	// Empty dirs should be cleaned up
	if _, err := os.Stat(subDir); err == nil {
		t.Error("empty subDir should have been removed")
	}
}

func TestRemoveCacheFiles_PreservesBoundDir(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	os.MkdirAll(subDir, 0755)

	removeCacheFiles(subDir, dir)

	// boundDir should still exist
	if _, err := os.Stat(dir); err != nil {
		t.Error("boundDir should not be removed")
	}
}

func TestListCacheEntries_Empty(t *testing.T) {
	s := testServer(t)
	entries := s.listCacheEntries()
	if len(entries) != 0 {
		t.Errorf("expected 0 entries, got %d", len(entries))
	}
}

func TestListCacheEntries_WithManifest(t *testing.T) {
	s := testServer(t)

	// Create directory structure
	subDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	os.MkdirAll(subDir, 0755)

	// Write a parquet file (just needs to exist)
	pqPath := filepath.Join(subDir, "AAPL__raw_symbol__instrument_id__20240101__20240131.parquet")
	os.WriteFile(pqPath, []byte("fake parquet data"), 0644)

	// Write a manifest
	writeManifest(pqPath, CacheManifest{
		Symbols:     []string{"AAPL"},
		StypeIn:     "raw_symbol",
		StypeOut:    "instrument_id",
		Start:       "2024-01-01",
		End:         "2024-01-31",
		RecordCount: 100,
		Cost:        0.01,
	})

	entries := s.listCacheEntries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}

	e := entries[0]
	if e.ViewName != "XNAS.ITCH/ohlcv-1d" {
		t.Errorf("ViewName = %q, want XNAS.ITCH/ohlcv-1d", e.ViewName)
	}
	if e.Dataset != "XNAS.ITCH" {
		t.Errorf("Dataset = %q, want XNAS.ITCH", e.Dataset)
	}
	if e.Schema != "ohlcv-1d" {
		t.Errorf("Schema = %q, want ohlcv-1d", e.Schema)
	}
	if len(e.Files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(e.Files))
	}

	f := e.Files[0]
	if f.Start != "2024-01-01" {
		t.Errorf("Start = %q, want 2024-01-01", f.Start)
	}
	if f.StypeOut != "instrument_id" {
		t.Errorf("StypeOut = %q, want instrument_id", f.StypeOut)
	}
	if f.RecordCount != 100 {
		t.Errorf("RecordCount = %d, want 100", f.RecordCount)
	}
}

func TestListCacheEntries_WithoutManifest(t *testing.T) {
	s := testServer(t)

	// Create directory structure with parquet but no manifest (legacy file)
	subDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	os.MkdirAll(subDir, 0755)
	pqPath := filepath.Join(subDir, "abcd1234.parquet")
	os.WriteFile(pqPath, []byte("old data"), 0644)

	entries := s.listCacheEntries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}

	f := entries[0].Files[0]
	if f.Filename != "abcd1234.parquet" {
		t.Errorf("Filename = %q, want abcd1234.parquet", f.Filename)
	}
	// Manifest fields should be empty/zero
	if len(f.Symbols) != 0 {
		t.Errorf("Symbols should be empty for legacy file, got %v", f.Symbols)
	}
	if f.Start != "" {
		t.Errorf("Start should be empty for legacy file, got %q", f.Start)
	}
}

func TestClearCache(t *testing.T) {
	s := testServer(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	_ = logger

	// Create files in two dataset/schema combos
	dir1 := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	dir2 := filepath.Join(s.cacheDir, "GLBX.MDP3", "trades")
	os.MkdirAll(dir1, 0755)
	os.MkdirAll(dir2, 0755)

	pq1 := filepath.Join(dir1, "test1.parquet")
	pq2 := filepath.Join(dir2, "test2.parquet")
	os.WriteFile(pq1, []byte("data"), 0644)
	os.WriteFile(pq2, []byte("data"), 0644)
	writeManifest(pq1, CacheManifest{Symbols: []string{"AAPL"}})
	writeManifest(pq2, CacheManifest{Symbols: []string{"ES"}})

	// Clear only XNAS.ITCH/ohlcv-1d
	removed := s.clearCache("XNAS.ITCH", "ohlcv-1d")
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}

	// dir1 files should be gone
	if _, err := os.Stat(pq1); err == nil {
		t.Error("pq1 should have been removed")
	}
	if _, err := os.Stat(manifestPath(pq1)); err == nil {
		t.Error("pq1 manifest should have been removed")
	}

	// dir2 files should still exist
	if _, err := os.Stat(pq2); err != nil {
		t.Error("pq2 should still exist")
	}
}

func TestClearCache_ByDataset(t *testing.T) {
	s := testServer(t)

	dir1 := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	dir2 := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	os.MkdirAll(dir1, 0755)
	os.MkdirAll(dir2, 0755)

	os.WriteFile(filepath.Join(dir1, "a.parquet"), []byte("data"), 0644)
	os.WriteFile(filepath.Join(dir2, "b.parquet"), []byte("data"), 0644)

	removed := s.clearCache("XNAS.ITCH", "")
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}
}

func TestClearCache_BySchema(t *testing.T) {
	s := testServer(t)

	dir1 := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	dir2 := filepath.Join(s.cacheDir, "GLBX.MDP3", "trades")
	dir3 := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	os.MkdirAll(dir1, 0755)
	os.MkdirAll(dir2, 0755)
	os.MkdirAll(dir3, 0755)

	pq1 := filepath.Join(dir1, "a.parquet")
	pq2 := filepath.Join(dir2, "b.parquet")
	pq3 := filepath.Join(dir3, "c.parquet")
	os.WriteFile(pq1, []byte("data"), 0644)
	os.WriteFile(pq2, []byte("data"), 0644)
	os.WriteFile(pq3, []byte("data"), 0644)

	removed := s.clearCache("", "trades")
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}

	if _, err := os.Stat(pq1); err == nil {
		t.Error("XNAS.ITCH/trades should have been removed")
	}
	if _, err := os.Stat(pq2); err == nil {
		t.Error("GLBX.MDP3/trades should have been removed")
	}
	if _, err := os.Stat(pq3); err != nil {
		t.Error("XNAS.ITCH/ohlcv-1d should still exist")
	}
}

func TestClearCache_All(t *testing.T) {
	s := testServer(t)

	dir1 := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1d")
	dir2 := filepath.Join(s.cacheDir, "GLBX.MDP3", "trades")
	os.MkdirAll(dir1, 0755)
	os.MkdirAll(dir2, 0755)

	os.WriteFile(filepath.Join(dir1, "a.parquet"), []byte("data"), 0644)
	os.WriteFile(filepath.Join(dir1, "a.json"), []byte("{}"), 0644)
	os.WriteFile(filepath.Join(dir2, "b.parquet"), []byte("data"), 0644)

	removed := s.clearCache("", "")
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}

	// JSON sidecar should also be gone
	if _, err := os.Stat(filepath.Join(dir1, "a.json")); err == nil {
		t.Error("sidecar json should have been removed")
	}
}

func TestSharedFetch_DeduplicatesConcurrentCalls(t *testing.T) {
	s := testServer(t)

	start := make(chan struct{})
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	var calls atomic.Int32
	var wg sync.WaitGroup
	results := make([]string, 8)
	errs := make([]error, 8)

	for i := 0; i < len(results); i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			miss := func() (string, bool, error) { return "", false, nil }
			results[idx], errs[idx] = s.sharedFetch("same-cache-key", false, miss, func() (string, error) {
				if calls.Add(1) == 1 {
					entered <- struct{}{}
				}
				<-release
				return "ok", nil
			})
		}(i)
	}

	close(start)
	<-entered
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("sharedFetch invoked the fetch %d times, want 1", got)
	}
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("call %d returned error: %v", i, errs[i])
		}
		if results[i] != "ok" {
			t.Fatalf("call %d result = %q, want ok", i, results[i])
		}
	}
}

func testServerWithDB(t *testing.T) *Server {
	t.Helper()
	s := testServer(t)
	if err := s.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestQueryDuckDB_CSV_Default(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB("SELECT 1 AS a, 'hello' AS b", queryDuckDBOptions{})
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}
	if !strings.Contains(result, "a,b") {
		t.Errorf("expected CSV header, got: %s", result)
	}
	if !strings.Contains(result, "1,hello") {
		t.Errorf("expected CSV data row, got: %s", result)
	}
}

func TestQueryDuckDB_CSV_Explicit(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB("SELECT 42 AS val", queryDuckDBOptions{Format: "csv"})
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}
	if !strings.Contains(result, "val") || !strings.Contains(result, "42") {
		t.Errorf("expected CSV output, got: %s", result)
	}
}

// The engine (ntduckbox) enforces the statement type and file allowlist; the
// host has no SQL regex of its own. Every one of these must still be rejected
// on the query_cache path.
func TestQueryDuckDB_BlocksExternalReadsAndDDL(t *testing.T) {
	s := testServerWithDB(t)
	blocked := []string{
		`SELECT * FROM read_csv_auto('/etc/hosts')`,
		`SELECT * FROM read_parquet('/tmp/data.parquet')`,
		`SELECT * FROM parquet_scan('/tmp/data.parquet')`,
		`SELECT * FROM '/etc/hosts'`,
		`PRAGMA show_tables`,
		`SELECT 1; SELECT 2`,
		`CREATE TABLE t AS SELECT 1`,
		// SQL hidden in a string literal is invisible to the keyword check
		`SELECT * FROM query('select content from read_text(''/etc/hosts'')')`,
		`SELECT * FROM query_table('t')`,
		`SELECT * FROM glob('/etc/*')`,
		`SELECT * FROM sniff_csv('/etc/hosts')`,
	}
	for _, q := range blocked {
		if _, err := s.queryDuckDBResult(context.Background(), q, queryDuckDBOptions{}); err == nil {
			t.Fatalf("query_cache should reject %q", q)
		}
	}
}

// writeSecretFile writes a file outside the cache directory for file-access tests.
func writeSecretFile(t *testing.T, name string) string {
	t.Helper()
	secretPath := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(secretPath, []byte("secret-canary\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return secretPath
}

func TestInitCache_DuckDBBlocksFilesOutsideCacheDir(t *testing.T) {
	s := testServerWithDB(t)
	secretPath := writeSecretFile(t, "secret.csv")

	// Run directly against the ntduckbox DB so this checks the engine-level
	// lockdown on its own, independent of the query_cache error mapping.
	queries := []string{
		fmt.Sprintf(`SELECT * FROM read_text(%s)`, sqlLiteral(secretPath)),
		fmt.Sprintf(`SELECT * FROM query('SELECT content FROM read_text(%s)')`, strings.ReplaceAll(sqlLiteral(secretPath), "'", "''")),
		fmt.Sprintf(`SELECT * FROM read_csv(%s)`, sqlLiteral(secretPath)),
		fmt.Sprintf(`SELECT * FROM sniff_csv(%s)`, sqlLiteral(secretPath)),
		fmt.Sprintf(`SELECT * FROM %s`, sqlLiteral(secretPath)),
		fmt.Sprintf(`SELECT * FROM "%s"`, secretPath),
		fmt.Sprintf(`SELECT * FROM glob(%s)`, sqlLiteral(filepath.Join(filepath.Dir(secretPath), "*"))),
	}
	for _, q := range queries {
		t.Run(q, func(t *testing.T) {
			_, err := s.box.Query(context.Background(), q)
			assertDuckDBPermissionError(t, err)
		})
	}
}

func assertDuckDBPermissionError(t *testing.T, err error) {
	t.Helper()
	var dbErr *duckdb.Error
	if !errors.As(err, &dbErr) || dbErr.Type != duckdb.ErrorTypePermission {
		t.Fatalf("expected DuckDB permission error, got %v", err)
	}
}

func TestInitCache_ExternalAccessCannotBeReenabled(t *testing.T) {
	s := testServerWithDB(t)
	_, err := s.box.Query(context.Background(), "SET enable_external_access = true")
	if err == nil {
		t.Fatal("expected SET enable_external_access = true to be rejected")
	}
}

func TestInitCache_DuckDBBlocksPathEscapes(t *testing.T) {
	s := testServer(t)
	root := t.TempDir()
	s.cacheDir = filepath.Join(root, "cache")
	sibling := filepath.Join(root, "cache-other")
	if err := os.MkdirAll(sibling, 0755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(sibling, "canary.csv")
	if err := os.WriteFile(outside, []byte("review-only\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.InitCache(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	cases := []struct{ name, path string }{
		{"sibling", outside},
		// Keep '..' in the SQL path: filepath.Join would clean it away.
		{"parent_traversal", s.cacheDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "cache-other" + string(filepath.Separator) + "canary.csv"},
		{"symlink", filepath.Join(s.cacheDir, "link.csv")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "symlink" {
				if err := os.Symlink(outside, tc.path); err != nil {
					t.Skipf("symlink creation unavailable: %v", err)
				}
			}
			// A quoted function name would have bypassed a keyword filter.
			// Assert that DuckDB enforces the boundary through query_cache.
			query := fmt.Sprintf(`SELECT content FROM "read_text"(%s)`, sqlLiteral(tc.path))
			_, err := s.queryDuckDB(query, queryDuckDBOptions{})
			assertDuckDBPermissionError(t, err)
		})
	}
}

func TestInitCache_ViewsReadParquetInsideCacheDir(t *testing.T) {
	s := testServer(t)
	parquetDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1s")
	if err := os.MkdirAll(parquetDir, 0755); err != nil {
		t.Fatal(err)
	}
	parquetPath := filepath.Join(parquetDir, "test.parquet")
	if err := file.WriteDbnFileAsParquet("../../../../tests/data/test_data.ohlcv-1s.dbn", false, parquetPath); err != nil {
		t.Fatalf("failed to write parquet: %v", err)
	}
	if err := s.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	result, err := s.queryDuckDB(`SELECT count(*) AS n FROM "XNAS.ITCH/ohlcv-1s"`, queryDuckDBOptions{})
	if err != nil {
		t.Fatalf("query over cached view failed: %v", err)
	}
	// The OHLCV fixture contains exactly two records.
	if result != "n\n2\n" {
		t.Errorf("cached view count: got %q, want %q", result, "n\n2\n")
	}
	if n, err := s.countParquetRecords(parquetPath); err != nil || n != 2 {
		t.Errorf("countParquetRecords = %d, %v; want 2", n, err)
	}
}

func TestQueryDuckDB_JSONRows(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 1 AS id, 'alice' AS name UNION ALL SELECT 2, 'bob'",
		queryDuckDBOptions{Format: "json_rows"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(result), &rows); err != nil {
		t.Fatalf("failed to parse JSON: %v\nraw: %s", err, result)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[0]["name"] != "alice" {
		t.Errorf("row 0 name = %v, want alice", rows[0]["name"])
	}
}

func TestQueryDuckDB_JSONRows_Empty(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 1 AS id WHERE false",
		queryDuckDBOptions{Format: "json_rows"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}
	if result != "[]" {
		t.Errorf("expected empty array, got: %s", result)
	}
}

func TestQueryDuckDB_JSONRows_NullValues(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 1 AS id, NULL AS val",
		queryDuckDBOptions{Format: "json_rows"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(result), &rows); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if rows[0]["val"] != nil {
		t.Errorf("expected null val, got: %v", rows[0]["val"])
	}
}

func TestQueryDuckDB_JSONColumnar(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 1 AS id, 'alice' AS name UNION ALL SELECT 2, 'bob'",
		queryDuckDBOptions{Format: "json_columnar"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var cols map[string][]any
	if err := json.Unmarshal([]byte(result), &cols); err != nil {
		t.Fatalf("failed to parse JSON: %v\nraw: %s", err, result)
	}
	if len(cols) != 2 {
		t.Fatalf("expected 2 columns, got %d", len(cols))
	}
	if len(cols["id"]) != 2 {
		t.Fatalf("expected 2 values in 'id' column, got %d", len(cols["id"]))
	}
	if len(cols["name"]) != 2 {
		t.Fatalf("expected 2 values in 'name' column, got %d", len(cols["name"]))
	}
	if cols["name"][0] != "alice" || cols["name"][1] != "bob" {
		t.Errorf("name column = %v, want [alice, bob]", cols["name"])
	}
}

func TestQueryDuckDB_JSONColumnar_Empty(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 1 AS id, 'x' AS name WHERE false",
		queryDuckDBOptions{Format: "json_columnar"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var cols map[string][]any
	if err := json.Unmarshal([]byte(result), &cols); err != nil {
		t.Fatalf("failed to parse JSON: %v\nraw: %s", err, result)
	}
	if len(cols["id"]) != 0 {
		t.Errorf("expected empty id column, got %d values", len(cols["id"]))
	}
}

func TestQueryDuckDB_JSONColumnar_PreservesColumnOrder(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 'z' AS z_col, 'a' AS a_col, 'm' AS m_col",
		queryDuckDBOptions{Format: "json_columnar"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	zIdx := strings.Index(result, `"z_col"`)
	aIdx := strings.Index(result, `"a_col"`)
	mIdx := strings.Index(result, `"m_col"`)
	if zIdx < 0 || aIdx < 0 || mIdx < 0 {
		t.Fatalf("missing column keys in output: %s", result)
	}
	if !(zIdx < aIdx && aIdx < mIdx) {
		t.Errorf("column order not preserved: z=%d, a=%d, m=%d\nraw: %s", zIdx, aIdx, mIdx, result)
	}
}

func TestQueryDuckDB_MaxRows(t *testing.T) {
	s := testServerWithDB(t)

	result, err := s.queryDuckDB(
		"SELECT unnest(range(100)) AS n",
		queryDuckDBOptions{Format: "json_rows", MaxRows: 5},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(result), &rows); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if len(rows) != 5 {
		t.Errorf("expected 5 rows, got %d", len(rows))
	}
}

func TestQueryDuckDB_MaxRows_Zero_UsesDefault(t *testing.T) {
	s := testServerWithDB(t)
	_, err := s.queryDuckDB(
		"SELECT 1 AS val",
		queryDuckDBOptions{MaxRows: 0},
	)
	if err != nil {
		t.Fatalf("queryDuckDB with MaxRows=0 failed: %v", err)
	}
}

func TestQueryDuckDB_MaxRows_CSV(t *testing.T) {
	s := testServerWithDB(t)

	result, err := s.queryDuckDB(
		"SELECT unnest(range(100)) AS n",
		queryDuckDBOptions{Format: "csv", MaxRows: 3},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(result), "\n")
	if len(lines) != 4 {
		t.Errorf("expected 4 lines (header + 3 rows), got %d:\n%s", len(lines), result)
	}
}

func TestQueryDuckDB_InvalidFormat(t *testing.T) {
	s := testServerWithDB(t)
	_, err := s.queryDuckDB(
		"SELECT 1 AS val",
		queryDuckDBOptions{Format: "xml"},
	)
	if err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if !strings.Contains(err.Error(), "format must be") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestQueryDuckDB_TruncationAndClamping(t *testing.T) {
	s := testServerWithDB(t)

	// Truncates to MaxRows and sets Truncated=true, Rows=5
	res, err := s.queryDuckDBResult(
		context.Background(),
		"SELECT unnest(range(100)) AS n",
		queryDuckDBOptions{Format: "csv", MaxRows: 5},
	)
	if err != nil {
		t.Fatalf("queryDuckDBResult failed: %v", err)
	}
	if !res.Truncated || res.Rows != 5 {
		t.Errorf("expected Truncated=true and Rows=5, got Truncated=%v Rows=%d", res.Truncated, res.Rows)
	}

	// MaxRows larger than maxQueryRows (100,000) is clamped rather than failing
	res, err = s.queryDuckDBResult(
		context.Background(),
		"SELECT 1 AS val",
		queryDuckDBOptions{Format: "csv", MaxRows: maxQueryRows + 50000},
	)
	if err != nil {
		t.Fatalf("expected clamped MaxRows to succeed, got error: %v", err)
	}
	if res.Truncated || res.Rows != 1 {
		t.Errorf("expected Truncated=false and Rows=1, got Truncated=%v Rows=%d", res.Truncated, res.Rows)
	}
}

func TestQueryDuckDB_JSONRows_NumericTypes(t *testing.T) {
	s := testServerWithDB(t)
	result, err := s.queryDuckDB(
		"SELECT 42 AS int_val, CAST(3.14 AS DOUBLE) AS float_val, true AS bool_val",
		queryDuckDBOptions{Format: "json_rows"},
	)
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(result), &rows); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}

	intVal, ok := rows[0]["int_val"].(float64)
	if !ok {
		t.Errorf("int_val should be a number, got %T: %v", rows[0]["int_val"], rows[0]["int_val"])
	} else if intVal != 42 {
		t.Errorf("int_val = %v, want 42", intVal)
	}

	floatVal, ok := rows[0]["float_val"].(float64)
	if !ok {
		t.Errorf("float_val should be a number, got %T: %v", rows[0]["float_val"], rows[0]["float_val"])
	} else if floatVal != 3.14 {
		t.Errorf("float_val = %v, want 3.14", floatVal)
	}
}

func TestQueryCacheHandler_RelaysTruncated(t *testing.T) {
	s := testServerWithDB(t)

	req := mcp.CallToolRequest{}
	req.Params.Name = "query_cache"
	req.Params.Arguments = map[string]any{
		"sql":      "SELECT unnest(range(20)) AS n",
		"format":   "json_rows",
		"max_rows": 5,
	}
	res, err := s.queryCacheHandler(context.Background(), req)
	if err != nil {
		t.Fatalf("queryCacheHandler returned error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected non-error result, got: %#v", res)
	}
	if len(res.Content) < 2 {
		t.Fatalf("expected truncation notice in Content[1], got %d content blocks", len(res.Content))
	}
	notice, ok := res.Content[1].(mcp.TextContent)
	if !ok || !strings.Contains(notice.Text, "Showing 5 rows, more exist") {
		t.Errorf("unexpected truncation notice: %#v", res.Content[1])
	}
}

// clearCacheFixture builds home/{important.json, .dbn-go/{state.json, logs/app.json, cache/...}}
// and returns a server whose cache dir is home/.dbn-go/cache, plus the files
// that clear_cache must never remove and the one cached parquet file.
func clearCacheFixture(t *testing.T) (s *Server, protected []string, cached string) {
	t.Helper()
	home := t.TempDir()
	s = testServer(t)
	s.cacheDir = filepath.Join(home, ".dbn-go", "cache")

	cached = filepath.Join(s.cacheDir, "XNAS.ITCH", "trades", "AAPL__raw_symbol__instrument_id__20240101__20240131.parquet")
	protected = []string{
		filepath.Join(home, "important.json"),
		filepath.Join(home, "data.parquet"),
		filepath.Join(home, ".dbn-go", "state.json"),
		filepath.Join(home, ".dbn-go", "logs", "app.json"),
		filepath.Join(s.cacheDir, "notes.json"),
		filepath.Join(s.cacheDir, "XNAS.ITCH", "dataset-notes.json"),
	}
	for _, p := range append([]string{cached}, protected...) {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return s, protected, cached
}

func TestClearCache_NeverRemovesFilesOutsideDatasetSchemaDirs(t *testing.T) {
	for _, tc := range []struct{ dataset, schema string }{
		{"..", ".."},
		{"..", ""},
		{"", ".."},
		{".", "."},
		{".", ""},
		{"", "."},
		{".", ".."},
		{"..", "."},
		{"XNAS.ITCH", ".."},
		{"XNAS.ITCH", "."},
		{"../..", "x"},
		{"XNAS.ITCH", "../.."},
	} {
		t.Run(fmt.Sprintf("%q_%q", tc.dataset, tc.schema), func(t *testing.T) {
			s, protected, cached := clearCacheFixture(t)
			if removed := s.clearCache(tc.dataset, tc.schema); removed != 0 {
				t.Errorf("clearCache removed %d files, want 0", removed)
			}
			for _, p := range append(protected, cached) {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("clearCache(%q, %q) removed %s", tc.dataset, tc.schema, p)
				}
			}
		})
	}
}

func TestClearCacheHandler_RejectsDotNames(t *testing.T) {
	for _, args := range []map[string]any{
		{"dataset": "..", "schema": ".."},
		{"dataset": ".."},
		{"schema": ".."},
		{"dataset": "."},
		{"schema": "."},
	} {
		s, protected, cached := clearCacheFixture(t)
		req := mcp.CallToolRequest{}
		req.Params.Name = "clear_cache"
		req.Params.Arguments = args
		res, err := s.clearCacheHandler(context.Background(), req)
		if err != nil {
			t.Fatalf("clearCacheHandler(%v) returned error: %v", args, err)
		}
		if !res.IsError {
			t.Errorf("clearCacheHandler(%v) succeeded, want a tool error", args)
		}
		for _, p := range append(protected, cached) {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("clearCacheHandler(%v) removed %s", args, p)
			}
		}
	}
}

func TestCacheParquetPath_SymbolsCannotEscapeSchemaDir(t *testing.T) {
	s := testServer(t)
	wantDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	seen := map[string]string{}
	for _, symbols := range []string{
		"../../../../x,AAPL",
		"..",
		"BRK/B",
		`BRK\B`,
		"BRK%2FB", // must not collide with the encoding of BRK/B
		"/etc/x",
		strings.Repeat("../", 80) + "x",
	} {
		path := s.cacheParquetPath("XNAS.ITCH", "trades", symbols, "raw_symbol", "instrument_id", "2024-01-02", "2024-01-03")
		if got := filepath.Dir(path); got != wantDir {
			t.Errorf("symbols %q: file placed in %q, want %q", symbols, got, wantDir)
		}
		if strings.ContainsAny(filepath.Base(path), `/\`) {
			t.Errorf("symbols %q: filename %q contains a path separator", symbols, filepath.Base(path))
		}
		if prev, dup := seen[path]; dup {
			t.Errorf("symbols %q and %q share cache path %q", symbols, prev, path)
		}
		seen[path] = symbols
	}
}

func TestCacheParquetPath_DatesCannotEscapeSchemaDir(t *testing.T) {
	s := testServer(t)
	wantDir := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	path := s.cacheParquetPath("XNAS.ITCH", "trades", "AAPL", "raw_symbol", "instrument_id", "2024/../../x", "../../y")
	if got := filepath.Dir(path); got != wantDir {
		t.Errorf("file placed in %q, want %q", got, wantDir)
	}
}

func TestClearCache_NeverFollowsSymlinksOutsideCache(t *testing.T) {
	for _, filter := range []struct {
		name, dataset, schema string
	}{
		{"dataset_and_schema", "XNAS.ITCH", "trades"},
		{"dataset_only", "XNAS.ITCH", ""},
		{"schema_only", "", "trades"},
		{"unfiltered", "", ""},
	} {
		for _, linkKind := range []string{"schema_symlink", "dataset_symlink"} {
			t.Run(filter.name+"_"+linkKind, func(t *testing.T) {
				s := testServer(t)
				outside := t.TempDir()
				outsideSchema := outside
				if linkKind == "dataset_symlink" {
					outsideSchema = filepath.Join(outside, "trades")
					if err := os.MkdirAll(outsideSchema, 0755); err != nil {
						t.Fatal(err)
					}
				}
				outsideParquet := filepath.Join(outsideSchema, "victim.parquet")
				outsideJSON := filepath.Join(outsideSchema, "victim.json")
				if err := os.WriteFile(outsideParquet, []byte("keep"), 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(outsideJSON, []byte("{}"), 0644); err != nil {
					t.Fatal(err)
				}

				if linkKind == "schema_symlink" {
					dsDir := filepath.Join(s.cacheDir, "XNAS.ITCH")
					if err := os.MkdirAll(dsDir, 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outside, filepath.Join(dsDir, "trades")); err != nil {
						t.Skipf("symlink creation unavailable: %v", err)
					}
				} else {
					if err := os.Symlink(outside, filepath.Join(s.cacheDir, "XNAS.ITCH")); err != nil {
						t.Skipf("symlink creation unavailable: %v", err)
					}
				}

				if removed := s.clearCache(filter.dataset, filter.schema); removed != 0 {
					t.Errorf("clearCache removed %d files through symlink, want 0", removed)
				}
				for _, p := range []string{outsideParquet, outsideJSON} {
					if _, err := os.Stat(p); err != nil {
						t.Errorf("outside file %s was deleted through symlink", p)
					}
				}
			})
		}
	}
}

func TestWriteCacheParquetAndManifest_RefusesSymlinkOutsideCache(t *testing.T) {
	s := testServer(t)
	outside := t.TempDir()
	dsDir := filepath.Join(s.cacheDir, "XNAS.ITCH")
	if err := os.MkdirAll(dsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dsDir, "ohlcv-1s")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	parquetPath := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", "raw_symbol", "instrument_id", "2020-12-28", "2020-12-29")
	if err := s.writeCacheParquet("../../../../tests/data/test_data.ohlcv-1s.dbn", false, parquetPath, nil); err == nil {
		t.Fatal("writeCacheParquet succeeded through symlinked schema dir, want error")
	}
	if err := s.writeCacheManifest(parquetPath, CacheManifest{Symbols: []string{"AAPL"}}); err == nil {
		t.Fatal("writeCacheManifest succeeded through symlinked schema dir, want error")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("files written to outside dir via symlink: %v", entries)
	}
}

func TestLegacyCacheMigration_AvoidsDoubleCountingAndCacheMiss(t *testing.T) {
	s := testServer(t)
	schemaDir := filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s")
	if err := os.MkdirAll(schemaDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Simulate a v0.11.0 cache file for a symbol containing ':' (unencoded on Linux/macOS).
	legacyParquet := filepath.Join(schemaDir, "ES:BF__raw_symbol__instrument_id__20201228__20201229.parquet")
	if err := file.WriteDbnFileAsParquet("../../../../tests/data/test_data.ohlcv-1s.dbn", false, legacyParquet); err != nil {
		t.Fatalf("failed to write legacy parquet: %v", err)
	}
	if err := writeManifest(legacyParquet, CacheManifest{
		Symbols:     []string{"ES:BF"},
		StypeIn:     "raw_symbol",
		StypeOut:    "instrument_id",
		Start:       "2020-12-28",
		End:         "2020-12-29",
		RecordCount: 2,
		Cost:        0.01,
	}); err != nil {
		t.Fatalf("failed to write legacy manifest: %v", err)
	}

	if err := s.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	newParquet := s.cacheParquetPath("GLBX.MDP3", "ohlcv-1s", "ES:BF", "raw_symbol", "instrument_id", "2020-12-28", "2020-12-29")
	if newParquet == legacyParquet {
		t.Fatalf("expected encoded path to differ from legacy path %q", legacyParquet)
	}

	params := &mcp_meta.CommonParams{
		Dataset:   "GLBX.MDP3",
		SchemaStr: "ohlcv-1s",
		Symbols:   []string{"ES:BF"},
		StypeIn:   dbn.SType_RawSymbol,
		StartStr:  "2020-12-28",
		EndStr:    "2020-12-29",
	}
	text, hit, err := s.cachedFetchRangeResult(newParquet, "GLBX.MDP3/ohlcv-1s", params, "ES:BF", CacheManifest{Symbols: params.Symbols, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: params.StartStr, End: params.EndStr}, false)
	if err != nil {
		t.Fatalf("cachedFetchRangeResult failed: %v", err)
	}
	if !hit {
		t.Fatal("expected legacy cache entry to be migrated and produce a cache hit")
	}
	if !strings.Contains(text, `"status":"cache_hit"`) {
		t.Errorf("unexpected response: %s", text)
	}

	if _, err := os.Stat(legacyParquet); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("legacy parquet %s still exists after migration", legacyParquet)
	}
	if _, err := os.Stat(manifestPath(legacyParquet)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("legacy manifest %s still exists after migration", manifestPath(legacyParquet))
	}
	if _, err := os.Stat(newParquet); err != nil {
		t.Errorf("migrated parquet %s missing: %v", newParquet, err)
	}
	if _, err := os.Stat(manifestPath(newParquet)); err != nil {
		t.Errorf("migrated manifest %s missing: %v", manifestPath(newParquet), err)
	}

	// Verify the view glob only sees the single migrated file (2 rows, not 4).
	res, err := s.queryDuckDB(`SELECT count(*) AS n FROM "GLBX.MDP3/ohlcv-1s"`, queryDuckDBOptions{})
	if err != nil {
		t.Fatalf("queryDuckDB failed: %v", err)
	}
	if res != "n\n2\n" {
		t.Errorf("row count = %q, want %q", res, "n\n2\n")
	}
}

func TestCacheParquetRefreshPreservesPreviousData(t *testing.T) {
	s := testServerWithDB(t)
	dir := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1s")
	m := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := filepath.Join(dir, m.filename(false))
	src := "../../../../tests/data/test_data.ohlcv-1s.dbn"
	if err := s.writeCacheParquet(src, false, path, &m); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.countParquetRecords(path); err != nil || rows != 2 {
		t.Fatalf("fresh write has %d rows (err %v), want 2", rows, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeCacheParquet(filepath.Join(t.TempDir(), "missing.dbn"), false, path, nil); err == nil {
		t.Fatal("expected refresh to fail")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed refresh changed previous parquet: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected parquet and sidecar only, got %v, %v", entries, err)
	}
	if err := s.writeCacheParquet(src, false, path, nil); err != nil {
		t.Fatalf("retry refresh: %v", err)
	}
}

// "+01:00" and "+0100" name the same instant and the same cache file, so a
// request that spells the offset differently is the same query.
func TestCacheLookupMatchesEquivalentTimestampSpellings(t *testing.T) {
	s := testServerWithDB(t)
	dir := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1s")
	cached := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28T01:00:00+01:00", End: "2020-12-29T01:00:00+01:00"}
	path := filepath.Join(dir, cached.filename(false))
	if err := s.writeCacheParquet("../../../../tests/data/test_data.ohlcv-1s.dbn", false, path, &cached); err != nil {
		t.Fatal(err)
	}

	want := cached
	want.Start, want.End = "2020-12-28T01:00:00+0100", "2020-12-29T01:00:00+0100"
	if got := filepath.Join(dir, want.filename(false)); got != path {
		t.Fatalf("the two spellings name different files: %s and %s", got, path)
	}
	info, err := s.lookupCacheEntry(path, want, false)
	if err != nil || info == nil {
		t.Fatalf("lookup with the other spelling: info=%v, err=%v; want a hit", info, err)
	}
}

func TestSameQueryComparesInstants(t *testing.T) {
	base := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28T00:00:00Z", End: "2020-12-29T00:00:00Z"}
	for _, tc := range []struct {
		start string
		want  bool
	}{
		{"2020-12-28T00:00:00Z", true},
		{"2020-12-28T01:00:00+01:00", true},  // the same instant
		{"2020-12-28T00:00:00+01:00", false}, // an hour earlier
		{"not a time", false},
	} {
		other := base
		other.Start = tc.start
		if got := base.sameQuery(other); got != tc.want {
			t.Errorf("sameQuery with start %q = %v, want %v", tc.start, got, tc.want)
		}
	}
}

func TestCacheLookupDisplacesPercentEncodedLegacyOwner(t *testing.T) {
	s := testServer(t)
	dir := filepath.Join(s.cacheDir, "GLBX.MDP3", "trades")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	want := CacheManifest{Symbols: []string{"A:B"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	literal := want
	literal.Symbols = []string{"A%3AB"}
	path := filepath.Join(dir, want.filename(false))
	if err := os.WriteFile(path, []byte("literal percent symbol"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(path, literal); err != nil {
		t.Fatal(err)
	}
	info, err := s.lookupCacheEntry(path, want, false)
	if err != nil || info != nil {
		t.Fatalf("lookup returned wrong owner: %v, %v", info, err)
	}
	moved := filepath.Join(dir, literal.filename(false))
	b, err := os.ReadFile(moved)
	if err != nil || string(b) != "literal percent symbol" {
		t.Fatalf("lost legacy data: %v", err)
	}
	info, err = s.lookupCacheEntry(moved, literal, false)
	if err != nil || info == nil {
		t.Fatalf("missing literal symbol hit: %v, %v", info, err)
	}
}

func TestCacheLookupChecksOnlyCandidateNames(t *testing.T) {
	s := testServer(t)
	dir := filepath.Join(s.cacheDir, "GLBX.MDP3", "trades")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	want := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	unrelated := filepath.Join(dir, "unrelated.parquet")
	if err := os.WriteFile(unrelated, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(unrelated, want); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, want.filename(false))
	info, err := s.lookupCacheEntry(path, want, false)
	if info != nil || err != nil {
		t.Fatalf("unrelated file treated as legacy candidate: %v, %v", info, err)
	}
	if err := os.WriteFile(path, []byte("unknown"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.lookupCacheEntry(path, want, false); err == nil {
		t.Fatal("accepted entry with no manifest")
	}
	if err := writeManifest(path, want); err != nil {
		t.Fatal(err)
	}
	if info, err := s.lookupCacheEntry(path, want, false); info == nil || err != nil {
		t.Fatalf("expected cache hit: %v, %v", info, err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("lookup removed unrelated file", err)
	}
}
