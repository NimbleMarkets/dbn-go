// Copyright (c) 2026 Neomantra Corp

package main

// The chart page's WebAssembly. It is the command's own reading and chart
// building, driven by the page's JavaScript through a dbnGoChart object. The
// flint compiler runs as the page's JavaScript (ntshim's flintchart shim), and
// what comes back to the page is the ECharts option the command would write.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"syscall/js"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	"nimbleterminal.dev/ntshim/flintchart"
)

///////////////////////////////////////////////////////////////////////////////

// webOptions is what the page asks of a chart: the command's flags, by name.
type webOptions struct {
	Symbols   string `json:"symbols"` // separated by commas or spaces
	Start     string `json:"start"`
	End       string `json:"end"`
	Limit     int    `json:"limit"`
	Trades    bool   `json:"trades"`
	Chart     string `json:"chart"`
	Fields    string `json:"fields"`
	Title     string `json:"title"`
	MaxPoints int    `json:"maxPoints"`
	Volume    bool   `json:"volume"`
	Width     int    `json:"width"`  // of the chart on the page, in pixels
	Height    int    `json:"height"` // of the chart on the page, in pixels
}

// webInfo describes the open file and what was charted from it.
type webInfo struct {
	Name        string      `json:"name"`
	Title       string      `json:"title"`
	Dataset     string      `json:"dataset"`
	Schema      string      `json:"schema"`
	Version     int         `json:"version"`     // DBN version of the file
	Records     int         `json:"records"`     // records read, of any kind
	Chartable   int         `json:"chartable"`   // of those, records of a kind that is charted
	Charted     int         `json:"charted"`     // of those, records the filters kept
	Candles     bool        `json:"candles"`     // the chart is candlesticks
	Symbols     []webSymbol `json:"symbols"`     // the file's symbols, by name; the first maxWebSymbols
	SymbolCount int         `json:"symbolCount"` // how many symbols the file has, listed or not
	Start       string      `json:"start"`       // earliest chartable record
	End         string      `json:"end"`         // latest chartable record
}

// webSymbol is a symbol in the open file and how many chartable records it
// has, before any filter.
type webSymbol struct {
	Symbol  string `json:"symbol"`
	Records int    `json:"records"`
}

// maxWebSymbols is how many symbols the page is given to list.
const maxWebSymbols = 5000

// webResult is what the page gets back: a chart, or, for a file that was read
// and had nothing to chart, the reason. Either way the file is described.
type webResult struct {
	Option json.RawMessage `json:"option,omitempty"` // the ECharts option
	Error  string          `json:"error,omitempty"`  // why there is no chart
	Notes  []string        `json:"notes"`
	Info   webInfo         `json:"info"`
}

// The open file. The page's JavaScript is single-threaded, and so is this.
var openFile struct {
	name string
	data []byte
}

func main() {
	samples := make([]map[string]string, len(sampleFiles))
	for i, sf := range sampleFiles {
		samples[i] = map[string]string{"id": sf.ID, "label": sf.Label}
	}
	samplesJSON, _ := json.Marshal(samples)

	js.Global().Set("dbnGoChart", map[string]any{
		"version": version.Get(),

		// open(bytes, name) takes a DBN file, plain or zstd, as a Uint8Array.
		"open": js.FuncOf(func(_ js.Value, args []js.Value) any {
			// The file before this one is let go of and collected first, so
			// that this one takes its room. Left to itself the collector runs
			// later, and by then WebAssembly memory, which never shrinks, has
			// grown by the size of every file opened.
			openFile.data = nil
			runtime.GC()
			data := make([]byte, args[0].Get("length").Int())
			js.CopyBytesToGo(data, args[0])
			openFile.name, openFile.data = args[1].String(), data
			return nil
		}),

		// samples() lists the built-in samples as JSON: [{id, label}].
		"samples": js.FuncOf(func(js.Value, []js.Value) any { return string(samplesJSON) }),

		// openSample(id) opens a built-in sample and returns its file name.
		"openSample": js.FuncOf(func(_ js.Value, args []js.Value) any {
			for _, sf := range sampleFiles {
				if sf.ID == args[0].String() {
					data, err := sf.build()
					if err != nil {
						panic(err) // a sample that cannot be built is a bug
					}
					openFile.name, openFile.data = sf.Name, data
					return sf.Name
				}
			}
			return js.Null()
		}),

		// chart(optionsJSON) charts the open file. It returns a promise of
		// the result as JSON: a chart, or why a file that was read has none.
		// A file that could not be read is an Error.
		"chart": js.FuncOf(func(_ js.Value, args []js.Value) any {
			options := args[0].String()
			return promise(func() (string, error) { return webChart(options) })
		}),
	})
	select {} // the page calls in from here on
}

