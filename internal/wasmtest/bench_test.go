// Copyright (c) 2026 Neomantra Corp

// TinyGo's testing package has no B.Loop or B.Elapsed, so these benchmarks
// are for the Go compiler only. The tests beside them run under both.

//go:build !tinygo

package wasmtest_test

import (
	"bytes"
	"io"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/wasmtest"
	"github.com/klauspost/compress/zstd"
)

// benchInput is a synthetic stream big enough to time, compressed hard.
func benchInput(b *testing.B) (plain, compressed []byte) {
	b.Helper()
	plain, err := wasmtest.SyntheticMbo(500_000)
	if err != nil {
		b.Fatalf("generating: %v", err)
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		b.Fatalf("zstd writer: %v", err)
	}
	defer enc.Close()
	return plain, enc.EncodeAll(plain, nil)
}

// BenchmarkZstdSettings compares the decoder settings a single-threaded host
// could use. Run it natively and under WebAssembly:
//
//	go test -run '^$' -bench ZstdSettings -benchmem ./internal/wasmtest
func BenchmarkZstdSettings(b *testing.B) {
	plain, compressed := benchInput(b)
	b.Logf("%d bytes plain, %d compressed (%.1fx)", len(plain), len(compressed), float64(len(plain))/float64(len(compressed)))
	for _, tc := range []struct {
		name string
		opts []zstd.DOption
	}{
		{"default", nil},
		{"one-lowmem", []zstd.DOption{zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true)}},
		{"one-fullmem", []zstd.DOption{zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(false)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(plain)))
			b.ReportAllocs()
			buf := make([]byte, 64<<10)
			for b.Loop() {
				dec, err := zstd.NewReader(bytes.NewReader(compressed), tc.opts...)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := io.CopyBuffer(io.Discard, onlyReader{dec}, buf); err != nil {
					b.Fatal(err)
				}
				dec.Close()
			}
		})
	}
}

// BenchmarkScanFromMemory times the whole path a browser host runs: detect,
// decompress and scan records from bytes held in memory.
func BenchmarkScanFromMemory(b *testing.B) {
	plain, compressed := benchInput(b)
	for _, tc := range []struct {
		name  string
		input []byte
	}{{"plain", plain}, {"zstd", compressed}} {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(plain)))
			b.ReportAllocs()
			var records int
			for b.Loop() {
				r := dbn.MakeCompressedReaderFrom(bytes.NewReader(tc.input))
				scanner := dbn.NewDbnScanner(r)
				for scanner.Next() {
					records++
				}
				if err := scanner.Error(); err != nil && err != io.EOF {
					b.Fatal(err)
				}
				r.Close()
			}
			b.ReportMetric(float64(records)/b.Elapsed().Seconds()/1e6, "Mrec/s")
		})
	}
}

// onlyReader hides the decoder's WriteTo so the copy goes through Read, as a
// scanner's reads do.
type onlyReader struct{ io.Reader }
