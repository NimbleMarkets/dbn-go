// Copyright (c) 2024-2025 Neomantra Corp

package mcp_data

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/file"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	testOhlcvDbnZst     = "../../../../tests/data/test_data.ohlcv-1s.v3.dbn.zst"
	testImbalanceDbnZst = "../../../../tests/data/test_data.imbalance.v3.dbn.zst"
	// Written by the v0.11.0 dbn-go-file from testImbalanceDbnZst: auction_time is UBIGINT.
	testLegacyImbalanceParquet = "testdata/imbalance.v0.11.0.parquet"
)

func copyTestFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func initTestCache(t *testing.T, s *Server) {
	t.Helper()
	if err := s.InitCache(); err != nil {
		t.Fatalf("InitCache failed: %v", err)
	}
	t.Cleanup(func() { s.Close() })
}

// A v0.11.0 cache file whose manifest was never written must not lock the
// query out: force=true replaces it, and the unforced error says so.
func TestForcedFetchReplacesUnverifiedEntry(t *testing.T) {
	s := testServerWithDB(t)
	want := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", want.StypeIn, want.StypeOut, want.Start, want.End)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("no manifest"), 0644); err != nil {
		t.Fatal(err)
	}
	params := &mcp_meta.CommonParams{Dataset: "XNAS.ITCH", SchemaStr: "ohlcv-1s", Symbols: want.Symbols, StypeIn: dbn.SType_RawSymbol, StartStr: want.Start, EndStr: want.End}

	_, hit, err := s.cachedFetchRangeResult(path, "XNAS.ITCH/ohlcv-1s", params, "AAPL", want, false)
	if !errors.Is(err, errUnverifiedEntry) || hit {
		t.Fatalf("unforced lookup: hit=%v err=%v, want errUnverifiedEntry", hit, err)
	}
	if !strings.Contains(err.Error(), "force=true") {
		t.Errorf("error does not say how to recover: %v", err)
	}

	_, hit, err = s.cachedFetchRangeResult(path, "XNAS.ITCH/ohlcv-1s", params, "AAPL", want, true)
	if err != nil || hit {
		t.Fatalf("forced lookup: hit=%v err=%v, want a miss", hit, err)
	}
	// The fetch then publishes over the unverified file, as for a new entry.
	prior, err := s.lookupCacheEntry(path, want, true)
	if err != nil || prior != nil {
		t.Fatalf("forced lookup before publish: %v, %v", prior, err)
	}
	if err := s.writeCacheParquet(testOhlcvDbnZst, true, path, &want); err != nil {
		t.Fatal(err)
	}
	if info, err := s.lookupCacheEntry(path, want, false); err != nil || info == nil {
		t.Fatalf("entry not verified after replacement: %v, %v", info, err)
	}
	if n := s.countParquetRecords(path); n != 2 {
		t.Errorf("replaced entry has %d rows, want 2", n)
	}
}

