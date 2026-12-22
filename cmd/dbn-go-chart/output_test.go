// Copyright (c) 2026 Neomantra Corp

//go:build !js

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/flint-ntcharts/compile"
	"github.com/NimbleMarkets/flint-ntcharts/envelope"
	"github.com/NimbleMarkets/flint-ntcharts/tui"
)

// runToFile runs the CLI on a test file, writing to a temp file with the given name, and returns its contents.
func runToFile(t *testing.T, c config, input, outName string) []byte {
	t.Helper()
	c.Output = filepath.Join(t.TempDir(), outName)
	if err := run(c, testDataDir+input); err != nil {
		t.Fatalf("run(%s, %s): %v", c.Format, outName, err)
	}
	out, err := os.ReadFile(c.Output)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOutputGlyph(t *testing.T) {
	out := runToFile(t, config{Format: formatGlyph, Width: 60, Height: 15}, "test_data.mbp-1.v3.dbn.zst", "chart.txt")
	if lines := strings.Count(string(out), "\n"); lines < 10 {
		t.Errorf("glyph chart has %d lines:\n%s", lines, out)
	}
}

// Lines whose points all share one time must still be drawn. flint does not
// infer that a column with a single distinct value holds times, so without a
// declared type it reads the times as numbers and drops every point.
func TestRenderLinesAtOneTime(t *testing.T) {
	ctx := context.Background()
	runner, err := compile.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close(ctx)

	const ts = 1609160400006136329
	tests := map[string][]sample{
		"one record":                   {quote(ts, 1, "ES", 10, 11)},
		"two records at one time":      {quote(ts, 1, "ES", 10, 11), quote(ts, 1, "ES", 10.5, 11.5)},
		"two records in a millisecond": {quote(ts, 1, "ES", 10, 11), quote(ts+5, 1, "ES", 10.5, 11.5)},
		"the mbp-1 sample file":        loadTestFile(t, "test_data.mbp-1.v3.dbn.zst", filter{}).Samples,
	}
	for name, samples := range tests {
		doc, _, err := buildChart(samples, chartOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := doc.marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		view, warnings, err := tui.Render(runner, raw, 60, 12)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(warnings) != 0 {
			t.Errorf("%s: chart warnings %v", name, warnings)
		}
		// Lines are drawn in braille; U+2800 is the blank braille cell.
		drawn := strings.ContainsFunc(view, func(r rune) bool { return r > 0x2800 && r <= 0x28FF })
		if !drawn {
			t.Errorf("%s: nothing was drawn:\n%s", name, view)
		}
	}
}

func TestOutputFlint(t *testing.T) {
	out := runToFile(t, config{Format: formatFlint}, "test_data.ohlcv-1s.v3.dbn.zst", "chart.json")
	var doc flintInput
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Chart.ChartType != "Candlestick Chart" || doc.Renderer != "" || doc.Chart.Title != "GLBX.MDP3 ohlcv-1s ESH1" {
		t.Errorf("flint doc: type %q renderer %q title %q", doc.Chart.ChartType, doc.Renderer, doc.Chart.Title)
	}
}

func TestOutputECharts(t *testing.T) {
	c := config{Format: formatECharts, Title: "</title><script>"}
	page := runToFile(t, c, "test_data.trades.v3.dbn.zst", "chart.html")
	for _, want := range []string{echartsURL, "const option = {", "echarts.init(", "&lt;/title&gt;"} {
		if !bytes.Contains(page, []byte(want)) {
			t.Errorf("HTML page lacks %q", want)
		}
	}

	option := runToFile(t, c, "test_data.trades.v3.dbn.zst", "chart.json")
	var parsed map[string]any
	if err := json.Unmarshal(option, &parsed); err != nil {
		t.Fatalf("option is not JSON: %v", err)
	}
	if _, ok := parsed["series"]; !ok {
		t.Errorf("option has no series: %s", option)
	}

	script := runToFile(t, c, "test_data.trades.v3.dbn.zst", "chart.js")
	if !bytes.HasPrefix(script, []byte("// ECharts option")) || !bytes.Contains(script, []byte("const option = {")) {
		t.Errorf("unexpected script:\n%s", script)
	}
}

func TestCompactTimeCategories(t *testing.T) {
	tests := []struct {
		data []string
		want []any
	}{
		{[]string{"2026-09-02T15:49:00.000Z", "2026-09-02T15:50:00.000Z"}, []any{"15:49", "15:50"}},
		{[]string{"2026-09-02T15:49:00.000Z", "2026-09-02T15:49:01.000Z"}, []any{"15:49:00", "15:49:01"}},
		{[]string{"2026-09-02T15:59:00.000Z", "2026-09-03T13:30:00.000Z"}, []any{"09-02 15:59", "09-03 13:30"}},
		{[]string{"2026-09-02T00:00:00.000Z", "2026-09-03T00:00:00.000Z"}, []any{"2026-09-02", "2026-09-03"}},
		{[]string{"2026-09-02T15:49:00.000Z", "AAPL"}, []any{"2026-09-02T15:49:00.000Z", "AAPL"}},
	}
	for _, tt := range tests {
		in, _ := json.Marshal(map[string]any{"xAxis": map[string]any{"type": "category", "data": tt.data}})
		var got struct {
			XAxis struct{ Data []any } `json:"xAxis"`
		}
		if err := json.Unmarshal(compactTimeCategories(in), &got); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(got.XAxis.Data) != fmt.Sprint(tt.want) {
			t.Errorf("compactTimeCategories(%v) = %v, want %v", tt.data, got.XAxis.Data, tt.want)
		}
	}
}

func TestAddVolumePanel(t *testing.T) {
	option := []byte(`{
		"grid": {"left": 86, "right": 38, "top": 36, "bottom": 80},
		"xAxis": {"type": "category", "data": ["13:30", "13:31"], "name": "time"},
		"yAxis": {"type": "value", "name": "Price"},
		"dataZoom": [{"type": "slider"}],
		"series": [{"type": "candlestick", "data": [[1, 2, 0, 3], [2, 1, 0, 3]],
			"itemStyle": {"color": "#up", "color0": "#down"}}]}`)
	out, err := addVolumePanel(option, []float64{100, 200}, 800)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Grid     []map[string]any  `json:"grid"`
		XAxis    []map[string]any  `json:"xAxis"`
		YAxis    []map[string]any  `json:"yAxis"`
		DataZoom []map[string]any  `json:"dataZoom"`
		Series   []json.RawMessage `json:"series"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Grid) != 2 || len(got.XAxis) != 2 || len(got.YAxis) != 2 || len(got.Series) != 2 {
		t.Fatalf("want two panels, got %s", out)
	}
	var vol struct {
		Type       string
		XAxisIndex int
		Data       []struct {
			Value     float64
			ItemStyle struct{ Color string }
		}
	}
	if err := json.Unmarshal(got.Series[1], &vol); err != nil {
		t.Fatal(err)
	}
	if got.Grid[1]["bottom"] != "10.0%" || got.Grid[0]["bottom"] != "34.0%" {
		t.Errorf("grids = %v", got.Grid)
	}
	if got.XAxis[1]["gridIndex"] != 1.0 || got.XAxis[1]["name"] != "time" || got.XAxis[0]["name"] != nil {
		t.Errorf("x axes = %v", got.XAxis)
	}
	if vol.Type != "bar" || vol.XAxisIndex != 1 || len(vol.Data) != 2 ||
		vol.Data[0].Value != 100 || vol.Data[0].ItemStyle.Color != "#up" || vol.Data[1].ItemStyle.Color != "#down" {
		t.Errorf("volume series = %+v", vol)
	}
	if fmt.Sprint(got.DataZoom[0]["xAxisIndex"]) != "[0 1]" {
		t.Errorf("dataZoom = %v", got.DataZoom)
	}

	if _, err := addVolumePanel(option, []float64{100}, 800); err == nil {
		t.Error("mismatched volumes: want error")
	}
	if _, err := addVolumePanel([]byte(`{"grid":{},"xAxis":{},"yAxis":{},"series":[{"type":"line"}]}`), nil, 800); err == nil {
		t.Error("line chart: want error")
	}
}

func TestOutputEChartsVolume(t *testing.T) {
	page := runToFile(t, config{Format: formatECharts, Volume: true}, "test_data.ohlcv-1s.v3.dbn.zst", "chart.json")
	if !bytes.Contains(page, []byte(`"name":"Volume"`)) && !bytes.Contains(page, []byte(`"name": "Volume"`)) {
		t.Errorf("no volume series in:\n%s", page)
	}
}

func TestOutputPNG(t *testing.T) {
	out := runToFile(t, config{Format: formatRaster, Width: 400, Height: 300}, "test_data.ohlcv-1s.v3.dbn.zst", "chart.png")
	if !bytes.HasPrefix(out, []byte("\x89PNG")) {
		t.Errorf("output is not a PNG")
	}
}

func TestOutputErrors(t *testing.T) {
	if err := run(config{Format: "svg"}, testDataDir+"test_data.trades.v3.dbn.zst"); err == nil {
		t.Error("unknown format: want error")
	}
	if err := run(config{Format: formatFlint, Symbols: []string{"NOPE"}}, testDataDir+"test_data.trades.v3.dbn.zst"); err == nil {
		t.Error("no matches: want error")
	}
	if err := run(config{Format: formatFlint, Start: "soon"}, testDataDir+"test_data.trades.v3.dbn.zst"); err == nil {
		t.Error("bad --start: want error")
	}
}

// sampleOption compiles a built-in sample into an ECharts option for a
// 1200×700 chart, as the echarts output and the web page do.
func sampleOption(t *testing.T, id string, volume bool) map[string]any {
	t.Helper()
	ctx := context.Background()
	runner, err := compile.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close(ctx)
	for _, sf := range sampleFiles {
		if sf.ID != id {
			continue
		}
		raw, err := sf.build()
		if err != nil {
			t.Fatal(err)
		}
		p, err := prepare(bytes.NewReader(raw), sf.Name, config{Format: formatECharts, Volume: volume})
		if err != nil {
			t.Fatal(err)
		}
		option, warnings, err := echartsOption(ctx, embeddedCompiler(runner), p.Doc, volume, 1200, 700)
		if err != nil {
			t.Fatal(err)
		}
		if len(warnings) != 0 {
			t.Errorf("%s: chart warnings %v", id, warnings)
		}
		var opt map[string]any
		if err := json.Unmarshal(option, &opt); err != nil {
			t.Fatal(err)
		}
		return opt
	}
	t.Fatalf("no sample %q", id)
	return nil
}

// fileOption compiles a test file into an ECharts option for a 1200×700 chart.
func fileOption(t *testing.T, name string) map[string]any {
	t.Helper()
	ctx := context.Background()
	runner, err := compile.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close(ctx)
	raw, err := os.ReadFile(testDataDir + name)
	if err != nil {
		t.Fatal(err)
	}
	reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(raw))
	defer reader.Close()
	p, err := prepare(reader, name, config{Format: formatECharts})
	if err != nil {
		t.Fatal(err)
	}
	option, _, err := echartsOption(ctx, embeddedCompiler(runner), p.Doc, false, 1200, 700)
	if err != nil {
		t.Fatal(err)
	}
	var opt map[string]any
	if err := json.Unmarshal(option, &opt); err != nil {
		t.Fatal(err)
	}
	return opt
}

// The legend sits in the room kept for it at the right of the chart, whether
// flint laid the chart out wider than it was asked to (many points) or
// narrower (few).
func TestEChartsLegendIsBesideThePlot(t *testing.T) {
	for name, opt := range map[string]map[string]any{
		"3000 quotes":   sampleOption(t, "quotes", false),
		"4 bbo records": fileOption(t, "test_data.bbo-1m.v3.dbn.zst"),
	} {
		legend, _ := opt["legend"].(map[string]any)
		grid, _ := opt["grid"].(map[string]any)
		margin, ok := grid["right"].(float64)
		if !ok || legend == nil {
			t.Fatalf("%s: legend %v, grid %v", name, legend, grid)
		}
		// A later flint places the legend from the right edge, which is in
		// the margin wherever it lays the chart out. Nothing is moved then.
		if right, ok := legend["right"].(float64); ok {
			if right > margin {
				t.Errorf("%s: the legend is %v from the right edge, past a margin of %v", name, right, margin)
			}
			continue
		}
		left, ok := legend["left"].(float64)
		if !ok {
			t.Fatalf("%s: legend %v", name, legend)
		}
		if plotEnd := 1200 - margin; left < plotEnd || left > plotEnd+20 {
			t.Errorf("%s: the legend is at x=%v, and the plot ends at x=%v of 1200", name, left, plotEnd)
		}
		// Its title is placed with it.
		for _, g := range opt["graphic"].([]any) {
			if l, _ := g.(map[string]any)["left"].(float64); l != left {
				t.Errorf("%s: the legend's title is at x=%v, and the legend at x=%v", name, l, left)
			}
		}
	}
}

// The name of the value axis clears the axis labels, however long the prices
// are. flint leaves the same gap whatever the labels.
func TestEChartsValueAxisNameClearsItsLabels(t *testing.T) {
	opt := fileOption(t, "test_data.bbo-1m.v3.dbn.zst") // prices near 3,705.1375
	yAxis, _ := opt["yAxis"].(map[string]any)
	grid, _ := opt["grid"].(map[string]any)
	gap, _ := yAxis["nameGap"].(float64)
	left, _ := grid["left"].(float64)
	if gap < 70 {
		t.Errorf("the axis name is %v pixels from the axis, under labels like 3,705.1375", gap)
	}
	if left < gap+20 {
		t.Errorf("the plot starts at x=%v, which leaves no room for a name %v pixels from the axis", left, gap)
	}
}

// A chart of many points is still laid out for the size asked for. flint
// otherwise lays a long series out on a wider canvas, which puts the legend
// past the right edge of the chart that is drawn and shrinks the axis labels.
func TestEChartsOptionIsLaidOutForItsSize(t *testing.T) {
	opt := sampleOption(t, "quotes", false)
	legend, _ := opt["legend"].(map[string]any)
	if legend == nil {
		t.Fatal("a chart of two lines has no legend")
	}
	if left, ok := legend["left"].(float64); ok && left > 1200-40 {
		t.Errorf("the legend is at x=%v of a chart 1200 wide", left)
	}

	// Labels of a time axis lie flat, and no room is kept under it for labels
	// standing on end: ECharts drops the ones that would overlap.
	xAxis, _ := opt["xAxis"].(map[string]any)
	label, _ := xAxis["axisLabel"].(map[string]any)
	if xAxis["type"] != "time" || label["rotate"] != float64(0) {
		t.Errorf("the time axis is %v with labels turned %v", xAxis["type"], label["rotate"])
	}
	grid, _ := opt["grid"].(map[string]any)
	if bottom, _ := grid["bottom"].(float64); bottom > 60 {
		t.Errorf("%v pixels are kept under a time axis", bottom)
	}

	for _, id := range []string{"quotes", "bars"} {
		opt := sampleOption(t, id, id == "bars")
		for _, name := range []string{"xAxis", "yAxis"} {
			axes, ok := opt[name].([]any)
			if !ok {
				axes = []any{opt[name]}
			}
			for _, a := range axes {
				axis := a.(map[string]any)
				label, _ := axis["axisLabel"].(map[string]any)
				if label["show"] == false {
					continue
				}
				if size, ok := label["fontSize"].(float64); ok && size < 10 {
					t.Errorf("%s: %s labels are %v pixels high", id, name, size)
				}
			}
		}
	}
}

// Times are shown in UTC on every axis. A category axis has its labels
// written in UTC already; a time axis is ECharts' to label, which it does in
// the viewer's own time zone unless told otherwise.
func TestEChartsOptionShowsTimesInUTC(t *testing.T) {
	for _, id := range []string{"quotes", "bars"} {
		if opt := sampleOption(t, id, false); opt["useUTC"] != true {
			t.Errorf("%s: useUTC is %v", id, opt["useUTC"])
		}
	}
}

// samplePNG writes a built-in sample as a 1200×700 PNG, as -f raster -o does,
// and returns the image.
func samplePNG(t *testing.T, id string) image.Image {
	t.Helper()
	dir := t.TempDir()
	for _, sf := range sampleFiles {
		if sf.ID != id {
			continue
		}
		raw, err := sf.build()
		if err != nil {
			t.Fatal(err)
		}
		source := filepath.Join(dir, sf.Name)
		if err := os.WriteFile(source, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, "chart.png")
		if err := run(config{Format: formatRaster, Output: output, Width: 1200, Height: 700}, source); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(output)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		img, err := png.Decode(file)
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	t.Fatalf("no sample %q", id)
	return nil
}

// A PNG of a line chart draws the prices. Ten minutes of quotes wander over
// most of the plot's height; drawn wrong, they are a flat line, because what
// is plotted is the time.
func TestPNGLineChartDrawsThePrices(t *testing.T) {
	img := samplePNG(t, "quotes")
	bounds := img.Bounds()
	top, bottom := bounds.Max.Y, bounds.Min.Y
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if hi, lo := max(r, g, b)>>8, min(r, g, b)>>8; hi-lo > 60 { // a series colour, not a gray axis or label
				top, bottom = min(top, y), max(bottom, y)
			}
		}
	}
	if drawn := bottom - top; drawn < bounds.Dy()/2 {
		t.Errorf("the lines cover %d of the image's %d rows", max(drawn, 0), bounds.Dy())
	}
}

// A PNG of candlesticks draws candles that rose and candles that fell, in
// their two colours. Drawn flat at their opens, none falls.
func TestPNGCandlesticksRiseAndFall(t *testing.T) {
	img := samplePNG(t, "bars")
	bounds := img.Bounds()
	var red, green int
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			switch {
			case r>>8 > g>>8+60 && r>>8 > b>>8+60:
				red++
			case g>>8 > r>>8+40 && g>>8 > b>>8+40:
				green++
			}
		}
	}
	if red < 500 || green < 500 {
		t.Errorf("the candles drew %d red and %d green pixels", red, green)
	}
}

// The interactive viewer draws a chart as --output FILE.png does at the same
// size: laid out the same, with the same labels. A text chart it draws as flint
// makes it. Candlesticks are the chart that flint labels worst.
func TestViewerDrawsWhatThePNGDoes(t *testing.T) {
	const cols, rows, cellW, cellH = 100, 26, 10, 20
	ctx := context.Background()
	runner, err := compile.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close(ctx)

	data, err := sampleBars()
	if err != nil {
		t.Fatal(err)
	}
	p, err := prepare(bytes.NewReader(data), "sample", config{Format: formatRaster})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := p.Doc.marshal()
	if err != nil {
		t.Fatal(err)
	}

	frame, err := tui.RenderFrame(viewerCompiler{runner}, raw, cols, rows, tui.FrameOptions{CellW: cellW, CellH: cellH})
	if err != nil {
		t.Fatal(err)
	}
	if frame.Image == nil {
		t.Fatalf("the viewer drew no image: %v", frame.Warnings)
	}
	out := filepath.Join(t.TempDir(), "chart.png")
	if err := writePNG(ctx, runner, p.Doc, config{Output: out, Width: cols * cellW, Height: rows * cellH}); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := png.Decode(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if differ := differingPixels(frame.Image, want); differ != 0 {
		t.Errorf("%d pixels of the viewer's chart differ from the PNG's", differ)
	}

	text := []envelope.Option{envelope.WithRenderer("text"), envelope.WithBaseSize(cols, rows)}
	wantText, err := runner.CompileResult(ctx, raw, text...)
	if err != nil {
		t.Fatal(err)
	}
	gotText, err := viewerCompiler{runner}.CompileResult(ctx, raw, text...)
	if err != nil {
		t.Fatal(err)
	}
	if gotText.Spec == nil || !reflect.DeepEqual(gotText, wantText) {
		t.Error("the viewer's compiler changed a text chart")
	}
}

// differingPixels counts the pixels of want that got does not match.
func differingPixels(got, want image.Image) int {
	differ := 0
	bounds := want.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r1, g1, b1, a1 := got.At(x, y).RGBA()
			r2, g2, b2, a2 := want.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				differ++
			}
		}
	}
	return differ
}
