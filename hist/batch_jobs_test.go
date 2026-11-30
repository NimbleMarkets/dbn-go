//go:build !integration

// Copyright (c) 2026 Neomantra Corp

package dbn_hist

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	dbn "github.com/NimbleMarkets/dbn-go"
)

const testJobsKey = "db-test-jobs-key"

// The short form that batch.list_jobs returns: only id, state, and ts_received.
const shortJobsJSON = `[
	{"id": "GLBX-20260102-AAAAAAAAAA", "state": "processing", "ts_received": "2026-01-02T15:51:19.251582000Z"},
	{"id": "XNAS-20260101-BBBBBBBBBB", "state": "done", "ts_received": "2026-01-01T23:00:04.095538123Z"}
]`

// jobDetailsJSON is a batch.get_job_details response for the job id.
func jobDetailsJSON(id, dataset string) string {
	return fmt.Sprintf(`{
		"id": %q,
		"user_id": "test_user",
		"cost_usd": 10.50,
		"dataset": %q,
		"symbols": "TSLA",
		"stype_in": "raw_symbol",
		"stype_out": "instrument_id",
		"schema": "trades",
		"start": "2023-06-14T00:00:00.000000000Z",
		"end": "2023-06-17T00:00:00.000000000Z",
		"limit": null,
		"encoding": "dbn",
		"compression": "zstd",
		"pretty_px": false,
		"pretty_ts": false,
		"map_symbols": false,
		"split_symbols": false,
		"split_duration": "day",
		"split_size": null,
		"delivery": "download",
		"state": "done",
		"ts_received": "2023-07-19T23:00:04.095538123Z",
		"ts_queued": "2023-07-19T23:00:08.095538123Z",
		"ts_process_start": "2023-07-19T23:01:04.000000000Z",
		"ts_process_done": "2023-07-19T23:02:04.000000000Z",
		"ts_expiration": "2023-08-19T23:00:00.000000000Z",
		"progress": 100
	}`, id, dataset)
}

// fakeJobsServer serves batch.list_jobs and batch.get_job_details.
type fakeJobsServer struct {
	mu       sync.Mutex
	list     string            // the batch.list_jobs body
	details  map[string]string // job ID -> batch.get_job_details body
	requests []*http.Request
}

// newFakeJobsServer starts the server and points the package HTTP client at it.
// A job with no entry in details gets an HTTP 500 from batch.get_job_details.
func newFakeJobsServer(t *testing.T, list string, details map[string]string) *fakeJobsServer {
	t.Helper()
	s := &fakeJobsServer{list: list, details: details}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r)
		s.mu.Unlock()
		if user, _, ok := r.BasicAuth(); !ok || user != testJobsKey {
			http.Error(w, "bad key", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v0/batch.list_jobs":
			_, _ = w.Write([]byte(s.list))
		case "/v0/batch.get_job_details":
			body, ok := s.details[r.URL.Query().Get("job_id")]
			if !ok {
				http.Error(w, "details unavailable", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	routeHTTPClientTo(t, server)
	return s
}

// detailRequests lists the job IDs asked of batch.get_job_details.
func (s *fakeJobsServer) detailRequests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, r := range s.requests {
		if r.URL.Path == "/v0/batch.get_job_details" {
			ids = append(ids, r.URL.Query().Get("job_id"))
		}
	}
	return ids
}

func TestGetJobDetails_DecodesTheRequestedJob(t *testing.T) {
	const jobID = "XNAS-20260101-BBBBBBBBBB"
	newFakeJobsServer(t, "[]", map[string]string{jobID: jobDetailsJSON(jobID, "XNAS.ITCH")})

	job, err := GetJobDetails(testJobsKey, jobID)
	if err != nil {
		t.Fatalf("GetJobDetails: %v", err)
	}
	if job.Id != jobID || job.Dataset != "XNAS.ITCH" || job.State != JobState_Done {
		t.Errorf("got id %q dataset %q state %q", job.Id, job.Dataset, job.State)
	}
	if job.Schema != dbn.Schema_Trades || job.Encoding != dbn.Encoding_Dbn || job.Symbols != "TSLA" {
		t.Errorf("got schema %v encoding %v symbols %q", job.Schema, job.Encoding, job.Symbols)
	}
	if job.Progress == nil || *job.Progress != 100 {
		t.Errorf("got progress %v, want 100", job.Progress)
	}
}

func TestGetJobDetails_ReportsAPIError(t *testing.T) {
	newFakeJobsServer(t, "[]", nil)

	job, err := GetJobDetails(testJobsKey, "GLBX-20260102-AAAAAAAAAA")
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("got job %v, err %v; want an HTTP 500 error", job, err)
	}
}

// batch.list_jobs returns only the short form of each job. ListJobs decodes it
// into BatchJob values with the remaining fields unset.
func TestListJobs_DecodesShortForm(t *testing.T) {
	newFakeJobsServer(t, shortJobsJSON, nil)

	jobs, err := ListJobs(testJobsKey, "", time.Time{})
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(jobs))
	}
	want := time.Date(2026, 1, 2, 15, 51, 19, 251582000, time.UTC)
	if jobs[0].Id != "GLBX-20260102-AAAAAAAAAA" || jobs[0].State != JobState_Processing || !jobs[0].TsReceived.Equal(want) {
		t.Errorf("got id %q state %q received %v", jobs[0].Id, jobs[0].State, jobs[0].TsReceived)
	}
	if jobs[0].Dataset != "" || jobs[0].Progress != nil {
		t.Errorf("short job has dataset %q progress %v, want them unset", jobs[0].Dataset, jobs[0].Progress)
	}
}

