// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

	testStatisticsDbnZst = "../../../../tests/data/test_data.statistics.v3.dbn.zst"
	// Written by the v0.11.0 dbn-go-file from testStatisticsDbnZst: sequence is USMALLINT.
	testLegacyStatisticsParquet = "testdata/statistics.v0.11.0.parquet"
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
	if n, err := s.countParquetRecords(path); err != nil || n != 2 {
		t.Errorf("replaced entry has %d rows (err %v), want 2", n, err)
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
		if strings.Contains(from, ".cache-") && strings.HasSuffix(to, ".parquet") {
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

// legacyOhlcvEntry writes a two-row v0.11.0 Parquet file for want at its
// unencoded file name, with no manifest, and returns that path.
func legacyOhlcvEntry(t *testing.T, s *Server, want CacheManifest) (legacy string) {
	t.Helper()
	legacy = filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s", want.filename(true))
	if legacy == glbxOhlcvPath(s, want) {
		t.Fatal("expected distinct legacy and encoded names")
	}
	if err := os.MkdirAll(filepath.Dir(legacy), 0755); err != nil {
		t.Fatal(err)
	}
	if err := file.WriteDbnFileAsParquet(testOhlcvDbnZst, true, legacy); err != nil {
		t.Fatal(err)
	}
	return legacy
}

// glbxOhlcvPath is the current, encoded cache path for want. InitCache
// resolves the cache directory, so it is computed when it is needed.
func glbxOhlcvPath(s *Server, want CacheManifest) string {
	return filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s", want.filename(false))
}

const countGlbxOhlcv = `SELECT count(*) AS n FROM glbx_mdp3_ohlcv_1s`

// wantSetAside checks that the unverified file at legacy was moved out of the
// view with its contents intact, not deleted.
func wantSetAside(t *testing.T, legacy string, contents []byte) {
	t.Helper()
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unverified file is still at %s (stat err %v)", filepath.Base(legacy), err)
	}
	if got, err := os.ReadFile(legacy + unverifiedSuffix); err != nil || !bytes.Equal(got, contents) {
		t.Errorf("the unverified file was not kept intact at %s%s: %v", filepath.Base(legacy), unverifiedSuffix, err)
	}
}

// A forced fetch over a v0.11.0 file with no manifest must leave one copy in
// the view, and the next ordinary request must hit it. The old file's name
// does not prove which query wrote it, so it is set aside, not deleted.
func TestForcedFetchSetsAsideUnverifiedLegacyFile(t *testing.T) {
	for _, tc := range []struct {
		name, symbol, start string
	}{
		{"symbol with a colon", "ES:BF", "2020-12-28"},
		{"symbol ending in a period", "ABC.", "2020-12-28"},
		// "ES%3ABF" is also the current name for the symbol ES:BF.
		{"name that is another query's encoding", "ES%3ABF", "2020-12-28"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			want := CacheManifest{Symbols: []string{tc.symbol}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: tc.start, End: "2020-12-29"}
			legacy := legacyOhlcvEntry(t, s, want)
			contents, err := os.ReadFile(legacy)
			if err != nil {
				t.Fatal(err)
			}
			initTestCache(t, s)
			path := glbxOhlcvPath(s, want)

			stored := want
			if err := s.storeFetchLocked(testOhlcvDbnZst, path, &stored, true); err != nil {
				t.Fatalf("storing the forced fetch: %v", err)
			}

			wantSetAside(t, legacy, contents)
			if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
				t.Errorf("view after the forced fetch: %q, %v; want 2 rows", res, err)
			}
			if info, err := s.lookupCacheEntry(path, want, false); err != nil || info == nil {
				t.Errorf("next ordinary lookup: info=%v, err=%v; want a hit", info, err)
			}
		})
	}
}

