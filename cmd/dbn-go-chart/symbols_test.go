// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

// A symbol and the instrument ID it goes by are not one for one. These are
// two days of one-minute bars: two bars on the first day and three on the
// second.

// rolledBars is one symbol that goes by a different instrument ID each day,
// as a continuous contract does across a roll.
func rolledBars(t *testing.T) []byte {
	t.Helper()
	day2 := sampleOpen.AddDate(0, 0, 1)
	return mappedBars(t, []dbn.SymbolMapping{{
		RawSymbol: "ROLL",
		Intervals: []dbn.MappingInterval{
			{StartDate: sampleDay(sampleOpen), EndDate: sampleDay(day2), Symbol: "1"},
			{StartDate: sampleDay(day2), EndDate: sampleDay(day2.AddDate(0, 0, 1)), Symbol: "2"},
		},
	}}, 1, 2)
}

// reusedBars is one instrument ID that two symbols go by, a day each, as an
// exchange that numbers its instruments afresh every day has it.
func reusedBars(t *testing.T) []byte {
	t.Helper()
	day2 := sampleOpen.AddDate(0, 0, 1)
	return mappedBars(t, []dbn.SymbolMapping{
		{RawSymbol: "OLD", Intervals: []dbn.MappingInterval{{StartDate: sampleDay(sampleOpen), EndDate: sampleDay(day2), Symbol: "1"}}},
		{RawSymbol: "NEW", Intervals: []dbn.MappingInterval{{StartDate: sampleDay(day2), EndDate: sampleDay(day2.AddDate(0, 0, 1)), Symbol: "1"}}},
	}, 1, 1)
}

// mappedBars writes two bars on the first day for instrument first, and
// three on the second day for instrument second.
func mappedBars(t *testing.T, mappings []dbn.SymbolMapping, first, second uint32) []byte {
	t.Helper()
	day2 := sampleOpen.AddDate(0, 0, 1)
	buf, err := sampleStreamMapped(dbn.Schema_Ohlcv1M, sampleOpen, day2.Add(time.Hour), mappings)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		appendSampleBar(buf, first, sampleOpen.Add(time.Duration(i)*time.Minute), 100, 101, 99, 100.5, 10)
	}
	for i := range 3 {
		appendSampleBar(buf, second, day2.Add(time.Duration(i)*time.Minute), 102, 103, 101, 102.5, 10)
	}
	return buf.Bytes()
}

// Instruments that go by one symbol are one symbol: it is listed once, with
// the records of all of them.
func TestLoadSamplesCountsInstrumentsOfOneSymbolTogether(t *testing.T) {
	data, err := loadSamples(bytes.NewReader(rolledBars(t)), filter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []symbolCount{{"ROLL", 5}}; !slices.Equal(data.SymbolCounts, want) {
		t.Errorf("counted %v, want %v", data.SymbolCounts, want)
	}
	if want := []string{"ROLL"}; !slices.Equal(data.Symbols, want) {
		t.Errorf("symbols %v, want %v", data.Symbols, want)
	}
}

// A record is counted under the symbol it had at its own time, which is the
// symbol --symbol matches it by.
func TestLoadSamplesCountsARecordUnderTheSymbolItHadThen(t *testing.T) {
	raw := reusedBars(t)
	data, err := loadSamples(bytes.NewReader(raw), filter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []symbolCount{{"NEW", 3}, {"OLD", 2}}; !slices.Equal(data.SymbolCounts, want) {
		t.Errorf("counted %v, want %v", data.SymbolCounts, want)
	}
	if want := []string{"OLD", "NEW"}; !slices.Equal(data.Symbols, want) {
		t.Errorf("symbols %v, want %v", data.Symbols, want)
	}
	for _, count := range data.SymbolCounts {
		chosen, err := loadSamples(bytes.NewReader(raw), filter{Symbols: []string{count.Symbol}})
		if err != nil {
			t.Fatal(err)
		}
		if len(chosen.Samples) != count.Records {
			t.Errorf("%s is listed with %d records, and choosing it gives %d", count.Symbol, count.Records, len(chosen.Samples))
		}
	}
}

// What a file has is told in symbols, each once, with no more of them
// promised than there are.
func TestNothingToChartListsEachSymbolOnce(t *testing.T) {
	for name, tt := range map[string]struct {
		raw  []byte
		want string
	}{
		"one symbol, two instruments": {rolledBars(t), "the file has ROLL, from "},
		"two symbols, one instrument": {reusedBars(t), "the file has OLD, NEW, from "},
	} {
		_, err := prepare(bytes.NewReader(tt.raw), "bars.dbn", config{Format: formatFlint, Symbols: []string{"NOPE"}})
		if err == nil {
			t.Errorf("%s: want an error", name)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error does not say %q: %v", name, tt.want, err)
		}
	}
}

// A chart follows the symbol, as the lists do: the bars of one symbol are
// one candlestick chart whatever instrument IDs it went by, and two symbols
// are two lines though they went by one.
func TestChartFollowsTheSymbolNotTheInstrumentID(t *testing.T) {
	rolled, err := prepare(bytes.NewReader(rolledBars(t)), "bars.dbn", config{Format: formatFlint})
	if err != nil {
		t.Fatalf("one symbol, two instruments: %v", err)
	}
	if got := rolled.Doc.Chart.ChartType; got != "Candlestick Chart" || len(rolled.Doc.Data.Values) != 5 {
		t.Errorf("one symbol, two instruments: a %s of %d bars, want a Candlestick Chart of 5", got, len(rolled.Doc.Data.Values))
	}

	reused, err := prepare(bytes.NewReader(reusedBars(t)), "bars.dbn", config{Format: formatFlint, Chart: chartLine})
	if err != nil {
		t.Fatalf("two symbols, one instrument: %v", err)
	}
	points := map[string]int{}
	for _, row := range reused.Doc.Data.Values {
		series, _ := row["series"].(string)
		points[series]++
	}
	if len(points) != 2 || points["OLD"] != 2 || points["NEW"] != 3 {
		t.Errorf("two symbols, one instrument: lines %v, want OLD with 2 points and NEW with 3", points)
	}

	_, err = prepare(bytes.NewReader(reusedBars(t)), "bars.dbn", config{Format: formatFlint, Chart: chartCandle})
	if err == nil || !strings.Contains(err.Error(), "[OLD NEW]") {
		t.Errorf("two symbols, one instrument: candlesticks must name both symbols to pick from, got: %v", err)
	}
}
