// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A forced fetch_range and an ordinary one for the same query must share one
// download: otherwise the same data is billed twice.
func TestSharedFetch_ForcedAndOrdinaryShareOneDownload(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second bool // force flags, in arrival order
	}{
		{"forced then ordinary", true, false},
		{"ordinary then forced", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			var fetches atomic.Int32
			var published atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})

			// The cache is empty until a fetch publishes the data, and a
			// forced request does not accept a cache hit.
			lookup := func(force bool) func() (string, bool, error) {
				return func() (string, bool, error) {
					if published.Load() && !force {
						return "cache_hit", true, nil
					}
					return "", false, nil
				}
			}
			fetch := func() (string, error) {
				if fetches.Add(1) == 1 {
					close(entered)
				}
				<-release
				published.Store(true)
				return "cached", nil
			}

			errs := make(chan error, 2)
			go func() { _, err := s.sharedFetch("query", tc.first, lookup(tc.first), fetch); errs <- err }()
			<-entered // the first download is underway
			go func() { _, err := s.sharedFetch("query", tc.second, lookup(tc.second), fetch); errs <- err }()
			time.Sleep(25 * time.Millisecond) // let the second request arrive
			close(release)

			for range 2 {
				if err := <-errs; err != nil {
					t.Fatalf("sharedFetch: %v", err)
				}
			}
			if got := fetches.Load(); got != 1 {
				t.Errorf("the data was fetched %d times, want once", got)
			}
		})
	}
}

// A forced request must fetch. If it arrives while an ordinary request is only
// reading the cache, it cannot take that request's cache hit as its answer.
func TestSharedFetch_ForcedRequestDoesNotSettleForCacheHit(t *testing.T) {
	s := testServer(t)
	var fetches atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})

	slowHit := func() (string, bool, error) {
		close(entered)
		<-release
		return "cache_hit", true, nil
	}
	forcedMiss := func() (string, bool, error) { return "", false, nil }
	fetch := func() (string, error) {
		fetches.Add(1)
		return "cached", nil
	}

	ordinary, forced := make(chan string, 1), make(chan string, 1)
	go func() { text, _ := s.sharedFetch("query", false, slowHit, fetch); ordinary <- text }()
	<-entered // the ordinary request is reading the cache
	go func() { text, _ := s.sharedFetch("query", true, forcedMiss, fetch); forced <- text }()
	time.Sleep(25 * time.Millisecond) // let the forced request arrive
	close(release)

	if got := <-ordinary; got != "cache_hit" {
		t.Errorf("ordinary request got %q, want cache_hit", got)
	}
	if got := <-forced; got != "cached" {
		t.Errorf("forced request got %q, want a fresh fetch", got)
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("the data was fetched %d times, want once", got)
	}
}

func TestSharedFetch_ReturnsLookupError(t *testing.T) {
	s := testServer(t)
	failure := errors.New("cannot read cache")
	lookup := func() (string, bool, error) { return "", false, failure }
	fetch := func() (string, error) {
		t.Error("fetched after a failed lookup")
		return "", nil
	}
	for _, force := range []bool{false, true} {
		if _, err := s.sharedFetch("query", force, lookup, fetch); !errors.Is(err, failure) {
			t.Errorf("force=%v: got %v, want the lookup error", force, err)
		}
	}
}

func TestFetchKey(t *testing.T) {
	const path = "/cache/XNAS.ITCH/trades/AAPL__raw_symbol__instrument_id__20201228T010000+0100__20201229T010000+0100.parquet"
	start := time.Date(2020, 12, 28, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	base := CacheManifest{Symbols: []string{"AAPL"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28T01:00:00+01:00", End: "2020-12-29T01:00:00+01:00"}
	key := fetchKey(path, base, start, end)

	// Another spelling of the same instants names the same file and query.
	respelled := base
	respelled.Start, respelled.End = "2020-12-28T01:00:00+0100", "2020-12-29T01:00:00+0100"
	if got := fetchKey(path, respelled, start.In(time.FixedZone("", 3600)), end); got != key {
		t.Errorf("respelled query has key %q, want %q", got, key)
	}

	// A truncated file name can be shared by different symbol lists.
	otherSymbols := base
	otherSymbols.Symbols = []string{"MSFT"}
	if fetchKey(path, otherSymbols, start, end) == key {
		t.Error("different symbols share a key")
	}
	if fetchKey(path, base, start.Add(time.Hour), end) == key {
		t.Error("different start times share a key")
	}
	if fetchKey(path+"x", base, start, end) == key {
		t.Error("different cache files share a key")
	}
}
