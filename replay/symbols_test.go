// Copyright (c) 2026 Neomantra Corp

package dbn_replay_test

import (
	"bytes"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	dbn_replay "github.com/NimbleMarkets/dbn-go/replay"
)

// mappedMetadata returns metadata that maps each symbol to an instrument ID
// on 2026-11-20.
func mappedMetadata(dataset string, symbols map[string]string) *dbn.Metadata {
	meta := &dbn.Metadata{
		VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Trades, Dataset: dataset,
		StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
	}
	for symbol, id := range symbols {
		meta.Mappings = append(meta.Mappings, dbn.SymbolMapping{RawSymbol: symbol, Intervals: []dbn.MappingInterval{
			{StartDate: 20261120, EndDate: 20261121, Symbol: id},
		}})
	}
	return meta
}

// mappingRecord is a symbol mapping as it comes inside a stream: from startTs
// on, the instrument is the symbol.
func mappingRecord(instrument uint32, symbol string, startTs, endTs uint64) []byte {
	msg := dbn.SymbolMappingMsgV2{
		StypeIn: dbn.SType_RawSymbol, StypeInSymbol: symbol,
		StypeOut: dbn.SType_RawSymbol, StypeOutSymbol: symbol,
		StartTs: startTs, EndTs: endTs,
	}
	msg.Header = dbn.RHeader{Length: dbn.SymbolMappingMsgV2_Size / 4, RType: dbn.RType_SymbolMapping, InstrumentID: instrument, TsEvent: startTs}
	return msg.AppendRaw(nil)
}

func TestSymbolsResolveThroughEachSourcesMetadata(t *testing.T) {
	symbols := dbn_replay.NewSymbols()
	// Two datasets use the same ID for different instruments.
	if err := symbols.AddMetadata(0, mappedMetadata("XNAS.ITCH", map[string]string{"NDAQ": "7290", "MSFT": "8100"})); err != nil {
		t.Fatalf("AddMetadata: %v", err)
	}
	if err := symbols.AddMetadata(1, mappedMetadata("OPRA.PILLAR", map[string]string{"NDAQ  261218C00090000": "7290"})); err != nil {
		t.Fatalf("AddMetadata: %v", err)
	}
	at := start + uint64(time.Minute)
	for _, tc := range []struct {
		source int
		id     uint32
		want   string
	}{
		{0, 7290, "NDAQ"},
		{0, 8100, "MSFT"},
		{1, 7290, "NDAQ  261218C00090000"},
		{1, 8100, ""}, // the other source's instrument
		{0, 9999, ""}, // no such instrument
		{5, 7290, ""}, // no such source
		{-1, 7290, ""},
	} {
		if got := symbols.Symbol(tc.source, tc.id, at); got != tc.want {
			t.Errorf("Symbol(source %d, id %d) = %q, want %q", tc.source, tc.id, got, tc.want)
		}
	}
	// A mapping is for its dates: the day before, the ID meant nothing.
	if got := symbols.Symbol(0, 7290, at-uint64(24*time.Hour)); got != "" {
		t.Errorf("the day before the mapping: %q", got)
	}
}

