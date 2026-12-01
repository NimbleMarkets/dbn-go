// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// Each sample is a DBN stream the reader takes: the records it was built
// with come back, with their symbol and sensible prices.
func TestSamplesAreReadableDBN(t *testing.T) {
	want := map[string]struct {
		records int
		schema  dbn.Schema
		fields  []field
	}{
		"bars":   {390, dbn.Schema_Ohlcv1M, []field{fieldOpen, fieldHigh, fieldLow, fieldClose, fieldVolume}},
		"quotes": {3000, dbn.Schema_Mbp1, []field{fieldBid, fieldAsk, fieldMid, fieldSpread}},
	}
	if len(sampleFiles) != len(want) {
		t.Fatalf("%d samples, and expectations for %d", len(sampleFiles), len(want))
	}
	for _, sf := range sampleFiles {
		raw, err := sf.build()
		if err != nil {
			t.Fatalf("%s: %v", sf.ID, err)
		}
		again, _ := sf.build()
		if !bytes.Equal(raw, again) {
			t.Errorf("%s: built differently the second time", sf.ID)
		}
		data, err := loadSamples(bytes.NewReader(raw), filter{})
		if err != nil {
			t.Fatalf("%s: %v", sf.ID, err)
		}
		w := want[sf.ID]
		if data.Records != w.records || len(data.Samples) != w.records {
			t.Errorf("%s: read %d records and %d samples, want %d", sf.ID, data.Records, len(data.Samples), w.records)
		}
		if data.Metadata.Schema != w.schema {
			t.Errorf("%s: schema %v, want %v", sf.ID, data.Metadata.Schema, w.schema)
		}
		for i, s := range data.Samples {
			if s.Symbol != sampleSymbol {
				t.Fatalf("%s: record %d has symbol %q, want %q", sf.ID, i, s.Symbol, sampleSymbol)
			}
			for _, f := range w.fields {
				if !s.Has(f) {
					t.Fatalf("%s: record %d has no %s", sf.ID, i, f)
				}
			}
			if i > 0 && s.Ts <= data.Samples[i-1].Ts {
				t.Fatalf("%s: record %d is not later than the one before", sf.ID, i)
			}
		}
		for _, s := range data.Samples {
			if s.IsCandle() {
				o, h, l, c := s.vals[fieldOpen], s.vals[fieldHigh], s.vals[fieldLow], s.vals[fieldClose]
				if l > min(o, c) || h < max(o, c) || l < 50 || h > 200 {
					t.Fatalf("%s: a bar of open %v high %v low %v close %v", sf.ID, o, h, l, c)
				}
			} else if bid, ask := s.vals[fieldBid], s.vals[fieldAsk]; bid >= ask || bid < 50 || ask > 200 {
				t.Fatalf("%s: a quote of bid %v ask %v", sf.ID, bid, ask)
			}
		}
	}
}

// twoSymbolBars is a stream of one-minute bars for two instruments: three for
// ZZZ, which comes first, and two for AAA.
func twoSymbolBars(t *testing.T) []byte {
	t.Helper()
	buf, err := sampleStream(dbn.Schema_Ohlcv1M, sampleOpen, sampleOpen.Add(5*time.Minute), "ZZZ", "AAA")
	if err != nil {
		t.Fatal(err)
	}
	for i, instrument := range []uint32{1, 2, 1, 2, 1} {
		appendSampleBar(buf, instrument, sampleOpen.Add(time.Duration(i)*time.Minute), 100, 101, 99, 100.5, 10)
	}
	return buf.Bytes()
}

// What a file holds is counted by symbol, in the order of the symbols'
// names, and before the filters: a list to choose from must not shrink to
// the one symbol chosen.
func TestLoadSamplesCountsRecordsBySymbol(t *testing.T) {
	raw := twoSymbolBars(t)
	want := []symbolCount{{"AAA", 2}, {"ZZZ", 3}}
	for name, filt := range map[string]filter{
		"no filter":     {},
		"one symbol":    {Symbols: []string{"AAA"}},
		"nothing kept":  {Symbols: []string{"NOPE"}},
		"a later start": {Start: uint64(sampleOpen.Add(3 * time.Minute).UnixNano())},
	} {
		data, err := loadSamples(bytes.NewReader(raw), filt)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(data.SymbolCounts, want) {
			t.Errorf("%s: counted %v, want %v", name, data.SymbolCounts, want)
		}
	}
}
