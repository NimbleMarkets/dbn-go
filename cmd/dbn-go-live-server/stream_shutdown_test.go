// Copyright (c) 2026 Neomantra Corp

//go:build unix

package main

import (
	"bytes"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/wasmtest"
	"github.com/klauspost/compress/zstd"
)

// writeLongStream writes a small zstd file that holds a very long DBN stream,
// and returns its path. It is one record many times over, so that reading it
// takes far longer than the test does.
func writeLongStream(t *testing.T) string {
	t.Helper()
	stream, err := wasmtest.SyntheticMbo(1)
	if err != nil {
		t.Fatal(err)
	}
	header, record := stream[:len(stream)-dbn.MboMsg_Size], stream[len(stream)-dbn.MboMsg_Size:]
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	// A zstd stream can be several frames, one after another.
	file := encoder.EncodeAll(header, nil)
	frame := encoder.EncodeAll(bytes.Repeat(record, 1_000_000), nil)
	path := filepath.Join(t.TempDir(), "long.dbn.zst")
	if err := os.WriteFile(path, append(file, bytes.Repeat(frame, 50)...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A signal can arrive while the input is being read. The race detector is
// what fails this test: closing the input from the goroutine that handles the
// signal closes a zstd decoder that is in use.
func TestStreamStopsOnASignalWhileReadingItsInput(t *testing.T) {
	// Take the signal here as well, so that it cannot end the test's process
	// if runStream is not listening for it.
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, syscall.SIGTERM)
	defer signal.Stop(caught)

	done := make(chan error, 1)
	flags := StreamFlags{Files: []string{writeLongStream(t)}, Listen: "127.0.0.1:0", AtEnd: "hold"}
	go func() { done <- runStream(flags) }()

	select {
	case err := <-done:
		t.Fatalf("the server stopped before the signal: %v", err)
	case <-time.After(300 * time.Millisecond): // it is reading by now
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("runStream: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop on SIGTERM")
	}
}
