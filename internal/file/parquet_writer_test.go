// Copyright (c) 2025 Neomantra Corp

package file

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/apache/arrow-go/v18/parquet"
	"github.com/apache/arrow-go/v18/parquet/compress"
	pqfile "github.com/apache/arrow-go/v18/parquet/file"
)

var testDataDir = filepath.Join("..", "..", "tests", "data")

///////////////////////////////////////////////////////////////////////////////
// Helpers

// parquetTable is a Parquet file read back: its column names in order, and
// each column's values, with nil for a null.
type parquetTable struct {
	names   []string
	columns map[string][]any
	rows    int
	reader  *pqfile.Reader
}

func (p *parquetTable) value(t *testing.T, column string, row int) any {
	t.Helper()
	values, ok := p.columns[column]
	if !ok {
		t.Fatalf("no column %q among %v", column, p.names)
	}
	if row >= len(values) {
		t.Fatalf("column %q has %d rows, want row %d", column, len(values), row)
	}
	return values[row]
}

func (p *parquetTable) expect(t *testing.T, column string, row int, want any) {
	t.Helper()
	if got := p.value(t, column, row); got != want {
		t.Errorf("%s[%d]: got %#v, want %#v", column, row, got, want)
	}
}

func readParquet(t *testing.T, data []byte) *parquetTable {
	t.Helper()
	rdr, err := pqfile.NewParquetReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("NewParquetReader: %v", err)
	}
	t.Cleanup(func() { rdr.Close() })

	schema := rdr.MetaData().Schema
	table := &parquetTable{columns: map[string][]any{}, rows: int(rdr.NumRows()), reader: rdr}
	for c := 0; c < schema.NumColumns(); c++ {
		name := schema.Column(c).Name()
		table.names = append(table.names, name)
		nullable := schema.Column(c).MaxDefinitionLevel() > 0
		var values []any
		for g := 0; g < rdr.NumRowGroups(); g++ {
			cr, err := rdr.RowGroup(g).Column(c)
			if err != nil {
				t.Fatalf("column %q of row group %d: %v", name, g, err)
			}
			rows := int(rdr.RowGroup(g).NumRows())
			defs := make([]int16, rows)
			var present []any
			var total int64
			switch cr := cr.(type) {
			case *pqfile.Int32ColumnChunkReader:
				vals := make([]int32, rows)
				var n int
				total, n, err = cr.ReadBatch(int64(rows), vals, defs, nil)
				for _, v := range vals[:n] {
					present = append(present, v)
				}
			case *pqfile.Int64ColumnChunkReader:
				vals := make([]int64, rows)
				var n int
				total, n, err = cr.ReadBatch(int64(rows), vals, defs, nil)
				for _, v := range vals[:n] {
					present = append(present, v)
				}
			case *pqfile.Float64ColumnChunkReader:
				vals := make([]float64, rows)
				var n int
				total, n, err = cr.ReadBatch(int64(rows), vals, defs, nil)
				for _, v := range vals[:n] {
					present = append(present, v)
				}
			case *pqfile.ByteArrayColumnChunkReader:
				vals := make([]parquet.ByteArray, rows)
				var n int
				total, n, err = cr.ReadBatch(int64(rows), vals, defs, nil)
				for _, v := range vals[:n] {
					present = append(present, string(v))
				}
			default:
				t.Fatalf("column %q has reader type %T", name, cr)
			}
			if err != nil || int(total) != rows {
				t.Fatalf("read %q: %d of %d rows, err=%v", name, total, rows, err)
			}
			for row := 0; row < rows; row++ {
				if nullable && defs[row] == 0 {
					values = append(values, nil)
					continue
				}
				values = append(values, present[0])
				present = present[1:]
			}
		}
		table.columns[name] = values
	}
	return table
}

// convertFile converts a sample DBN file and reads the result back.
func convertFile(t *testing.T, name string, opts ...ParquetOption) *parquetTable {
	t.Helper()
	var out bytes.Buffer
	if err := WriteDbnFileToParquetWriter(filepath.Join(testDataDir, name), false, &out, opts...); err != nil {
		t.Fatalf("converting %s: %v", name, err)
	}
	return readParquet(t, out.Bytes())
}

