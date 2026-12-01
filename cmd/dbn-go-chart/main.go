// Copyright (c) 2026 Neomantra Corp

package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	"github.com/spf13/cobra"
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

var cfg config

func main() {
	flags := rootCmd.Flags()
	flags.StringVarP(&cfg.Format, "format", "f", formatGlyph, "Output format: glyph (terminal text chart), raster (terminal image or PNG), echarts (HTML/JS/JSON), flint (flint chart JSON)")
	flags.StringVarP(&cfg.Output, "output", "o", "", "Output file; '-' is stdout. raster writes a PNG; echarts writes HTML, or JS/JSON by .js/.json suffix")
	flags.BoolVarP(&cfg.Print, "print", "p", false, "Print the chart once instead of opening the interactive viewer")
	flags.IntVarP(&cfg.Width, "width", "W", 0, "Chart width: cells for terminal output, pixels for PNG and ECharts (default: terminal size, or 1200)")
	flags.IntVarP(&cfg.Height, "height", "H", 0, "Chart height: cells for terminal output, pixels for PNG and ECharts (default: terminal size, or 700)")
	flags.BoolVarP(&cfg.ForceZstd, "zstd", "z", false, "Input is zstd (useful for handling zstd on stdin)")
	flags.BoolVarP(&cfg.Verbose, "verbose", "v", false, "Verbose output")

	flags.StringSliceVarP(&cfg.Symbols, "symbol", "s", nil, "Only chart these symbols (or instrument IDs); repeatable or comma-separated")
	flags.UintSliceVarP(&cfg.InstrumentIDs, "instrument-id", "i", nil, "Only chart these instrument IDs; repeatable or comma-separated")
	flags.StringVar(&cfg.Start, "start", "", "Only chart records at or after this time (RFC 3339, YYYY-MM-DD, or epoch nanoseconds; UTC if no zone)")
	flags.StringVar(&cfg.End, "end", "", "Only chart records before this time (RFC 3339, YYYY-MM-DD, or epoch nanoseconds; UTC if no zone)")
	flags.IntVarP(&cfg.Limit, "limit", "n", 0, "Stop after this many matching records (0 is no limit)")
	flags.BoolVar(&cfg.TradesOnly, "trades", false, "Only chart trade events (Action 'T') of MBO and MBP records")

	flags.StringVarP(&cfg.Chart, "chart", "c", chartAuto, "Chart type: auto, candle, or line")
	flags.StringSliceVarP(&cfg.Fields, "field", "F", nil, "Fields to plot as lines: "+strings.Join(fieldNames[:], ", ")+" (default depends on the schema)")
	flags.StringVarP(&cfg.Title, "title", "t", "", "Chart title (default describes the data)")
	flags.BoolVarP(&cfg.Volume, "volume", "V", false, "Add a volume panel under candlesticks, with volume in the tooltip (echarts output)")
	flags.IntVar(&cfg.MaxPoints, "max-points", 0, "Downsample lines (or merge candles) beyond this many points per series (default 2000; 20000 for echarts; -1 is no limit)")

	rootCmd.SetVersionTemplate(version.String(rootCmd.Name()) + "\n")
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:   "dbn-go-chart [flags] file",
	Short: "dbn-go-chart charts a Databento DBN file",
	Long: `dbn-go-chart charts a Databento DBN file, or a subset of it.

OHLCV records are drawn as candlesticks; other records as lines of
their prices (bid/ask for book records, trade price for trades).
Use --field to choose what to plot, and --symbol, --start, --end,
and --limit to choose which records.

Output formats:
  glyph    a text chart in the terminal (interactive; --print for once)
  raster   an image chart in the terminal (Kitty graphics, or half-block
           glyphs), or a PNG file with --output
  echarts  an Apache ECharts page (HTML), script (.js), or option (.json)
  flint    the flint chart document, for flint-tui and other flint tools

In the interactive viewer, 'r' toggles text/raster, 'g' toggles Kitty
graphics/glyphs, and 'q' quits.`,
	Example: `  dbn-go-chart ohlcv-1d.dbn.zst
  dbn-go-chart -s AAPL --start 2024-01-02 --end 2024-01-03 trades.dbn
  dbn-go-chart -F mid,spread -n 5000 --print mbp-1.dbn
  dbn-go-chart -f raster -o chart.png ohlcv-1m.dbn
  dbn-go-chart -f echarts -o chart.html -s ESM4 --volume ohlcv-1h.dbn`,
	Version:      version.Get(),
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return run(cfg, args[0])
	},
}

///////////////////////////////////////////////////////////////////////////////

func run(cfg config, sourceFile string) error {
	switch cfg.Format {
	case formatGlyph, formatRaster, formatECharts, formatFlint:
	default:
		return fmt.Errorf("unknown format %q: use glyph, raster, echarts, or flint", cfg.Format)
	}

	filt := filter{Symbols: cfg.Symbols, Limit: cfg.Limit, TradesOnly: cfg.TradesOnly}
	for _, iid := range cfg.InstrumentIDs {
		filt.InstrumentIDs = append(filt.InstrumentIDs, uint32(iid))
	}
	var err error
	if filt.Start, err = parseTime(cfg.Start); err != nil {
		return fmt.Errorf("--start: %w", err)
	}
	if filt.End, err = parseTime(cfg.End); err != nil {
		return fmt.Errorf("--end: %w", err)
	}
	fields, err := parseFields(cfg.Fields)
	if err != nil {
		return err
	}

	reader, closer, err := dbn.MakeCompressedReader(sourceFile, cfg.ForceZstd)
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", sourceFile, err)
	}
	defer closer.Close()

	data, err := loadSamples(reader, filt)
	if err != nil {
		return fmt.Errorf("%s: %w", sourceFile, err)
	}
	if cfg.Verbose {
		fmt.Fprintf(os.Stderr, "dbn-go-chart: %s: %d of %d records matched\n", sourceFile, len(data.Samples), data.Scanned)
	}
	if data.Limited {
		notef("stopped at --limit %d records", cfg.Limit)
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
	if len(data.Samples) == 0 {
		return nothingToChartError(sourceFile, data, cfg)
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
		return err
	}
	for _, note := range notes {
		notef("%s", note)
	}
	if cfg.Volume {
		switch {
		case doc.Volumes == nil:
			notef("--volume applies only to candlestick charts")
		case cfg.Format != formatECharts:
			notef("--volume is drawn only in echarts output for now")
		}
	}
	return output(cfg, doc, sourceFile)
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

	symbols := strings.Join(data.Symbols, ", ")
	if more := data.Instruments - len(data.Symbols); more > 0 {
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

// notef reports a note about the chart on stderr.
func notef(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "dbn-go-chart: "+format+"\n", args...)
}
