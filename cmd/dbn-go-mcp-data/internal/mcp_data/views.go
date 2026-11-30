// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"strings"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/file"
	pqfile "github.com/apache/arrow-go/v18/parquet/file"
	pqschema "github.com/apache/arrow-go/v18/parquet/schema"
)

// Each cached {dataset}/{schema} directory is exposed as two DuckDB views:
//
//   - the raw view, named "XNAS.ITCH/trades", reads the Parquet files directly
//     and keeps nanosecond TIMESTAMPTZ_NS timestamps;
//   - the alias view, named xnas_itch_trades, is a plain identifier (no quoting
//     needed) whose timestamp columns are cast to microsecond TIMESTAMPTZ so
//     date_trunc, extract, time_bucket and friends work without a cast.
//
// Both are replaced atomically by ntduckbox.SetAllViews whenever the cache
// changes, so the alias can never outlive its raw view.

// aliasViewName maps a raw view name such as "XNAS.ITCH/ohlcv-1d" to a plain
// lowercase identifier such as "xnas_itch_ohlcv_1d".
func aliasViewName(viewName string) string {
	var b strings.Builder
	b.Grow(len(viewName))
	for _, r := range strings.ToLower(viewName) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// timestampColumnsForSchema returns the Parquet column names that the writer
// encodes as nanosecond timestamps for the given DBN schema name (for example
// "ts_event", "ts_recv"). Unknown schemas yield nil.
func timestampColumnsForSchema(schemaName string) []string {
	schema, err := dbn.SchemaFromString(schemaName)
	if err != nil {
		return nil
	}
	node := file.ParquetGroupNodeForDbnSchema(schema)
	if node == nil {
		return nil
	}
	tsType := pqschema.NewTimestampLogicalType(true, pqschema.TimeUnitNanos)
	var cols []string
	for i := 0; i < node.NumFields(); i++ {
		prim, ok := node.Field(i).(*pqschema.PrimitiveNode)
		if ok && prim.LogicalType().Equals(tsType) {
			cols = append(cols, prim.Name())
		}
	}
	return cols
}

// aliasViewSQL returns the SELECT body for the alias view over rawView, casting
// each nanosecond timestamp column of schemaName to TIMESTAMPTZ.
func aliasViewSQL(rawView, schemaName string) string {
	return aliasSelectSQL(`"`+strings.ReplaceAll(rawView, `"`, `""`)+`"`, schemaName)
}

// aliasSelectSQL is aliasViewSQL over any FROM item, such as a subquery.
func aliasSelectSQL(from, schemaName string) string {
	tsCols := timestampColumnsForSchema(schemaName)
	if len(tsCols) == 0 {
		return "SELECT * FROM " + from
	}
	casts := make([]string, len(tsCols))
	for i, c := range tsCols {
		casts[i] = `"` + c + `"::TIMESTAMPTZ AS "` + c + `"`
	}
	return "SELECT * REPLACE (" + strings.Join(casts, ", ") + ") FROM " + from
}

// rawView is the definition of one raw view: a Parquet glob, or SQL when the
// files of the directory cannot be read with a single read_parquet.
type rawView struct {
	glob string
	sql  string
}

func (v rawView) selectSQL() string {
	if v.sql != "" {
		return v.sql
	}
	return "SELECT * FROM read_parquet(" + sqlLiteral(v.glob) + ")"
}

// legacyColumn is a column that v0.11.0 wrote with a different Parquet type
// from the current writer's.
type legacyColumn struct {
	name    string
	was     pqschema.LogicalType           // the type v0.11.0 gave the column
	convert func(quotedName string) string // SQL that yields the current type
}

// legacyColumns lists, per schema, the columns whose type has changed since
// v0.11.0. DuckDB takes the types of a read_parquet from the first file it
// opens, so one read over old and new files gives a type that depends on the
// file order and can fail on the other files' values. Files with the old type
// are therefore converted inside the raw view.
var legacyColumns = map[string][]legacyColumn{
	// An unsigned 64-bit nanosecond count, now a nanosecond timestamp. The
	// integer form used UINT64_MAX for an undefined timestamp; the timestamp
	// form uses NULL.
	"imbalance": {{
		name: "auction_time",
		was:  pqschema.NewIntLogicalType(64, false),
		convert: func(q string) string {
			return "CASE WHEN " + q + " > 9223372036854775807 THEN NULL ELSE make_timestamp_ns(" + q + "::BIGINT)::TIMESTAMPTZ_NS END"
		},
	}},
	// Declared as 16-bit, though the sequence number is 32-bit. A sequence
	// number above 65535 in such a file cannot be recovered through DuckDB.
	"statistics": {{
		name:    "sequence",
		was:     pqschema.NewIntLogicalType(16, false),
		convert: func(q string) string { return q + "::UINTEGER" },
	}},
}

// rawViewForFiles returns the raw view over files, which are the matches of
// glob in a schemaName directory. It is the plain glob unless some files hold
// a legacy type of a column.
func rawViewForFiles(schemaName, glob string, files []string) rawView {
	cols := legacyColumns[schemaName]
	if len(cols) == 0 {
		return rawView{glob: glob}
	}
	var current, legacy []string
	for _, f := range files {
		if hasLegacyColumns(f, cols) {
			legacy = append(legacy, f)
		} else {
			current = append(current, f)
		}
	}
	if len(legacy) == 0 {
		return rawView{glob: glob}
	}

	conv := make([]string, len(cols))
	for i, c := range cols {
		q := `"` + c.name + `"`
		conv[i] = c.convert(q) + " AS " + q
	}
	sql := "SELECT * REPLACE (" + strings.Join(conv, ", ") + ") FROM " + readParquetList(legacy)
	if len(current) > 0 {
		sql = "SELECT * FROM " + readParquetList(current) + " UNION ALL BY NAME " + sql
	}
	return rawView{sql: sql}
}

func readParquetList(files []string) string {
	lits := make([]string, len(files))
	for i, f := range files {
		lits[i] = sqlLiteral(f)
	}
	return "read_parquet([" + strings.Join(lits, ", ") + "])"
}

// hasLegacyColumns reports whether the Parquet file at path stores any of cols
// with its legacy type. Files stamped with a writer version are known not to,
// and are not opened.
func hasLegacyColumns(path string, cols []legacyColumn) bool {
	if m := readManifest(path); m != nil && m.ParquetWriterVersion > 0 {
		return false
	}
	rdr, err := pqfile.OpenParquetFile(path, false)
	if err != nil {
		return false
	}
	defer rdr.Close()
	schema := rdr.MetaData().Schema
	for _, c := range cols {
		if i := schema.ColumnIndexByName(c.name); i >= 0 && schema.Column(i).LogicalType().Equals(c.was) {
			return true
		}
	}
	return false
}
