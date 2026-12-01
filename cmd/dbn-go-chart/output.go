// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	defaultPxWidth    = 1200
	defaultPxHeight   = 700

	// echartsURL is the Apache ECharts build that HTML output loads.
	echartsURL = "https://cdn.jsdelivr.net/npm/echarts@5.6.0/dist/echarts.min.js"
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
			return writePNG(ctx, runner, raw, cfg)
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
	p := tea.NewProgram(tui.New(runner))
	go p.Send(tui.InputMsg{Raw: raw, Source: filepath.Base(source)})
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("chart viewer: %w", err)
	}
	return nil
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

// pixelSize returns the image chart size: the flags, else a default.
func pixelSize(cfg config) (int, int) {
	w, h := cfg.Width, cfg.Height
	if w <= 0 {
		w = defaultPxWidth
	}
	if h <= 0 {
		h = defaultPxHeight
	}
	return w, h
}

// compileECharts compiles raw into flint's ECharts option for a w×h pixel chart.
func compileECharts(ctx context.Context, runner *compile.Runner, raw []byte, w, h int) ([]byte, error) {
	res, err := runner.CompileResult(ctx, raw, envelope.WithBaseSize(w, h), envelope.WithRenderer("raster"))
	if err != nil {
		return nil, fmt.Errorf("failed to compile chart: %w", err)
	}
	reportWarnings(res.Warnings)
	if res.ECharts == nil {
		return nil, errors.New("the chart compiler returned no ECharts option")
	}
	return compactTimeCategories(res.ECharts), nil
}

// compactTimeCategories shortens the labels of category axes whose values are
// all RFC 3339 times, as flint makes for candlesticks, to the shortest format
// that keeps them distinct. option is returned unchanged if it has none.
func compactTimeCategories(option []byte) []byte {
	var opt map[string]any
	if json.Unmarshal(option, &opt) != nil {
		return option
	}
	axes, ok := opt["xAxis"].([]any)
	if !ok {
		axes = []any{opt["xAxis"]}
	}
	changed := false
	for _, a := range axes {
		axis, ok := a.(map[string]any)
		if !ok || axis["type"] != "category" {
			continue
		}
		data, _ := axis["data"].([]any)
		times := make([]time.Time, 0, len(data))
		for _, d := range data {
			str, _ := d.(string)
			t, err := time.Parse(time.RFC3339Nano, str)
			if err != nil {
				break
			}
			times = append(times, t)
		}
		if len(times) == 0 || len(times) != len(data) {
			continue
		}
		layout := timeLabelLayout(times)
		for i, t := range times {
			data[i] = t.Format(layout)
		}
		// flint turned and shrank the labels to fit the long ones; ECharts skips overlapping labels.
		label, _ := axis["axisLabel"].(map[string]any)
		if label == nil {
			label = map[string]any{}
			axis["axisLabel"] = label
		}
		label["rotate"], label["fontSize"] = 0, 12
		axis["nameGap"] = 28
		changed = true
	}
	if !changed {
		return option
	}
	// flint's bottom margin made room for the long rotated labels; keep room
	// for one row of labels, the axis name, and any dataZoom slider.
	if grid, ok := opt["grid"].(map[string]any); ok {
		bottom := 50.0
		if hasSliderZoom(opt) {
			bottom += 30
		}
		if b, ok := grid["bottom"].(float64); !ok || b > bottom {
			grid["bottom"] = bottom
		}
	}
	out, err := json.Marshal(opt)
	if err != nil {
		return option
	}
	return out
}

func hasSliderZoom(opt map[string]any) bool {
	zooms, _ := opt["dataZoom"].([]any)
	for _, z := range zooms {
		if zm, ok := z.(map[string]any); ok && zm["type"] == "slider" {
			return true
		}
	}
	return false
}

// timeLabelLayout returns the shortest layout that shows what varies among times.
func timeLabelLayout(times []time.Time) string {
	var subSecond, seconds, clock, multiDay bool
	first := times[0]
	for _, t := range times {
		subSecond = subSecond || t.Nanosecond() != 0
		seconds = seconds || t.Second() != 0
		clock = clock || t.Hour() != 0 || t.Minute() != 0
		multiDay = multiDay || t.YearDay() != first.YearDay() || t.Year() != first.Year()
	}
	var layout string
	switch {
	case subSecond:
		layout = "15:04:05.000"
	case seconds:
		layout = "15:04:05"
	case clock:
		layout = "15:04"
	default:
		return "2006-01-02" // daily bars
	}
	if multiDay {
		layout = "01-02 " + layout
	}
	return layout
}