// Two accepted start times almost four hours apart get the same file name, so
// a file with no manifest may hold either range. A forced fetch of one range
// must not destroy what may be the other range's only copy.
func TestForcedFetchSetsAsideUnverifiedFileAtRequestedName(t *testing.T) {
	s := testServerWithDB(t)
	narrow := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28T12:00:00.1230400", End: "2020-12-29"}
	broad := narrow
	broad.Start = "2020-12-28T12:00:00.123-04:00"
	if narrow.sameQuery(broad) || narrow.filename(false) != broad.filename(false) {
		t.Fatalf("want two different ranges with one file name, got %q and %q", narrow.filename(false), broad.filename(false))
	}

	path := filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s", narrow.filename(false))
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	// The broader range's v0.11.0 file, whose manifest is missing.
	if err := file.WriteDbnFileAsParquet(testOhlcvDbnZst, true, path); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	stored := narrow
	if err := s.storeFetchLocked(testOhlcvDbnZst, path, &stored, true); err != nil {
		t.Fatalf("storing the forced fetch: %v", err)
	}

	if got, err := os.ReadFile(path + unverifiedSuffix); err != nil || !bytes.Equal(got, contents) {
		t.Errorf("the unverified file was not kept intact at %s%s: %v", filepath.Base(path), unverifiedSuffix, err)
	}
	if info, err := s.lookupCacheEntry(path, narrow, false); err != nil || info == nil {
		t.Errorf("lookup of the fetched range: info=%v, err=%v; want a hit", info, err)
	}
	if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Errorf("view after the forced fetch: %q, %v; want 2 rows", res, err)
	}
}

// A cache that an earlier forced fetch left with both copies recovers on the
// next request: the verified entry is a hit and the legacy copy is set aside.
func TestLookupSetsAsideLegacyFileBesideVerifiedEntry(t *testing.T) {
	s := testServer(t)
	want := CacheManifest{Symbols: []string{"ES:BF"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	legacy := legacyOhlcvEntry(t, s, want)
	contents, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeCacheParquet(testOhlcvDbnZst, true, glbxOhlcvPath(s, want), &want); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)
	path := glbxOhlcvPath(s, want)
	// With both copies in place the view would count every row twice, so it
	// is not offered at all.
	if reason := s.viewError("GLBX.MDP3/ohlcv-1s"); !strings.Contains(reason, filepath.Base(legacy)) {
		t.Errorf("view error at startup = %q, want it to name the unverified copy", reason)
	}

	if info, err := s.lookupCacheEntry(path, want, false); err != nil || info == nil {
		t.Fatalf("lookup: info=%v, err=%v; want a hit", info, err)
	}
	wantSetAside(t, legacy, contents)
	if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Errorf("view after the lookup: %q, %v; want 2 rows", res, err)
	}
}

// An unverified file at the requested name must not hide a verified v0.11.0
// entry for the same query at its legacy name. The verified entry takes the
// requested name and the unverified file is set aside, with or without force.
// Before, force=true failed with the same "use force=true" error.
func TestVerifiedLegacyEntryReplacesUnverifiedFileAtRequestedName(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			s := testServer(t)
			want := CacheManifest{Symbols: []string{"ES:BF"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
			legacy := legacyOhlcvEntry(t, s, want)
			if err := writeManifest(legacy, want); err != nil {
				t.Fatal(err)
			}
			path := glbxOhlcvPath(s, want)
			if err := os.WriteFile(path, []byte("no manifest"), 0644); err != nil {
				t.Fatal(err)
			}

			info, err := s.lookupCacheEntry(path, want, force)
			if err != nil || info == nil {
				t.Fatalf("lookup: info=%v, err=%v; want the verified entry", info, err)
			}
			// The requested name now holds the verified data, and the file
			// that was there is kept beside it.
			if got, err := os.ReadFile(path + unverifiedSuffix); err != nil || string(got) != "no manifest" {
				t.Errorf("the unverified file was not kept intact: %q, %v", got, err)
			}
			if !isParquetFile(path) {
				t.Error("the requested name does not hold the verified Parquet data")
			}
			if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the verified entry was not moved from its legacy name (stat err %v)", err)
			}
			if m := readManifest(path); !m.verifiesQuery() || !want.sameQuery(m.normalizedQuery()) {
				t.Errorf("manifest at the requested name = %+v; want the query's", m)
			}
		})
	}
}

