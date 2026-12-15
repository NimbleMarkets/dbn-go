// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"fmt"
	"strings"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

// Files of one schema are read as one table, so the cache writes every file
// with the columns of DBN version 3, whatever version the download was in. A
// statistics file of version 1 has a 32-bit quantity on its own, and its
// undefined quantity is not version 3's.
func TestCacheWritesEveryDbnVersionWithVersion3Columns(t *testing.T) {
	s := testServer(t)
	for _, entry := range []struct{ src, start, end string }{
		{"../../../../tests/data/test_data.statistics.v1.dbn.zst", "2023-04-23", "2023-04-24"},
		{testStatisticsDbnZst, "2023-04-24", "2023-04-25"},
	} {
		m := CacheManifest{Symbols: []string{"ESM3"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: entry.start, End: entry.end}
		path := s.cacheParquetPath("GLBX.MDP3", "statistics", "ESM3", m.StypeIn, m.StypeOut, m.Start, m.End)
		if err := s.writeCacheParquet(entry.src, true, path, &m); err != nil {
			t.Fatal(err)
		}
	}
	initTestCache(t, s)

	res, err := s.queryDuckDB(`SELECT typeof(quantity) AS t, count(*) AS n, count(*) FILTER (quantity = 9223372036854775807) AS undefined FROM glbx_mdp3_statistics GROUP BY 1`, queryDuckDBOptions{})
	if err != nil {
		t.Fatalf("querying statistics of two DBN versions: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(res), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "BIGINT,") {
		t.Fatalf("quantity is not one 64-bit column: %q", res)
	}
	// No record of either sample has a quantity, and all four say so the
	// same way.
	if lines[1] != "BIGINT,4,4" {
		t.Errorf("undefined quantities of version 1 are not version 3's: %q", res)
	}
}

// Every schema but a mix of them can be cached: each has a Parquet layout.
func TestEverySchemaCanBeCached(t *testing.T) {
	for _, name := range []string{
		"mbo", "mbp-1", "mbp-10", "tbbo", "trades",
		"ohlcv-1s", "ohlcv-1m", "ohlcv-1h", "ohlcv-1d", "ohlcv-eod",
		"definition", "statistics", "status", "imbalance",
		"cmbp-1", "cbbo-1s", "cbbo-1m", "tcbbo", "bbo-1s", "bbo-1m",
	} {
		schema, err := dbn.SchemaFromString(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !schemaSupportsParquet(schema) {
			t.Errorf("%s cannot be cached", name)
		}
	}
	if schemaSupportsParquet(dbn.Schema_Mixed) {
		t.Error("a mix of schemas can be cached")
	}
}

// Definitions of DBN versions 1, 2 and 3 have different fields. Cached, they
// are one table with the columns of version 3.
func TestCacheReadsDefinitionsOfEveryVersionAsOneTable(t *testing.T) {
	s := testServer(t)
	for i, src := range []string{
		"../../../../tests/data/test_data.definition.v1.dbn.zst",
		"../../../../tests/data/test_data.definition.v2.dbn.zst",
		"../../../../tests/data/test_data.definition.v3.dbn.zst",
	} {
		m := CacheManifest{Symbols: []string{"MSFT"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: fmt.Sprintf("2021-10-0%d", i+1), End: fmt.Sprintf("2021-10-0%d", i+2)}
		path := s.cacheParquetPath("XNAS.ITCH", "definition", "MSFT", m.StypeIn, m.StypeOut, m.Start, m.End)
		if err := s.writeCacheParquet(src, true, path, &m); err != nil {
			t.Fatal(err)
		}
	}
	initTestCache(t, s)

	res, err := s.queryDuckDB(`SELECT count(*) AS n, count(DISTINCT raw_symbol) > 0 AS named, typeof(any_value(raw_instrument_id)) AS id, typeof(any_value(expiration)) AS expiration, count(leg_count) AS legs FROM xnas_itch_definition`, queryDuckDBOptions{})
	if err != nil {
		t.Fatalf("querying definitions of three DBN versions: %v", err)
	}
	// Two definitions in each sample; the alias view's timestamps are plain.
	if lines := strings.Split(strings.TrimSpace(res), "\n"); len(lines) != 2 || lines[1] != "6,true,UBIGINT,TIMESTAMP WITH TIME ZONE,6" {
		t.Errorf("definitions are not one table of version 3's columns: %q", res)
	}
}

// Order book events cache as their own view.
func TestCacheReadsMbo(t *testing.T) {
	s := testServer(t)
	m := CacheManifest{Symbols: []string{"ESH1"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := s.cacheParquetPath("GLBX.MDP3", "mbo", "ESH1", m.StypeIn, m.StypeOut, m.Start, m.End)
	if err := s.writeCacheParquet("../../../../tests/data/test_data.mbo.v3.dbn.zst", true, path, &m); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	res, err := s.queryDuckDB(`SELECT count(*) AS n, typeof(any_value(order_id)) AS id, min(symbol) AS symbol FROM glbx_mdp3_mbo`, queryDuckDBOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(res), "\n"); len(lines) != 2 || lines[1] != "2,UBIGINT,ESH1" {
		t.Errorf("mbo view: %q", res)
	}
}