func TestListJobsWithDetails_FillsInShortJobs(t *testing.T) {
	const first, second = "GLBX-20260102-AAAAAAAAAA", "XNAS-20260101-BBBBBBBBBB"
	s := newFakeJobsServer(t, shortJobsJSON, map[string]string{
		first:  jobDetailsJSON(first, "GLBX.MDP3"),
		second: jobDetailsJSON(second, "XNAS.ITCH"),
	})

	jobs, err := ListJobsWithDetails(testJobsKey, "", time.Time{})
	if err != nil {
		t.Fatalf("ListJobsWithDetails: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(jobs))
	}
	// The listing's order is kept, whichever details request finishes first.
	if jobs[0].Id != first || jobs[0].Dataset != "GLBX.MDP3" {
		t.Errorf("job 0: got id %q dataset %q", jobs[0].Id, jobs[0].Dataset)
	}
	if jobs[1].Id != second || jobs[1].Dataset != "XNAS.ITCH" {
		t.Errorf("job 1: got id %q dataset %q", jobs[1].Id, jobs[1].Dataset)
	}
	if got := s.detailRequests(); len(got) != 2 {
		t.Errorf("got details requests %v, want one per job", got)
	}
}

// If batch.list_jobs returns full job descriptions, they are used as they are.
func TestListJobsWithDetails_DoesNotRefetchFullJobs(t *testing.T) {
	const jobID = "XNAS-20260101-BBBBBBBBBB"
	s := newFakeJobsServer(t, "["+jobDetailsJSON(jobID, "XNAS.ITCH")+"]", nil)

	jobs, err := ListJobsWithDetails(testJobsKey, "", time.Time{})
	if err != nil {
		t.Fatalf("ListJobsWithDetails: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Dataset != "XNAS.ITCH" {
		t.Fatalf("got jobs %+v", jobs)
	}
	if got := s.detailRequests(); len(got) != 0 {
		t.Errorf("got details requests %v, want none", got)
	}
}

// A job whose details cannot be fetched stays in the result in its short form,
// and the error names it.
func TestListJobsWithDetails_KeepsShortJobWhenDetailsFail(t *testing.T) {
	const failing, working = "GLBX-20260102-AAAAAAAAAA", "XNAS-20260101-BBBBBBBBBB"
	newFakeJobsServer(t, shortJobsJSON, map[string]string{
		working: jobDetailsJSON(working, "XNAS.ITCH"),
	})

	jobs, err := ListJobsWithDetails(testJobsKey, "", time.Time{})
	if err == nil || !strings.Contains(err.Error(), failing) {
		t.Fatalf("got err %v, want one naming %s", err, failing)
	}
	if len(jobs) != 2 {
		t.Fatalf("got %d jobs, want 2", len(jobs))
	}
	if jobs[0].Id != failing || jobs[0].State != JobState_Processing || jobs[0].Dataset != "" {
		t.Errorf("job 0: got id %q state %q dataset %q, want the short form", jobs[0].Id, jobs[0].State, jobs[0].Dataset)
	}
	if jobs[1].Id != working || jobs[1].Dataset != "XNAS.ITCH" {
		t.Errorf("job 1: got id %q dataset %q", jobs[1].Id, jobs[1].Dataset)
	}
}