func writePNG(ctx context.Context, runner *compile.Runner, raw []byte, cfg config) error {
	w, h := pixelSize(cfg)
	option, err := compileECharts(ctx, runner, raw, w, h)
	if err != nil {
		return err
	}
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
	raw, err := doc.marshal()
	if err != nil {
		return fmt.Errorf("failed to encode chart: %w", err)
	}
	w, h := pixelSize(cfg)
	option, err := compileECharts(ctx, runner, raw, w, h)
	if err != nil {
		return err
	}
	if cfg.Volume && doc.Volumes != nil {
		if option, err = addVolumePanel(option, doc.Volumes, h); err != nil {
			return err
		}
	}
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

// The volume panel's height, and its gap to the candles, as shares of the chart height.
const (
	volumePanelShare = 0.2
	volumePanelGap   = 0.04
)

// addVolumePanel adds a volume bar panel under the candlesticks of an ECharts
// option compiled for a chart h pixels high, one bar per candle coloured like
// it. The panels share the x axis pointer, so the axis tooltip lists the
// volume with the candle.
func addVolumePanel(option []byte, volumes []float64, h int) ([]byte, error) {
	var opt map[string]any
	if err := json.Unmarshal(option, &opt); err != nil {
		return nil, fmt.Errorf("invalid ECharts option: %w", err)
	}
	xAxis, _ := opt["xAxis"].(map[string]any)
	yAxis, _ := opt["yAxis"].(map[string]any)
	grid, _ := opt["grid"].(map[string]any)
	series, _ := opt["series"].([]any)
	var candles map[string]any
	if len(series) == 1 {
		candles, _ = series[0].(map[string]any)
	}
	if xAxis == nil || yAxis == nil || grid == nil || candles == nil || candles["type"] != "candlestick" {
		return nil, errors.New("--volume: the chart is not a single candlestick series")
	}
	labels, _ := xAxis["data"].([]any)
	data, _ := candles["data"].([]any)
	if len(labels) != len(volumes) || len(data) != len(volumes) {
		return nil, fmt.Errorf("--volume: the chart has %d candles but there are %d volumes", len(data), len(volumes))
	}

	// Colour each bar like its candle: up (close >= open) or down.
	style, _ := candles["itemStyle"].(map[string]any)
	up, down := "#06982d", "#ae1325"
	if c, ok := style["color"].(string); ok {
		up = c
	}
	if c, ok := style["color0"].(string); ok {
		down = c
	}
	bars := make([]any, len(volumes))
	for i, v := range volumes {
		color := up
		if ohlc, ok := data[i].([]any); ok && len(ohlc) == 4 {
			if o, ok1 := ohlc[0].(float64); ok1 {
				if c, ok2 := ohlc[1].(float64); ok2 && c < o {
					color = down
				}
			}
		}
		bars[i] = map[string]any{"value": v, "itemStyle": map[string]any{"color": color, "opacity": 0.6}}
	}

	// The candles keep the top of the plot; the volume panel takes the bottom,
	// above the x axis labels, which move to it. flint's margins are pixels of
	// a chart h high; percentages keep the panels apart when the page resizes.
	bottom, _ := grid["bottom"].(float64)
	bottomShare := bottom / float64(h)
	pct := func(share float64) string { return fmt.Sprintf("%.1f%%", 100*share) }
	candleGrid := map[string]any{"left": grid["left"], "right": grid["right"], "top": grid["top"],
		"bottom": pct(bottomShare + volumePanelShare + volumePanelGap)}
	volumeGrid := map[string]any{"left": grid["left"], "right": grid["right"],
		"bottom": pct(bottomShare), "height": pct(volumePanelShare)}

	volumeX := maps.Clone(xAxis)
	volumeX["gridIndex"] = 1
	xAxis["axisLabel"] = map[string]any{"show": false}
	delete(xAxis, "name")

	volumeY := map[string]any{
		"type": "value", "gridIndex": 1, "name": "Volume", "nameLocation": "middle",
		"nameGap": yAxis["nameGap"], "nameTextStyle": yAxis["nameTextStyle"], "splitNumber": 2,
		"axisLabel": map[string]any{"fontSize": 12},
	}

	opt["grid"] = []any{candleGrid, volumeGrid}
	opt["xAxis"] = []any{xAxis, volumeX}
	opt["yAxis"] = []any{yAxis, volumeY}
	candles["name"] = "Price"
	opt["series"] = []any{candles, map[string]any{
		"name": "Volume", "type": "bar", "xAxisIndex": 1, "yAxisIndex": 1, "data": bars,
	}}
	opt["axisPointer"] = map[string]any{"link": []any{map[string]any{"xAxisIndex": "all"}}}
	zooms, _ := opt["dataZoom"].([]any)
	for _, z := range zooms {
		if zm, ok := z.(map[string]any); ok {
			zm["xAxisIndex"] = []any{0, 1}
		}
	}
	return json.Marshal(opt)
}

// echartsPage returns a standalone HTML page that draws option with ECharts.
func echartsPage(title string, option []byte) []byte {
	if title == "" {
		title = "dbn-go-chart"
	}
	// Keep "</script>" inside a JSON string from closing the script element.
	safe := bytes.ReplaceAll(option, []byte("</"), []byte(`<\/`))
	return fmt.Appendf(nil, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>
  html, body { margin: 0; height: 100%%; background: #fff; }
  #chart { width: 100%%; height: 100%%; }
</style>
<script src="%s"></script>
</head>
<body>
<div id="chart"></div>
<script>
const option = %s;
const chart = echarts.init(document.getElementById("chart"));
chart.setOption(option);
window.addEventListener("resize", () => chart.resize());
</script>
</body>
</html>
`, html.EscapeString(title), echartsURL, safe)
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

func reportWarnings(warnings []envelope.Warning) {
	for _, w := range warnings {
		notef("chart %s: %s", w.Severity, w.Message)
	}
}
