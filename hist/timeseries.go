// Copyright (C) 2024 Neomantra Corp

package dbn_hist

import (
	"fmt"
	"io"
	"net/url"
)

// Databento Time Series API:
//  https://databento.com/docs/api-reference-historical/timeseries/timeseries-get-range?historical=http&live=python

///////////////////////////////////////////////////////////////////////////////

// timeseriesGetRangeURL is the timeseries.get_range endpoint. Tests point it
// at a local server.
var timeseriesGetRangeURL = "https://hist.databento.com/v0/timeseries.get_range"

// GetRange makes a streaming request for timeseries data from Databento.
//
// This method returns the byte array of the DBN stream, holding all of it in
// memory. Use GetRangeToWriter for a response too large for that.
//
// # Errors
// This function returns an error when it fails to communicate with the Databento API
// or the API indicates there's an issue with the request.
func GetRange(apiKey string, jobParams SubmitJobParams) ([]byte, error) {
	formData := url.Values{}
	err := jobParams.ApplyToURLValues(&formData)
	if err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}

	body, err := databentoPostFormRequest(timeseriesGetRangeURL, apiKey, formData, "application/octet-stream")
	if err != nil {
		return nil, fmt.Errorf("failed post request: %w", err)
	}

	return body, nil
}

// GetRangeToWriter makes a streaming request for timeseries data from
// Databento and copies the response to w as it arrives, so a large response
// is never held in memory. It returns the number of bytes written.
//
// A response that is an error is not written to w. A response cut short is an
// error, but w has by then received the bytes that did arrive: write to a
// temporary file and keep it only when this returns nil.
//
// # Errors
// This function returns an error when it fails to communicate with the Databento API,
// the API indicates there's an issue with the request, or w fails.
func GetRangeToWriter(apiKey string, jobParams SubmitJobParams, w io.Writer) (int64, error) {
	formData := url.Values{}
	if err := jobParams.ApplyToURLValues(&formData); err != nil {
		return 0, fmt.Errorf("bad params: %w", err)
	}
	n, err := databentoPostFormStream(timeseriesGetRangeURL, apiKey, formData, "application/octet-stream", w)
	if err != nil {
		return n, fmt.Errorf("get_range: %w", err)
	}
	return n, nil
}
