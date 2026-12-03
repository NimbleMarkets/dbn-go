// Copyright (c) 2026 Neomantra Corp

package dbn_hist

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
)

// ResponseInfo is what the Historical API said of a request it served, apart
// from the data.
//
// The API serves what it can. When that is only part of what was asked, such
// as a date range that begins before a symbol first traded, or symbols of
// which only some resolved, it still answers with the data there is, marks
// the response HTTP 206 Partial Content, and says what is missing in a
// warning. Warnings also come with complete responses, to say for example
// that a parameter is deprecated.
type ResponseInfo struct {
	// Partial is true when the API served only part of what was asked
	// (HTTP 206 Partial Content). The data returned is good, and is not all
	// of it; Warnings usually says why.
	Partial bool

	// Warnings are the API's notices about the request, in its own words,
	// from the X-Warning response header.
	Warnings []string
}

// warningHeader is the response header that carries the API's warnings, as a
// JSON list of strings.
const warningHeader = "X-Warning"

// servedData reports whether a response of this status carries what was
// asked for, in whole or in part. Every other status is an error.
func servedData(statusCode int) bool {
	return statusCode == http.StatusOK || statusCode == http.StatusPartialContent
}

// responseInfo reads what the API said of resp.
func responseInfo(resp *http.Response) ResponseInfo {
	info := ResponseInfo{Partial: resp.StatusCode == http.StatusPartialContent}
	for _, raw := range resp.Header.Values(warningHeader) {
		var warnings []string
		if err := json.Unmarshal([]byte(raw), &warnings); err != nil {
			// Not the list it is documented to be: keep it as it came
			// rather than lose it.
			warnings = []string{raw}
		}
		info.Warnings = append(info.Warnings, warnings...)
	}
	return info
}

// said reports whether the API said anything worth passing on.
func (info ResponseInfo) said() bool {
	return info.Partial || len(info.Warnings) != 0
}

//////////////////////////////////////////////////////////////////////////////

// A WarningHandler is told what the API said of a request, when the function
// that made the request has no way to return it. url is the request's URL,
// which holds no API key.
type WarningHandler func(url string, info ResponseInfo)

var (
	warningHandlerMu sync.RWMutex
	warningHandler   WarningHandler = LogWarnings
)

// SetWarningHandler sets the function told of partial responses and API
// warnings by every function in this package that does not return a
// ResponseInfo itself. The handler may be called from several goroutines at
// once. A nil handler drops what the API said.
//
// The default is LogWarnings.
func SetWarningHandler(handler WarningHandler) {
	warningHandlerMu.Lock()
	defer warningHandlerMu.Unlock()
	warningHandler = handler
}

// LogWarnings is the default WarningHandler. It logs each warning, and a
// partial response that came without one, with the default slog logger at
// the Warn level.
func LogWarnings(url string, info ResponseInfo) {
	for _, warning := range info.Warnings {
		slog.Warn("Databento: "+warning, "url", url, "partial", info.Partial)
	}
	if info.Partial && len(info.Warnings) == 0 {
		slog.Warn("Databento: the response holds only part of what was asked for (HTTP 206 Partial Content)", "url", url, "partial", true)
	}
}

// reportResponseInfo passes on what the API said to the warning handler.
func reportResponseInfo(url string, info ResponseInfo) {
	if !info.said() {
		return
	}
	warningHandlerMu.RLock()
	handler := warningHandler
	warningHandlerMu.RUnlock()
	if handler != nil {
		handler(url, info)
	}
}
