// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// ns returns a UTC time on 2026-11-20 as nanoseconds since the Unix epoch.
func trimNs(hour, minute, second int) uint64 {
	return uint64(time.Date(2026, 11, 20, hour, minute, second, 0, time.UTC).UnixNano())
}

// trade returns a raw trades record. Its ts_event is 1 ms before its ts_recv,
// and its sequence number is distinct, so a copy can be told from any other.
func trimTrade(publisher uint16, instrument uint32, tsRecv uint64, sequence uint32) []byte {
	rec := make([]byte, dbn.Mbp0Msg_Size)
	rec[0] = dbn.Mbp0Msg_Size / 4
	rec[1] = byte(dbn.RType_Mbp0)
	binary.LittleEndian.PutUint16(rec[2:], publisher)
	binary.LittleEndian.PutUint32(rec[4:], instrument)
	binary.LittleEndian.PutUint64(rec[8:], tsRecv-1_000_000)
	binary.LittleEndian.PutUint64(rec[16:], 100_250_000_000) // price
	binary.LittleEndian.PutUint32(rec[24:], 100)             // size
	rec[28], rec[29], rec[30] = 'T', 'B', dbn.RFlag_LAST
	binary.LittleEndian.PutUint64(rec[32:], tsRecv)
	binary.LittleEndian.PutUint32(rec[44:], sequence)
	return rec
}

// Instrument IDs used below. NDAQ has one ID on the 19th and another on the
// 20th, as an equity on a venue that renumbers daily does.
const (
	trimIdNdaqThe19th = 7001
	trimIdNdaq        = 7290
	trimIdMsft        = 8100
	trimIdAapl        = 8200
)

// trimSourceMetadata describes a day's trades request for three symbols, one of
// which did not resolve.
func trimSourceMetadata(version uint8) *dbn.Metadata {
	return &dbn.Metadata{
		VersionNum:    version,
		Schema:        dbn.Schema_Trades,
		Start:         trimNs(0, 0, 0),
		End:           trimNs(0, 0, 0) + uint64(24*time.Hour),
		Limit:         5000,
		StypeIn:       dbn.SType_RawSymbol,
		StypeOut:      dbn.SType_InstrumentId,
		SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		Dataset:       "XNAS.ITCH",
		Symbols:       []string{"AAPL", "MSFT", "NDAQ", "ZZZZ"},
		NotFound:      []string{"ZZZZ"},
		Mappings: []dbn.SymbolMapping{
			{RawSymbol: "AAPL", Intervals: []dbn.MappingInterval{{StartDate: 20261120, EndDate: 20261121, Symbol: "8200"}}},
			{RawSymbol: "MSFT", Intervals: []dbn.MappingInterval{{StartDate: 20261120, EndDate: 20261121, Symbol: "8100"}}},
			{RawSymbol: "NDAQ", Intervals: []dbn.MappingInterval{
				{StartDate: 20261119, EndDate: 20261120, Symbol: "7001"},
				{StartDate: 20261120, EndDate: 20261121, Symbol: "7290"},
			}},
		},
	}
}

// trimSourceRecords are a day's trades, in ts_recv order, from two publishers.
func trimSourceRecords() [][]byte {
	return [][]byte{
		trimTrade(2, trimIdNdaq, trimNs(9, 30, 0), 1),
		trimTrade(2, trimIdMsft, trimNs(15, 29, 59), 2),
		trimTrade(2, trimIdNdaq, trimNs(15, 30, 0), 3), // the window's first instant
		trimTrade(3, trimIdNdaq, trimNs(15, 31, 0), 4), // another publisher
		trimTrade(2, trimIdAapl, trimNs(15, 32, 0), 5),
		trimTrade(2, trimIdMsft, trimNs(15, 33, 0), 6),
		trimTrade(2, trimIdNdaqThe19th, trimNs(15, 34, 0), 7), // NDAQ's ID of the day before
		trimTrade(2, trimIdNdaq, trimNs(15, 39, 59), 8),
		trimTrade(2, trimIdNdaq, trimNs(15, 40, 0), 9), // the window's end, which is outside it
		trimTrade(2, trimIdMsft, trimNs(16, 0, 0), 10),
	}
}

