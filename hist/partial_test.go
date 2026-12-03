//go:build !integration

// Copyright (c) 2026 Neomantra Corp

package dbn_hist

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// A warning as the X-Warning header carries it: a JSON list of strings. The
// wording is made up; the API's own was not seen.
const (
	partialWarning       = "Warning: no data for part of the range asked for"
	partialWarningHeader = `["` + partialWarning + `"]`
)

// heard collects what the warning handler is told, for the length of a test.
type heard struct {
	urls  []string
	infos []ResponseInfo
}

func hearWarnings(t *testing.T) *heard {
	t.Helper()
	h := &heard{}
	SetWarningHandler(func(url string, info ResponseInfo) {
		h.urls = append(h.urls, url)
		h.infos = append(h.infos, info)
	})
	t.Cleanup(func() { SetWarningHandler(LogWarnings) })
	return h
}

// servePartial answers every request with 206 Partial Content and body, and
// with the X-Warning header when it is not empty.
func servePartial(body, warningHeader string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if warningHeader != "" {
			w.Header().Set("X-Warning", warningHeader)
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte(body))
	}
}

// The API answers 206 when it could serve only part of what was asked, such
// as a range that begins before a symbol first traded. The body is the data
// there is, so the request succeeded.
func TestPartialContentIsASuccess(t *testing.T) {
	hearWarnings(t)
	const body = "DBN bytes for the days there are"
	for _, header := range []string{partialWarningHeader, ""} {
		serveGetRange(t, servePartial(body, header))

		var out bytes.Buffer
		n, err := GetRangeToWriter(testKey, rangeParams(), &out)
		if err != nil {
			t.Fatalf("GetRangeToWriter (X-Warning %q): %v", header, err)
		}
		if n != int64(len(body)) || out.String() != body {
			t.Errorf("GetRangeToWriter (X-Warning %q): wrote %q, want the body", header, out.String())
		}

		got, err := GetRange(testKey, rangeParams())
		if err != nil || string(got) != body {
			t.Errorf("GetRange (X-Warning %q): got %q, error %v", header, got, err)
		}

		ts := httptest.NewServer(servePartial(body, header))
		got, err = databentoGetRequest(ts.URL, testKey)
		if err != nil || string(got) != body {
			t.Errorf("GET (X-Warning %q): got %q, error %v", header, got, err)
		}
		got, err = databentoPostFormRequest(ts.URL, testKey, url.Values{}, "")
		if err != nil || string(got) != body {
			t.Errorf("POST (X-Warning %q): got %q, error %v", header, got, err)
		}
		ts.Close()
	}
}

// Every status but 200 and 206 is still an error, and nothing of an error
// is written out.
func TestOtherStatusesAreStillErrors(t *testing.T) {
	hearWarnings(t)
	for _, status := range []int{http.StatusNoContent, http.StatusMultipleChoices, http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusInternalServerError} {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Warning", partialWarningHeader)
			w.WriteHeader(status)
			if status != http.StatusNoContent {
				_, _ = w.Write([]byte("why it failed"))
			}
		}
		serveGetRange(t, handler)
		var out bytes.Buffer
		if n, err := GetRangeToWriter(testKey, rangeParams(), &out); err == nil || n != 0 || out.Len() != 0 {
			t.Errorf("HTTP %d: GetRangeToWriter wrote %d bytes, error %v", status, out.Len(), err)
		}
		if got, err := GetRange(testKey, rangeParams()); err == nil || got != nil {
			t.Errorf("HTTP %d: GetRange gave %q, error %v", status, got, err)
		}
		ts := httptest.NewServer(http.HandlerFunc(handler))
		if got, err := databentoGetRequest(ts.URL, testKey); err == nil || got != nil {
			t.Errorf("HTTP %d: GET gave %q, error %v", status, got, err)
		}
		ts.Close()
	}
}

// A caller can learn from the call itself that the data is partial, and why.
func TestGetRangeWithInfoSaysWhatTheAPISaid(t *testing.T) {
	const body = "DBN bytes"
	tests := []struct {
		name   string
		status int
		header []string // X-Warning header lines
		want   ResponseInfo
	}{
		{"partial, with the reason", http.StatusPartialContent, []string{partialWarningHeader},
			ResponseInfo{Partial: true, Warnings: []string{partialWarning}}},
		{"partial, with no reason given", http.StatusPartialContent, nil,
			ResponseInfo{Partial: true}},
		{"complete, with warnings", http.StatusOK, []string{`["DeprecationWarning: stype_in=smart is deprecated", "Warning: another"]`},
			ResponseInfo{Warnings: []string{"DeprecationWarning: stype_in=smart is deprecated", "Warning: another"}}},
		{"complete, with warnings on two header lines", http.StatusOK, []string{`["one"]`, `["two"]`},
			ResponseInfo{Warnings: []string{"one", "two"}}},
		{"a warning that is not the JSON list expected", http.StatusOK, []string{"plain words"},
			ResponseInfo{Warnings: []string{"plain words"}}},
		{"complete, and nothing said", http.StatusOK, nil, ResponseInfo{}},
	}
	for _, tt := range tests {
		told := hearWarnings(t)
		serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
			for _, line := range tt.header {
				w.Header().Add("X-Warning", line)
			}
			w.WriteHeader(tt.status)
			_, _ = w.Write([]byte(body))
		})

		var out bytes.Buffer
		n, info, err := GetRangeToWriterWithInfo(testKey, rangeParams(), &out)
		if err != nil || n != int64(len(body)) || out.String() != body {
			t.Errorf("%s: GetRangeToWriterWithInfo wrote %q, error %v", tt.name, out.String(), err)
		}
		if !reflect.DeepEqual(info, tt.want) {
			t.Errorf("%s: GetRangeToWriterWithInfo said %+v, want %+v", tt.name, info, tt.want)
		}

		got, info, err := GetRangeWithInfo(testKey, rangeParams())
		if err != nil || string(got) != body {
			t.Errorf("%s: GetRangeWithInfo gave %q, error %v", tt.name, got, err)
		}
		if !reflect.DeepEqual(info, tt.want) {
			t.Errorf("%s: GetRangeWithInfo said %+v, want %+v", tt.name, info, tt.want)
		}

		if len(told.infos) != 0 {
			t.Errorf("%s: the warning handler was told %+v, of calls that returned it themselves", tt.name, told.infos)
		}
	}
}