// writeRecords writes records through a record type's table, as a conversion
// does, and reads the result back. A record with no symbol in symbols has
// none.
func writeRecords[R any](t *testing.T, table *recordTable[R], symbols *dbn.TsSymbolMap, records ...*R) *parquetTable {
	t.Helper()
	var out bytes.Buffer
	sink, err := newParquetSink(&out, parquetFields(table.fields(), false), "", parquetConfig{})
	if err != nil {
		t.Fatalf("newParquetSink: %v", err)
	}
	for _, record := range records {
		indexTs, instrumentID := table.appendRecord(record, sink)
		sink.putSymbol(symbols.GetForTs(indexTs, instrumentID))
		if err := sink.endRow(); err != nil {
			t.Fatalf("endRow: %v", err)
		}
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return readParquet(t, out.Bytes())
}

func countDBNRecords(t *testing.T, filename string) int {
	t.Helper()
	reader, closer, err := dbn.MakeCompressedReader(filename, false)
	if err != nil {
		t.Fatalf("MakeCompressedReader(%q): %v", filename, err)
	}
	defer closer.Close()

	scanner := dbn.NewDbnScanner(reader)
	if _, err := scanner.Metadata(); err != nil {
		t.Fatalf("Metadata(%q): %v", filename, err)
	}
	rows := 0
	for scanner.Next() {
		rows++
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		t.Fatalf("scanner error for %q: %v", filename, err)
	}
	return rows
}

func firstDBNRecord[R dbn.Record, RP dbn.RecordPtr[R]](t *testing.T, name string) *R {
	t.Helper()
	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, name), false)
	if err != nil {
		t.Fatalf("MakeCompressedReader(%q): %v", name, err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	if !scanner.Next() {
		t.Fatalf("%s has no records: %v", name, scanner.Error())
	}
	record, err := dbn.DbnScannerDecode[R, RP](scanner)
	if err != nil {
		t.Fatalf("decoding the first record of %s: %v", name, err)
	}
	return record
}

const (
	testInstrumentID uint32 = 15144
	testSymbol              = "SPY"
)

var (
	// testTsRecv is inside the one day the test symbol is mapped.
	testTsRecv = uint64(time.Date(2026, 9, 15, 13, 31, 0, 0, time.UTC).UnixNano())
	// testTsOtherDay is on a day the test symbol is not mapped.
	testTsOtherDay = uint64(time.Date(2026, 9, 10, 13, 30, 59, 0, time.UTC).UnixNano())
)

// testSymbolMap maps the test instrument to SPY on 2026-09-15 only.
func testSymbolMap(t *testing.T) *dbn.TsSymbolMap {
	t.Helper()
	m := dbn.NewTsSymbolMap()
	if err := m.Insert(testInstrumentID, 20260915, 20260916, testSymbol); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	return m
}

///////////////////////////////////////////////////////////////////////////////
// Whole files

// Every sample file of a schema the writer covers converts: all its records,
// with upstream's columns in upstream's order and the symbol last.
func TestWriteDbnFileAsParquet_SampleFiles(t *testing.T) {
	files := []string{
		"test_data.mbo.v1.dbn.zst", "test_data.mbo.v2.dbn.zst", "test_data.mbo.v3.dbn", "test_data.mbo.v3.dbn.zst",
		"test_data.cbbo-1s.v3.dbn.zst",
		"test_data.definition.dbn", "test_data.definition.v1.dbn.zst", "test_data.definition.v2.dbn.zst", "test_data.definition.v3.dbn.zst",
		"test_data.trades.dbn", "test_data.trades.v1.dbn.zst", "test_data.trades.v2.dbn.zst", "test_data.trades.v3.dbn.zst",
		"test_data.mbp-1.dbn", "test_data.mbp-1.v1.dbn.zst", "test_data.mbp-1.v2.dbn.zst", "test_data.mbp-1.v3.dbn.zst",
		"test_data.tbbo.v1.dbn.zst", "test_data.tbbo.v2.dbn.zst", "test_data.tbbo.v3.dbn.zst",
		"test_data.mbp-10.v1.dbn.zst", "test_data.mbp-10.v2.dbn.zst", "test_data.mbp-10.v3.dbn.zst",
		"test_data.bbo-1s.dbn", "test_data.bbo-1s.v2.dbn.zst", "test_data.bbo-1s.v3.dbn.zst",
		"test_data.bbo-1m.dbn", "test_data.bbo-1m.v2.dbn.zst", "test_data.bbo-1m.v3.dbn.zst",
		"test_data.cmbp-1.v2.dbn.zst", "test_data.cmbp-1.v3.dbn.zst",
		"test_data.ohlcv-1s.dbn", "test_data.ohlcv-1s.v1.dbn", "test_data.ohlcv-1s.v3.dbn.zst",
		"test_data.ohlcv-1m.v3.dbn.zst", "test_data.ohlcv-1h.v3.dbn.zst", "test_data.ohlcv-1d.v3.dbn.zst",
		"test_data.status.v2.dbn.zst", "test_data.status.v3.dbn.zst",
		"test_data.imbalance.dbn", "test_data.imbalance.v1.dbn.zst", "test_data.imbalance.v2.dbn.zst", "test_data.imbalance.v3.dbn.zst",
		"test_data.statistics.v1.dbn.zst", "test_data.statistics.v2.dbn.zst", "test_data.statistics.v3.dbn.zst",
	}
	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(testDataDir, name)
			reader, closer, err := dbn.MakeCompressedReader(src, false)
			if err != nil {
				t.Fatal(err)
			}
			metadata, err := dbn.NewDbnScanner(reader).Metadata()
			closer.Close()
			if err != nil {
				t.Fatal(err)
			}

			table := convertFile(t, name)

			wantRows := countDBNRecords(t, src)
			// Upstream's daily bar sample is a file with metadata and no records.
			if wantRows == 0 && name != "test_data.ohlcv-1d.v3.dbn.zst" {
				t.Fatalf("%s has no records", name)
			}
			if table.rows != wantRows {
				t.Errorf("rows: got %d, want %d", table.rows, wantRows)
			}
			want := upstreamColumns[upstreamRecord(metadata.Schema, metadata.VersionNum)]
			want = strings.Join(strings.Fields(want), " ") + " symbol:symbol"
			var wantNames []string
			for _, column := range strings.Fields(want) {
				wantNames = append(wantNames, column[:strings.Index(column, ":")])
			}
			if got := strings.Join(table.names, " "); got != strings.Join(wantNames, " ") {
				t.Errorf("columns:\n got  %s\n want %s", got, strings.Join(wantNames, " "))
			}
		})
	}
}

// The file is compressed with Zstandard, as the Python client's is.
func TestWriteDbnFileAsParquet_IsZstdCompressed(t *testing.T) {
	table := convertFile(t, "test_data.mbp-1.v3.dbn.zst")
	group := table.reader.MetaData().RowGroup(0)
	for c := 0; c < group.NumColumns(); c++ {
		chunk, err := group.ColumnChunk(c)
		if err != nil {
			t.Fatal(err)
		}
		if got := chunk.Compression(); got != compress.Codecs.Zstd {
			t.Errorf("column %s: compression %s, want ZSTD", table.names[c], got)
		}
	}
}

// The file carries the DBN metadata as JSON, under upstream's key.
func TestWriteDbnFileAsParquet_CarriesTheMetadata(t *testing.T) {
	table := convertFile(t, "test_data.ohlcv-1s.v3.dbn.zst")
	kv := table.reader.MetaData().KeyValueMetadata()
	if kv.Len() != 1 {
		t.Errorf("key-value metadata: got keys %v, want only databento:metadata", kv.Keys())
	}
	got := kv.FindValue("databento:metadata")
	if got == nil {
		t.Fatalf("no databento:metadata among %v", kv.Keys())
	}
	want := `{"version":3,"dataset":"GLBX.MDP3","schema":"ohlcv-1s","start":"1609160400000000000","end":"1609200000000000000","limit":"2","stype_in":"raw_symbol","stype_out":"instrument_id","ts_out":false,"symbol_cstr_len":71,"layout":null,"symbols":["ESH1"],"partial":[],"not_found":[],"mappings":[{"raw_symbol":"ESH1","intervals":[{"start_date":20201228,"end_date":20201229,"symbol":"5482"}]}],"intervals":[]}`
	if *got != want {
		t.Errorf("databento:metadata:\n got  %s\n want %s", *got, want)
	}
}

