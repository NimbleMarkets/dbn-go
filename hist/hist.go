// Copyright (c) 2024 Neomantra Corp

package dbn_hist

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// A **half**-closed date interval with an inclusive start date and an exclusive end date.
type DateRange struct {
	// The start date (inclusive).
	Start time.Time `json:"start"`
	// The end date (exclusive).
	End time.Time `json:"end"`
}

type RequestError struct {
	Case       string `json:"case"`
	Message    string `json:"message"`
	StatusCode int    `json:"status_code"`
	Docs       string `json:"docs,omitempty"`
	Payload    string `json:"payload,omitempty"`
}

type RequestErrorResp struct {
	Detail RequestError `json:"detail"`
}

//////////////////////////////////////////////////////////////////////////////

// newHTTPClient returns an HTTP client whose transport gives up on a server
// that does not send response headers within headerTimeout.
func newHTTPClient(headerTimeout time.Duration) *http.Client {
	var transport *http.Transport
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaultTransport.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.ResponseHeaderTimeout = headerTimeout
	return &http.Client{Transport: transport}
}

// responseHeaderTimeout bounds how long a request waits for the server to
// start responding. There is deliberately no overall Client.Timeout, so large
// GetRange downloads are not cut off; dial and TLS handshake timeouts come
// from http.DefaultTransport.
const responseHeaderTimeout = 100 * time.Second

// httpClient is shared by all Databento HTTP requests.
var httpClient = newHTTPClient(responseHeaderTimeout)

//////////////////////////////////////////////////////////////////////////////

// databentoGetRequest makes a GET request and returns the body of a response
// that served data. What the API said besides goes to the warning handler.
func databentoGetRequest(urlStr string, apiKey string) ([]byte, error) {
	apiUrl, err := url.Parse(urlStr)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("GET", apiUrl.String(), nil)
	if err != nil {
		return nil, err
	}
	body, info, err := databentoDo(req, apiKey)
	reportResponseInfo(apiUrl.String(), info)
	return body, err
}

// databentoDo sends req with the API key and reads the whole response. It
// returns the body of a response that served data, and what the API said of
// any response it got. A response of any other status is an error that holds
// the body.
func databentoDo(req *http.Request, apiKey string) ([]byte, ResponseInfo, error) {
	auth := base64.StdEncoding.EncodeToString([]byte(apiKey + ":"))
	req.Header.Add("Authorization", "Basic "+auth)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, ResponseInfo{}, err
	}
	defer resp.Body.Close()
	info := responseInfo(resp)

	badStatusCode := !servedData(resp.StatusCode)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if badStatusCode {
			return nil, info, fmt.Errorf("HTTP %d %s %s %w", resp.StatusCode, resp.Status, string(body), err)
		}
		return nil, info, err
	}

	if badStatusCode {
		return nil, info, fmt.Errorf("HTTP %d %s %s", resp.StatusCode, resp.Status, string(body))
	}

	return body, info, nil
}

//////////////////////////////////////////////////////////////////////////////

// maxErrorBody is how much of an error response is kept for the error message.
const maxErrorBody = 4 << 10

// databentoPostFormStream posts the form and copies a response that served
// data to w as it arrives. It returns the number of bytes written, and what
// the API said of any response it got. An error response is not written to
// w; the start of it becomes the error.
func databentoPostFormStream(urlStr string, apiKey string, form url.Values, accept string, w io.Writer) (int64, ResponseInfo, error) {
	req, err := http.NewRequest("POST", urlStr, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, ResponseInfo{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	auth := base64.StdEncoding.EncodeToString([]byte(apiKey + ":"))
	req.Header.Add("Authorization", "Basic "+auth)

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, ResponseInfo{}, err
	}
	defer resp.Body.Close()
	info := responseInfo(resp)

	if !servedData(resp.StatusCode) {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return 0, info, fmt.Errorf("HTTP %s %s", resp.Status, strings.TrimSpace(string(detail)))
	}
	n, err := io.Copy(w, resp.Body)
	return n, info, err
}

//////////////////////////////////////////////////////////////////////////////

// databentoPostFormRequest posts the form and returns the body of a response
// that served data. What the API said besides goes to the warning handler.
func databentoPostFormRequest(urlStr string, apiKey string, form url.Values, accept string) ([]byte, error) {
	body, info, err := databentoPostForm(urlStr, apiKey, form, accept)
	reportResponseInfo(urlStr, info)
	return body, err
}

// databentoPostForm is databentoPostFormRequest, returning what the API said
// in place of reporting it.
func databentoPostForm(urlStr string, apiKey string, form url.Values, accept string) ([]byte, ResponseInfo, error) {
	apiUrl, err := url.Parse(urlStr)
	if err != nil {
		return nil, ResponseInfo{}, err
	}

	formBody := strings.NewReader(form.Encode())
	req, err := http.NewRequest("POST", apiUrl.String(), formBody)
	if err != nil {
		return nil, ResponseInfo{}, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	return databentoDo(req, apiKey)
}