// stream returns a DBN stream of the metadata and records.
func trimStream(t testing.TB, meta *dbn.Metadata, records [][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := meta.Write(&out); err != nil {
		t.Fatalf("writing metadata: %v", err)
	}
	for _, rec := range records {
		out.Write(rec)
	}
	return out.Bytes()
}

// read splits a DBN stream into its metadata and raw records.
func trimRead(t testing.TB, data []byte) (*dbn.Metadata, [][]byte) {
	t.Helper()
	scanner := dbn.NewDbnScanner(bytes.NewReader(data))
	meta, err := scanner.Metadata()
	if err != nil {
		t.Fatalf("reading metadata: %v", err)
	}
	var records [][]byte
	for scanner.Next() {
		records = append(records, bytes.Clone(scanner.GetLastRecord()[:scanner.GetLastSize()]))
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		t.Fatalf("reading records: %v", err)
	}
	return meta, records
}

// sequences lists the sequence numbers of trade records.
func trimSequences(records [][]byte) []uint32 {
	seqs := []uint32{}
	for _, rec := range records {
		seqs = append(seqs, binary.LittleEndian.Uint32(rec[44:]))
	}
	return seqs
}

// trim runs Trim over the source day and returns what it wrote.
func trimWith(t testing.TB, spec dbn.TrimSpec) (*dbn.Metadata, [][]byte, dbn.TrimResult) {
	t.Helper()
	var out bytes.Buffer
	result, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())), spec)
	if err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, records := trimRead(t, out.Bytes())
	return meta, records, result
}

func TestTrimKeepsTheWindow(t *testing.T) {
	_, records, result := trimWith(t, dbn.TrimSpec{Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0)})
	if got, want := trimSequences(records), []uint32{3, 4, 5, 6, 7, 8}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept trades %v, want %v: the start is inside the window and the end is not", got, want)
	}
	if result.Records != 6 || result.FirstTs != trimNs(15, 30, 0) || result.LastTs != trimNs(15, 39, 59) {
		t.Errorf("result %+v", result)
	}
	if result.OutsideWindow != 4 {
		t.Errorf("counted %d records outside the window, want 4", result.OutsideWindow)
	}
}

func TestTrimCopiesRecordBytesUnchanged(t *testing.T) {
	_, records, _ := trimWith(t, dbn.TrimSpec{Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0)})
	source := trimSourceRecords()
	for i, want := range source[2:8] {
		if !bytes.Equal(records[i], want) {
			t.Errorf("record %d is not the source's bytes", i)
		}
	}
}

func TestTrimKeepsSymbolsThroughTheFilesOwnMappings(t *testing.T) {
	_, records, result := trimWith(t, dbn.TrimSpec{Symbols: []string{"NDAQ"}})
	// Trade 7 carries the ID that meant NDAQ the day before. On the 20th that
	// ID is not NDAQ, so it is not kept.
	if got, want := trimSequences(records), []uint32{1, 3, 4, 8, 9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept trades %v, want %v", got, want)
	}
	if result.OtherInstruments != 5 {
		t.Errorf("counted %d records of other instruments, want 5", result.OtherInstruments)
	}
}

func TestTrimKeepsPublishers(t *testing.T) {
	_, records, result := trimWith(t, dbn.TrimSpec{Symbols: []string{"NDAQ"}, Publishers: []uint16{3}})
	if got, want := trimSequences(records), []uint32{4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("kept trades %v, want %v", got, want)
	}
	if result.OtherPublishers != 4 {
		t.Errorf("counted %d records of other publishers, want 4", result.OtherPublishers)
	}
	if !reflect.DeepEqual(result.Publishers, []uint16{3}) {
		t.Errorf("result lists publishers %v, want [3]", result.Publishers)
	}
}

