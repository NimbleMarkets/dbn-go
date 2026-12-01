// Copyright (c) 2026 Neomantra Corp

// TinyGo's testing package has no B.Loop, so this benchmark is for the Go
// compiler only.

//go:build !tinygo

package dbn_replay_test

import (
	"bytes"
	"io"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/wasmtest"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
	"github.com/klauspost/compress/zstd"
)

// zstdWindow is the window the benchmark's stream is compressed with: 8 MB,
// a size a browser can hold for each open stream.
const zstdWindow = 8 << 20

// BenchmarkSeekBack measures the worst case of going back in a replay: the
// streams are started over and everything before the new time is read again.
// One iteration is a seek from the end of an order-book file back to its last
// record, caught up in frames of 20,000 records, as a display would do it.
//
// The megabytes per second it reports are of decompressed DBN. Dividing the
// size of a file's records before a time by that speed gives how long a seek
// back to that time takes. Run it natively and as WebAssembly:
//
//	go test -run '^$' -bench SeekBack ./replay
//	GOOS=js GOARCH=wasm go test -run '^$' -bench SeekBack \
//	    -exec "$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./replay
func BenchmarkSeekBack(b *testing.B) {
	const records = 500_000
	plain, err := wasmtest.SyntheticMbo(records)
	if err != nil {
		b.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithWindowSize(zstdWindow))
	if err != nil {
		b.Fatal(err)
	}
	compressed := enc.EncodeAll(plain, nil)
	enc.Close()

	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	defer player.Close()
	if _, err := player.AddStream(func() (io.Reader, error) {
		return bytes.NewReader(compressed), nil
	}, nil, dbn.WithZstdMaxWindow(zstdWindow)); err != nil {
		b.Fatal(err)
	}
	// Play to the end once, to find the time of the last record.
	var last uint64
	if _, err := player.Poll(^uint64(0), 0, func(rec *dbn_replay.Record) error { last = rec.Ts; return nil }); err != nil {
		b.Fatal(err)
	}

	b.SetBytes(int64(len(plain)))
	b.ReportAllocs()
	frames := 0
	for b.Loop() {
		// The player is at the last record; a nanosecond earlier is behind it.
		if err := player.Seek(last - 1); err != nil {
			b.Fatal(err)
		}
		delivered := 0
		for {
			batch, err := player.Poll(last, 20_000, func(*dbn_replay.Record) error { return nil })
			if err != nil {
				b.Fatal(err)
			}
			delivered += batch.Records
			frames++
			if batch.Behind == 0 {
				break
			}
		}
		if delivered != records {
			b.Fatalf("caught up with %d records, want %d", delivered, records)
		}
	}
	b.ReportMetric(float64(frames)/float64(b.N), "frames/seek")
	b.ReportMetric(float64(records)*float64(b.N)/b.Elapsed().Seconds()/1e6, "Mrecords/s")
}