// Files set aside as unverified are not left behind when the cache is cleared.
func TestClearCacheRemovesSetAsideFiles(t *testing.T) {
	s := testServer(t)
	dir := filepath.Join(s.cacheDir, "GLBX.MDP3", "ohlcv-1s")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	// Only the names that setAsideUnverified generates are the cache's own.
	// setAsideUnverified adds no number first, then -2 up to -1000.
	ours := []string{
		"a.parquet",
		"b.parquet" + unverifiedSuffix,
		"c.parquet" + unverifiedSuffix + "-2",
		"d.parquet" + unverifiedSuffix + "-17",
		"e.parquet" + unverifiedSuffix + "-1000",
		// A symbol can itself contain the suffix; the last one counts.
		"SYM.parquet.unverified__raw_symbol.parquet" + unverifiedSuffix,
	}
	foreign := []string{
		"orders.parquet.unverified.backup",
		"notes.parquet.unverified.txt",
		"f.parquet.unverified-",
		"g.parquet.unverified-2x",
		"h.parquet.unverified-old",
		"i.parquet.unverified-0",
		"j.parquet.unverified-1",
		"k.parquet.unverified-01",
		"l.parquet.unverified-02",
		"m.parquet.unverified-1001",
		"n.parquet.unverified-+2",
	}
	for _, name := range slices.Concat(ours, foreign) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	removeCacheFiles(dir, s.cacheDir)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	slices.Sort(left)
	slices.Sort(foreign)
	if !slices.Equal(left, foreign) {
		t.Errorf("after clearing, the directory holds %q; want only the files the cache did not create, %q", left, foreign)
	}
}

