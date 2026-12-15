// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"strings"
	"testing"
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
