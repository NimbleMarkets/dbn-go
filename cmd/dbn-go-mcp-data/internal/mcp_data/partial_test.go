// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"testing"

	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/mark3labs/mcp-go/mcp"
)

const partialRangeWarning = "Warning: no data for part of the range asked for"

func barsRequest() mcp.CallToolRequest {
	request := mcp.CallToolRequest{}
	request.Params.Name = "fetch_range"
	request.Params.Arguments = map[string]any{
		"dataset": "GLBX.MDP3",
		"schema":  "ohlcv-1s",
		"symbols": "ESH1",
		"start":   "2020-12-28",
		"end":     "2020-12-29",
	}
	return request
}

// fetchBars stores the range of barsRequest as if the API had answered with a
// sample file and info, and returns the result a model gets.
func fetchBars(t *testing.T, s *Server, info dbn_hist.ResponseInfo) fetchRangeResult {
	t.Helper()
	p, errResult := mcp_meta.ParseCommonParams(barsRequest())
	if errResult != nil {
		t.Fatalf("ParseCommonParams: %+v", errResult.Content)
	}
	want := CacheManifest{Symbols: p.Symbols, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: p.StartStr, End: p.EndStr, Cost: 0.25}
	path := s.cacheParquetPath(p.Dataset, p.SchemaStr, "ESH1", want.StypeIn, want.StypeOut, want.Start, want.End)
	text, err := s.storeRange(p, "GLBX.MDP3/ohlcv-1s", path, "ESH1", want, false, func(w io.Writer) (dbn_hist.ResponseInfo, error) {
		file, err := os.Open("../../../../tests/data/test_data.ohlcv-1s.v3.dbn.zst")
		if err != nil {
			return dbn_hist.ResponseInfo{}, err
		}
		defer file.Close()
		_, err = io.Copy(w, file)
		return info, err
	})
	if err != nil {
		t.Fatalf("storeRange: %v", err)
	}
	return parseFetchResult(t, text)
}

func parseFetchResult(t *testing.T, text string) fetchRangeResult {
	t.Helper()
	var result fetchRangeResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("result %q: %v", text, err)
	}
	return result
}

// The API can serve only part of a range. The data is good and has been paid
// for, so it is kept, and every answer about it says that it is not all of
// what was asked: the fetch, a later request that the cache answers, and the
// listing of the cache.
func TestFetchRange_SaysThatARangeIsPartial(t *testing.T) {
	s := testServerWithDB(t)
	s.Server = mcp_meta.NewServer("not-a-key", s.Logger)
	warnings := []string{partialRangeWarning}

	fetched := fetchBars(t, s, dbn_hist.ResponseInfo{Partial: true, Warnings: warnings})
	if fetched.Status != "cached" || fetched.RecordCount == 0 {
		t.Errorf("the partial range was not stored: %+v", fetched)
	}
	if !fetched.Partial || !slices.Equal(fetched.Warnings, warnings) {
		t.Errorf("the fetch says partial=%v, warnings %q", fetched.Partial, fetched.Warnings)
	}

	res, err := s.fetchRangeHandler(context.Background(), barsRequest())
	if err != nil {
		t.Fatal(err)
	}
	hit := parseFetchResult(t, res.Content[0].(mcp.TextContent).Text)
	if hit.Status != "cache_hit" {
		t.Fatalf("the second request was not answered from the cache: %+v", hit)
	}
	if !hit.Partial || !slices.Equal(hit.Warnings, warnings) {
		t.Errorf("the cache hit says partial=%v, warnings %q", hit.Partial, hit.Warnings)
	}

	entries := s.listCacheEntries()
	if len(entries) != 1 || len(entries[0].Files) != 1 {
		t.Fatalf("listCacheEntries: %+v", entries)
	}
	if file := entries[0].Files[0]; !file.Partial || !slices.Equal(file.Warnings, warnings) {
		t.Errorf("the listing says partial=%v, warnings %q", file.Partial, file.Warnings)
	}
}

// A complete range says nothing of being partial, in its result or manifest.
func TestFetchRange_CompleteRangeIsNotPartial(t *testing.T) {
	s := testServerWithDB(t)
	fetched := fetchBars(t, s, dbn_hist.ResponseInfo{})
	if fetched.Partial || fetched.Warnings != nil {
		t.Errorf("a complete fetch says partial=%v, warnings %q", fetched.Partial, fetched.Warnings)
	}
}

// A download that breaks off is an error, and leaves nothing in the cache.
func TestFetchRange_BrokenDownloadIsNotStored(t *testing.T) {
	s := testServerWithDB(t)
	p, _ := mcp_meta.ParseCommonParams(barsRequest())
	want := CacheManifest{Symbols: p.Symbols, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: p.StartStr, End: p.EndStr}
	path := s.cacheParquetPath(p.Dataset, p.SchemaStr, "ESH1", want.StypeIn, want.StypeOut, want.Start, want.End)
	_, err := s.storeRange(p, "GLBX.MDP3/ohlcv-1s", path, "ESH1", want, false, func(w io.Writer) (dbn_hist.ResponseInfo, error) {
		_, _ = w.Write([]byte("the start of a file"))
		return dbn_hist.ResponseInfo{}, io.ErrUnexpectedEOF
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("storeRange: got error %v, want the download's", err)
	}
	if entries := s.listCacheEntries(); len(entries) != 0 {
		t.Errorf("a broken download was cached: %+v", entries)
	}
}