// truncatedNameQuery returns a 28-symbol query whose file name is truncated so
// that the current name holds no "%" escape and still differs from the
// v0.11.0 name: the symbol with the escaped character is the last one that
// fits unescaped and the first one that does not fit escaped.
func truncatedNameQuery(t *testing.T) CacheManifest {
	t.Helper()
	for special := 1; special < 28; special++ {
		for pad := 0; pad < 12; pad++ {
			q := CacheManifest{StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
			for i := range 28 {
				symbol := fmt.Sprintf("SYMBOL%02d", i)
				if i == special {
					symbol += ":" + strings.Repeat("X", pad)
				}
				q.Symbols = append(q.Symbols, symbol)
			}
			if current := q.filename(false); current != q.filename(true) && !strings.Contains(current, "%") {
				return q
			}
		}
	}
	t.Fatal("found no query whose truncated name differs from its legacy name without an escape")
	return CacheManifest{}
}

// A verified entry whose long name was truncated has no "%" in it, yet its
// v0.11.0 name can differ. An unverified file at that name must still keep
// the view unavailable.
func TestUnsettledCopyBehindTruncatedNameFailsTheView(t *testing.T) {
	s := testServer(t)
	want := truncatedNameQuery(t)
	legacy := legacyOhlcvEntry(t, s, want)
	if err := s.writeCacheParquet(testOhlcvDbnZst, true, glbxOhlcvPath(s, want), &want); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	if reason := s.viewError("GLBX.MDP3/ohlcv-1s"); !strings.Contains(reason, filepath.Base(legacy)) {
		t.Errorf("view error = %q, want it to name the unverified copy", reason)
	}
	if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err == nil {
		t.Errorf("the view answered %q with both copies in place", res)
	}
}

// If the unverified copy cannot be set aside, the view would count its rows
// twice. The fetch must say so, and the view must stay unavailable until the
// copy is out of the way.
func TestFailedSetAsideFailsTheFetchAndTheView(t *testing.T) {
	s := testServer(t)
	want := CacheManifest{Symbols: []string{"ES:BF"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	legacy := legacyOhlcvEntry(t, s, want)
	contents, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)
	path := glbxOhlcvPath(s, want)

	failure := errors.New("permission denied")
	rename := renameCacheFile
	renameCacheFile = func(root *os.Root, from, to string) error {
		if strings.Contains(to, unverifiedSuffix) {
			return failure
		}
		return rename(root, from, to)
	}
	t.Cleanup(func() { renameCacheFile = rename })

	stored := want
	stored.Cost = 1.25
	if err := s.storeFetchLocked(testOhlcvDbnZst, path, &stored, true); !errors.Is(err, failure) {
		t.Fatalf("storing the forced fetch: %v; want the set-aside failure", err)
	}
	// The data was fetched and paid for, so its manifest is complete even
	// though the fetch reports the failure. The DBN checksum is what lets a
	// later Parquet writer rebuild the entry without fetching again.
	if m := readManifest(path); m == nil || m.RecordCount != 2 || m.Cost != 1.25 || m.DbnSHA256 == "" || m.ParquetWriterVersion != file.ParquetWriterVersion {
		t.Errorf("manifest after the failed set-aside = %+v; want the record count, cost, DBN checksum, and writer version", m)
	}
	if reason := s.viewError("GLBX.MDP3/ohlcv-1s"); !strings.Contains(reason, filepath.Base(legacy)) {
		t.Errorf("view error = %q, want it to name the unverified copy", reason)
	}
	if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err == nil {
		t.Errorf("the view answered %q with both copies in place", res)
	}

	// Once the copy can be moved, the next request settles the cache.
	renameCacheFile = rename
	if info, err := s.lookupCacheEntry(path, want, false); err != nil || info == nil {
		t.Fatalf("lookup after the failure cleared: info=%v, err=%v; want a hit", info, err)
	}
	wantSetAside(t, legacy, contents)
	if res, err := s.queryDuckDB(countGlbxOhlcv, queryDuckDBOptions{}); err != nil || res != "n\n2\n" {
		t.Errorf("view after settling: %q, %v; want 2 rows", res, err)
	}
}

// A cache hit on a file that cannot be read must not be reported as a
// successful range with zero records.
func TestCacheHitOnUnreadableFileIsAnError(t *testing.T) {
	s := testServerWithDB(t)
	want := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := s.cacheParquetPath("XNAS.ITCH", "ohlcv-1s", "AAPL", want.StypeIn, want.StypeOut, want.Start, want.End)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(path, want); err != nil {
		t.Fatal(err)
	}
	params := &mcp_meta.CommonParams{Dataset: "XNAS.ITCH", SchemaStr: "ohlcv-1s", Symbols: want.Symbols, StypeIn: dbn.SType_RawSymbol, StartStr: want.Start, EndStr: want.End}

	text, hit, err := s.cachedFetchRangeResult(path, "XNAS.ITCH/ohlcv-1s", params, "AAPL", want, false)
	if err == nil || hit {
		t.Fatalf("lookup of an unreadable file: hit=%v, err=%v, text=%s; want an error", hit, err, text)
	}
	if !strings.Contains(err.Error(), "force=true") {
		t.Errorf("error does not say how to recover: %v", err)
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

// Statistics files from v0.11.0 declare sequence as a 16-bit column; it is now
// 32-bit, as the field is. They must stay queryable, alone and beside files
// from the current writer, with one column type either way.
func TestLegacyStatisticsSequenceIsReadable(t *testing.T) {
	// DuckDB takes a glob's column types from the first file it opens, so the
	// current file is tried on both sides of the legacy one.
	for _, current := range []string{"", "a_current.parquet", "z_current.parquet"} {
		s := testServer(t)
		dir := filepath.Join(s.cacheDir, "GLBX.MDP3", "statistics")
		copyTestFile(t, testLegacyStatisticsParquet, filepath.Join(dir, "legacy.parquet"))
		wantRows := "2"
		if current != "" {
			if err := file.WriteDbnFileAsParquet(testStatisticsDbnZst, true, filepath.Join(dir, current)); err != nil {
				t.Fatal(err)
			}
			wantRows = "4"
		}
		initTestCache(t, s)

		for _, view := range []string{`"GLBX.MDP3/statistics"`, `glbx_mdp3_statistics`} {
			res, err := s.queryDuckDB(`SELECT count(*) AS n, count(DISTINCT typeof(sequence)) AS types, any_value(typeof(sequence)) AS t, count(DISTINCT sequence) AS vals FROM `+view, queryDuckDBOptions{})
			if err != nil {
				t.Fatalf("beside %q: query %s failed: %v", current, view, err)
			}
			// The legacy and current files hold the same two records.
			if want := "n,types,t,vals\n" + wantRows + ",1,UINTEGER,2\n"; res != want {
				t.Errorf("beside %q: %s = %q, want %q", current, view, res, want)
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
