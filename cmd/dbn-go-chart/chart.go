// Copyright (c) 2026 Neomantra Corp

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/NimbleMarkets/dbn-go"
)

///////////////////////////////////////////////////////////////////////////////

const (
	chartAuto   = "auto"
	chartCandle = "candle"
	chartLine   = "line"
)

// chartOptions controls how samples become a flint chart.
type chartOptions struct {
	Kind      string  // chartAuto, chartCandle, or chartLine
	Fields    []field // fields to plot as lines; empty picks a default for the records
	Title     string
	MaxPoints int    // cap on points per series (lines) or bars (candles); 0 means no cap
	Renderer  string // flint "renderer": "", "text", or "raster"
}

// flintInput is a flint ChartAssemblyInput document.
type flintInput struct {
	Renderer string         `json:"renderer,omitempty"`
	Data     flintData      `json:"data"`
	Semantic map[string]any `json:"semantic_types,omitempty"`
	Chart    flintChartSpec `json:"chart_spec"`

	// Volumes holds each candle's volume, in row order, for a volume panel.
	// flint's candlestick has no volume channel, so it is not sent to flint.
	Volumes []float64 `json:"-"`
}

type flintData struct {
	Values []map[string]any `json:"values"`
}

type flintChartSpec struct {
	ChartType string                    `json:"chartType"`
	Title     string                    `json:"title,omitempty"`
	Encodings map[string]map[string]any `json:"encodings"`
	Props     map[string]any            `json:"chartProperties,omitempty"`
}

func enc(fieldName string) map[string]any { return map[string]any{"field": fieldName} }

// encTime is an encoding of a field that holds times. It says so, because
// flint only infers a field's type from its values, and does not take a field
// for times when every row has the same one.
func encTime(fieldName string) map[string]any {
	return map[string]any{"field": fieldName, "type": "temporal"}
}

// formatTime formats a DBN timestamp for flint, which parses times in JavaScript (millisecond precision).
func formatTime(ts uint64) string {
	return dbn.TimestampToTime(ts).UTC().Format("2006-01-02T15:04:05.000Z")
}

///////////////////////////////////////////////////////////////////////////////

// buildChart converts samples into a flint ChartAssemblyInput.
// It returns the document and any notes worth telling the user (e.g. downsampling).
func buildChart(samples []sample, opts chartOptions) (*flintInput, []string, error) {
	if len(samples) == 0 {
		return nil, nil, errors.New("no records to chart")
	}
	kind := opts.Kind
	switch kind {
	case "", chartAuto:
		kind = chartLine
		if len(opts.Fields) == 0 && allCandles(samples) {
			kind = chartCandle
		}
	case chartCandle:
		if !allCandles(samples) {
			return nil, nil, errors.New("candlestick charts need OHLCV records")
		}
	case chartLine:
	default:
		return nil, nil, fmt.Errorf("unknown chart type %q: use auto, candle, or line", kind)
	}

	var doc *flintInput
	var notes []string
	var err error
	if kind == chartCandle {
		doc, notes, err = buildCandles(samples, opts.MaxPoints)
	} else {
		doc, notes, err = buildLines(samples, opts.Fields, opts.MaxPoints)
	}
	if err != nil {
		return nil, nil, err
	}
	doc.Renderer = opts.Renderer
	doc.Chart.Title = opts.Title
	return doc, notes, nil
}

func allCandles(samples []sample) bool {
	for i := range samples {
		if !samples[i].IsCandle() {
			return false
		}
	}
	return true
}

// seriesKey identifies a line: one field of one instrument.
type seriesKey struct {
	iid   uint32
	field field
}

func buildLines(samples []sample, fields []field, maxPoints int) (*flintInput, []string, error) {
	if len(fields) == 0 {
		fields = defaultFields(samples)
	}

	// Count points per series to decide on a stride, and name each series.
	counts := map[seriesKey]int{}
	names := map[uint32]string{}
	var keys []seriesKey
	for i := range samples {
		s := &samples[i]
		for _, f := range fields {
			if !s.Has(f) {
				continue
			}
			k := seriesKey{s.InstrumentID, f}
			if counts[k] == 0 {
				keys = append(keys, k)
			}
			counts[k]++
		}
		if _, ok := names[s.InstrumentID]; !ok {
			names[s.InstrumentID] = displaySymbol(s)
		}
	}
	if len(keys) == 0 {
		return nil, nil, fmt.Errorf("the matched records have none of the fields %v", fields)
	}

	var notes []string
	stride := 1
	if maxPoints > 0 {
		most := 0
		for _, c := range counts {
			most = max(most, c)
		}
		if most > maxPoints {
			stride = int(math.Ceil(float64(most) / float64(maxPoints)))
			notes = append(notes, fmt.Sprintf("downsampled %d points per series to about %d (every %d); raise --max-points to keep more", most, most/stride, stride))
		}
	}

	multiSymbol := len(names) > 1
	seriesName := func(k seriesKey) string {
		switch {
		case multiSymbol && len(fields) > 1:
			return names[k.iid] + " " + k.field.String()
		case multiSymbol:
			return names[k.iid]
		default:
			return k.field.String()
		}
	}

	// A single series is named for its field, which labels the Y axis.
	valueKey := "value"
	if len(keys) == 1 {
		valueKey = seriesName(keys[0])
	}

	seen := map[seriesKey]int{}
	var rows []map[string]any
	for i := range samples {
		s := &samples[i]
		for _, f := range fields {
			v, ok := s.Get(f)
			if !ok {
				continue
			}
			k := seriesKey{s.InstrumentID, f}
			n := seen[k]
			seen[k]++
			if n%stride != 0 && n != counts[k]-1 { // always keep the last point
				continue
			}
			row := map[string]any{"time": formatTime(s.Ts), valueKey: v}
			if len(keys) > 1 {
				row["series"] = seriesName(k)
			}
			rows = append(rows, row)
		}
	}

	doc := &flintInput{
		Data: flintData{Values: rows},
		Chart: flintChartSpec{
			ChartType: "Line Chart",
			Encodings: map[string]map[string]any{"x": encTime("time"), "y": enc(valueKey)},
			Props:     map[string]any{"includeZero_y": false},
		},
	}
	if len(keys) > 1 {
		doc.Chart.Encodings["color"] = enc("series")
	}
	return doc, notes, nil
}

