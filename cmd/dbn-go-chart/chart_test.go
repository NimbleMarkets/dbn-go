// Copyright (c) 2026 Neomantra Corp

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/NimbleMarkets/dbn-go"
)

const testDataDir = "../../tests/data/"

func loadTestFile(t *testing.T, name string, filt filter) *loaded {
	t.Helper()
	reader, closer, err := dbn.MakeCompressedReader(testDataDir+name, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	data, err := loadSamples(reader, filt)
	if err != nil {
		t.Fatalf("loadSamples(%s): %v", name, err)
	}
	return data
}

func TestLoadSamples(t *testing.T) {
	tests := []struct {
		file   string
		want   int
		fields []field
	}{
		{"test_data.ohlcv-1s.v3.dbn.zst", 2, []field{fieldOpen, fieldHigh, fieldLow, fieldClose, fieldVolume}},
		{"test_data.mbp-1.v3.dbn.zst", 2, []field{fieldPrice, fieldBid, fieldAsk, fieldMid, fieldSpread}},
		{"test_data.trades.v3.dbn.zst", 2, []field{fieldPrice, fieldSize}},
		{"test_data.bbo-1s.v3.dbn.zst", 4, []field{fieldBid, fieldAsk}},
		{"test_data.imbalance.v3.dbn.zst", 2, []field{fieldRefPrice}},
		{"test_data.definition.v3.dbn.zst", 0, nil},
	}
	for _, tt := range tests {
		data := loadTestFile(t, tt.file, filter{})
		if len(data.Samples) != tt.want {
			t.Errorf("%s: got %d samples, want %d", tt.file, len(data.Samples), tt.want)
			continue
		}
		for _, s := range data.Samples {
			if s.Symbol == "" {
				t.Errorf("%s: sample for instrument %d has no symbol", tt.file, s.InstrumentID)
			}
			for _, f := range tt.fields {
				if !s.Has(f) {
					t.Errorf("%s: sample missing field %s", tt.file, f)
				}
			}
		}
	}
}

func TestBboIndexedByTsRecv(t *testing.T) {
	data := loadTestFile(t, "test_data.bbo-1s.v3.dbn.zst", filter{})
	for _, s := range data.Samples {
		if s.Ts == dbn.UNDEF_TIMESTAMP || s.Ts == 0 {
			t.Errorf("sample has undefined index time")
		}
	}
}

func TestFilter(t *testing.T) {
	all := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{})
	sym := all.Samples[0].Symbol

	if got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{Symbols: []string{strings.ToLower(sym)}}); len(got.Samples) != len(all.Samples) {
		t.Errorf("symbol filter %q (case-insensitive): got %d samples, want %d", sym, len(got.Samples), len(all.Samples))
	}
	if got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{Symbols: []string{"NOPE"}}); len(got.Samples) != 0 {
		t.Errorf("unknown symbol: got %d samples, want 0", len(got.Samples))
	}
	if got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{InstrumentIDs: []uint32{all.Samples[0].InstrumentID}}); len(got.Samples) != len(all.Samples) {
		t.Errorf("instrument filter: got %d samples, want %d", len(got.Samples), len(all.Samples))
	}
	got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{Limit: 1})
	if len(got.Samples) != 1 || !got.Limited {
		t.Errorf("limit 1: got %d samples (limited %v), want 1 (limited)", len(got.Samples), got.Limited)
	}
	last := all.Samples[len(all.Samples)-1].Ts
	if got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{Start: last + 1}); len(got.Samples) != 0 {
		t.Errorf("start after last: got %d samples, want 0", len(got.Samples))
	}
	if got := loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{End: all.Samples[0].Ts}); len(got.Samples) != 0 {
		t.Errorf("end at first (exclusive): got %d samples, want 0", len(got.Samples))
	}
}

func TestParseTime(t *testing.T) {
	want := uint64(time.Date(2024, 1, 2, 14, 30, 0, 0, time.UTC).UnixNano())
	for _, str := range []string{"2024-01-02T14:30:00Z", "2024-01-02T09:30:00-05:00", "2024-01-02T14:30", "2024-01-02 14:30:00", "1704205800000000000"} {
		got, err := parseTime(str)
		if err != nil || got != want {
			t.Errorf("parseTime(%q) = %d, %v; want %d", str, got, err, want)
		}
	}
	if got, _ := parseTime("20240102"); got != uint64(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC).UnixNano()) {
		t.Errorf("parseTime(20240102) = %d", got)
	}
	if _, err := parseTime("yesterday"); err == nil {
		t.Error("parseTime(yesterday): want error")
	}
}

func TestParseFields(t *testing.T) {
	got, err := parseFields([]string{"bid,ASK", "bid", " mid "})
	if err != nil || len(got) != 3 || got[0] != fieldBid || got[1] != fieldAsk || got[2] != fieldMid {
		t.Errorf("parseFields = %v, %v", got, err)
	}
	if _, err := parseFields([]string{"vwap"}); err == nil {
		t.Error("parseFields(vwap): want error")
	}
}

///////////////////////////////////////////////////////////////////////////////