func TestTrimRewritesTheMetadataToMatch(t *testing.T) {
	meta, _, _ := trimWith(t, dbn.TrimSpec{Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0), Symbols: []string{"NDAQ", "AAPL"}})
	if meta.Start != trimNs(15, 30, 0) || meta.End != trimNs(15, 40, 0) {
		t.Errorf("start %d end %d, want the window", meta.Start, meta.End)
	}
	if meta.Limit != 0 {
		t.Errorf("limit %d: the source's limit is not true of the trimmed file", meta.Limit)
	}
	if !reflect.DeepEqual(meta.Symbols, []string{"AAPL", "NDAQ"}) {
		t.Errorf("symbols %v, want the kept ones in the source's order", meta.Symbols)
	}
	if len(meta.Partial) != 0 || len(meta.NotFound) != 0 {
		t.Errorf("partial %v, not found %v: want neither", meta.Partial, meta.NotFound)
	}
	want := []dbn.SymbolMapping{
		{RawSymbol: "AAPL", Intervals: []dbn.MappingInterval{{StartDate: 20261120, EndDate: 20261121, Symbol: "8200"}}},
		// NDAQ's interval for the 19th does not touch the window.
		{RawSymbol: "NDAQ", Intervals: []dbn.MappingInterval{{StartDate: 20261120, EndDate: 20261121, Symbol: "7290"}}},
	}
	if !reflect.DeepEqual(meta.Mappings, want) {
		t.Errorf("mappings %+v\nwant %+v", meta.Mappings, want)
	}
	// What a trim has no reason to change.
	source := trimSourceMetadata(dbn.HeaderVersion3)
	if meta.Dataset != source.Dataset || meta.Schema != source.Schema || meta.StypeIn != source.StypeIn || meta.StypeOut != source.StypeOut || meta.TsOut != source.TsOut {
		t.Errorf("metadata changed: %+v", meta)
	}
}

func TestTrimCutsMappingIntervalsToTheDatesKept(t *testing.T) {
	// A source that spans a year maps MSFT to one ID for all of it. Cut to a
	// window on the 20th, the mapping is for the 20th: the same header a
	// source holding only that day would give.
	source := trimSourceMetadata(dbn.HeaderVersion3)
	source.Start = uint64(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	source.End = uint64(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	source.Mappings[1].Intervals = []dbn.MappingInterval{{StartDate: 20260101, EndDate: 20270101, Symbol: "8100"}}
	var out bytes.Buffer
	if _, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, trimSourceRecords())), dbn.TrimSpec{
		Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0), Symbols: []string{"MSFT"},
	}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, _ := trimRead(t, out.Bytes())
	want := []dbn.SymbolMapping{{RawSymbol: "MSFT", Intervals: []dbn.MappingInterval{{StartDate: 20261120, EndDate: 20261121, Symbol: "8100"}}}}
	if !reflect.DeepEqual(meta.Mappings, want) {
		t.Errorf("mappings %+v\nwant %+v", meta.Mappings, want)
	}

	// A window that ends at midnight does not reach into the next day.
	out.Reset()
	if _, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, trimSourceRecords())), dbn.TrimSpec{
		Start: trimNs(0, 0, 0) - uint64(24*time.Hour), End: trimNs(0, 0, 0) + uint64(24*time.Hour), Symbols: []string{"MSFT"},
	}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, _ = trimRead(t, out.Bytes())
	want[0].Intervals[0] = dbn.MappingInterval{StartDate: 20261119, EndDate: 20261121, Symbol: "8100"}
	if !reflect.DeepEqual(meta.Mappings, want) {
		t.Errorf("two days: mappings %+v\nwant %+v", meta.Mappings, want)
	}
}

func TestTrimNarrowsTheMetadataRangeOnlyToWhatTheSourceCovers(t *testing.T) {
	// A window wider than the source cannot claim more than the source holds.
	meta, _, _ := trimWith(t, dbn.TrimSpec{Start: trimNs(0, 0, 0) - uint64(time.Hour), End: trimNs(23, 0, 0)})
	if meta.Start != trimNs(0, 0, 0) || meta.End != trimNs(23, 0, 0) {
		t.Errorf("start %d end %d", meta.Start, meta.End)
	}
	// With no window the source's range stands.
	meta, _, _ = trimWith(t, dbn.TrimSpec{})
	source := trimSourceMetadata(dbn.HeaderVersion3)
	if meta.Start != source.Start || meta.End != source.End {
		t.Errorf("start %d end %d, want the source's", meta.Start, meta.End)
	}
}