// defaultFields picks the fields to plot when none are given: the close of
// candles, the bid and ask of quotes, else the first price-like field present.
func defaultFields(samples []sample) []field {
	var has uint32
	trades := true
	for i := range samples {
		has |= samples[i].has
		trades = trades && samples[i].Action == byte(dbn.Action_Trade)
	}
	present := func(f field) bool { return has&(1<<f) != 0 }
	switch {
	case present(fieldClose):
		return []field{fieldClose}
	case present(fieldBid) && present(fieldAsk) && !trades:
		return []field{fieldBid, fieldAsk}
	}
	for _, f := range []field{fieldPrice, fieldRefPrice, fieldQuantity} {
		if present(f) {
			return []field{f}
		}
	}
	return []field{fieldPrice}
}

func displaySymbol(s *sample) string {
	if s.Symbol != "" {
		return s.Symbol
	}
	return strconv.FormatUint(uint64(s.InstrumentID), 10)
}

///////////////////////////////////////////////////////////////////////////////

func buildCandles(samples []sample, maxBars int) (*flintInput, []string, error) {
	var iids []uint32
	for i := range samples {
		if !slices.Contains(iids, samples[i].InstrumentID) {
			iids = append(iids, samples[i].InstrumentID)
		}
	}
	if len(iids) > 1 {
		var syms []string
		for _, iid := range iids {
			idx := slices.IndexFunc(samples, func(s sample) bool { return s.InstrumentID == iid })
			syms = append(syms, displaySymbol(&samples[idx]))
		}
		return nil, nil, fmt.Errorf("candlestick charts show one instrument, but the records have %d (%v); pick one with --symbol, or use --chart line", len(iids), syms)
	}

	var notes []string
	bars := samples
	if maxBars > 0 && len(samples) > maxBars {
		group := int(math.Ceil(float64(len(samples)) / float64(maxBars)))
		bars = mergeCandles(samples, group)
		notes = append(notes, fmt.Sprintf("merged %d bars into %d (%d per bar); raise --max-points to keep more", len(samples), len(bars), group))
	}

	rows := make([]map[string]any, 0, len(bars))
	volumes := make([]float64, 0, len(bars))
	for i := range bars {
		s := &bars[i]
		volumes = append(volumes, s.vals[fieldVolume])
		rows = append(rows, map[string]any{
			"time":  formatTime(s.Ts),
			"open":  s.vals[fieldOpen],
			"high":  s.vals[fieldHigh],
			"low":   s.vals[fieldLow],
			"close": s.vals[fieldClose],
		})
	}
	doc := &flintInput{
		Data:    flintData{Values: rows},
		Volumes: volumes,
		Chart: flintChartSpec{
			ChartType: "Candlestick Chart",
			Encodings: map[string]map[string]any{
				"x":    enc("time"),
				"open": enc("open"), "high": enc("high"),
				"low": enc("low"), "close": enc("close"),
			},
		},
	}
	return doc, notes, nil
}

// mergeCandles combines each run of n consecutive bars into one.
func mergeCandles(samples []sample, n int) []sample {
	merged := make([]sample, 0, (len(samples)+n-1)/n)
	for i := 0; i < len(samples); i += n {
		run := samples[i:min(i+n, len(samples))]
		bar := run[0]
		for j := 1; j < len(run); j++ {
			bar.vals[fieldHigh] = max(bar.vals[fieldHigh], run[j].vals[fieldHigh])
			bar.vals[fieldLow] = min(bar.vals[fieldLow], run[j].vals[fieldLow])
			bar.vals[fieldVolume] += run[j].vals[fieldVolume]
		}
		bar.vals[fieldClose] = run[len(run)-1].vals[fieldClose]
		merged = append(merged, bar)
	}
	return merged
}

// marshal returns the document as JSON.
func (doc *flintInput) marshal() ([]byte, error) {
	return json.Marshal(doc)
}