func TestSymbolsLearnFromMappingsInsideAStream(t *testing.T) {
	mapping := mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP)
	player := dbn_replay.NewPlayer(dbn_replay.Options{})
	mustAdd(t, player, newTape(mapping, trade(4242, 1*s, 1)))

	symbols := dbn_replay.NewSymbols()
	var got []string
	_, err := player.Poll(start+uint64(10*s), 100, func(rec *dbn_replay.Record) error {
		if err := symbols.Observe(rec); err != nil {
			return err
		}
		if rec.RType() == dbn.RType_Mbp0 {
			got = append(got, symbols.Resolve(rec))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(got) != 1 || got[0] != "ESZ6" {
		t.Fatalf("resolved %q, want ESZ6", got)
	}
	// The mapping began at start, not before.
	if got := symbols.Symbol(0, 4242, start-1); got != "" {
		t.Errorf("before the mapping began: %q", got)
	}
}

func TestSymbolsResolveTheSameOnEveryPassOfALoop(t *testing.T) {
	// On a later pass every timestamp is carried forward, the mapping's own
	// included. The symbol is still found, by the time as recorded.
	mapping := mappingRecord(4242, "ESZ6", start, start+uint64(8*s))
	player := dbn_replay.NewPlayer(dbn_replay.Options{LoopStart: start, LoopEnd: start + uint64(10*s)})
	mustAdd(t, player, newTape(mapping, trade(4242, 1*s, 1), trade(4242, 9*s, 9)))

	symbols := dbn_replay.NewSymbols()
	type resolved struct {
		Sequence uint32
		Pass     int
		Symbol   string
	}
	var got []resolved
	_, err := player.Poll(start+uint64(25*s), 100, func(rec *dbn_replay.Record) error {
		if err := symbols.Observe(rec); err != nil {
			return err
		}
		if rec.RType() == dbn.RType_Mbp0 {
			got = append(got, resolved{sequenceOf(rec.Raw), rec.Pass, symbols.Resolve(rec)})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	// The mapping ends at 8 s, so the trade at 9 s has no symbol, on any pass.
	want := []resolved{{1, 0, "ESZ6"}, {9, 0, ""}, {1, 1, "ESZ6"}, {9, 1, ""}, {1, 2, "ESZ6"}}
	if len(got) != len(want) {
		t.Fatalf("resolved %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSymbolsIgnoreWhatIsNotAMapping(t *testing.T) {
	symbols := dbn_replay.NewSymbols()
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: trade(1, s, 1)}); err != nil {
		t.Errorf("observing a trade: %v", err)
	}
	// A record that says it is a mapping and is too short to be one.
	short := mappingRecord(1, "X", start, dbn.UNDEF_TIMESTAMP)[:40]
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: short}); err == nil {
		t.Error("a cut-off mapping was accepted")
	}
	if err := symbols.Observe(&dbn_replay.Record{Source: -1, Raw: mappingRecord(1, "X", start, dbn.UNDEF_TIMESTAMP)}); err == nil {
		t.Error("a mapping for source -1 was accepted")
	}
	// A mapping whose end is before its start.
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: mappingRecord(1, "X", start, start-5)}); err == nil {
		t.Error("a mapping that ends before it starts was accepted")
	}
	if err := symbols.AddMetadata(-1, mappedMetadata("X", nil)); err == nil {
		t.Error("metadata for source -1 was accepted")
	}
	if err := symbols.AddMetadata(0, nil); err == nil {
		t.Error("nil metadata was accepted")
	}
}

func TestSymbolsRefuseAMappingShorterThanItSaysInALargerBuffer(t *testing.T) {
	// A caller that passes a scanner's whole buffer passes more than the
	// record. A mapping that declares a few bytes must not be read out of
	// what follows it.
	buffer := mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP)
	buffer[0] = 5 // the length byte now says 20 bytes
	symbols := dbn_replay.NewSymbols()
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: buffer}); err == nil {
		t.Fatal("a mapping declaring 20 bytes was accepted")
	}
	if got := symbols.Symbol(0, 4242, start+5); got != "" {
		t.Fatalf("it resolves to %q", got)
	}
	// One whose declared length is right is read from a longer buffer.
	padded := append(mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP), bytes.Repeat([]byte{0xEE}, 32)...)
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: padded}); err != nil {
		t.Fatalf("a mapping in a longer buffer: %v", err)
	}
	if got := symbols.Symbol(0, 4242, start+5); got != "ESZ6" {
		t.Fatalf("it resolves to %q, want ESZ6", got)
	}
}

func TestMetadataAndInlineMappingsWorkTogether(t *testing.T) {
	symbols := dbn_replay.NewSymbols()
	// A mapping seen in the stream first, then the file's metadata.
	if err := symbols.Observe(&dbn_replay.Record{Source: 0, Raw: mappingRecord(4242, "ESZ6", start, dbn.UNDEF_TIMESTAMP)}); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if err := symbols.AddMetadata(0, mappedMetadata("XNAS.ITCH", map[string]string{"NDAQ": "7290"})); err != nil {
		t.Fatalf("AddMetadata: %v", err)
	}
	at := start + uint64(time.Minute)
	if got := symbols.Symbol(0, 4242, at); got != "ESZ6" {
		t.Errorf("the inline mapping after AddMetadata: %q", got)
	}
	if got := symbols.Symbol(0, 7290, at); got != "NDAQ" {
		t.Errorf("the metadata's mapping: %q", got)
	}
}
