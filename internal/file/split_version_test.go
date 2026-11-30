// Copyright (c) 2026 Neomantra Corp

package file

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

// decodedRecords reads a DBN file and returns its version and each of its
// statistics or definition records, decoded according to that version and
// formatted for comparison.
func decodedRecords(t *testing.T, path string) (version uint8, records []string) {
	t.Helper()
	reader, closer, err := dbn.MakeCompressedReader(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	scanner := dbn.NewDbnScanner(reader)
	metadata, err := scanner.Metadata()
	if err != nil {
		t.Fatalf("%s: metadata: %v", filepath.Base(path), err)
	}
	for scanner.Next() {
		var record any
		switch metadata.Schema {
		case dbn.Schema_Statistics:
			record, err = scanner.DecodeStatMsg()
		case dbn.Schema_Definition:
			record, err = scanner.DecodeInstrumentDefMsg()
		default:
			t.Fatalf("%s: unexpected schema %s", filepath.Base(path), metadata.Schema)
		}
		if err != nil {
			t.Fatalf("%s: decoding a record as DBN version %d: %v", filepath.Base(path), metadata.VersionNum, err)
		}
		records = append(records, fmt.Sprintf("%+v", record))
	}
	slices.Sort(records)
	return metadata.VersionNum, records
}

// SplitFile copies each record's bytes unchanged, so every output file must
// be labelled with the source's DBN version. Statistics and definition
// records are laid out differently in each version, so a file labelled with
// another version is decoded wrongly.
func TestSplitFileKeepsTheSourceVersion(t *testing.T) {
	for _, name := range []string{
		"test_data.statistics.v1.dbn.zst",
		"test_data.statistics.v2.dbn.zst",
		"test_data.statistics.v3.dbn.zst",
		"test_data.definition.v2.dbn.zst",
		"test_data.definition.v3.dbn.zst",
	} {
		t.Run(name, func(t *testing.T) {
			source := filepath.Join("..", "..", "tests", "data", name)
			wantVersion, want := decodedRecords(t, source)
			if len(want) == 0 {
				t.Fatal("the source has no records")
			}

			dest := t.TempDir()
			if err := SplitFile(source, dest, false, false); err != nil {
				t.Fatalf("SplitFile: %v", err)
			}
			var got []string
			for _, rel := range regularFiles(t, dest) {
				version, records := decodedRecords(t, filepath.Join(dest, rel))
				if version != wantVersion {
					t.Errorf("%s is labelled DBN version %d, want the source's version %d", rel, version, wantVersion)
				}
				got = append(got, records...)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("the split files decode to %d records that differ from the source's %d", len(got), len(want))
			}
		})
	}
}
