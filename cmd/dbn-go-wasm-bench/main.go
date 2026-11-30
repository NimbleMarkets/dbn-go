// Copyright (c) 2026 Neomantra Corp

//go:build !js

// dbn-go-wasm-bench measures how fast dbn-go decodes DBN in a browser.
//
// It serves a page that loads the decoder as WebAssembly, decodes a DBN file
// held in memory several times, and posts what it measured back here. Run it
// against headless Chrome, or open the page on a phone. See README.md.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/wasmtest"
	"github.com/klauspost/compress/zstd"
	"github.com/spf13/pflag"
)

//go:embed index.html
var indexHTML []byte

// maxResultBytes bounds a posted result. A real one is a few kilobytes.
const maxResultBytes = 1 << 20

// benchConfig tells the page what it is measuring.
type benchConfig struct {
	Name    string `json:"name"`    // what to call the input
	Bytes   int    `json:"bytes"`   // bytes served at /data
	Records int    `json:"records"` // records the input holds, counted natively
	Runs    int    `json:"runs"`    // how many times the page decodes it
}

// benchServer serves the page, its files and the input, and takes results.
type benchServer struct {
	config  benchConfig
	data    []byte
	wasmDir string
	results chan json.RawMessage
}

func newBenchServer(config benchConfig, data []byte, wasmDir string) *benchServer {
	return &benchServer{config: config, data: data, wasmDir: wasmDir, results: make(chan json.RawMessage, 16)}
}

func (s *benchServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.config)
	})
	mux.HandleFunc("GET /data", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(s.data)))
		w.Write(s.data)
	})
	mux.HandleFunc("GET /bench.wasm", s.wasmFile("bench.wasm", "application/wasm"))
	mux.HandleFunc("GET /wasm_exec.js", s.wasmFile("wasm_exec.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("POST /result", s.takeResult)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every run should fetch what this process serves now.
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

// wasmFile serves one named file of the wasm directory.
func (s *benchServer) wasmFile(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		body, err := os.ReadFile(filepath.Join(s.wasmDir, name))
		if err != nil {
			http.Error(w, fmt.Sprintf("%s is not in %s; build it with: task build-wasm-bench", name, s.wasmDir), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Write(body)
	}
}

func (s *benchServer) takeResult(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxResultBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		http.Error(w, "result too large", http.StatusRequestEntityTooLarge)
		return
	case err != nil:
		http.Error(w, "could not read the result", http.StatusBadRequest)
		return
	case !json.Valid(body):
		http.Error(w, "the result is not JSON", http.StatusBadRequest)
		return
	}
	select {
	case s.results <- body:
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "too many results waiting", http.StatusServiceUnavailable)
	}
}

// benchResult is the part of a posted result the summary reads. The page
// posts more than this, and all of it is kept in the output file.
type benchResult struct {
	UserAgent string `json:"userAgent"`
	Error     string `json:"error"`
	Input     struct {
		Name       string `json:"name"`
		Bytes      int64  `json:"bytes"`
		PlainBytes int64  `json:"plainBytes"`
		Records    int64  `json:"records"`
	} `json:"input"`
	Runs []struct {
		Seconds         float64 `json:"seconds"`
		WasmMemoryBytes int64   `json:"wasmMemoryBytes"`
	} `json:"runs"`
	WasmBytes       int64 `json:"wasmBytes"`
	WasmMemoryBytes int64 `json:"wasmMemoryBytes"`
	// SecureContext is whether the page was served over HTTPS or from
	// localhost. Nil when the page did not say.
	SecureContext *bool `json:"secureContext"`
}

// summarize describes a posted result in a few lines. Megabytes are 10^6 bytes.
func summarize(raw []byte) (string, error) {
	var res benchResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("reading the result: %w", err)
	}
	const mb = 1e6
	var out bytes.Buffer
	fmt.Fprintf(&out, "result from %s\n", res.UserAgent)
	if res.Error != "" {
		fmt.Fprintf(&out, "  error   %s\n", res.Error)
	}
	if res.SecureContext != nil && !*res.SecureContext {
		// Measured: Safari decodes 15 to 30 times slower on such a page.
		fmt.Fprintf(&out, "  warning the page was not a secure context (plain http to an address that is not localhost).\n"+
			"          Safari runs WebAssembly many times slower there, so this is not a measurement. Serve it over https.\n")
	}
	if len(res.Runs) == 0 {
		return out.String(), nil
	}
	seconds := make([]float64, len(res.Runs))
	for i, run := range res.Runs {
		seconds[i] = run.Seconds
	}
	slices.Sort(seconds)
	best, median := seconds[0], seconds[len(seconds)/2]
	fmt.Fprintf(&out, "  input   %s: %.1f MB compressed, %.1f MB of DBN, %d records\n",
		res.Input.Name, float64(res.Input.Bytes)/mb, float64(res.Input.PlainBytes)/mb, res.Input.Records)
	fmt.Fprintf(&out, "  best    %.3f s of %d runs (median %.3f s)\n", best, len(seconds), median)
	if best > 0 {
		fmt.Fprintf(&out, "  speed   %.1f MB/s of DBN, %.0f records/s\n",
			float64(res.Input.PlainBytes)/mb/best, float64(res.Input.Records)/best)
	}
	// WebAssembly memory never shrinks. It grows between runs as garbage from
	// earlier runs waits for a collection, so both ends are worth seeing.
	fmt.Fprintf(&out, "  memory  %.1f MB after the first run, %.1f MB after the last; the binary is %.1f MB\n",
		float64(res.Runs[0].WasmMemoryBytes)/mb, float64(res.WasmMemoryBytes)/mb, float64(res.WasmBytes)/mb)
	return out.String(), nil
}

