// Copyright (c) 2026 Neomantra Corp

//go:build !js

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	"github.com/spf13/cobra"
)

///////////////////////////////////////////////////////////////////////////////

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
  raster   an image chart in the terminal (Kitty, Sixel, or iTerm2
           graphics, or half-block glyphs), or a PNG file with --output
  echarts  an Apache ECharts page (HTML), script (.js), or option (.json)
  flint    the flint chart document, for flint-tui and other flint tools

In the interactive viewer, 'r' toggles text/raster, 'g' toggles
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

	reader, closer, err := dbn.MakeCompressedReader(sourceFile, cfg.ForceZstd)
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", sourceFile, err)
	}
	defer closer.Close()

	p, err := prepare(reader, sourceFile, cfg)
	if p != nil && cfg.Verbose {
		fmt.Fprintf(os.Stderr, "dbn-go-chart: %s: %d of %d records matched\n", sourceFile, len(p.Data.Samples), p.Data.Scanned)
	}
	if err != nil {
		return err
	}
	for _, note := range p.Notes {
		notef("%s", note)
	}
	return output(cfg, p.Doc, sourceFile)
}

// notef reports a note about the chart on stderr.
func notef(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "dbn-go-chart: "+format+"\n", args...)
}
