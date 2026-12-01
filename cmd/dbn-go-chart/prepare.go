// Copyright (c) 2026 Neomantra Corp

package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/NimbleMarkets/dbn-go"
)

///////////////////////////////////////////////////////////////////////////////

const (
	formatGlyph   = "glyph"
	formatRaster  = "raster"
	formatECharts = "echarts"
	formatFlint   = "flint"
)

type config struct {
	Format    string
	Output    string
	Print     bool
	Width     int
	Height    int
	ForceZstd bool
	Verbose   bool

	Symbols       []string
	InstrumentIDs []uint
	Start, End    string
	Limit         int
	TradesOnly    bool

	Chart     string
	Fields    []string
	Title     string
	MaxPoints int
	Volume    bool
}

///////////////////////////////////////////////////////////////////////////////

// noteVolumeNeedsCandles is the note given when --volume was asked of a
// chart that is not candlesticks.
const noteVolumeNeedsCandles = "--volume applies only to candlestick charts"

// prepared is a chart ready to be compiled, and what was learned of the data
// on the way to it.
type prepared struct {
	Doc   *flintInput
	Data  *loaded
	Notes []string // worth telling the user, such as downsampling
}

// prepare reads a DBN stream and builds the chart cfg asks for. source names
// the stream in errors. When the stream was read and there was still nothing
// to chart, it returns the error together with what was read.
func prepare(r io.Reader, source string, cfg config) (*prepared, error) {
	filt := filter{Symbols: cfg.Symbols, Limit: cfg.Limit, TradesOnly: cfg.TradesOnly}
	for _, iid := range cfg.InstrumentIDs {
		filt.InstrumentIDs = append(filt.InstrumentIDs, uint32(iid))
	}
	var err error
	if filt.Start, err = parseTime(cfg.Start); err != nil {
		return nil, fmt.Errorf("--start: %w", err)
	}
	if filt.End, err = parseTime(cfg.End); err != nil {
		return nil, fmt.Errorf("--end: %w", err)
	}
	fields, err := parseFields(cfg.Fields)
	if err != nil {
		return nil, err
	}

	data, err := loadSamples(r, filt)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	p := &prepared{Data: data}
	if data.Limited {
		p.Notes = append(p.Notes, fmt.Sprintf("stopped at --limit %d records", cfg.Limit))
	}
	if len(data.Samples) == 0 {
		return p, nothingToChartError(source, data, cfg)
	}

	maxPoints := cfg.MaxPoints
	switch {
	case maxPoints < 0:
		maxPoints = 0
	case maxPoints == 0 && cfg.Format == formatECharts:
		maxPoints = 20000
	case maxPoints == 0:
		maxPoints = 2000
	}

	var renderer string // flint output leaves the renderer to its consumer
	switch cfg.Format {
	case formatGlyph:
		renderer = "text"
	case formatRaster, formatECharts:
		renderer = "raster"
	}
	title := cfg.Title
	if title == "" {
		title = defaultTitle(data)
	}
	doc, notes, err := buildChart(data.Samples, chartOptions{
		Kind:      cfg.Chart,
		Fields:    fields,
		Title:     title,
		MaxPoints: maxPoints,
		Renderer:  renderer,
	})
	if err != nil {
		return p, err
	}
	p.Doc = doc
	p.Notes = append(p.Notes, notes...)
	if cfg.Volume {
		switch {
		case doc.Volumes == nil:
			p.Notes = append(p.Notes, noteVolumeNeedsCandles)
		case cfg.Format != formatECharts:
			p.Notes = append(p.Notes, "--volume is drawn only in echarts output for now")
		}
	}
	return p, nil
}

// nothingToChartError says why a file gave nothing to chart: it is empty, its
// records are of a kind that is not charted, or the filters matched none.
func nothingToChartError(sourceFile string, data *loaded, cfg config) error {
	if data.Records == 0 {
		return fmt.Errorf("%s has no records", sourceFile)
	}
	if data.Scanned == 0 {
		schema := ""
		if data.Metadata.Schema != dbn.Schema_Mixed {
			schema = fmt.Sprintf(" (schema %s)", data.Metadata.Schema)
		}
		return fmt.Errorf("%s has nothing to chart: none of its %d records%s is an OHLCV, trade, MBO, MBP, BBO, imbalance, or statistics record",
			sourceFile, data.Records, schema)
	}

	var given []string
	if len(cfg.Symbols) != 0 {
		given = append(given, "--symbol "+strings.Join(cfg.Symbols, ","))
	}
	if len(cfg.InstrumentIDs) != 0 {
		ids := make([]string, len(cfg.InstrumentIDs))
		for i, iid := range cfg.InstrumentIDs {
			ids[i] = strconv.FormatUint(uint64(iid), 10)
		}
		given = append(given, "--instrument-id "+strings.Join(ids, ","))
	}
	if cfg.Start != "" {
		given = append(given, "--start "+cfg.Start)
	}
	if cfg.End != "" {
		given = append(given, "--end "+cfg.End)
	}
	if cfg.TradesOnly {
		given = append(given, "--trades")
	}

	listed := data.Symbols[:min(len(data.Symbols), 5)]
	symbols := strings.Join(listed, ", ")
	if more := len(data.SymbolCounts) - len(listed); more > 0 {
		symbols += fmt.Sprintf(" and %d more", more)
	}
	const layout = "2006-01-02T15:04:05.000000000Z"
	return fmt.Errorf("none of the %d chartable records in %s matched %s; the file has %s, from %s to %s",
		data.Scanned, sourceFile, strings.Join(given, " and "), symbols,
		dbn.TimestampToTime(data.FirstTs).UTC().Format(layout), dbn.TimestampToTime(data.LastTs).UTC().Format(layout))
}

// defaultTitle describes the charted data, e.g. "XNAS.ITCH ohlcv-1d AAPL".
func defaultTitle(data *loaded) string {
	var parts []string
	if data.Metadata.Dataset != "" {
		parts = append(parts, data.Metadata.Dataset)
	}
	if data.Metadata.Schema != dbn.Schema_Mixed {
		parts = append(parts, data.Metadata.Schema.String())
	}
	var syms []string
	for i := range data.Samples {
		sym := displaySymbol(&data.Samples[i])
		if !slices.Contains(syms, sym) {
			syms = append(syms, sym)
		}
		if len(syms) > 3 {
			syms = append(syms[:3], "…")
			break
		}
	}
	parts = append(parts, strings.Join(syms, ", "))
	return strings.Join(parts, " ")
}