func TestTrimKeepsTheSourcesDbnVersion(t *testing.T) {
	for _, file := range []string{
		"test_data.mbo.v1.dbn.zst", "test_data.mbo.v2.dbn.zst", "test_data.mbo.v3.dbn.zst",
		// Definition records differ in size between versions, so a header
		// that claimed another version would make them unreadable.
		"test_data.definition.v2.dbn.zst", "test_data.definition.v3.dbn.zst",
		"test_data.statistics.v1.dbn.zst", "test_data.statistics.v3.dbn.zst",
		"test_data.ohlcv-1s.v1.dbn",
	} {
		compressed, err := os.ReadFile("tests/data/" + file)
		if err != nil {
			t.Fatal(err)
		}
		source, err := io.ReadAll(dbn.MakeCompressedReaderFrom(bytes.NewReader(compressed)))
		if err != nil {
			t.Fatal(err)
		}
		wantMeta, wantRecords := trimRead(t, source)

		var out bytes.Buffer
		result, err := dbn.Trim(&out, bytes.NewReader(source), dbn.TrimSpec{})
		if err != nil {
			t.Fatalf("%s: Trim: %v", file, err)
		}
		gotMeta, gotRecords := trimRead(t, out.Bytes())
		if gotMeta.VersionNum != wantMeta.VersionNum {
			t.Errorf("%s: wrote DBN version %d from a version %d source", file, gotMeta.VersionNum, wantMeta.VersionNum)
		}
		if !reflect.DeepEqual(gotRecords, wantRecords) {
			t.Errorf("%s: the records are not the source's bytes", file)
		}
		if result.Records != uint64(len(wantRecords)) || result.DbnVersion != wantMeta.VersionNum {
			t.Errorf("%s: result %+v", file, result)
		}
	}
}

func TestTrimGivesTheSameBytesEveryTime(t *testing.T) {
	spec := dbn.TrimSpec{Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0), Symbols: []string{"NDAQ", "MSFT"}, Publishers: []uint16{2, 3}}
	source := trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())
	var first, second bytes.Buffer
	if _, err := dbn.Trim(&first, bytes.NewReader(source), spec); err != nil {
		t.Fatal(err)
	}
	// The order symbols and publishers are named in must not matter.
	spec.Symbols, spec.Publishers = []string{"MSFT", "NDAQ"}, []uint16{3, 2}
	if _, err := dbn.Trim(&second, trimOneByte(source), spec); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("two trims of the same input differ")
	}
}

// trimOneByte reads data one byte at a time.
func trimOneByte(data []byte) io.Reader {
	return &trimOneByteReader{r: bytes.NewReader(data)}
}

type trimOneByteReader struct{ r io.Reader }

func (o *trimOneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestTrimRefusesASymbolTheSourceDoesNotMap(t *testing.T) {
	var out bytes.Buffer
	source := trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())
	_, err := dbn.Trim(&out, bytes.NewReader(source), dbn.TrimSpec{Symbols: []string{"NDAQ", "GOOG", "ZZZZ"}})
	if err == nil {
		t.Fatal("a symbol the source has no mapping for was accepted")
	}
	for _, want := range []string{"GOOG", "ZZZZ"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "NDAQ") {
		t.Errorf("the error names a symbol the source does map: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %d bytes before refusing", out.Len())
	}
}

func TestTrimReportsRecordsOutOfOrder(t *testing.T) {
	records := trimSourceRecords()
	records[4], records[5] = records[5], records[4]
	var out bytes.Buffer
	result, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), records)), dbn.TrimSpec{})
	if err != nil {
		t.Fatalf("Trim: %v", err)
	}
	if result.OutOfOrder != 1 {
		t.Errorf("counted %d records out of order, want 1", result.OutOfOrder)
	}
}