// A forced fetch that fails while replacing an unverified file must leave the
// old file unverified: its contents were never matched to the query.
func TestFailedForcedReplacementLeavesEntryUnverified(t *testing.T) {
	s := testServerWithDB(t)
	want := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", want.StypeIn, want.StypeOut, want.Start, want.End)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("no manifest"), 0644); err != nil {
		t.Fatal(err)
	}

	// The new Parquet file is converted, but moving it into place fails.
	failure := errors.New("rename failed")
	rename := renameCacheFile
	renameCacheFile = func(root *os.Root, from, to string) error {
		if strings.HasSuffix(to, ".parquet") {
			return failure
		}
		return rename(root, from, to)
	}
	t.Cleanup(func() { renameCacheFile = rename })

	if err := s.writeCacheParquet(testOhlcvDbnZst, true, path, &want); !errors.Is(err, failure) {
		t.Fatalf("writeCacheParquet: %v, want the rename failure", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "no manifest" {
		t.Fatalf("old file is now %q (err %v), want it kept", got, err)
	}
	if info, err := s.lookupCacheEntry(path, want, false); !errors.Is(err, errUnverifiedEntry) {
		t.Fatalf("lookup after the failed replacement: info=%v, err=%v; want errUnverifiedEntry", info, err)
	}
}

// A cache hit that renames a v0.11.0 file to its encoded name must not leave
// the views reading the old name.
func TestCacheHitMigrationKeepsViewQueryable(t *testing.T) {
	s := testServer(t)
	want := CacheManifest{Symbols: []string{"ES:BF"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	dir := filepath.Join(s.cacheDir, "XNAS.ITCH", "imbalance")
	legacyPath := filepath.Join(dir, want.filename(true))
	copyTestFile(t, testLegacyImbalanceParquet, legacyPath)
	if err := writeManifest(legacyPath, want); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	const query = `SELECT count(*) AS n FROM xnas_itch_imbalance`
	if res, err := s.queryDuckDB(query, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Fatalf("before the cache hit: %q, %v", res, err)
	}

	path := s.cacheParquetPath("XNAS.ITCH", "imbalance", "ES:BF", want.StypeIn, want.StypeOut, want.Start, want.End)
	if path == legacyPath {
		t.Fatalf("the encoded path equals the legacy path %q", legacyPath)
	}
	params := &mcp_meta.CommonParams{Dataset: "XNAS.ITCH", SchemaStr: "imbalance", Symbols: want.Symbols, StypeIn: dbn.SType_RawSymbol, StartStr: want.Start, EndStr: want.End}
	if _, hit, err := s.cachedFetchRangeResult(path, "XNAS.ITCH/imbalance", params, "ES:BF", want, false); err != nil || !hit {
		t.Fatalf("cache lookup: hit=%v, err=%v; want a hit", hit, err)
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the legacy file was not renamed: %v", err)
	}

	if res, err := s.queryDuckDB(query, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Errorf("after the cache hit: %q, %v", res, err)
	}
}

// An unreadable file beside a healthy one in the same directory breaks every
// query of that view, so the view must be reported as broken.
func TestUnreadableFileBesideHealthyFileIsReported(t *testing.T) {
	s := testServer(t)
	healthy := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1s")
	mixed := filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s")
	for _, d := range []string{healthy, mixed} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(healthy, "ok.parquet"), filepath.Join(mixed, "a.parquet")} {
		if err := file.WriteDbnFileAsParquet(testOhlcvDbnZst, true, path); err != nil {
			t.Fatal(err)
		}
	}
	// An interrupted v0.11.0 fetch leaves an empty Parquet file behind.
	if err := os.WriteFile(filepath.Join(mixed, "z.parquet"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	if reason := s.viewError("GLBX.MDP3/ohlcv-1s"); !strings.Contains(reason, "z.parquet") {
		t.Errorf("view error for the mixed directory = %q, want it to name z.parquet", reason)
	}
	if reason := s.viewError("XNAS.ITCH/ohlcv-1s"); reason != "" {
		t.Errorf("view error for the healthy directory = %q, want none", reason)
	}
	if res, err := s.queryDuckDB(`SELECT count(*) AS n FROM xnas_itch_ohlcv_1s`, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Errorf("healthy view: %q, %v", res, err)
	}
}

// Forcing must not disturb an unverified file sitting at the legacy name.
func TestForcedLookupLeavesUnverifiedLegacyFile(t *testing.T) {
	s := testServer(t)
	want := CacheManifest{Symbols: []string{"ES:BF"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	dir := filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s")
	legacy := filepath.Join(dir, want.filename(true))
	path := filepath.Join(dir, want.filename(false))
	if legacy == path {
		t.Fatal("expected distinct legacy and encoded names")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.lookupCacheEntry(path, want, false); !errors.Is(err, errUnverifiedEntry) {
		t.Fatalf("unforced lookup err = %v, want errUnverifiedEntry", err)
	}
	if info, err := s.lookupCacheEntry(path, want, true); err != nil || info != nil {
		t.Fatalf("forced lookup: %v, %v, want a miss", info, err)
	}
	if b, err := os.ReadFile(legacy); err != nil || string(b) != "keep" {
		t.Fatalf("legacy file changed: %q, %v", b, err)
	}
}

// writeStaleEntry writes a cache entry whose Parquet file is a placeholder
// attributed to an older writer, with the real DBN retained beside it.
func writeStaleEntry(t *testing.T, s *Server) (path string, placeholder []byte) {
	t.Helper()
	m := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29", RecordCount: 2, Cost: 0.25}
	path = s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", m.StypeIn, m.StypeOut, m.Start, m.End)
	if err := s.writeCacheParquet(testOhlcvDbnZst, true, path, &m); err != nil {
		t.Fatal(err)
	}
	hash, err := s.writeCacheDbn(testOhlcvDbnZst, path)
	if err != nil {
		t.Fatal(err)
	}
	placeholder = []byte("parquet from an older writer")
	if err := os.WriteFile(path, placeholder, 0644); err != nil {
		t.Fatal(err)
	}
	m.DbnSHA256 = hash
	m.ParquetWriterVersion = file.ParquetWriterVersion - 1
	if err := s.writeCacheManifest(path, m); err != nil {
		t.Fatal(err)
	}
	return path, placeholder
}

func TestInitCacheRebuildsStaleParquetFromRetainedDbn(t *testing.T) {
	s := testServer(t)
	path, _ := writeStaleEntry(t, s)
	initTestCache(t, s)

	res, err := s.queryDuckDB(`SELECT count(*) AS n FROM xnas_itch_ohlcv_1s`, queryDuckDBOptions{})
	if err != nil || res != "n\n2\n" {
		t.Fatalf("rebuilt view: %q, %v", res, err)
	}
	m := readManifest(path)
	if m == nil || m.ParquetWriterVersion != file.ParquetWriterVersion {
		t.Fatalf("manifest not restamped: %+v", m)
	}
	if m.Cost != 0.25 || m.RecordCount != 2 || m.DbnSHA256 == "" || m.FetchedAt == "" {
		t.Errorf("rebuild lost manifest fields: %+v", m)
	}
	want, _ := os.ReadFile(testOhlcvDbnZst)
	if got, err := os.ReadFile(dbnPath(path)); err != nil || !bytes.Equal(got, want) {
		t.Errorf("retained DBN differs from the source: %v", err)
	}
}

func TestInitCacheKeepsParquetWhenRetainedDbnDoesNotMatch(t *testing.T) {
	s := testServer(t)
	path, placeholder := writeStaleEntry(t, s)
	if err := os.WriteFile(dbnPath(path), []byte("truncated"), 0644); err != nil {
		t.Fatal(err)
	}
	// The placeholder is not valid Parquet, so its view is skipped; startup still succeeds.
	initTestCache(t, s)

	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, placeholder) {
		t.Fatalf("parquet replaced from a DBN that failed its hash: %v", err)
	}
	if m := readManifest(path); m == nil || m.ParquetWriterVersion == file.ParquetWriterVersion {
		t.Errorf("manifest restamped without a rebuild: %+v", m)
	}
}

func TestClearAndListCacheCoverRetainedDbn(t *testing.T) {
	s := testServerWithDB(t)
	m := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29", ParquetWriterVersion: file.ParquetWriterVersion}
	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", m.StypeIn, m.StypeOut, m.Start, m.End)
	if err := s.writeCacheParquet(testOhlcvDbnZst, true, path, &m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writeCacheDbn(testOhlcvDbnZst, path); err != nil {
		t.Fatal(err)
	}
	entries := s.listCacheEntries()
	if len(entries) != 1 || len(entries[0].Files) != 1 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	fi := entries[0].Files[0]
	if fi.DbnSizeBytes == 0 || fi.ParquetWriterVersion != file.ParquetWriterVersion {
		t.Errorf("list_cache file info: %+v", fi)
	}
	if entries[0].TotalSize != fi.SizeBytes+fi.DbnSizeBytes {
		t.Errorf("total size %d, want %d", entries[0].TotalSize, fi.SizeBytes+fi.DbnSizeBytes)
	}

	if removed := s.clearCache("XNAS.ITCH", "ohlcv-1s"); removed != 1 {
		t.Errorf("removed %d files, want 1", removed)
	}
	if _, err := os.Stat(filepath.Join(s.cacheDir, "XNAS.ITCH")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cache directory not emptied (retained DBN left behind?): %v", err)
	}
}

// Imbalance files from v0.11.0 store auction_time as UBIGINT. They must stay
// queryable, alone and beside files from the current writer.
func TestLegacyImbalanceAuctionTimeIsReadable(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		s := testServer(t)
		dir := filepath.Join(s.cacheDir, "XNAS.ITCH", "imbalance")
		copyTestFile(t, testLegacyImbalanceParquet, filepath.Join(dir, "legacy.parquet"))
		wantRows := "2"
		if mixed {
			if err := file.WriteDbnFileAsParquet(testImbalanceDbnZst, true, filepath.Join(dir, "current.parquet")); err != nil {
				t.Fatal(err)
			}
			wantRows = "4"
		}
		initTestCache(t, s)

		for view, wantType := range map[string]string{
			`"XNAS.ITCH/imbalance"`: "TIMESTAMPTZ_NS",
			`xnas_itch_imbalance`:   "TIMESTAMP WITH TIME ZONE",
		} {
			res, err := s.queryDuckDB(`SELECT count(*) AS n, count(DISTINCT typeof(auction_time)) AS types, any_value(typeof(auction_time)) AS t, count(DISTINCT epoch_ns(auction_time)) AS vals FROM `+view, queryDuckDBOptions{})
			if err != nil {
				t.Fatalf("mixed=%v: query %s failed: %v", mixed, view, err)
			}
			// The legacy and current files hold the same records, so every value must agree.
			if want := "n,types,t,vals\n" + wantRows + ",1," + wantType + ",1\n"; res != want {
				t.Errorf("mixed=%v: %s = %q, want %q", mixed, view, res, want)
			}
		}
	}
}

// One directory that DuckDB cannot read must not remove every other view or
// stop the server from starting.
func TestUnreadableCacheDirectoryIsIsolated(t *testing.T) {
	s := testServer(t)
	good := filepath.Join(s.cacheDir, "XNAS.ITCH", "ohlcv-1s")
	bad := filepath.Join(s.cacheDir, "XNAS.ITCH", "trades")
	// An interrupted v0.11.0 fetch leaves an empty Parquet file behind.
	empty := filepath.Join(s.cacheDir, "XNAS.ITCH", "mbp-1")
	for _, d := range []string{good, bad, empty} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.WriteDbnFileAsParquet(testOhlcvDbnZst, true, filepath.Join(good, "ok.parquet")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "bad.parquet"), []byte("not parquet"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(empty, "empty.parquet"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	res, err := s.queryDuckDB(`SELECT count(*) AS n FROM xnas_itch_ohlcv_1s`, queryDuckDBOptions{})
	if err != nil || res != "n\n2\n" {
		t.Fatalf("healthy view: %q, %v", res, err)
	}
	for _, e := range s.listCacheEntries() {
		unreadable := e.ViewName == "XNAS.ITCH/trades" || e.ViewName == "XNAS.ITCH/mbp-1"
		if unreadable != (e.ViewError != "") {
			t.Errorf("view_error for %s = %q", e.ViewName, e.ViewError)
		}
	}
	out, err := s.describeCacheHandler(context.Background(), mcp.CallToolRequest{})
	if err != nil || out.IsError {
		t.Fatalf("describe_cache failed with one unreadable view: %v, %+v", err, out)
	}

	// Clearing the bad directory restores a clean state.
	s.clearCache("XNAS.ITCH", "trades")
	if reason := s.viewError("XNAS.ITCH/trades"); reason != "" {
		t.Errorf("view error not cleared: %s", reason)
	}
}
