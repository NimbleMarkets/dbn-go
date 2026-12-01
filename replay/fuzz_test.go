// Copyright (c) 2026 Neomantra Corp

package dbn_replay_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
)

// fuzzWindow is the largest zstd window a fuzzed stream may ask for. Without
// a limit ten bytes can ask a decoder for hundreds of megabytes.
const fuzzWindow = 1 << 20

// fuzzSeeds are DBN streams for the fuzz targets to start from: plain and
// zstd, with trades from two instruments and a symbol mapping inside.
func fuzzSeeds(f *testing.F) [][]byte {
	f.Helper()
	trades := dbnStream(f, dbn.Schema_Trades, map[string]string{"NDAQ": "7290", "MSFT": "8100"},
		mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP),
		trade(7290, 1*s, 1), trade(8100, 2*s, 2), trade(4242, 3*s, 3), trade(7290, 12*s, 4))
	// An older stream, whose statistics records are re-encoded as they are read.
	stat := dbn.StatMsgV2{TsRecv: start + 1, Price: 91_000_000_000, Quantity: 1500}
	stat.Header = dbn.RHeader{Length: dbn.StatMsgV2_Size / 4, RType: dbn.RType_Statistics, InstrumentID: 7290, TsEvent: start}
	rec, err := binary.Append(nil, binary.LittleEndian, &stat)
	if err != nil {
		f.Fatal(err)
	}
	meta := mappedMetadata("XNAS.ITCH", map[string]string{"NDAQ": "7290"})
	meta.Schema, meta.VersionNum = dbn.Schema_Statistics, dbn.HeaderVersion2
	var older bytes.Buffer
	if err := meta.Write(&older); err != nil {
		f.Fatal(err)
	}
	older.Write(rec)
	return [][]byte{trades, zstdOf(f, trades), older.Bytes(), []byte("DBN\x03 not really")}
}

// FuzzSource reads arbitrary bytes as a DBN stream, the way a file that was
// handed over is read. It must not panic, and every record it yields must be
// exactly as long as its own length byte says, since everything downstream
// trusts that.
func FuzzSource(f *testing.F) {
	for _, seed := range fuzzSeeds(f) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		source, err := dbn_replay.NewSource(bytes.NewReader(data), dbn.WithZstdMaxWindow(fuzzWindow))
		if err != nil {
			return
		}
		defer source.Close()
		for n := 0; source.Next() && n < 10_000; n++ {
			raw := source.GetLastRecord()
			if len(raw) < dbn.RHeader_Size || 4*int(raw[0]) != len(raw) {
				t.Fatalf("a record of %d bytes whose length byte says %d", len(raw), 4*int(raw[0]))
			}
		}
	})
}

// FuzzPlayer plays arbitrary bytes as a stream, asks for records up to an
// arbitrary time with an arbitrary limit, with and without a loop, and seeks.
// The Player must not panic, must never deliver more than the limit, and must
// hand out whole records.
func FuzzPlayer(f *testing.F) {
	for _, seed := range fuzzSeeds(f) {
		f.Add(seed, start+uint64(5*time.Second), uint16(3), true, start+uint64(time.Second))
		f.Add(seed, ^uint64(0), uint16(1000), false, uint64(0))
		f.Add(seed, start+uint64(24*time.Hour), uint16(50), true, start+uint64(23*time.Hour))
	}
	f.Fuzz(func(t *testing.T, data []byte, upTo uint64, limit uint16, loop bool, seekTo uint64) {
		// A limit of zero is no limit, which with a loop and a far-off time
		// is a great deal of work: the limit is what bounds a call.
		limit = limit%2000 + 1
		opts := dbn_replay.Options{}
		if loop {
			opts.LoopStart, opts.LoopEnd = start, start+uint64(10*time.Second)
		}
		player := dbn_replay.NewPlayer(opts)
		defer player.Close()
		symbols := dbn_replay.NewSymbols()
		_, err := player.AddStream(func() (io.Reader, error) { return bytes.NewReader(data), nil }, symbols, dbn.WithZstdMaxWindow(fuzzWindow))
		if err != nil {
			return
		}
		visit := func(rec *dbn_replay.Record) error {
			if len(rec.Raw) < dbn.RHeader_Size || 4*int(rec.Raw[0]) != len(rec.Raw) {
				t.Fatalf("a record of %d bytes whose length byte says %d", len(rec.Raw), 4*int(rec.Raw[0]))
			}
			if rec.Ts-rec.Offset != rec.DataTs() || (!loop && (rec.Offset != 0 || rec.Pass != 0)) {
				t.Fatalf("a record at %d with offset %d on pass %d", rec.Ts, rec.Offset, rec.Pass)
			}
			// A mapping that does not decode is the stream's fault, not a panic.
			_ = symbols.Observe(rec)
			symbols.Resolve(rec)
			return nil
		}
		poll := func() {
			batch, err := player.Poll(upTo, int(limit), visit)
			if batch.Records > int(limit) {
				t.Fatalf("%d records delivered with a limit of %d", batch.Records, limit)
			}
			if err == nil && batch.Done && loop {
				t.Fatal("a looping player says it is done")
			}
		}
		poll()
		if err := player.Seek(seekTo); err != nil {
			return
		}
		poll()
		poll()
	})
}

// FuzzSymbolsObserve gives Symbols arbitrary bytes as a record. It must not
// panic, whatever the record claims to be and however long it claims to be.
func FuzzSymbolsObserve(f *testing.F) {
	f.Add(mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP), uint64(0), uint32(4242), start+5)
	f.Add(mappingRecord(1, "X", start, start-5), uint64(0), uint32(1), start)
	f.Add(mappingRecord(4242, "ESZ6", start, start+100)[:40], uint64(10), uint32(4242), start)
	f.Add(trade(7290, s, 1), uint64(0), uint32(7290), start)
	f.Fuzz(func(t *testing.T, raw []byte, offset uint64, instrument uint32, ts uint64) {
		symbols := dbn_replay.NewSymbols()
		err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: raw, Offset: offset})
		symbol := symbols.Symbol(0, instrument, ts)
		if err != nil && symbol != "" {
			t.Fatalf("a record that was refused resolves instrument %d to %q", instrument, symbol)
		}
	})
}