// A truncated input is an error, not a short file passed off as whole.
func TestWriteDbnFileAsParquet_TruncatedInputReturnsError(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(testDataDir, "test_data.trades.dbn"))
	if err != nil {
		t.Fatalf("failed to read fixture: %v", err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "truncated.dbn")
	if err := os.WriteFile(src, data[:len(data)-1], 0644); err != nil {
		t.Fatalf("failed to write truncated fixture: %v", err)
	}
	if err := WriteDbnFileAsParquet(src, false, filepath.Join(dir, "out.parquet")); err == nil {
		t.Fatalf("expected error for truncated input, got nil")
	}
}

// WriteDbnFileAsParquet writes the same file to a path.
func TestWriteDbnFileAsParquet_WritesTheFile(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out.parquet")
	if err := WriteDbnFileAsParquet(filepath.Join(testDataDir, "test_data.trades.dbn"), false, dst); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if table := readParquet(t, data); table.rows != 2 || table.names[0] != "ts_recv" {
		t.Errorf("got %d rows and first column %s, want 2 rows and ts_recv", table.rows, table.names[0])
	}
}

// A stream of mixed record types has no one set of columns, and is refused
// before anything is written.
func TestWriteDbnFileAsParquet_RefusesAStreamOfMixedSchemas(t *testing.T) {
	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, "test_data.trades.dbn"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	metadata, err := dbn.NewDbnScanner(reader).Metadata()
	if err != nil {
		t.Fatal(err)
	}
	metadata.Schema = dbn.Schema_Mixed
	var stream bytes.Buffer
	if err := metadata.Write(&stream); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = WriteDbnReaderToParquetWriter(&stream, false, &out)
	if err == nil || !strings.Contains(err.Error(), "no converter for schema") {
		t.Errorf("got %v, want a no-converter error", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %d bytes for a stream with no converter", out.Len())
	}
}

// A record that is not of the stream's schema is an error, as it is
// upstream: its fields are not those of the columns.
func TestWriteDbnFileAsParquet_RefusesARecordOfAnotherSchema(t *testing.T) {
	// A consolidated quote stream that says it is the sampled kind.
	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, "test_data.cmbp-1.v3.dbn.zst"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	metadata, err := scanner.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	metadata.Schema = dbn.Schema_Cbbo1S
	var stream bytes.Buffer
	if err := metadata.Write(&stream); err != nil {
		t.Fatal(err)
	}
	for scanner.Next() {
		stream.Write(scanner.GetLastRecord()[:scanner.GetLastSize()])
	}

	err = WriteDbnReaderToParquetWriter(&stream, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "expected a record of type") {
		t.Errorf("got %v, want an error about the record's type", err)
	}
}

///////////////////////////////////////////////////////////////////////////////
// Values of the first record of a sample file

func TestParquetValues_Trades(t *testing.T) {
	name := "test_data.trades.v3.dbn.zst"
	r := firstDBNRecord[dbn.Mbp0Msg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "ts_event", 0, int64(r.Header.TsEvent))
	table.expect(t, "rtype", 0, int32(r.Header.RType))
	table.expect(t, "publisher_id", 0, int32(r.Header.PublisherID))
	table.expect(t, "instrument_id", 0, int32(r.Header.InstrumentID))
	table.expect(t, "action", 0, string(rune(r.Action)))
	table.expect(t, "side", 0, string(rune(r.Side)))
	table.expect(t, "depth", 0, int32(r.Depth))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	table.expect(t, "size", 0, int32(r.Size))
	table.expect(t, "flags", 0, int32(r.Flags))
	table.expect(t, "ts_in_delta", 0, r.TsInDelta)
	table.expect(t, "sequence", 0, int32(r.Sequence))
	table.expect(t, "symbol", 0, "ESH1")
}

func TestParquetValues_Mbp10(t *testing.T) {
	name := "test_data.mbp-10.v3.dbn.zst"
	r := firstDBNRecord[dbn.Mbp10Msg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	for i, level := range r.Levels {
		table.expect(t, fmt.Sprintf("bid_px_%02d", i), 0, float64(level.BidPx)/1e9)
		table.expect(t, fmt.Sprintf("ask_px_%02d", i), 0, float64(level.AskPx)/1e9)
		table.expect(t, fmt.Sprintf("bid_sz_%02d", i), 0, int32(level.BidSz))
		table.expect(t, fmt.Sprintf("ask_sz_%02d", i), 0, int32(level.AskSz))
		table.expect(t, fmt.Sprintf("bid_ct_%02d", i), 0, int32(level.BidCt))
		table.expect(t, fmt.Sprintf("ask_ct_%02d", i), 0, int32(level.AskCt))
	}
}

func TestParquetValues_Bbo(t *testing.T) {
	name := "test_data.bbo-1s.v3.dbn.zst"
	r := firstDBNRecord[dbn.BboMsg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "side", 0, string(rune(r.Side)))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	table.expect(t, "size", 0, int32(r.Size))
	table.expect(t, "flags", 0, int32(r.Flags))
	table.expect(t, "sequence", 0, int32(r.Sequence))
	table.expect(t, "bid_px_00", 0, float64(r.Level.BidPx)/1e9)
	table.expect(t, "ask_ct_00", 0, int32(r.Level.AskCt))
}

func TestParquetValues_Cmbp1(t *testing.T) {
	name := "test_data.cmbp-1.v3.dbn.zst"
	r := firstDBNRecord[dbn.Cmbp1Msg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "action", 0, string(rune(r.Action)))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	table.expect(t, "ts_in_delta", 0, r.TsInDelta)
	table.expect(t, "bid_px_00", 0, float64(r.Level.BidPx)/1e9)
	table.expect(t, "ask_sz_00", 0, int32(r.Level.AskSz))
	table.expect(t, "bid_pb_00", 0, int32(r.Level.BidPb))
	table.expect(t, "ask_pb_00", 0, int32(r.Level.AskPb))
}

func TestParquetValues_Mbo(t *testing.T) {
	name := "test_data.mbo.v3.dbn.zst"
	r := firstDBNRecord[dbn.MboMsg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "ts_event", 0, int64(r.Header.TsEvent))
	table.expect(t, "action", 0, string(rune(r.Action)))
	table.expect(t, "side", 0, string(rune(r.Side)))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	table.expect(t, "size", 0, int32(r.Size))
	table.expect(t, "channel_id", 0, int32(r.ChannelID))
	table.expect(t, "order_id", 0, int64(r.OrderID))
	table.expect(t, "flags", 0, int32(r.Flags))
	table.expect(t, "ts_in_delta", 0, r.TsInDelta)
	table.expect(t, "sequence", 0, int32(r.Sequence))
}

// The sampled consolidated quote has neither an action nor a ts_in_delta.
func TestParquetValues_Cbbo(t *testing.T) {
	name := "test_data.cbbo-1s.v3.dbn.zst"
	table := convertFile(t, name)

	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, name), false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	if !scanner.Next() {
		t.Fatal(scanner.Error())
	}
	var r dbn.Cmbp1Msg
	if err := r.Fill_Raw(scanner.GetLastRecord()[:scanner.GetLastSize()]); err != nil {
		t.Fatal(err)
	}
	if r.Header.RType != dbn.RType_Cbbo1S {
		t.Fatalf("the sample's records are %s", r.Header.RType)
	}

	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "rtype", 0, int32(dbn.RType_Cbbo1S))
	table.expect(t, "side", 0, string(rune(r.Side)))
	table.expect(t, "price", 0, float64(r.Price)/1e9)
	table.expect(t, "size", 0, int32(r.Size))
	table.expect(t, "flags", 0, int32(r.Flags))
	table.expect(t, "bid_px_00", 0, float64(r.Level.BidPx)/1e9)
	table.expect(t, "ask_px_00", 0, float64(r.Level.AskPx)/1e9)
	table.expect(t, "bid_sz_00", 0, int32(r.Level.BidSz))
	table.expect(t, "ask_pb_00", 0, int32(r.Level.AskPb))
	for _, absent := range []string{"action", "ts_in_delta", "sequence"} {
		if _, ok := table.columns[absent]; ok {
			t.Errorf("a %s column, which the sampled quote does not have", absent)
		}
	}
}

