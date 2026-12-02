// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// goroutinesSettle waits for the goroutines a reader started to end, and
// reports how many are left over the count before it was made.
func goroutinesSettle(before int) int {
	for range 200 {
		if runtime.NumGoroutine() <= before {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runtime.NumGoroutine() - before
}

// closesWithin reports whether closing the reader returns in a moment.
func closesWithin(t *testing.T, closer interface{ Close() error }) bool {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- closer.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

// abandonedZstd writes a zstd file far larger than a decoder reads ahead, so
// that a reader which stops early leaves the decoder with more to do.
func abandonedZstd(t *testing.T) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "big.zst")
	writer, closer, err := dbn.MakeCompressedWriter(name, false)
	if err != nil {
		t.Fatal(err)
	}
	noise := make([]byte, 1<<20) // random, so that it stays large when compressed
	source := rand.NewChaCha8([32]byte{1})
	for range 32 {
		source.Read(noise)
		if _, err := writer.Write(noise); err != nil {
			t.Fatal(err)
		}
	}
	closer()
	return name
}

// readSome reads the start of a stream and no more.
func readSome(t *testing.T, reader io.Reader) {
	t.Helper()
	if _, err := io.ReadFull(reader, make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the decoder run ahead as far as it will
}

// A zstd reader decodes ahead in goroutines of its own. Closing the reader
// ends them, also when the caller stopped reading early: a server that opens
// a file for every client must not keep a decoder for each one that left.
func TestMakeCompressedReaderCloseEndsTheDecoder(t *testing.T) {
	name := abandonedZstd(t)
	before := runtime.NumGoroutine()
	reader, closer, err := dbn.MakeCompressedReader(name, false)
	if err != nil {
		t.Fatal(err)
	}
	readSome(t, reader)
	if !closesWithin(t, closer) {
		t.Fatal("Close did not return")
	}
	if left := goroutinesSettle(before); left > 0 {
		t.Errorf("%d goroutines of the decoder outlived Close", left)
	}
}

// The same holds for standard input, which Close leaves open.
func TestMakeCompressedReaderCloseEndsTheDecoderOfStandardInput(t *testing.T) {
	file, err := os.Open(abandonedZstd(t))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stdin := os.Stdin
	os.Stdin = file
	defer func() { os.Stdin = stdin }()

	before := runtime.NumGoroutine()
	reader, closer, err := dbn.MakeCompressedReader("-", true)
	if err != nil {
		t.Fatal(err)
	}
	readSome(t, reader)
	if !closesWithin(t, closer) {
		t.Fatal("Close did not return")
	}
	if left := goroutinesSettle(before); left > 0 {
		t.Errorf("%d goroutines of the decoder outlived Close", left)
	}
}

// Standard input cannot be closed to end a read of it, and it may have
// nothing to give for as long as the program runs. Closing the reader does
// not wait for it; the decoder ends when standard input next gives or ends.
func TestMakeCompressedReaderCloseDoesNotWaitOnStandardInput(t *testing.T) {
	idle, feed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	stdin := os.Stdin
	os.Stdin = idle
	defer func() { os.Stdin = stdin }()

	before := runtime.NumGoroutine()
	_, closer, err := dbn.MakeCompressedReader("-", true)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the decoder start waiting on standard input
	if !closesWithin(t, closer) {
		feed.Close()
		t.Fatal("Close waited on standard input, which had nothing to give")
	}
	feed.Close() // standard input ends
	if left := goroutinesSettle(before); left > 0 {
		t.Errorf("%d goroutines of the decoder were left after standard input ended", left)
	}
}

// MakeCompressedReader says its closer is to be deferred, so there must be one
// to defer for standard input as well. Closing it leaves standard input open.
func TestMakeCompressedReaderGivesACloserForStandardInput(t *testing.T) {
	file, err := os.Open("./tests/data/test_data.trades.v3.dbn.zst")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	stdin := os.Stdin
	os.Stdin = file
	defer func() { os.Stdin = stdin }()

	reader, closer, err := dbn.MakeCompressedReader("-", true)
	if err != nil {
		t.Fatal(err)
	}
	if closer == nil {
		t.Fatal("no closer for standard input: a deferred closer.Close() panics")
	}
	scanner := dbn.NewDbnScanner(reader)
	metadata, err := scanner.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Schema != dbn.Schema_Trades {
		t.Errorf("read schema %v from standard input, want trades", metadata.Schema)
	}
	if err := closer.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if _, err := file.Stat(); err != nil {
		t.Errorf("closing the reader closed standard input: %v", err)
	}
}