// loadInput returns the bytes to serve and what they hold: the file at path,
// or, with no path, a synthetic stream of the given number of records.
func loadInput(path string, records int) ([]byte, benchConfig, error) {
	var (
		data []byte
		name string
	)
	if path != "" {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return nil, benchConfig{}, err
		}
		name = filepath.Base(path)
	} else {
		plain, err := wasmtest.SyntheticMbo(records)
		if err != nil {
			return nil, benchConfig{}, err
		}
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
		if err != nil {
			return nil, benchConfig{}, err
		}
		data = enc.EncodeAll(plain, nil)
		enc.Close()
		name = fmt.Sprintf("synthetic-mbo-%d.dbn.zst", records)
	}

	// Count the records here, so the page can check what it decoded.
	reader := dbn.MakeCompressedReaderFrom(bytes.NewReader(data))
	defer reader.Close()
	scanner := dbn.NewDbnScanner(reader)
	if _, err := scanner.Metadata(); err != nil {
		return nil, benchConfig{}, fmt.Errorf("%s: %w", name, err)
	}
	count := 0
	for scanner.Next() {
		count++
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		return nil, benchConfig{}, fmt.Errorf("%s: after %d records: %w", name, count, err)
	}
	return data, benchConfig{Name: name, Bytes: len(data), Records: count}, nil
}

// chromeCandidates are where a Chrome or Chromium binary is usually found.
var chromeCandidates = []string{
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
	"google-chrome",
	"google-chrome-stable",
	"chromium",
	"chromium-browser",
}

// findChrome resolves the --chrome flag: a path, or "auto" to look for one.
func findChrome(flag string) (string, error) {
	if flag != "auto" {
		return exec.LookPath(flag)
	}
	for _, candidate := range chromeCandidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New("no Chrome or Chromium found; pass its path to --chrome")
}

// pageURLs lists the addresses the page can be opened at.
func pageURLs(scheme string, addr net.Addr) []string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return []string{scheme + "://" + addr.String() + "/"}
	}
	port := strconv.Itoa(tcp.Port)
	if !tcp.IP.IsUnspecified() {
		return []string{scheme + "://" + net.JoinHostPort(tcp.IP.String(), port) + "/"}
	}
	urls := []string{scheme + "://" + net.JoinHostPort("127.0.0.1", port) + "/"}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
			urls = append(urls, scheme+"://"+net.JoinHostPort(ipnet.IP.String(), port)+"/")
		}
	}
	return urls
}