func TestParquetValues_Ohlcv(t *testing.T) {
	name := "test_data.ohlcv-1s.v3.dbn.zst"
	r := firstDBNRecord[dbn.OhlcvMsg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_event", 0, int64(r.Header.TsEvent))
	table.expect(t, "open", 0, float64(r.Open)/1e9)
	table.expect(t, "high", 0, float64(r.High)/1e9)
	table.expect(t, "low", 0, float64(r.Low)/1e9)
	table.expect(t, "close", 0, float64(r.Close)/1e9)
	table.expect(t, "volume", 0, int64(r.Volume))
	table.expect(t, "symbol", 0, "ESH1")
}

func TestParquetValues_Status(t *testing.T) {
	name := "test_data.status.v3.dbn.zst"
	r := firstDBNRecord[dbn.StatusMsg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "action", 0, int32(r.Action))
	table.expect(t, "reason", 0, int32(r.Reason))
	table.expect(t, "trading_event", 0, int32(r.TradingEvent))
	table.expect(t, "is_trading", 0, string(rune(r.IsTrading)))
	table.expect(t, "is_quoting", 0, string(rune(r.IsQuoting)))
	table.expect(t, "is_short_sell_restricted", 0, string(rune(r.IsShortSellRestricted)))
}

func TestParquetValues_Imbalance(t *testing.T) {
	name := "test_data.imbalance.v3.dbn.zst"
	r := firstDBNRecord[dbn.ImbalanceMsg](t, name)
	table := convertFile(t, name)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "ref_price", 0, float64(r.RefPrice)/1e9)
	table.expect(t, "paired_qty", 0, int32(r.PairedQty))
	table.expect(t, "total_imbalance_qty", 0, int32(r.TotalImbalanceQty))
	table.expect(t, "auction_type", 0, string(rune(r.AuctionType)))
	table.expect(t, "side", 0, string(rune(r.Side)))
	table.expect(t, "significant_imbalance", 0, string(rune(r.SignificantImbalance)))
}

///////////////////////////////////////////////////////////////////////////////
// Statistics, whose quantity changed width in DBN version 3

// A statistics file of DBN version 1 or 2 keeps its 32-bit quantity, as
// upstream writes it, and one of version 3 has the 64-bit quantity.
func TestParquetStatistics_KeepTheQuantityOfTheirVersion(t *testing.T) {
	for _, name := range []string{"test_data.statistics.v1.dbn.zst", "test_data.statistics.v2.dbn.zst"} {
		r := firstDBNRecord[dbn.StatMsgV2](t, name)
		table := convertFile(t, name)
		table.expect(t, "quantity", 0, r.Quantity)
		table.expect(t, "ts_recv", 0, int64(r.TsRecv))
		table.expect(t, "sequence", 0, int32(r.Sequence))
		table.expect(t, "stat_type", 0, int32(r.StatType))
		table.expect(t, "update_action", 0, int32(r.UpdateAction))
	}

	r := firstDBNRecord[dbn.StatMsgV3](t, "test_data.statistics.v3.dbn.zst")
	table := convertFile(t, "test_data.statistics.v3.dbn.zst")
	table.expect(t, "quantity", 0, r.Quantity)
}

// With ParquetUpgradeToV3, a statistics file of an older version is written
// as version 3 is: a 64-bit quantity, whose undefined value is that of
// version 3. The metadata says version 3 too.
func TestParquetStatistics_UpgradedToVersion3(t *testing.T) {
	name := "test_data.statistics.v1.dbn.zst"
	table := convertFile(t, name, ParquetUpgradeToV3())

	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, name), false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	for row := 0; scanner.Next(); row++ {
		r, err := scanner.DecodeStatMsg()
		if err != nil {
			t.Fatal(err)
		}
		table.expect(t, "quantity", row, r.Quantity)
	}

	got := table.reader.MetaData().KeyValueMetadata().FindValue("databento:metadata")
	if got == nil || !strings.HasPrefix(*got, `{"version":3,`) || !strings.Contains(*got, `"symbol_cstr_len":71,`) {
		t.Errorf("databento:metadata does not describe version 3: %v", got)
	}
}

///////////////////////////////////////////////////////////////////////////////
// Nulls

// Databento's UNDEF_PRICE and UNDEF_TIMESTAMP mean "no value", and are null.
// Written as numbers they would be a price of nine billion and a date in 1969.
func TestParquetNulls_UndefinedPricesAndTimestamps(t *testing.T) {
	table := writeRecords(t, bboTable, testSymbolMap(t), &dbn.BboMsg{
		Header: dbn.RHeader{RType: dbn.RType_Bbo1M, InstrumentID: testInstrumentID, TsEvent: dbn.UNDEF_TIMESTAMP},
		Price:  dbn.UNDEF_PRICE,
		TsRecv: testTsRecv,
		Level:  dbn.BidAskPair{BidPx: dbn.UNDEF_PRICE, AskPx: 331_070_000_000},
	})
	table.expect(t, "ts_event", 0, nil)
	table.expect(t, "price", 0, nil)
	table.expect(t, "bid_px_00", 0, nil)
	table.expect(t, "ask_px_00", 0, 331.07)
	table.expect(t, "ts_recv", 0, int64(testTsRecv))
	// The symbol is looked up at ts_recv, not at the undefined ts_event.
	table.expect(t, "symbol", 0, testSymbol)
}

