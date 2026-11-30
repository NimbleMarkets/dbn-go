// Copyright (c) 2026 Neomantra Corp

package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
)

// A listing that comes with an error for some jobs' details still shows the
// jobs, and says how many are missing their details.
func TestJobsPage_ShowsJobsWhenSomeDetailsFailed(t *testing.T) {
	page := NewJobsPage(Config{})
	update := func(msg tea.Msg) {
		t.Helper()
		model, _ := page.Update(msg)
		page = model.(JobsPageModel)
	}
	update(tea.WindowSizeMsg{Width: 200, Height: 50})

	received := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	update(JobsMsg{
		Jobs: []dbn_hist.BatchJob{
			{Id: "XNAS-20260102-AAAAAAAAAA", Dataset: "XNAS.ITCH", State: dbn_hist.JobState_Done, TsReceived: received},
			{Id: "GLBX-20260101-BBBBBBBBBB", State: dbn_hist.JobState_Processing, TsReceived: received.Add(-time.Hour)},
		},
		Error: errors.New("failed to get details of job GLBX-20260101-BBBBBBBBBB: HTTP 500"),
	})

	view := page.View().Content
	// The first job is selected, so its fields also appear in the detail pane.
	// Only the jobs table shows the second job.
	if !strings.Contains(view, "2026-01-02 14:00:00") {
		t.Error("View() does not list the jobs in the table")
	}
	if !strings.Contains(view, "No details for 1 job") {
		t.Error("View() does not report the job without details")
	}

	// A later listing with every job's details clears the report.
	update(JobsMsg{Jobs: []dbn_hist.BatchJob{
		{Id: "XNAS-20260102-AAAAAAAAAA", Dataset: "XNAS.ITCH", State: dbn_hist.JobState_Done, TsReceived: received},
	}})
	if strings.Contains(page.View().Content, "No details for") {
		t.Error("View() still reports missing details after a complete listing")
	}
}

// A listing that fails outright shows the error in place of the table.
func TestJobsPage_ShowsErrorWhenListingFails(t *testing.T) {
	page := NewJobsPage(Config{})
	model, _ := page.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	model, _ = model.Update(JobsMsg{Error: errors.New("HTTP 401 bad key")})

	if view := model.(JobsPageModel).View().Content; !strings.Contains(view, "HTTP 401 bad key") {
		t.Error("View() does not show the listing error")
	}
}
