// Copyright (c) 2026 Neomantra Corp

package file

import (
	"math"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

// upstreamTestMetadata is the metadata of upstream's own test of the embedded
// JSON (test_metadata in rust/dbn/src/encode/arrow/tests.rs).
func upstreamTestMetadata() *dbn.Metadata {
	return &dbn.Metadata{
		VersionNum:    3,
		Dataset:       "GLBX.MDP3",
		Schema:        dbn.Schema_Mbo,
		Start:         1658441851000000000,
		End:           math.MaxUint64,
		Limit:         0,
		StypeIn:       dbn.SType_RawSymbol,
		StypeOut:      dbn.SType_InstrumentId,
		TsOut:         0,
		SymbolCstrLen: 22,
		Symbols:       []string{"ESM4"},
		Mappings: []dbn.SymbolMapping{{
			RawSymbol: "ESM4",
			Intervals: []dbn.MappingInterval{{StartDate: 20240318, EndDate: 20240621, Symbol: "12345"}},
		}},
	}
}

// The metadata is written as upstream's JSON encoder writes it: the same
// fields in the same order, timestamps and the limit as strings so that no
// reader rounds them, and null for what the metadata does not have.
func TestMetadataJSON(t *testing.T) {
	got := metadataJSON(upstreamTestMetadata(), 3)
	want := `{"version":3,"dataset":"GLBX.MDP3","schema":"mbo","start":"1658441851000000000","end":null,"limit":null,"stype_in":"raw_symbol","stype_out":"instrument_id","ts_out":false,"symbol_cstr_len":22,"layout":null,"symbols":["ESM4"],"partial":[],"not_found":[],"mappings":[{"raw_symbol":"ESM4","intervals":[{"start_date":20240318,"end_date":20240621,"symbol":"12345"}]}],"intervals":[]}`
	if got != want {
		t.Errorf("metadataJSON:\n got  %s\n want %s", got, want)
	}
}

func TestMetadataJSON_EmptyListsAndMixedSymbology(t *testing.T) {
	m := upstreamTestMetadata()
	m.StypeIn = dbn.SType(0xFF)
	m.Symbols = nil
	m.Mappings = nil
	m.End = 1658445451000000000
	m.Limit = 100
	m.TsOut = 1
	m.Partial = []string{"A"}
	m.NotFound = []string{`quote"d`, "B"}
	got := metadataJSON(m, 3)
	want := `{"version":3,"dataset":"GLBX.MDP3","schema":"mbo","start":"1658441851000000000","end":"1658445451000000000","limit":"100","stype_in":null,"stype_out":"instrument_id","ts_out":true,"symbol_cstr_len":22,"layout":null,"symbols":[],"partial":["A"],"not_found":["quote\"d","B"],"mappings":[],"intervals":[]}`
	if got != want {
		t.Errorf("metadataJSON:\n got  %s\n want %s", got, want)
	}
}

// Metadata of an older version written for records upgraded to version 3
// describes version 3, whose symbols are 71 bytes long.
func TestMetadataJSON_Upgraded(t *testing.T) {
	m := upstreamTestMetadata()
	m.VersionNum = 1
	got := metadataJSON(m, 3)
	want := `{"version":3,"dataset":"GLBX.MDP3","schema":"mbo","start":"1658441851000000000","end":null,"limit":null,"stype_in":"raw_symbol","stype_out":"instrument_id","ts_out":false,"symbol_cstr_len":71,"layout":null,"symbols":["ESM4"],"partial":[],"not_found":[],"mappings":[{"raw_symbol":"ESM4","intervals":[{"start_date":20240318,"end_date":20240621,"symbol":"12345"}]}],"intervals":[]}`
	if got != want {
		t.Errorf("metadataJSON:\n got  %s\n want %s", got, want)
	}
}
