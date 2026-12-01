// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"os"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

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