func TestTrimRefusesASourceCutShort(t *testing.T) {
	source := trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())
	for name, data := range map[string][]byte{
		"inside a record":   source[:len(source)-10],
		"inside the header": source[:40],
		"nothing":           nil,
		"not DBN":           []byte("these bytes are not a DBN stream at all"),
	} {
		if _, err := dbn.Trim(io.Discard, bytes.NewReader(data), dbn.TrimSpec{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestTrimReturnsTheWritersError(t *testing.T) {
	source := trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())
	if _, err := dbn.Trim(trimFailAfter(300), bytes.NewReader(source), dbn.TrimSpec{}); err == nil {
		t.Fatal("no error from a writer that failed")
	}
}

// trimFailAfter returns a writer that fails once it has taken n bytes.
func trimFailAfter(n int) io.Writer { return &trimLimitedWriter{room: n} }

type trimLimitedWriter struct{ room int }

func (l *trimLimitedWriter) Write(p []byte) (int, error) {
	if len(p) > l.room {
		return 0, io.ErrShortWrite
	}
	l.room -= len(p)
	return len(p), nil
}

func TestTrimNamesTheSymbolsKeptWhateverTheSourceWasAskedFor(t *testing.T) {
	// A download of every symbol lists "ALL_SYMBOLS" as what was asked for,
	// and maps each instrument that traded. Cut to two of them, the header
	// names those two.
	source := trimSourceMetadata(dbn.HeaderVersion3)
	source.Symbols, source.NotFound = []string{"ALL_SYMBOLS"}, nil
	var out bytes.Buffer
	if _, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, trimSourceRecords())), dbn.TrimSpec{
		Symbols: []string{"NDAQ", "AAPL", "NDAQ"},
	}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, _ := trimRead(t, out.Bytes())
	if !reflect.DeepEqual(meta.Symbols, []string{"AAPL", "NDAQ"}) {
		t.Errorf("symbols %v, want the two kept, in order, once each", meta.Symbols)
	}
	if len(meta.NotFound) != 0 || len(meta.Partial) != 0 {
		t.Errorf("not found %v, partial %v", meta.NotFound, meta.Partial)
	}
}

func TestTrimByTimeAloneKeepsWhatWasNotFound(t *testing.T) {
	// The source asked for ZZZZ and did not find it. Cut by time alone, that
	// is still true, and the header must still say so: a symbol listed with
	// neither a mapping nor a place among those not found is a contradiction.
	source := trimSourceMetadata(dbn.HeaderVersion3)
	source.Partial = []string{"MSFT"}
	var out bytes.Buffer
	if _, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, trimSourceRecords())), dbn.TrimSpec{
		Start: trimNs(15, 30, 0), End: trimNs(15, 40, 0),
	}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, _ := trimRead(t, out.Bytes())
	if !reflect.DeepEqual(meta.Symbols, source.Symbols) || !reflect.DeepEqual(meta.NotFound, []string{"ZZZZ"}) || !reflect.DeepEqual(meta.Partial, []string{"MSFT"}) {
		t.Errorf("symbols %v, not found %v, partial %v", meta.Symbols, meta.NotFound, meta.Partial)
	}

	// Cut to symbols, the lists are cut with them.
	out.Reset()
	if _, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, trimSourceRecords())), dbn.TrimSpec{Symbols: []string{"MSFT", "NDAQ"}}); err != nil {
		t.Fatalf("Trim: %v", err)
	}
	meta, _ = trimRead(t, out.Bytes())
	if !reflect.DeepEqual(meta.Symbols, []string{"MSFT", "NDAQ"}) || len(meta.NotFound) != 0 || !reflect.DeepEqual(meta.Partial, []string{"MSFT"}) {
		t.Errorf("cut to symbols: symbols %v, not found %v, partial %v", meta.Symbols, meta.NotFound, meta.Partial)
	}
}

