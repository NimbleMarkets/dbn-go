// Copyright (c) 2026 Neomantra Corp

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPxWidth  = 1200
	defaultPxHeight = 700

	// echartsURL is the Apache ECharts build that HTML output loads.
	echartsURL = "https://cdn.jsdelivr.net/npm/echarts@5.6.0/dist/echarts.min.js"
)

///////////////////////////////////////////////////////////////////////////////

// compileFunc runs the flint compiler on a document and returns the envelope
// it writes. The command runs the compiler embedded in flint-ntcharts; the web
// page runs the same compiler as the page's JavaScript.
type compileFunc func(ctx context.Context, input []byte) ([]byte, error)

// chartWarning is a warning the compiler gives about a chart.
type chartWarning struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// echartsOption compiles doc into an ECharts option for a w×h pixel chart,
// with a volume panel under its candlesticks if volume is set and it has
// them. It also returns the compiler's warnings.
func echartsOption(ctx context.Context, compile compileFunc, doc *flintInput, volume bool, w, h int) ([]byte, []chartWarning, error) {
	sized := *doc
	sized.Renderer = "raster" // the renderer whose output is an ECharts option
	// flint lays a long series out on a canvas wider than the base size
	// unless the canvas is held to it, and what is drawn is w×h.
	sized.Chart.BaseSize = &flintSize{Width: w, Height: h}
	sized.Chart.CanvasSize = &flintSize{Width: w, Height: h}
	raw, err := sized.marshal()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to encode chart: %w", err)
	}
	out, err := compile(ctx, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to compile chart: %w", err)
	}
	// The envelope holds the option, or the reason there is none.
	var env struct {
		ECharts  json.RawMessage `json:"echarts"`
		Warnings []chartWarning  `json:"warnings"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, nil, fmt.Errorf("failed to compile chart: bad envelope: %w", err)
	}
	if env.Error != nil {
		return nil, nil, fmt.Errorf("failed to compile chart: %s", env.Error.Message)
	}
	if len(env.ECharts) == 0 || string(env.ECharts) == "null" {
		return nil, nil, errors.New("the chart compiler returned no ECharts option")
	}
	option := layOutOption(env.ECharts, w)
	if volume && doc.Volumes != nil {
		if option, err = addVolumePanel(option, doc.Volumes, h); err != nil {
			return nil, nil, err
		}
	}
	return option, env.Warnings, nil
}

// layOutOption puts right the layout of an option that flint compiled for a
// chart w pixels wide.
func layOutOption(option []byte, w int) []byte {
	return tidyOption(compactTimeCategories(option), w)
}

// tidyOption puts right what flint's layout gets wrong for a chart drawn w
// pixels wide. option is returned unchanged if it cannot be read.
//
// Time axes are labelled in UTC, as category axes already are, and not in the
// time zone of whoever is looking.
//
// The legend is put in the room kept for it. flint keeps the grid's right
// margin for the legend, but places it for a chart wider than the size it was
// asked for when there are many points, and narrower when there are few.
//
// Labels of value axes are a readable size. flint shrinks every axis label
// when a chart has many candles, and only the time labels needed it.
//
// The name of a value axis clears its labels. flint leaves the same gap
// whatever the labels, so a name ran through prices of four digits or more.
//
// Labels of a time axis lie flat, with room under the axis for one row of them
// and the axis name. flint has stood them on end, and keeps more room than that
// even when it lays them flat. ECharts drops the labels that would overlap.
func tidyOption(option []byte, w int) []byte {
	var opt map[string]any
	if json.Unmarshal(option, &opt) != nil {
		return option
	}
	opt["useUTC"] = true

	grid, _ := opt["grid"].(map[string]any)
	legend, _ := opt["legend"].(map[string]any)
	if right, ok := grid["right"].(float64); ok && legend != nil {
		if was, ok := legend["left"].(float64); ok {
			left := float64(w) - right + 12 // just past where the plot ends
			legend["left"] = left
			// The legend's title is a text element placed with it.
			graphics, _ := opt["graphic"].([]any)
			for _, g := range graphics {
				if graphic, ok := g.(map[string]any); ok && graphic["left"] == was {
					graphic["left"] = left
				}
			}
		}
	}

	for _, name := range []string{"xAxis", "yAxis"} {
		axes, ok := opt[name].([]any)
		if !ok {
			axes = []any{opt[name]}
		}
		for _, a := range axes {
			axis, _ := a.(map[string]any)
			label, _ := axis["axisLabel"].(map[string]any)
			if size, ok := label["fontSize"].(float64); ok && axis["type"] == "value" && size < 11 {
				label["fontSize"] = 12
			}
			if name == "yAxis" && axis["type"] == "value" {
				// The longest labels are the ends of the axis, where flint gives them.
				lo, ok1 := axis["min"].(float64)
				hi, ok2 := axis["max"].(float64)
				gap, _ := axis["nameGap"].(float64)
				if need := max(labelWidth(lo), labelWidth(hi)) + 12; ok1 && ok2 && need > gap {
					axis["nameGap"] = need
					if left, ok := grid["left"].(float64); ok && left < need+24 {
						grid["left"] = need + 24 // the name's own height, and a margin
					}
				}
			}
			if name == "xAxis" && axis["type"] == "time" && label != nil {
				label["rotate"] = 0
				axis["nameGap"] = 28
				// Room for one row of labels and the axis name, as under a
				// category axis.
				if bottom, ok := grid["bottom"].(float64); ok && bottom > 50 {
					grid["bottom"] = 50
				}
			}
		}
	}

	out, err := json.Marshal(opt)
	if err != nil {
		return option
	}
	return out
}

// labelWidth estimates how many pixels wide ECharts draws v as an axis label
// at 12 pixels: its digits, with a comma between each three.
func labelWidth(v float64) float64 {
	text := strconv.FormatFloat(v, 'f', -1, 64)
	whole := len(strings.TrimLeft(strings.SplitN(text, ".", 2)[0], "-"))
	return math.Ceil(6.7 * float64(len(text)+(whole-1)/3))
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
