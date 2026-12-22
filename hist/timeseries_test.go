//go:build !integration

// Copyright (c) 2026 Neomantra Corp

package dbn_hist

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// serveGetRange points GetRange at a test server for the length of a test.
func serveGetRange(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	ts := httptest.NewServer(handler)
	old := timeseriesGetRangeURL
	timeseriesGetRangeURL = ts.URL
	t.Cleanup(func() {
		timeseriesGetRangeURL = old
		ts.Close()
	})
}

func rangeParams() SubmitJobParams {
	return SubmitJobParams{
		Dataset:     "XNAS.ITCH",
		Symbols:     "NDAQ",
		Schema:      dbn.Schema_Trades,
		DateRange:   DateRange{Start: time.Date(2026, 11, 20, 15, 30, 0, 0, time.UTC), End: time.Date(2026, 11, 20, 15, 40, 0, 0, time.UTC)},
		Encoding:    dbn.Encoding_Dbn,
		Compression: dbn.Compress_ZStd,
		StypeIn:     dbn.SType_RawSymbol,
		StypeOut:    dbn.SType_InstrumentId,
	}
}

const testKey = "db-SECRETSECRETSECRET"

func TestGetRangeToWriterStreamsTheBody(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789abcdef"), 64*1024) // 1 MB
	var form map[string]string
	var accept, user string
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		accept = r.Header.Get("Accept")
		user, _, _ = r.BasicAuth()
		_, _ = w.Write(body)
	})

	var out bytes.Buffer
	n, _, err := GetRangeToWriter(testKey, rangeParams(), &out)
	if err != nil {
		t.Fatalf("GetRangeToWriter: %v", err)
	}
	if n != int64(len(body)) || !bytes.Equal(out.Bytes(), body) {
		t.Fatalf("wrote %d bytes (reported %d), want the %d sent", out.Len(), n, len(body))
	}
	for k, want := range map[string]string{
		"dataset": "XNAS.ITCH", "symbols": "NDAQ", "schema": "trades", "encoding": "dbn", "compression": "zstd",
		"start": "2026-11-20T15:30:00Z", "end": "2026-11-20T15:40:00Z", "stype_in": "raw_symbol", "stype_out": "instrument_id",
	} {
		if form[k] != want {
			t.Errorf("form %s = %q, want %q", k, form[k], want)
		}
	}
	if accept != "application/octet-stream" {
		t.Errorf("Accept = %q", accept)
	}
	if user != testKey {
		t.Errorf("the key was not sent as the basic-auth user")
	}
}

func TestGetRangeToWriterReportsAnAPIErrorAndWritesNothing(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail": {"case": "symbology_invalid_request", "message": "None of the symbols could be resolved"}}`))
	})
	var out bytes.Buffer
	n, _, err := GetRangeToWriter(testKey, rangeParams(), &out)
	if err == nil {
		t.Fatal("no error for HTTP 422")
	}
	if n != 0 || out.Len() != 0 {
		t.Errorf("wrote %d bytes of an error response to the output", out.Len())
	}
	for _, want := range []string{"422", "None of the symbols could be resolved"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("the error holds the API key: %v", err)
	}
}

func TestGetRangeToWriterBoundsAnErrorBody(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
	})
	_, _, err := GetRangeToWriter(testKey, rangeParams(), &bytes.Buffer{})
	if err == nil {
		t.Fatal("no error for HTTP 500")
	}
	if len(err.Error()) > 8<<10 {
		t.Errorf("the error carries %d bytes of the response body", len(err.Error()))
	}
}

func TestGetRangeToWriterReportsABodyCutShort(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("only this much"))
		// Returning now closes the connection before the 1000 bytes promised.
	})
	var out bytes.Buffer
	if _, _, err := GetRangeToWriter(testKey, rangeParams(), &out); err == nil {
		t.Fatalf("no error for a body cut short after %d bytes", out.Len())
	}
}

// failingWriter fails after accepting some bytes.
type failingWriter struct {
	room int
	err  error
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if len(p) > f.room {
		n := f.room
		f.room = 0
		return n, f.err
	}
	f.room -= len(p)
	return len(p), nil
}

func TestGetRangeToWriterReturnsTheWritersError(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
	})
	diskFull := errors.New("disk full")
	n, _, err := GetRangeToWriter(testKey, rangeParams(), &failingWriter{room: 1000, err: diskFull})
	if !errors.Is(err, diskFull) {
		t.Fatalf("got error %v, want %v", err, diskFull)
	}
	if n != 1000 {
		t.Errorf("reported %d bytes written, want the 1000 the writer took", n)
	}
}

func TestGetRangeToWriterChecksParamsBeforeAnyRequest(t *testing.T) {
	called := false
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) { called = true })
	params := rangeParams()
	params.Dataset = ""
	if _, _, err := GetRangeToWriter(testKey, params, &bytes.Buffer{}); err == nil {
		t.Fatal("no error for a missing dataset")
	}
	if called {
		t.Error("a request was made with bad parameters")
	}
}

func TestGetRangeStillReturnsTheWholeBody(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("DBN bytes")) })
	got, err := GetRange(testKey, rangeParams())
	if err != nil || string(got) != "DBN bytes" {
		t.Fatalf("got %q, error %v", got, err)
	}
}
