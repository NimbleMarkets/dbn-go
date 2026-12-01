// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NimbleMarkets/flint-ntcharts/compile"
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
