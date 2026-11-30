// Copyright (c) 2026 Neomantra Corp

package wasmtest_test

import (
	"bytes"
	"io"
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/wasmtest"
)

func TestSyntheticMboDecodesInOrder(t *testing.T) {
	const n = 1000
	data, err := wasmtest.SyntheticMbo(n)
	if err != nil {
		t.Fatalf("generating: %v", err)
	}
	again, _ := wasmtest.SyntheticMbo(n)
	if !bytes.Equal(data, again) {
		t.Fatal("two runs gave different bytes")
	}

	scanner := dbn.NewDbnScanner(bytes.NewReader(data))
	meta, err := scanner.Metadata()
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if meta.Schema != dbn.Schema_Mbo || meta.VersionNum != dbn.HeaderVersion3 {
		t.Fatalf("got schema %v version %d", meta.Schema, meta.VersionNum)
	}
	var records int
	var last uint64
	for scanner.Next() {
		msg, err := dbn.DbnScannerDecode[dbn.MboMsg](scanner)
		if err != nil {
			t.Fatalf("record %d: %v", records, err)
		}
		if msg.TsRecv < last {
			t.Fatalf("record %d: ts_recv %d is before %d", records, msg.TsRecv, last)
		}
		last = msg.TsRecv
		records++
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		t.Fatalf("scanning: %v", err)
	}
	if records != n {
		t.Fatalf("got %d records, want %d", records, n)
	}
}
