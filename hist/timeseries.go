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
// When the API can serve only part of what was asked, this returns that part
// without an error, and the warning handler is told: see SetWarningHandler.
// Use GetRangeWithInfo to be told by the call itself.
//
// # Errors
// This function returns an error when it fails to communicate with the Databento API
// or the API indicates there's an issue with the request.
func GetRange(apiKey string, jobParams SubmitJobParams) ([]byte, error) {
	body, info, err := GetRangeWithInfo(apiKey, jobParams)
	reportResponseInfo(timeseriesGetRangeURL, info)
	return body, err
}

// GetRangeWithInfo is GetRange, and also returns what the API said of the
// request: whether the data is only part of what was asked, and its warnings.
// It does not call the warning handler.
func GetRangeWithInfo(apiKey string, jobParams SubmitJobParams) ([]byte, ResponseInfo, error) {
	formData := url.Values{}
	err := jobParams.ApplyToURLValues(&formData)
	if err != nil {
		return nil, ResponseInfo{}, fmt.Errorf("bad params: %w", err)
	}

	body, info, err := databentoPostForm(timeseriesGetRangeURL, apiKey, formData, "application/octet-stream")
	if err != nil {
		return nil, info, fmt.Errorf("failed post request: %w", err)
	}

	return body, info, nil
}

// GetRangeToWriter makes a streaming request for timeseries data from
// Databento and copies the response to w as it arrives, so a large response
// is never held in memory. It returns the number of bytes written.
//
// A response that is an error is not written to w. A response cut short is an
// error, but w has by then received the bytes that did arrive: write to a
// temporary file and keep it only when this returns nil.
//
// When the API can serve only part of what was asked, this writes that part
// without an error, and the warning handler is told: see SetWarningHandler.
// Use GetRangeToWriterWithInfo to be told by the call itself.
//
// # Errors
// This function returns an error when it fails to communicate with the Databento API,
// the API indicates there's an issue with the request, or w fails.
func GetRangeToWriter(apiKey string, jobParams SubmitJobParams, w io.Writer) (int64, error) {
	n, info, err := GetRangeToWriterWithInfo(apiKey, jobParams, w)
	reportResponseInfo(timeseriesGetRangeURL, info)
	return n, err
}

// GetRangeToWriterWithInfo is GetRangeToWriter, and also returns what the API
// said of the request: whether the data is only part of what was asked, and
// its warnings. It does not call the warning handler.
func GetRangeToWriterWithInfo(apiKey string, jobParams SubmitJobParams, w io.Writer) (int64, ResponseInfo, error) {
	formData := url.Values{}
	if err := jobParams.ApplyToURLValues(&formData); err != nil {
		return 0, ResponseInfo{}, fmt.Errorf("bad params: %w", err)
	}
	n, info, err := databentoPostFormStream(timeseriesGetRangeURL, apiKey, formData, "application/octet-stream", w)
	if err != nil {
		return n, info, fmt.Errorf("get_range: %w", err)
	}
	return n, info, nil
}
