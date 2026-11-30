// Copyright (c) 2026 Neomantra Corp

//go:build !js

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestServer returns a bench server over a made-up input, with a wasm
// directory holding stand-in files.
func newTestServer(t *testing.T) *benchServer {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"bench.wasm": "\x00asm", "wasm_exec.js": "// glue"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return newBenchServer(benchConfig{Name: "input.dbn.zst", Bytes: 5, Records: 7, Runs: 3}, []byte("hello"), dir)
}

func do(t *testing.T, s *benchServer, method, path string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handler().ServeHTTP(rec, httptest.NewRequest(method, path, body))
	return rec
}

func TestConfigDescribesTheInput(t *testing.T) {
	rec := do(t, newTestServer(t), http.MethodGet, "/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var got benchConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if want := (benchConfig{Name: "input.dbn.zst", Bytes: 5, Records: 7, Runs: 3}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDataIsTheInputBytes(t *testing.T) {
	rec := do(t, newTestServer(t), http.MethodGet, "/data", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q; a browser must not reuse an earlier input", got)
	}
}

func TestPageAndWasmFilesAreServed(t *testing.T) {
	s := newTestServer(t)
	page := do(t, s, http.MethodGet, "/", nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "bench.wasm") {
		t.Fatalf("page: status %d, mentions bench.wasm: %v", page.Code, strings.Contains(page.Body.String(), "bench.wasm"))
	}
	wasm := do(t, s, http.MethodGet, "/bench.wasm", nil)
	if wasm.Code != http.StatusOK || wasm.Body.String() != "\x00asm" {
		t.Fatalf("bench.wasm: status %d body %q", wasm.Code, wasm.Body.String())
	}
	// Browsers refuse to stream-compile WebAssembly served as anything else.
	if got := wasm.Header().Get("Content-Type"); got != "application/wasm" {
		t.Errorf("bench.wasm Content-Type %q", got)
	}
	if glue := do(t, s, http.MethodGet, "/wasm_exec.js", nil); glue.Code != http.StatusOK || glue.Body.String() != "// glue" {
		t.Fatalf("wasm_exec.js: status %d body %q", glue.Code, glue.Body.String())
	}
}

func TestNothingElseIsServed(t *testing.T) {
	s := newTestServer(t)
	for _, path := range []string{"/main.go", "/../main.go", "/bench.wasm/..", "/favicon.ico"} {
		if rec := do(t, s, http.MethodGet, path, nil); rec.Code == http.StatusOK {
			t.Errorf("GET %s returned 200", path)
		}
	}
}

func TestMissingWasmSaysHowToBuildIt(t *testing.T) {
	s := newBenchServer(benchConfig{}, nil, t.TempDir())
	rec := do(t, s, http.MethodGet, "/bench.wasm", nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "task build-wasm-bench") {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestResultIsAcceptedAndDelivered(t *testing.T) {
	s := newTestServer(t)
	rec := do(t, s, http.MethodPost, "/result", strings.NewReader(`{"records": 7}`))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
	select {
	case got := <-s.results:
		if string(got) != `{"records": 7}` {
			t.Fatalf("delivered %q", got)
		}
	default:
		t.Fatal("no result was delivered")
	}
}

func TestBadResultsAreRefused(t *testing.T) {
	s := newTestServer(t)
	for name, tc := range map[string]struct {
		method string
		body   io.Reader
		status int
	}{
		"not JSON":  {http.MethodPost, strings.NewReader("records=7"), http.StatusBadRequest},
		"too large": {http.MethodPost, bytes.NewReader(append([]byte(`{"a":"`), append(bytes.Repeat([]byte("x"), maxResultBytes), `"}`...)...)), http.StatusRequestEntityTooLarge},
		"a GET":     {http.MethodGet, nil, http.StatusMethodNotAllowed},
	} {
		if rec := do(t, s, tc.method, "/result", tc.body); rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d", name, rec.Code, tc.status)
		}
	}
	select {
	case got := <-s.results:
		t.Fatalf("a refused result was delivered: %q", got)
	default:
	}
}

func TestSummaryNamesWhatWasMeasured(t *testing.T) {
	result := `{
		"userAgent": "TestBrowser/1.0",
		"input": {"name": "input.dbn.zst", "bytes": 1000000, "plainBytes": 4000000, "records": 70000},
		"runs": [{"seconds": 0.5, "wasmMemoryBytes": 20000000}, {"seconds": 0.25, "wasmMemoryBytes": 30000000}, {"seconds": 0.4, "wasmMemoryBytes": 33554432}],
		"wasmMemoryBytes": 33554432
	}`
	got, err := summarize([]byte(result))
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	// The best run took 0.25 s: 4 MB of DBN and 70,000 records.
	for _, want := range []string{"TestBrowser/1.0", "input.dbn.zst", "3 runs", "16.0 MB/s", "280000 records/s", "20.0 MB after the first run", "33.6 MB after the last"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
}

func TestSummaryWarnsWhenThePageWasNotASecureContext(t *testing.T) {
	// Safari runs WebAssembly many times slower on a page served over plain
	// HTTP from anything but localhost, so such a result is not a measurement.
	run := `"runs": [{"seconds": 9.0, "wasmMemoryBytes": 20000000}], "input": {"plainBytes": 4000000, "records": 70000}`
	got, err := summarize([]byte(`{"userAgent": "TestBrowser/1.0", "secureContext": false, ` + run + `}`))
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	for _, want := range []string{"warning", "not a secure context", "https"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	for name, result := range map[string]string{
		"a secure context":            `{"userAgent": "TestBrowser/1.0", "secureContext": true, ` + run + `}`,
		"a page that does not say so": `{"userAgent": "TestBrowser/1.0", ` + run + `}`,
	} {
		if got, _ := summarize([]byte(result)); strings.Contains(got, "warning") {
			t.Errorf("%s: the summary warns:\n%s", name, got)
		}
	}
}

func TestSummaryReportsAPageError(t *testing.T) {
	got, err := summarize([]byte(`{"userAgent": "TestBrowser/1.0", "error": "decode failed: bad record"}`))
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if !strings.Contains(got, "decode failed: bad record") {
		t.Errorf("summary lacks the page's error:\n%s", got)
	}
}

func TestLoadInputCountsRecordsOfAFile(t *testing.T) {
	data, config, err := loadInput("../../tests/data/test_data.mbp-1.v3.dbn.zst", 0)
	if err != nil {
		t.Fatalf("loadInput: %v", err)
	}
	if config.Name != "test_data.mbp-1.v3.dbn.zst" || config.Records != 2 || config.Bytes != len(data) || len(data) == 0 {
		t.Fatalf("got %+v with %d bytes", config, len(data))
	}
}

func TestLoadInputMakesASyntheticStream(t *testing.T) {
	data, config, err := loadInput("", 1000)
	if err != nil {
		t.Fatalf("loadInput: %v", err)
	}
	if config.Records != 1000 || config.Bytes != len(data) || !strings.Contains(config.Name, "synthetic") {
		t.Fatalf("got %+v with %d bytes", config, len(data))
	}
	// It is served compressed, as a shipped file would be.
	if !bytes.HasPrefix(data, []byte{0x28, 0xB5, 0x2F, 0xFD}) {
		t.Fatalf("the synthetic input does not start with the zstd magic: % x", data[:4])
	}
}

func TestLoadInputRefusesAFileThatIsNotDbn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("not a dbn stream"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadInput(path, 0); err == nil {
		t.Fatal("a file that is not DBN was accepted")
	}
}