// A timestamp above the largest signed 64-bit value is null, whether or not
// it is the undefined value: as a signed count of nanoseconds it would be
// negative.
func TestParquetNulls_TimestampsAboveInt64(t *testing.T) {
	tests := []struct {
		ts   uint64
		want any
	}{
		{math.MaxInt64, int64(math.MaxInt64)},
		{math.MaxInt64 + 1, nil},
		{dbn.UNDEF_TIMESTAMP - 1, nil},
		{dbn.UNDEF_TIMESTAMP, nil},
	}
	for _, tt := range tests {
		table := writeRecords(t, tradeTable, dbn.NewTsSymbolMap(), &dbn.Mbp0Msg{TsRecv: tt.ts})
		table.expect(t, "ts_recv", 0, tt.want)
	}
}

func TestParquetNulls_Ohlcv(t *testing.T) {
	table := writeRecords(t, ohlcvTable, testSymbolMap(t), &dbn.OhlcvMsg{
		Header: dbn.RHeader{RType: dbn.RType_Ohlcv1M, InstrumentID: testInstrumentID, TsEvent: testTsRecv},
		Open:   dbn.UNDEF_PRICE, High: dbn.UNDEF_PRICE, Low: dbn.UNDEF_PRICE, Close: dbn.UNDEF_PRICE,
	})
	for _, column := range []string{"open", "high", "low", "close"} {
		table.expect(t, column, 0, nil)
	}
	table.expect(t, "volume", 0, int64(0))
	// OHLCV has no ts_recv: its symbol is looked up at ts_event.
	table.expect(t, "symbol", 0, testSymbol)
}

func TestParquetNulls_Statistics(t *testing.T) {
	table := writeRecords(t, statTable, testSymbolMap(t), &dbn.StatMsgV3{
		Header:   dbn.RHeader{RType: dbn.RType_Statistics, InstrumentID: testInstrumentID, TsEvent: testTsOtherDay},
		TsRecv:   testTsRecv,
		TsRef:    dbn.UNDEF_TIMESTAMP,
		Price:    dbn.UNDEF_PRICE,
		Quantity: 12345,
		Sequence: 70_000, // above what 16 bits hold
	})
	table.expect(t, "ts_ref", 0, nil)
	table.expect(t, "price", 0, nil)
	table.expect(t, "quantity", 0, int64(12345))
	table.expect(t, "sequence", 0, int32(70_000))
	table.expect(t, "symbol", 0, testSymbol)
}

func TestParquetNulls_Imbalance(t *testing.T) {
	table := writeRecords(t, imbalanceTable, testSymbolMap(t), &dbn.ImbalanceMsg{
		Header:               dbn.RHeader{RType: dbn.RType_Imbalance, InstrumentID: testInstrumentID, TsEvent: testTsOtherDay},
		TsRecv:               testTsRecv,
		RefPrice:             229_430_000_000,
		AuctionTime:          dbn.UNDEF_TIMESTAMP,
		ContBookClrPrice:     dbn.UNDEF_PRICE,
		AuctInterestClrPrice: dbn.UNDEF_PRICE,
		SsrFillingPrice:      dbn.UNDEF_PRICE,
		IndMatchPrice:        dbn.UNDEF_PRICE,
		UpperCollar:          dbn.UNDEF_PRICE,
		LowerCollar:          dbn.UNDEF_PRICE,
	})
	table.expect(t, "auction_time", 0, nil)
	for _, column := range []string{"cont_book_clr_price", "auct_interest_clr_price", "ssr_filling_price", "ind_match_price", "upper_collar", "lower_collar"} {
		table.expect(t, column, 0, nil)
	}
	table.expect(t, "ref_price", 0, 229.43)
	table.expect(t, "symbol", 0, testSymbol)
}

// An instrument with no symbol on the day of the record has a null symbol,
// as upstream writes it, and not an empty one.
func TestParquetNulls_SymbolOfAnUnmappedInstrument(t *testing.T) {
	table := writeRecords(t, tradeTable, testSymbolMap(t),
		&dbn.Mbp0Msg{Header: dbn.RHeader{InstrumentID: testInstrumentID}, TsRecv: testTsRecv},
		&dbn.Mbp0Msg{Header: dbn.RHeader{InstrumentID: testInstrumentID}, TsRecv: testTsOtherDay},
		&dbn.Mbp0Msg{Header: dbn.RHeader{InstrumentID: testInstrumentID + 1}, TsRecv: testTsRecv},
	)
	table.expect(t, "symbol", 0, testSymbol)
	table.expect(t, "symbol", 1, nil)
	table.expect(t, "symbol", 2, nil)
}

// A character field is a one-character string. A zero byte, or one that is
// not ASCII, is an empty string and not a null: the column cannot be null.
func TestParquetCharacters(t *testing.T) {
	table := writeRecords(t, tradeTable, dbn.NewTsSymbolMap(),
		&dbn.Mbp0Msg{Action: 'T', Side: 'B'},
		&dbn.Mbp0Msg{Action: 0, Side: 0xC3},
	)
	table.expect(t, "action", 0, "T")
	table.expect(t, "side", 0, "B")
	table.expect(t, "action", 1, "")
	table.expect(t, "side", 1, "")
}

// Unsigned values keep all their bits: a column of unsigned 32-bit values is
// stored in a signed 32-bit one and read through its annotation.
func TestParquetUnsignedValuesKeepTheirBits(t *testing.T) {
	table := writeRecords(t, tradeTable, dbn.NewTsSymbolMap(), &dbn.Mbp0Msg{
		Header:   dbn.RHeader{InstrumentID: math.MaxUint32, PublisherID: math.MaxUint16},
		Size:     math.MaxUint32,
		Sequence: 3_000_000_000,
	})
	table.expect(t, "instrument_id", 0, int32(-1))
	table.expect(t, "publisher_id", 0, int32(math.MaxUint16))
	table.expect(t, "size", 0, int32(-1))
	var sequence uint32 = 3_000_000_000
	table.expect(t, "sequence", 0, int32(sequence))
}

///////////////////////////////////////////////////////////////////////////////
// Batches and row groups