func run() error {
	var (
		listen   = pflag.StringP("listen", "l", "127.0.0.1:8080", "Address to serve on; use 0.0.0.0:PORT to reach it from a phone")
		wasmDir  = pflag.String("wasm-dir", "bin/wasm-bench", "Directory holding bench.wasm and wasm_exec.js (task build-wasm-bench)")
		file     = pflag.StringP("file", "f", "", "DBN file to decode, plain or zstd; a synthetic stream when not set")
		records  = pflag.Int("records", 2_000_000, "Records in the synthetic stream")
		runs     = pflag.Int("runs", 5, "Times the page decodes the input")
		certFile = pflag.String("cert", "", "TLS certificate file; serves HTTPS when set with --key")
		keyFile  = pflag.String("key", "", "TLS private key file")
		outFile  = pflag.StringP("out", "o", "", "Append each result, as a line of JSON, to this file")
		once     = pflag.Bool("once", false, "Exit after the first result")
		chrome   = pflag.String("chrome", "", "Run the page in headless Chrome and exit: a path, or 'auto' to find one")
		timeout  = pflag.Duration("timeout", 0, "Give up when no result arrives in this long (0 waits forever)")
	)
	pflag.Lookup("chrome").NoOptDefVal = "auto"
	pflag.Parse()
	if (*certFile == "") != (*keyFile == "") {
		return errors.New("--cert and --key go together")
	}
	if *runs < 1 || *records < 1 {
		return errors.New("--runs and --records must be at least 1")
	}

	data, config, err := loadInput(*file, *records)
	if err != nil {
		return err
	}
	config.Runs = *runs
	server := newBenchServer(config, data, *wasmDir)

	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	scheme := "http"
	if *certFile != "" {
		scheme = "https"
	}
	serveErr := make(chan error, 1)
	go func() {
		httpServer := &http.Server{Handler: server.handler(), ReadHeaderTimeout: 10 * time.Second}
		if scheme == "https" {
			serveErr <- httpServer.ServeTLS(listener, *certFile, *keyFile)
		} else {
			serveErr <- httpServer.Serve(listener)
		}
	}()

	urls := pageURLs(scheme, listener.Addr())
	fmt.Fprintf(os.Stderr, "serving %s (%d bytes, %d records), %d runs per visit\n", config.Name, config.Bytes, config.Records, config.Runs)
	for _, u := range urls {
		fmt.Fprintf(os.Stderr, "  open %s\n", u)
	}

	if *chrome != "" {
		path, err := findChrome(*chrome)
		if err != nil {
			return err
		}
		profile, err := os.MkdirTemp("", "dbn-go-wasm-bench-chrome-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(profile)
		args := []string{"--headless=new", "--no-first-run", "--no-default-browser-check", "--disable-gpu", "--user-data-dir=" + profile}
		if scheme == "https" {
			args = append(args, "--ignore-certificate-errors")
		}
		browser := exec.Command(path, append(args, urls[0])...)
		if err := browser.Start(); err != nil {
			return fmt.Errorf("starting %s: %w", path, err)
		}
		defer func() {
			browser.Process.Kill()
			browser.Wait()
		}()
		fmt.Fprintf(os.Stderr, "running headless %s\n", path)
		*once = true
	}

	var deadline <-chan time.Time
	if *timeout > 0 {
		deadline = time.After(*timeout)
	}
	for {
		select {
		case err := <-serveErr:
			return err
		case <-deadline:
			return fmt.Errorf("no result arrived in %s", *timeout)
		case raw := <-server.results:
			summary, err := summarize(raw)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			fmt.Print(summary)
			if *outFile != "" {
				if err := appendLine(*outFile, raw); err != nil {
					return err
				}
			}
			if *once {
				var res benchResult
				if json.Unmarshal(raw, &res); res.Error != "" {
					return errors.New("the page reported an error")
				}
				return nil
			}
		}
	}
}

// appendLine appends one result to the output file as a single line.
func appendLine(path string, raw []byte) error {
	var line bytes.Buffer
	if err := json.Compact(&line, raw); err != nil {
		return err
	}
	line.WriteByte('\n')
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(line.Bytes()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
