// Copyright (c) 2026 Neomantra Corp

//go:build !js

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NimbleMarkets/flint-ntcharts/compile"
	"github.com/NimbleMarkets/flint-ntcharts/envelope"
	"github.com/NimbleMarkets/flint-ntcharts/raster"
	"github.com/NimbleMarkets/flint-ntcharts/tui"
	"github.com/charmbracelet/x/term"
)

const (
	defaultCellWidth  = 100
	defaultCellHeight = 30
)

///////////////////////////////////////////////////////////////////////////////

// output renders the flint document in the configured format.
func output(cfg config, doc *flintInput, source string) error {
	raw, err := doc.marshal()
	if err != nil {
		return fmt.Errorf("failed to encode chart: %w", err)
	}
	if cfg.Format == formatFlint {
		return writeOutput(cfg.Output, append(raw, '\n'))
	}

	ctx := context.Background()
	runner, err := compile.New(ctx)
	if err != nil {
		return fmt.Errorf("failed to start chart compiler: %w", err)
	}
	defer runner.Close(ctx)

	toStdout := cfg.Output == "" || cfg.Output == "-"
	terminal := term.IsTerminal(os.Stdout.Fd())
	interactive := toStdout && !cfg.Print && terminal

	switch cfg.Format {
	case formatECharts:
		return writeECharts(ctx, runner, doc, cfg)
	case formatRaster:
		switch {
		case !toStdout, cfg.Output == "-" && !terminal:
			// A PNG is asked for by naming where it goes. "-" names stdout,
			// which takes one when it is a file or a pipe.
			return writePNG(ctx, runner, doc, cfg)
		case cfg.Print:
			return errors.New("--print cannot print a raster chart: write a PNG with --output FILE.png, or leave --print out to view the chart")
		case !interactive:
			return errors.New("raster output needs a terminal, or --output FILE.png ('-' for stdout)")
		}
		return runViewer(runner, raw, source)
	default:
		if interactive {
			return runViewer(runner, raw, source)
		}
		w, h := cellSize(cfg)
		view, warnings, err := tui.Render(runner, raw, w, h)
		if err != nil {
			return fmt.Errorf("failed to render chart: %w", err)
		}
		reportWarnings(warnings)
		return writeOutput(cfg.Output, []byte(view+"\n"))
	}
}

// runViewer shows raw in flint's interactive chart window until the user quits.
func runViewer(runner *compile.Runner, raw []byte, source string) error {
	p := tea.NewProgram(tui.New(viewerCompiler{runner}))
	go p.Send(tui.InputMsg{Raw: raw, Source: filepath.Base(source)})
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("chart viewer: %w", err)
	}
	return nil
}

// viewerCompiler is the compiler of flint's chart window. The window draws the
// ECharts option as the compiler gives it, so this one puts its layout right,
// as echartsOption does for the other outputs.
type viewerCompiler struct{ *compile.Runner }

// CompileResult compiles input as the options say. The ECharts option of a
// raster chart is laid out for the size that the window asked for. A text
// chart, whose size is in cells, is as flint makes it.
func (c viewerCompiler) CompileResult(ctx context.Context, input []byte, opts ...envelope.Option) (envelope.Result, error) {
	sized, err := envelope.Apply(input, opts)
	if err != nil {
		return envelope.Result{}, err
	}
	var doc struct {
		Renderer string `json:"renderer"`
		Chart    struct {
			BaseSize *flintSize `json:"baseSize"`
		} `json:"chart_spec"`
	}
	if err := json.Unmarshal(sized, &doc); err != nil {
		return envelope.Result{}, fmt.Errorf("invalid chart document: %w", err)
	}
	size := doc.Chart.BaseSize
	if doc.Renderer != "raster" || size == nil {
		return c.Runner.CompileResult(ctx, sized)
	}
	res, err := c.Runner.CompileResult(ctx, sized, envelope.WithCanvasSize(size.Width, size.Height))
	if err == nil && res.ECharts != nil {
		res.ECharts = layOutOption(res.ECharts, size.Width)
	}
	return res, err
}

// cellSize returns the terminal chart size: the flags, else the terminal's, else a default.
func cellSize(cfg config) (int, int) {
	w, h := cfg.Width, cfg.Height
	if tw, th, err := term.GetSize(os.Stdout.Fd()); err == nil {
		if w == 0 {
			w = tw
		}
		if h == 0 {
			h = th - 1 // leave room for the prompt
		}
	}
	if w <= 0 {
		w = defaultCellWidth
	}
	if h <= 0 {
		h = defaultCellHeight
	}
	return w, h
}

func writePNG(ctx context.Context, runner *compile.Runner, doc *flintInput, cfg config) error {
	w, h := pixelSize(cfg)
	option, warnings, err := echartsOption(ctx, embeddedCompiler(runner), doc, false, w, h)
	if err != nil {
		return err
	}
	reportChartWarnings(warnings)
	img, err := raster.Render(option, w, h)
	if err != nil {
		return fmt.Errorf("failed to draw chart: %w", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fmt.Errorf("failed to encode PNG: %w", err)
	}
	return writeOutput(cfg.Output, buf.Bytes())
}

func writeECharts(ctx context.Context, runner *compile.Runner, doc *flintInput, cfg config) error {
	w, h := pixelSize(cfg)
	option, warnings, err := echartsOption(ctx, embeddedCompiler(runner), doc, cfg.Volume, w, h)
	if err != nil {
		return err
	}
	reportChartWarnings(warnings)
	var indented bytes.Buffer
	if err := json.Indent(&indented, option, "", "  "); err != nil {
		return fmt.Errorf("invalid ECharts option: %w", err)
	}
	var out []byte
	switch strings.ToLower(filepath.Ext(cfg.Output)) {
	case ".json":
		out = append(indented.Bytes(), '\n')
	case ".js", ".mjs":
		out = fmt.Appendf(nil, "// ECharts option generated by dbn-go-chart\nconst option = %s;\n", indented.Bytes())
	default:
		out = echartsPage(doc.Chart.Title, indented.Bytes())
	}
	return writeOutput(cfg.Output, out)
}

// writeOutput writes data to path, or to stdout if path is empty or "-".
func writeOutput(path string, data []byte) error {
	if path != "" && path != "-" {
		f, err := os.Create(path)
		if err != nil {
			return fmt.Errorf("failed to create output: %w", err)
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return fmt.Errorf("failed to write output: %w", err)
		}
		// A file system may only say at the close that the data did not fit.
		if err := f.Close(); err != nil {
			return fmt.Errorf("failed to write output: %w", err)
		}
		return nil
	}
	if _, err := os.Stdout.Write(data); err != nil {
		return fmt.Errorf("failed to write output: %w", err)
	}
	return nil
}

// embeddedCompiler is the flint compiler embedded in flint-ntcharts.
func embeddedCompiler(runner *compile.Runner) compileFunc {
	return func(ctx context.Context, input []byte) ([]byte, error) {
		return runner.CompileRaw(ctx, input)
	}
}

func reportChartWarnings(warnings []chartWarning) {
	for _, w := range warnings {
		notef("chart %s: %s", w.Severity, w.Message)
	}
}

func reportWarnings(warnings []envelope.Warning) {
	for _, w := range warnings {
		notef("chart %s: %s", w.Severity, w.Message)
	}
}
