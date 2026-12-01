// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"testing"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// A record upgraded to the version 3 layout must say it is as long as a
// version 3 record. With the length of the layout it was read from, encoding
// it gives a record whose header disagrees with its size, which a reader
// cannot step over.
func TestUpgradedRecordsStateTheirV3Length(t *testing.T) {
	for _, tt := range []struct {
		file       string
		wantLength uint8 // in 4-byte units
	}{
		{"test_data.statistics.v1.dbn.zst", 20},  // 80 bytes
		{"test_data.statistics.v2.dbn.zst", 20},  // 80 bytes
		{"test_data.definition.v2.dbn.zst", 130}, // 520 bytes
	} {
		t.Run(tt.file, func(t *testing.T) {
			reader, closer, err := dbn.MakeCompressedReader("./tests/data/"+tt.file, false)
			if err != nil {
				t.Fatal(err)
			}
			defer closer.Close()
			visitor := &capturingVisitor{}
			if err := visitAll(dbn.NewDbnScanner(reader), visitor); err != nil {
				t.Fatal(err)
			}
			if len(visitor.Stats)+len(visitor.Defs) == 0 {
				t.Fatal("the file gave no statistics or definitions")
			}

			check := func(length uint8, record any) {
				t.Helper()
				if length != tt.wantLength {
					t.Errorf("header length is %d, want %d", length, tt.wantLength)
				}
				encoded, err := dbn.AppendRecord(nil, record)
				if err != nil {
					t.Fatal(err)
				}
				if declared := 4 * int(encoded[0]); declared != len(encoded) {
					t.Errorf("encoded to %d bytes, and the header says %d", len(encoded), declared)
				}
			}
			for i := range visitor.Stats {
				check(visitor.Stats[i].Header.Length, &visitor.Stats[i])
			}
			for i := range visitor.Defs {
				check(visitor.Defs[i].Header.Length, &visitor.Defs[i])
			}
		})
	}
}