// promise runs work in a goroutine and returns a JavaScript promise of its
// result. The work may wait on JavaScript, which a call made directly from
// JavaScript cannot.
func promise(work func() (string, error)) js.Value {
	var executor js.Func
	executor = js.FuncOf(func(_ js.Value, args []js.Value) any {
		resolve, reject := args[0], args[1]
		fail := func(message string) { reject.Invoke(js.Global().Get("Error").New(message)) }
		go func() {
			defer executor.Release()
			defer func() {
				if r := recover(); r != nil {
					fail(fmt.Sprint("dbn-go-chart: ", r))
				}
			}()
			out, err := work()
			if err != nil {
				fail(err.Error())
				return
			}
			resolve.Invoke(out)
		}()
		return nil
	})
	return js.Global().Get("Promise").New(executor)
}

// webChart charts the open file as the options ask.
func webChart(optionsJSON string) (string, error) {
	var opts webOptions
	if err := json.Unmarshal([]byte(optionsJSON), &opts); err != nil {
		return "", fmt.Errorf("invalid options: %w", err)
	}
	if openFile.data == nil {
		return "", errors.New("no file is open")
	}
	cfg := config{
		Format:     formatECharts,
		Symbols:    strings.FieldsFunc(opts.Symbols, func(r rune) bool { return r == ',' || r == ' ' }),
		Start:      opts.Start,
		End:        opts.End,
		Limit:      opts.Limit,
		TradesOnly: opts.Trades,
		Chart:      opts.Chart,
		Title:      opts.Title,
		MaxPoints:  opts.MaxPoints,
		Volume:     opts.Volume,
		Width:      opts.Width,
		Height:     opts.Height,
	}
	if opts.Fields != "" {
		cfg.Fields = []string{opts.Fields}
	}

	reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(openFile.data))
	defer reader.Close()
	p, err := prepare(reader, openFile.name, cfg)
	if p == nil {
		return "", err // the file could not be read
	}
	result := webResult{Notes: []string{}, Info: describe(p)}
	if err == nil {
		result.Option, result.Notes, err = webOption(p, cfg)
	}
	if err != nil {
		result.Error = err.Error()
	}
	out, err := json.Marshal(result)
	return string(out), err
}

// webOption compiles a prepared chart into its ECharts option, and gathers
// the notes about it.
func webOption(p *prepared, cfg config) (json.RawMessage, []string, error) {
	w, h := pixelSize(cfg)
	option, warnings, err := echartsOption(context.Background(), webCompile, p.Doc, cfg.Volume, w, h)
	if err != nil {
		return nil, []string{}, err
	}
	// The page leaves volume on, to mean a volume panel where there are
	// candles: a chart without them is not worth a note.
	notes := slices.DeleteFunc(slices.Clone(p.Notes), func(note string) bool { return note == noteVolumeNeedsCandles })
	if notes == nil {
		notes = []string{}
	}
	for _, warning := range warnings {
		notes = append(notes, fmt.Sprintf("chart %s: %s", warning.Severity, warning.Message))
	}
	return option, notes, nil
}

// describe says what the open file holds, and what of it was charted.
func describe(p *prepared) webInfo {
	const layout = "2006-01-02T15:04:05.000000000Z"
	data := p.Data
	info := webInfo{
		Name:        openFile.name,
		Dataset:     data.Metadata.Dataset,
		Schema:      data.Metadata.Schema.String(),
		Version:     int(data.Metadata.VersionNum),
		Records:     data.Records,
		Chartable:   data.Scanned,
		Charted:     len(data.Samples),
		Symbols:     []webSymbol{},
		SymbolCount: len(data.SymbolCounts),
	}
	for _, count := range data.SymbolCounts[:min(len(data.SymbolCounts), maxWebSymbols)] {
		info.Symbols = append(info.Symbols, webSymbol{Symbol: count.Symbol, Records: count.Records})
	}
	if data.Scanned > 0 {
		info.Start = dbn.TimestampToTime(data.FirstTs).UTC().Format(layout)
		info.End = dbn.TimestampToTime(data.LastTs).UTC().Format(layout)
	}
	if p.Doc != nil {
		info.Title = p.Doc.Chart.Title
		info.Candles = p.Doc.Volumes != nil
	}
	return info
}

// webCompile runs the flint compiler on the page.
func webCompile(ctx context.Context, input []byte) ([]byte, error) {
	return flintchart.Compile(ctx, input)
}