// Rows are written in batches and the batches fill row groups. Neither
// boundary loses, repeats or reorders a row, or moves a null.
func TestParquetBatchesAndRowGroups(t *testing.T) {
	const rows = 23
	var out bytes.Buffer
	fields := parquetFields(tradeTable.fields(), false)
	sink, err := newParquetSink(&out, fields, "", parquetConfig{batchRows: 5, groupRows: 8})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < rows; i++ {
		record := &dbn.Mbp0Msg{Sequence: uint32(i), TsRecv: uint64(i), Price: int64(i) * 1e9}
		if i%3 == 0 {
			record.Price = dbn.UNDEF_PRICE
		}
		tradeTable.appendRecord(record, sink)
		if i%5 == 0 {
			sink.putSymbol("")
		} else {
			sink.putSymbol(fmt.Sprintf("S%d", i))
		}
		if err := sink.endRow(); err != nil {
			t.Fatal(err)
		}
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}

	table := readParquet(t, out.Bytes())
	if table.rows != rows {
		t.Fatalf("rows: got %d, want %d", table.rows, rows)
	}
	var groups []int64
	for g := 0; g < table.reader.NumRowGroups(); g++ {
		groups = append(groups, table.reader.RowGroup(g).NumRows())
	}
	if fmt.Sprint(groups) != "[8 8 7]" {
		t.Errorf("rows in each row group: got %v, want [8 8 7]", groups)
	}
	for i := 0; i < rows; i++ {
		table.expect(t, "sequence", i, int32(i))
		table.expect(t, "ts_recv", i, int64(i))
		if i%3 == 0 {
			table.expect(t, "price", i, nil)
		} else {
			table.expect(t, "price", i, float64(i))
		}
		if i%5 == 0 {
			table.expect(t, "symbol", i, nil)
		} else {
			table.expect(t, "symbol", i, fmt.Sprintf("S%d", i))
		}
	}
}