func TestTrimHandlesTimesPastTheYear2262(t *testing.T) {
	// A DBN timestamp is unsigned and reaches the year 2554. As a signed
	// count it runs out in 2262, and a date worked out through one comes out
	// centuries wrong, dropping the mapping.
	day := uint64(time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC).Unix()) * uint64(time.Second)
	if day <= uint64(1<<63) {
		t.Fatal("the test's day is not past the signed range")
	}
	source := trimSourceMetadata(dbn.HeaderVersion3)
	source.Start, source.End = day, day+uint64(24*time.Hour)
	source.Symbols, source.NotFound = []string{"MSFT"}, nil
	source.Mappings = []dbn.SymbolMapping{{RawSymbol: "MSFT", Intervals: []dbn.MappingInterval{{StartDate: 22991231, EndDate: 23000103, Symbol: "8100"}}}}
	record := trimTrade(2, trimIdMsft, day+uint64(time.Hour), 1)
	var out bytes.Buffer
	result, err := dbn.Trim(&out, bytes.NewReader(trimStream(t, source, [][]byte{record})), dbn.TrimSpec{
		Start: day, End: day + uint64(2*time.Hour), Symbols: []string{"MSFT"},
	})
	if err != nil || result.Records != 1 {
		t.Fatalf("Trim: %d records, %v", result.Records, err)
	}
	meta, _ := trimRead(t, out.Bytes())
	want := []dbn.SymbolMapping{{RawSymbol: "MSFT", Intervals: []dbn.MappingInterval{{StartDate: 23000101, EndDate: 23000102, Symbol: "8100"}}}}
	if !reflect.DeepEqual(meta.Mappings, want) {
		t.Errorf("mappings %+v\nwant %+v", meta.Mappings, want)
	}

	// An error about a window that misses the source names the right years.
	_, err = dbn.Trim(io.Discard, bytes.NewReader(trimStream(t, source, [][]byte{record})), dbn.TrimSpec{End: day - 1})
	if err == nil || !strings.Contains(err.Error(), "2300-01-01") {
		t.Errorf("a window before the source: %v", err)
	}
}

func TestTrimSaysWhenItsOwnWindowIsEmpty(t *testing.T) {
	source := trimStream(t, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords())
	for _, spec := range []dbn.TrimSpec{
		{Start: trimNs(15, 40, 0), End: trimNs(15, 30, 0)},
		{Start: trimNs(15, 30, 0), End: trimNs(15, 30, 0)},
	} {
		_, err := dbn.Trim(io.Discard, bytes.NewReader(source), spec)
		if err == nil || !strings.Contains(err.Error(), "before its start") || strings.Contains(err.Error(), "overlap") {
			t.Errorf("a window from %d to %d: %v", spec.Start, spec.End, err)
		}
	}
	// A symbol asked for twice and not there is named once.
	_, err := dbn.Trim(io.Discard, bytes.NewReader(source), dbn.TrimSpec{Symbols: []string{"GOOG", "GOOG"}})
	if err == nil || strings.Count(err.Error(), "GOOG") != 1 {
		t.Errorf("a missing symbol named twice: %v", err)
	}
}

// FuzzTrim feeds Trim bytes that may not be DBN at all, as a file named in a
// config's inputs may not be. It must return an error and never panic, and
// what it does write must be DBN that trims to itself.
func FuzzTrim(f *testing.F) {
	f.Add(trimStream(f, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords()), true, trimNs(15, 30, 0), trimNs(15, 40, 0))
	f.Add(trimStream(f, trimSourceMetadata(dbn.HeaderVersion1), trimSourceRecords()), false, uint64(0), uint64(0))
	f.Add([]byte("DBN\x03 not really"), true, trimNs(15, 30, 0), trimNs(15, 40, 0))
	// Times past the year 2262, where a signed count of nanoseconds runs out.
	f.Add(trimStream(f, trimSourceMetadata(dbn.HeaderVersion3), trimSourceRecords()), false, uint64(1)<<63, ^uint64(0)-1)
	f.Fuzz(func(t *testing.T, data []byte, bySymbol bool, start, end uint64) {
		spec := dbn.TrimSpec{Start: start, End: end, Publishers: []uint16{2}}
		if bySymbol {
			spec.Symbols = []string{"NDAQ"}
		}
		var out bytes.Buffer
		result, err := dbn.Trim(&out, bytes.NewReader(data), spec)
		if err != nil {
			return
		}
		var again bytes.Buffer
		second, err := dbn.Trim(&again, bytes.NewReader(out.Bytes()), spec)
		if err != nil {
			t.Fatalf("a trim's output does not trim: %v", err)
		}
		if second.Records != result.Records || !bytes.Equal(again.Bytes(), out.Bytes()) {
			t.Fatalf("trimming a trim's output changed it: %d records became %d", result.Records, second.Records)
		}
	})
}
