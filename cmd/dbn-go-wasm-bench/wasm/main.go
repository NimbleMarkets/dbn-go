// Copyright (c) 2026 Neomantra Corp

//go:build js && wasm

// The WebAssembly half of dbn-go-wasm-bench. It gives the page a dbnBench
// object: load(Uint8Array) copies a DBN file into Go memory, and decode()
// scans it from there and says what it found and how long it took.
package main

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"syscall/js"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// input is the file under test, plain or zstd, as the page loaded it.
var input []byte

func main() {
	js.Global().Set("dbnBench", map[string]any{
		"load":      js.FuncOf(guard(load)),
		"decode":    js.FuncOf(guard(decode)),
		"goVersion": runtime.Version(),
	})
	select {} // stay loaded so the page can call in
}

// guard turns an error or a panic into an object with an "error" property, so
// the page reports it and nothing is thrown across the boundary.
func guard(fn func(args []js.Value) (map[string]any, error)) func(js.Value, []js.Value) any {
	return func(_ js.Value, args []js.Value) (result any) {
		defer func() {
			if r := recover(); r != nil {
				result = map[string]any{"error": fmt.Sprint("panic: ", r)}
			}
		}()
		out, err := fn(args)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return out
	}
}

func load(args []js.Value) (map[string]any, error) {
	if len(args) != 1 || !args[0].InstanceOf(js.Global().Get("Uint8Array")) {
		return nil, fmt.Errorf("load takes one Uint8Array")
	}
	input = make([]byte, args[0].Get("byteLength").Int())
	copied := js.CopyBytesToGo(input, args[0])
	return map[string]any{"bytes": copied}, nil
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func decode([]js.Value) (map[string]any, error) {
	if len(input) == 0 {
		return nil, fmt.Errorf("nothing is loaded")
	}
	start := time.Now()
	reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(input))
	defer reader.Close()
	plain := &countingReader{r: reader}
	scanner := dbn.NewDbnScanner(plain)
	meta, err := scanner.Metadata()
	if err != nil {
		return nil, fmt.Errorf("metadata: %w", err)
	}
	var records int
	var firstTs, lastTs uint64
	for scanner.Next() {
		lastTs = dbn.RecordIndexTs(scanner.GetLastRecord())
		if records == 0 {
			firstTs = lastTs
		}
		records++
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		return nil, fmt.Errorf("after %d records: %w", records, err)
	}
	seconds := time.Since(start).Seconds()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return map[string]any{
		"seconds":    seconds,
		"records":    records,
		"plainBytes": float64(plain.n),
		"dataset":    meta.Dataset,
		"schema":     meta.Schema.String(),
		"dbnVersion": int(meta.VersionNum),
		// Nanosecond timestamps do not fit a JavaScript number.
		"firstTs":      strconv.FormatUint(firstTs, 10),
		"lastTs":       strconv.FormatUint(lastTs, 10),
		"goSysBytes":   float64(mem.Sys),
		"goHeapBytes":  float64(mem.HeapInuse),
		"goAllocBytes": float64(mem.TotalAlloc),
		"goGCs":        int(mem.NumGC),
	}, nil
}