// A stream with no records is a Parquet file with the schema and no rows.
func TestParquetOfNoRecords(t *testing.T) {
	var out bytes.Buffer
	sink, err := newParquetSink(&out, parquetFields(tradeTable.fields(), false), "", parquetConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	table := readParquet(t, out.Bytes())
	if table.rows != 0 || len(table.names) != 14 {
		t.Errorf("got %d rows and %d columns, want 0 rows and 14 columns", table.rows, len(table.names))
	}
}

///////////////////////////////////////////////////////////////////////////////
// ts_out

// withTsOut returns the DBN stream of a sample file with a gateway send time
// appended to each record, as a stream asked for with ts_out has. The i-th
// record's is tsOut(i).
func withTsOut(t *testing.T, name string, tsOut func(i int) uint64) []byte {
	t.Helper()
	reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, name), false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	metadata, err := scanner.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	metadata.TsOut = 1

	var out bytes.Buffer
	if err := metadata.Write(&out); err != nil {
		t.Fatal(err)
	}
	for i := 0; scanner.Next(); i++ {
		record := bytes.Clone(scanner.GetLastRecord()[:scanner.GetLastSize()])
		record = binary.LittleEndian.AppendUint64(record, tsOut(i))
		record[0] = byte(len(record) / 4) // the length, in 32-bit words
		out.Write(record)
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A stream with ts_out has a ts_out column, after the record's columns and
// before the symbol, as upstream writes it.
func TestParquetTsOut(t *testing.T) {
	const first = 1_700_000_000_000_000_000
	name := "test_data.trades.v3.dbn.zst"
	stream := withTsOut(t, name, func(i int) uint64 {
		if i == 1 {
			return dbn.UNDEF_TIMESTAMP
		}
		return first + uint64(i)
	})

	var out bytes.Buffer
	if err := WriteDbnReaderToParquetWriter(bytes.NewReader(stream), false, &out); err != nil {
		t.Fatal(err)
	}
	table := readParquet(t, out.Bytes())

	if n := len(table.names); table.names[n-2] != "ts_out" || table.names[n-1] != "symbol" {
		t.Errorf("last columns: got %v, want ts_out and symbol", table.names[n-2:])
	}
	r := firstDBNRecord[dbn.Mbp0Msg](t, name)
	table.expect(t, "ts_out", 0, int64(first))
	table.expect(t, "ts_out", 1, nil)
	table.expect(t, "ts_recv", 0, int64(r.TsRecv))
	table.expect(t, "sequence", 0, int32(r.Sequence))
	table.expect(t, "symbol", 0, "ESH1")

	got := table.reader.MetaData().KeyValueMetadata().FindValue("databento:metadata")
	if got == nil || !strings.Contains(*got, `"ts_out":true`) {
		t.Errorf("databento:metadata does not say ts_out: %v", got)
	}
}

// Records that are decoded by DBN version keep their values with a ts_out
// behind them.
func TestParquetTsOut_Statistics(t *testing.T) {
	for _, name := range []string{"test_data.statistics.v1.dbn.zst", "test_data.statistics.v2.dbn.zst", "test_data.statistics.v3.dbn.zst"} {
		for _, opts := range [][]ParquetOption{nil, {ParquetUpgradeToV3()}} {
			stream := withTsOut(t, name, func(i int) uint64 { return 1000 + uint64(i) })
			var out bytes.Buffer
			if err := WriteDbnReaderToParquetWriter(bytes.NewReader(stream), false, &out, opts...); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			with := readParquet(t, out.Bytes())
			without := convertFile(t, name, opts...)
			for row := 0; row < without.rows; row++ {
				with.expect(t, "ts_out", row, int64(1000+row))
				for _, column := range []string{"ts_recv", "quantity", "sequence", "stat_type"} {
					with.expect(t, column, row, without.value(t, column, row))
				}
			}
		}
	}
}

///////////////////////////////////////////////////////////////////////////////
// Definitions, whose fields changed in each DBN version

// cString is the string a fixed-length field holds.
func cString(field []byte) string {
	if end := bytes.IndexByte(field, 0); end >= 0 {
		return string(field[:end])
	}
	return ""
}

// expectPrice expects a price column to hold a fixed-point price, or a null
// when the price is undefined.
func (p *parquetTable) expectPrice(t *testing.T, column string, row int, fixed int64) {
	t.Helper()
	if fixed == dbn.UNDEF_PRICE {
		p.expect(t, column, row, nil)
	} else {
		p.expect(t, column, row, float64(fixed)/1e9)
	}
}

// expectTime expects a timestamp column to hold a time, or a null when the
// time is undefined.
func (p *parquetTable) expectTime(t *testing.T, column string, row int, ts uint64) {
	t.Helper()
	if ts > math.MaxInt64 {
		p.expect(t, column, row, nil)
	} else {
		p.expect(t, column, row, int64(ts))
	}
}

// A definition of DBN version 3 has that version's fields: the legs, and a
// 64-bit raw instrument ID.
func TestParquetDefinition_Version3(t *testing.T) {
	name := "test_data.definition.v3.dbn.zst"
	r := firstDBNRecord[dbn.InstrumentDefMsgV3](t, name)
	table := convertFile(t, name)

	table.expectTime(t, "ts_recv", 0, r.TsRecv)
	table.expectTime(t, "ts_event", 0, r.Header.TsEvent)
	table.expect(t, "instrument_id", 0, int32(r.Header.InstrumentID))
	table.expect(t, "raw_symbol", 0, cString(r.RawSymbol[:]))
	table.expect(t, "security_update_action", 0, string(rune(r.SecurityUpdateAction)))
	table.expect(t, "instrument_class", 0, string(rune(r.InstrumentClass)))
	table.expectPrice(t, "min_price_increment", 0, r.MinPriceIncrement)
	table.expectPrice(t, "display_factor", 0, r.DisplayFactor)
	table.expectTime(t, "expiration", 0, r.Expiration)
	table.expectTime(t, "activation", 0, r.Activation)
	table.expectPrice(t, "high_limit_price", 0, r.HighLimitPrice)
	table.expectPrice(t, "strike_price", 0, r.StrikePrice)
	table.expect(t, "inst_attrib_value", 0, r.InstAttribValue)
	table.expect(t, "raw_instrument_id", 0, int64(r.RawInstrumentID))
	table.expect(t, "min_lot_size_round_lot", 0, r.MinLotSizeRoundLot)
	table.expect(t, "appl_id", 0, int32(r.ApplID))
	table.expect(t, "maturity_year", 0, int32(r.MaturityYear))
	table.expect(t, "channel_id", 0, int32(r.ChannelID))
	table.expect(t, "currency", 0, cString(r.Currency[:]))
	table.expect(t, "group", 0, cString(r.Group[:]))
	table.expect(t, "exchange", 0, cString(r.Exchange[:]))
	table.expect(t, "asset", 0, cString(r.Asset[:]))
	table.expect(t, "security_type", 0, cString(r.SecurityType[:]))
	table.expect(t, "match_algorithm", 0, string(rune(r.MatchAlgorithm)))
	table.expect(t, "user_defined_instrument", 0, string(rune(r.UserDefinedInstrument)))
	table.expect(t, "contract_multiplier_unit", 0, int32(r.ContractMultiplierUnit))
	table.expect(t, "tick_rule", 0, int32(r.TickRule))
	table.expect(t, "leg_count", 0, int32(r.LegCount))
	table.expect(t, "leg_raw_symbol", 0, cString(r.LegRawSymbol[:]))
	table.expectPrice(t, "leg_price", 0, r.LegPrice)
	table.expect(t, "leg_underlying_id", 0, int32(r.LegUnderlyingID))
	if raw := table.value(t, "raw_symbol", 0); raw == "" {
		t.Error("the sample's first definition has no raw symbol to check")
	}
	if _, ok := table.columns["trading_reference_price"]; ok {
		t.Error("a trading_reference_price column, which version 3 does not have")
	}
}

// A definition of DBN version 1 or 2 keeps the fields that version 3
// dropped, and has no legs. The two versions have the same columns.
func TestParquetDefinition_Versions1And2(t *testing.T) {
	check := func(t *testing.T, table *parquetTable, r *dbn.InstrumentDefMsgV2) {
		t.Helper()
		table.expectTime(t, "ts_recv", 0, r.TsRecv)
		table.expect(t, "raw_symbol", 0, cString(r.RawSymbol[:]))
		table.expect(t, "instrument_class", 0, string(rune(r.InstrumentClass)))
		table.expectPrice(t, "min_price_increment", 0, r.MinPriceIncrement)
		table.expectTime(t, "expiration", 0, r.Expiration)
		table.expectPrice(t, "trading_reference_price", 0, r.TradingReferencePrice)
		table.expectPrice(t, "strike_price", 0, r.StrikePrice)
		table.expect(t, "raw_instrument_id", 0, int32(r.RawInstrumentID))
		table.expect(t, "trading_reference_date", 0, int32(r.TradingReferenceDate))
		table.expect(t, "md_security_trading_status", 0, int32(r.MdSecurityTradingStatus))
		table.expect(t, "settl_price_type", 0, int32(r.SettlPrice_type))
		table.expect(t, "currency", 0, cString(r.Currency[:]))
		table.expect(t, "exchange", 0, cString(r.Exchange[:]))
		table.expect(t, "asset", 0, cString(r.Asset[:]))
		table.expect(t, "underlying", 0, cString(r.Underlying[:]))
		table.expect(t, "match_algorithm", 0, string(rune(r.MatchAlgorithm)))
		table.expect(t, "maturity_month", 0, int32(r.MaturityMonth))
		table.expect(t, "flow_schedule_type", 0, int32(r.FlowScheduleType))
		if raw := table.value(t, "raw_symbol", 0); raw == "" {
			t.Error("the sample's first definition has no raw symbol to check")
		}
		if _, ok := table.columns["leg_count"]; ok {
			t.Error("a leg_count column, which this version does not have")
		}
	}

	t.Run("version 2", func(t *testing.T) {
		name := "test_data.definition.v2.dbn.zst"
		check(t, convertFile(t, name), firstDBNRecord[dbn.InstrumentDefMsgV2](t, name))
	})
	t.Run("version 1", func(t *testing.T) {
		name := "test_data.definition.v1.dbn.zst"
		v1 := firstDBNRecord[dbn.InstrumentDefMsgV1](t, name)
		table := convertFile(t, name)
		check(t, table, definitionV1AsV2(v1))
		// Read from the version 1 record itself, not through the copy.
		table.expect(t, "raw_symbol", 0, cString(v1.RawSymbol[:]))
		table.expectPrice(t, "strike_price", 0, v1.StrikePrice)
		table.expect(t, "settl_price_type", 0, int32(v1.SettlPrice_type))
		table.expect(t, "tick_rule", 0, int32(v1.TickRule))
	})
}

// With ParquetUpgradeToV3, a definition of an older version has the columns
// of version 3 and the values the library's upgrade gives it.
func TestParquetDefinition_UpgradedToVersion3(t *testing.T) {
	for _, name := range []string{"test_data.definition.v1.dbn.zst", "test_data.definition.v2.dbn.zst"} {
		table := convertFile(t, name, ParquetUpgradeToV3())
		want := strings.Fields(upstreamColumns["InstrumentDefMsg"])
		if len(table.names) != len(want)+1 {
			t.Fatalf("%s: %d columns, want the %d of version 3 and the symbol", name, len(table.names), len(want))
		}

		reader, closer, err := dbn.MakeCompressedReader(filepath.Join(testDataDir, name), false)
		if err != nil {
			t.Fatal(err)
		}
		scanner := dbn.NewDbnScanner(reader)
		for row := 0; scanner.Next(); row++ {
			r, err := scanner.DecodeInstrumentDefMsg()
			if err != nil {
				t.Fatal(err)
			}
			table.expect(t, "raw_symbol", row, cString(r.RawSymbol[:]))
			table.expect(t, "raw_instrument_id", row, int64(r.RawInstrumentID))
			table.expectPrice(t, "strike_price", row, r.StrikePrice)
			table.expect(t, "leg_count", row, int32(r.LegCount))
		}
		closer.Close()
	}
}

// A fixed-length field holds a string up to its first zero byte. As upstream
// has it, a field with no zero byte, or bytes that are not UTF-8, is an empty
// string.
func TestParquetStrings(t *testing.T) {
	record := func(symbol string) *dbn.InstrumentDefMsgV3 {
		r := &dbn.InstrumentDefMsgV3{}
		copy(r.RawSymbol[:], symbol)
		copy(r.Currency[:], "USD")
		return r
	}
	full := record("")
	for i := range full.Currency {
		full.Currency[i] = 'X' // no room for the zero byte
	}
	table := writeRecords(t, definitionTable, dbn.NewTsSymbolMap(),
		record("ESH1"),
		record("ES\x00garbage after the end"),
		record("\xff\xfe"),
		full,
	)
	table.expect(t, "raw_symbol", 0, "ESH1")
	table.expect(t, "currency", 0, "USD")
	table.expect(t, "raw_symbol", 1, "ES")
	table.expect(t, "raw_symbol", 2, "")
	table.expect(t, "currency", 3, "")
	table.expect(t, "exchange", 0, "")
}

// A version 1 string with no zero byte is no string, and does not become one
// when its record is moved to the longer field of version 2.
func TestParquetDefinition_Version1StringWithoutAnEnd(t *testing.T) {
	v1 := &dbn.InstrumentDefMsgV1{}
	for i := range v1.RawSymbol {
		v1.RawSymbol[i] = 'A'
	}
	copy(v1.Exchange[:], "XCME")
	v2 := definitionV1AsV2(v1)
	if got := cString(v2.RawSymbol[:]); got != "" {
		t.Errorf("raw_symbol: got %q, want none", got)
	}
	if got := cString(v2.Exchange[:]); got != "XCME" {
		t.Errorf("exchange: got %q, want XCME", got)
	}
}

// distinctRecord fills every field of a record struct, but its header, with a
// value no other field has, and returns the value of each field by its JSON
// name, which is the name of its column.
func distinctRecord(t *testing.T, record any) map[string]reflect.Value {
	t.Helper()
	byName := map[string]reflect.Value{}
	v := reflect.ValueOf(record).Elem()
	for i := 0; i < v.NumField(); i++ {
		name := strings.Split(v.Type().Field(i).Tag.Get("json"), ",")[0]
		f := v.Field(i)
		if name == "hd" || strings.HasPrefix(name, "_") {
			continue
		}
		n := int64(i + 1)
		switch f.Kind() {
		case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			f.SetUint(uint64(n))
		case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			f.SetInt(-n)
		case reflect.Array:
			reflect.Copy(f, reflect.ValueOf([]byte(fmt.Sprintf("s%d", n))))
		default:
			t.Fatalf("field %s is a %s", name, f.Kind())
		}
		byName[name] = f
	}
	return byName
}

// Every column of a definition comes from the field of its name. The fields
// are many and alike, and a sample's are mostly empty, so each is given a
// value of its own.
func TestParquetDefinition_EveryColumnIsItsField(t *testing.T) {
	check := func(t *testing.T, table *parquetTable, fields []field, byName map[string]reflect.Value) {
		t.Helper()
		checked := 0
		for _, f := range fields {
			value, ok := byName[f.name]
			if !ok {
				continue // a column of the header
			}
			checked++
			var want any
			switch f.kind {
			case kindU8, kindU16, kindU32:
				want = int32(value.Uint())
			case kindI8, kindI16, kindI32:
				want = int32(value.Int())
			case kindU64, kindTs:
				want = int64(value.Uint())
			case kindI64:
				want = value.Int()
			case kindPx:
				want = float64(value.Int()) / 1e9
			case kindChar:
				want = string(rune(value.Uint()))
			case kindStr:
				want = cString(value.Slice(0, value.Len()).Bytes())
			}
			table.expect(t, f.name, 0, want)
		}
		if checked != len(byName) {
			t.Errorf("%d of the record's %d fields have a column", checked, len(byName))
		}
	}

	t.Run("version 3", func(t *testing.T) {
		record := &dbn.InstrumentDefMsgV3{}
		byName := distinctRecord(t, record)
		check(t, writeRecords(t, definitionTable, dbn.NewTsSymbolMap(), record), definitionTable.fields(), byName)
	})
	t.Run("version 2", func(t *testing.T) {
		record := &dbn.InstrumentDefMsgV2{}
		byName := distinctRecord(t, record)
		check(t, writeRecords(t, definitionV2Table, dbn.NewTsSymbolMap(), record), definitionV2Table.fields(), byName)
	})
	t.Run("version 1", func(t *testing.T) {
		v1 := &dbn.InstrumentDefMsgV1{}
		distinctRecord(t, v1)
		record := definitionV1AsV2(v1)
		// The same values, read from the version 1 record by name.
		byName := map[string]reflect.Value{}
		v := reflect.ValueOf(v1).Elem()
		for i := 0; i < v.NumField(); i++ {
			if name := v.Type().Field(i).Tag.Get("json"); name != "hd" && !strings.HasPrefix(name, "_") {
				byName[name] = v.Field(i)
			}
		}
		check(t, writeRecords(t, definitionV1Table, dbn.NewTsSymbolMap(), record), definitionV1Table.fields(), byName)
	})
}
