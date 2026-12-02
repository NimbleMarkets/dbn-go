// Copyright (c) 2026 Neomantra Corp

//go:build unix

package dbn_test

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// A named pipe is a file whose writer may have nothing to send. Closing the
// reader does not wait for it, even where closing a file cannot end a read of
// it; the decoder ends when the writer goes.
func TestMakeCompressedReaderCloseDoesNotWaitOnAnIdleNamedPipe(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "stream.dbn.zst")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	// Opening a named pipe to read waits for a writer. This one writes nothing.
	opened := make(chan *os.File, 1)
	go func() {
		f, _ := os.OpenFile(fifo, os.O_WRONLY, 0)
		opened <- f
	}()

	before := runtime.NumGoroutine()
	_, closer, err := dbn.MakeCompressedReader(fifo, false)
	writer := <-opened
	if err != nil {
		t.Fatal(err)
	}
	if writer == nil {
		t.Fatal("the named pipe got no writer")
	}
	time.Sleep(50 * time.Millisecond) // let the decoder start waiting on the pipe
	closed := closesWithin(t, closer)
	writer.Close()
	if !closed {
		t.Fatal("Close waited on a named pipe whose writer had nothing to send")
	}
	if left := goroutinesSettle(before); left > 0 {
		t.Errorf("%d goroutines of the decoder were left after the writer went", left)
	}
}