// An error response can carry warnings too, and they come back with the error.
func TestGetRangeWithInfoKeepsTheWarningsOfAnError(t *testing.T) {
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Warning", partialWarningHeader)
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte("why it failed"))
	})
	var out bytes.Buffer
	n, info, err := GetRangeToWriterWithInfo(testKey, rangeParams(), &out)
	if err == nil || n != 0 || out.Len() != 0 {
		t.Fatalf("wrote %d bytes, error %v", out.Len(), err)
	}
	if want := (ResponseInfo{Warnings: []string{partialWarning}}); !reflect.DeepEqual(info, want) {
		t.Errorf("said %+v, want %+v", info, want)
	}
}

// The functions that return only the data tell the warning handler, once for
// each request, with the URL asked.
func TestWarningHandlerIsToldByFunctionsThatCannotReturnIt(t *testing.T) {
	want := ResponseInfo{Partial: true, Warnings: []string{partialWarning}}
	serveGetRange(t, servePartial("DBN bytes", partialWarningHeader))
	ts := httptest.NewServer(servePartial(`{"result": {}}`, partialWarningHeader))
	defer ts.Close()

	calls := map[string]func() (string, error){
		"GetRange": func() (string, error) {
			_, err := GetRange(testKey, rangeParams())
			return timeseriesGetRangeURL, err
		},
		"GetRangeToWriter": func() (string, error) {
			_, err := GetRangeToWriter(testKey, rangeParams(), &bytes.Buffer{})
			return timeseriesGetRangeURL, err
		},
		"a GET request": func() (string, error) {
			_, err := databentoGetRequest(ts.URL+"/v0/metadata.get_cost?symbols=NDAQ", testKey)
			return ts.URL + "/v0/metadata.get_cost?symbols=NDAQ", err
		},
		"a POST request": func() (string, error) {
			_, err := databentoPostFormRequest(ts.URL+"/v0/symbology.resolve", testKey, url.Values{}, "")
			return ts.URL + "/v0/symbology.resolve", err
		},
	}
	for name, call := range calls {
		told := hearWarnings(t)
		wantURL, err := call()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(told.infos) != 1 || !reflect.DeepEqual(told.infos[0], want) || told.urls[0] != wantURL {
			t.Errorf("%s: the handler was told %+v of %v, want %+v of %s, once", name, told.infos, told.urls, want, wantURL)
		}
	}

	// A response that says nothing is not reported.
	serveGetRange(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("DBN bytes")) })
	told := hearWarnings(t)
	if _, err := GetRange(testKey, rangeParams()); err != nil || len(told.infos) != 0 {
		t.Errorf("a plain 200: error %v, and the handler was told %+v", err, told.infos)
	}

	// With no handler, what the API said is dropped.
	serveGetRange(t, servePartial("DBN bytes", partialWarningHeader))
	SetWarningHandler(nil)
	defer SetWarningHandler(LogWarnings)
	if got, err := GetRange(testKey, rangeParams()); err != nil || string(got) != "DBN bytes" {
		t.Errorf("no handler: got %q, error %v", got, err)
	}
}

// Left alone, the package logs what the API said, so that a program written
// before there were partial responses does not take partial data in silence.
func TestWarningsAreLoggedUnlessHandled(t *testing.T) {
	var logged bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(old)

	serveGetRange(t, servePartial("DBN bytes", partialWarningHeader))
	if _, err := GetRange(testKey, rangeParams()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"level=WARN", partialWarning, "partial=true", timeseriesGetRangeURL} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log lacks %q: %s", want, logged.String())
		}
	}

	logged.Reset()
	serveGetRange(t, servePartial("DBN bytes", ""))
	if _, err := GetRange(testKey, rangeParams()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "206 Partial Content") {
		t.Errorf("a partial response with no warning was not logged: %s", logged.String())
	}
	if strings.Contains(logged.String(), testKey) {
		t.Errorf("the log holds the API key: %s", logged.String())
	}
}