func quote(ts uint64, iid uint32, sym string, bid, ask float64) sample {
	s := sample{Ts: ts, InstrumentID: iid, Symbol: sym}
	s.setBidAsk(int64(bid*dbn.FIXED_PRICE_SCALE), int64(ask*dbn.FIXED_PRICE_SCALE), 1, 1)
	return s
}

func candle(ts uint64, o, h, l, c float64) sample {
	s := sample{Ts: ts, InstrumentID: 1, Symbol: "ES"}
	s.set(fieldOpen, o)
	s.set(fieldHigh, h)
	s.set(fieldLow, l)
	s.set(fieldClose, c)
	s.set(fieldVolume, 10)
	return s
}

func TestBuildChartAutoCandles(t *testing.T) {
	doc, _, err := buildChart([]sample{candle(1e18, 1, 3, 0, 2)}, chartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Chart.ChartType != "Candlestick Chart" || len(doc.Data.Values) != 1 {
		t.Errorf("got %s with %d rows", doc.Chart.ChartType, len(doc.Data.Values))
	}

	// Asking for a field makes a line chart.
	doc, _, err = buildChart([]sample{candle(1e18, 1, 3, 0, 2)}, chartOptions{Fields: []field{fieldVolume}})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Chart.ChartType != "Line Chart" || doc.Chart.Encodings["y"]["field"] != "volume" {
		t.Errorf("got %s on %v", doc.Chart.ChartType, doc.Chart.Encodings["y"])
	}
}

func TestBuildChartCandlesNeedOneInstrument(t *testing.T) {
	a, b := candle(1e18, 1, 3, 0, 2), candle(1e18, 1, 3, 0, 2)
	b.InstrumentID, b.Symbol = 2, "NQ"
	if _, _, err := buildChart([]sample{a, b}, chartOptions{}); err == nil || !strings.Contains(err.Error(), "NQ") {
		t.Errorf("want error naming the instruments, got %v", err)
	}
}

func TestMergeCandles(t *testing.T) {
	bars := []sample{candle(1, 10, 12, 9, 11), candle(2, 11, 15, 10, 14), candle(3, 14, 14, 8, 9)}
	doc, notes, err := buildChart(bars, chartOptions{MaxPoints: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Data.Values) != 2 || len(notes) != 1 {
		t.Fatalf("got %d bars and notes %v; want 2 bars and a note", len(doc.Data.Values), notes)
	}
	first := doc.Data.Values[0]
	if first["open"] != 10.0 || first["high"] != 15.0 || first["low"] != 9.0 || first["close"] != 14.0 {
		t.Errorf("merged bar = %v", first)
	}
}

func TestBuildChartQuotes(t *testing.T) {
	samples := []sample{
		quote(1e18, 1, "ES", 10, 11),
		quote(2e18, 1, "ES", 10.5, 11.5),
		quote(1e18, 2, "NQ", 20, 21),
	}
	doc, _, err := buildChart(samples, chartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Chart.Encodings["color"]["field"] != "series" {
		t.Fatalf("multiple series should be colored: %v", doc.Chart.Encodings)
	}
	series := map[string]int{}
	for _, row := range doc.Data.Values {
		series[row["series"].(string)]++
	}
	if len(series) != 4 || series["ES bid"] != 2 || series["NQ ask"] != 1 {
		t.Errorf("series = %v", series)
	}

	// One field of one instrument is a single, uncolored series named for the field.
	doc, _, err = buildChart(samples[:2], chartOptions{Fields: []field{fieldMid}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Chart.Encodings["color"]; ok || doc.Chart.Encodings["y"]["field"] != "mid" || doc.Data.Values[1]["mid"] != 11.0 {
		t.Errorf("single series: encodings %v, rows %v", doc.Chart.Encodings, doc.Data.Values)
	}
}

func TestBuildChartDownsample(t *testing.T) {
	var samples []sample
	for i := range 10 {
		samples = append(samples, quote(uint64(i+1)*1e9, 1, "ES", float64(i), float64(i)+1))
	}
	doc, notes, err := buildChart(samples, chartOptions{Fields: []field{fieldBid}, MaxPoints: 4})
	if err != nil {
		t.Fatal(err)
	}
	// Every 3rd point (0, 3, 6, 9), which includes the last.
	if len(doc.Data.Values) != 4 || len(notes) != 1 || doc.Data.Values[3]["bid"] != 9.0 {
		t.Errorf("got rows %v and notes %v", doc.Data.Values, notes)
	}
}

func TestBuildChartErrors(t *testing.T) {
	if _, _, err := buildChart(nil, chartOptions{}); err == nil {
		t.Error("no samples: want error")
	}
	if _, _, err := buildChart([]sample{quote(1, 1, "ES", 1, 2)}, chartOptions{Kind: chartCandle}); err == nil {
		t.Error("candles from quotes: want error")
	}
	if _, _, err := buildChart([]sample{quote(1, 1, "ES", 1, 2)}, chartOptions{Fields: []field{fieldVolume}}); err == nil {
		t.Error("absent field: want error")
	}
}
