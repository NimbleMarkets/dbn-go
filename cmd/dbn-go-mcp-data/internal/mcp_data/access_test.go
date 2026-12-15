// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"context"
	"strings"
	"testing"

	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
	"github.com/mark3labs/mcp-go/mcp"
)

func mustFetchRules(t *testing.T, allow, deny []string) fetchRules {
	t.Helper()
	rules, err := newFetchRules(allow, deny)
	if err != nil {
		t.Fatalf("newFetchRules(%v, %v): %v", allow, deny, err)
	}
	return rules
}

// With no rules, every dataset and schema may be fetched.
func TestFetchRules_NoneAllowsEverything(t *testing.T) {
	rules := mustFetchRules(t, nil, nil)
	if err := rules.check("GLBX.MDP3", "mbo"); err != nil {
		t.Errorf("no rules: %v", err)
	}
	if !rules.empty() {
		t.Error("no rules is not empty")
	}
}

// A deny rule refuses what it matches and nothing else. Either side of a rule
// may be, or hold, a wildcard.
func TestFetchRules_Deny(t *testing.T) {
	tests := []struct {
		rule            string
		dataset, schema string
		denied          bool
	}{
		{"*/mbo", "GLBX.MDP3", "mbo", true},
		{"*/mbo", "XNAS.ITCH", "mbo", true},
		{"*/mbo", "GLBX.MDP3", "mbp-1", false},
		{"OPRA.PILLAR/*", "OPRA.PILLAR", "trades", true},
		{"OPRA.PILLAR/*", "GLBX.MDP3", "trades", false},
		{"GLBX.MDP3/mbp-10", "GLBX.MDP3", "mbp-10", true},
		{"GLBX.MDP3/mbp-10", "GLBX.MDP3", "mbp-1", false},
		{"GLBX.MDP3/mbp-10", "XNAS.ITCH", "mbp-10", false},
		{"*/mbp-*", "XNAS.ITCH", "mbp-1", true},
		{"*/mbp-*", "XNAS.ITCH", "mbp-10", true},
		{"*/mbp-*", "XNAS.ITCH", "mbo", false},
		{"XNAS.*/trades", "XNAS.ITCH", "trades", true},
		{"XNAS.*/trades", "XNAS.BASIC", "trades", true},
		{"XNAS.*/trades", "XNYS.PILLAR", "trades", false},
		{"*/*", "GLBX.MDP3", "ohlcv-1d", true},
		// A wildcard at the start, in the middle, and more than one.
		{"*.ITCH/trades", "XNAS.ITCH", "trades", true},
		{"*.ITCH/trades", "XNAS.BASIC", "trades", false},
		{"*/ohlcv-*d", "GLBX.MDP3", "ohlcv-1d", true},
		{"*/ohlcv-*d", "GLBX.MDP3", "ohlcv-1h", false},
		{"X*S.*TCH/*", "XNAS.ITCH", "mbo", true},
		{"X*S.*TCH/*", "XNYS.PILLAR", "mbo", false},
		{"X*S.*TCH/*", "XNAS.ITCHY", "mbo", false},
		{"*/*b*-1*", "XNAS.ITCH", "mbp-10", true},
		{"*/*b*-1*", "XNAS.ITCH", "bbo-1s", true},
		{"*/*b*-1*", "XNAS.ITCH", "ohlcv-1s", false},
		// A rule is written in any case; names are matched whole.
		{"glbx.mdp3/MBO", "GLBX.MDP3", "mbo", true},
		{"GLBX.MDP3/mbo", "glbx.mdp3", "MBO", true},
		{"GLBX/mbo", "GLBX.MDP3", "mbo", false},
		{"*/ohlcv-1", "GLBX.MDP3", "ohlcv-1d", false},
	}
	for _, tt := range tests {
		rules, err := newFetchRules(nil, []string{tt.rule})
		if tt.rule == "*/ohlcv-1" {
			// Names no schema, so it is refused when the server starts.
			if err == nil {
				t.Errorf("rule %q was accepted", tt.rule)
			}
			continue
		}
		if err != nil {
			t.Errorf("rule %q: %v", tt.rule, err)
			continue
		}
		err = rules.check(tt.dataset, tt.schema)
		if denied := err != nil; denied != tt.denied {
			t.Errorf("deny %q, %s/%s: denied=%v (%v), want %v", tt.rule, tt.dataset, tt.schema, denied, err, tt.denied)
		}
	}
}

// With allow rules, only what one of them matches may be fetched.
func TestFetchRules_Allow(t *testing.T) {
	rules := mustFetchRules(t, []string{"GLBX.MDP3/ohlcv-*", "XNAS.ITCH/trades"}, nil)
	for _, ok := range [][2]string{{"GLBX.MDP3", "ohlcv-1d"}, {"GLBX.MDP3", "ohlcv-1s"}, {"XNAS.ITCH", "trades"}} {
		if err := rules.check(ok[0], ok[1]); err != nil {
			t.Errorf("%s/%s: %v", ok[0], ok[1], err)
		}
	}
	for _, no := range [][2]string{{"GLBX.MDP3", "trades"}, {"XNAS.ITCH", "ohlcv-1d"}, {"OPRA.PILLAR", "mbo"}} {
		if err := rules.check(no[0], no[1]); err == nil {
			t.Errorf("%s/%s was allowed", no[0], no[1])
		}
	}
}

// A deny rule wins over an allow rule.
func TestFetchRules_DenyWinsOverAllow(t *testing.T) {
	rules := mustFetchRules(t, []string{"GLBX.MDP3/*"}, []string{"*/mbo"})
	if err := rules.check("GLBX.MDP3", "trades"); err != nil {
		t.Errorf("GLBX.MDP3/trades: %v", err)
	}
	if err := rules.check("GLBX.MDP3", "mbo"); err == nil {
		t.Error("GLBX.MDP3/mbo was allowed")
	}
	if err := rules.check("XNAS.ITCH", "trades"); err == nil {
		t.Error("XNAS.ITCH/trades was allowed")
	}
}

// A refusal says which rule refused, and that only the operator can change
// it, so that a model tells its user and does not try again.
func TestFetchRules_RefusalSaysWhy(t *testing.T) {
	rules := mustFetchRules(t, []string{"GLBX.MDP3/*", "XNAS.ITCH/trades"}, []string{"*/mbo"})

	err := rules.check("GLBX.MDP3", "mbo")
	if err == nil {
		t.Fatal("GLBX.MDP3/mbo was allowed")
	}
	for _, want := range []string{"GLBX.MDP3/mbo", "--deny */mbo", "operator", "rather than retrying"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("denial %q does not say %q", err, want)
		}
	}

	err = rules.check("OPRA.PILLAR", "trades")
	if err == nil {
		t.Fatal("OPRA.PILLAR/trades was allowed")
	}
	for _, want := range []string{"OPRA.PILLAR/trades", "--allow", "GLBX.MDP3/*", "XNAS.ITCH/trades", "operator", "rather than retrying"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not say %q", err, want)
		}
	}
}

// A rule that could never apply is an error when the server starts. A deny
// rule with a mistyped schema would otherwise deny nothing, in silence.
func TestFetchRules_RefusesARuleThatIsNotOne(t *testing.T) {
	for _, rule := range []string{
		"",                // nothing
		"mbo",             // no dataset
		"GLBX.MDP3",       // no schema
		"GLBX.MDP3/",      // no schema
		"/mbo",            // no dataset
		"GLBX.MDP3/mbo/x", // too many parts
		"GLBX.MDP3/mbp1",  // not a schema
		"GLBX.MDP3/ohlcv", // not a schema
		"*/mixed",         // not a schema that is fetched
		"GLBX MDP3/mbo",   // not a dataset name
		"GLBX.MDP3/mb?",   // only * is a wildcard
		"../*",            // not a dataset name
	} {
		if _, err := newFetchRules(nil, []string{rule}); err == nil {
			t.Errorf("deny rule %q was accepted", rule)
		}
		if _, err := newFetchRules([]string{rule}, nil); err == nil {
			t.Errorf("allow rule %q was accepted", rule)
		}
	}
}

// A rule that names a dataset this build does not know still applies:
// Databento adds datasets. It is reported, as it may be a slip.
func TestFetchRules_UnknownDatasets(t *testing.T) {
	rules := mustFetchRules(t, []string{"GLBX.MDP3/*", "XNAS.ITHC/trades"}, []string{"NEW.DATASET/*", "XNAS.*/mbo", "*/mbo"})
	got := strings.Join(rules.unknownDatasets(), ",")
	if got != "XNAS.ITHC,NEW.DATASET" {
		t.Errorf("unknownDatasets: got %q, want XNAS.ITHC,NEW.DATASET", got)
	}
	if err := rules.check("NEW.DATASET", "trades"); err == nil {
		t.Error("NEW.DATASET/trades was allowed")
	}
}

// Rules are trimmed and listed as given, for the tool's description.
func TestFetchRules_Describe(t *testing.T) {
	if got := mustFetchRules(t, nil, nil).describe(); got != "" {
		t.Errorf("no rules: %q", got)
	}
	got := mustFetchRules(t, []string{" GLBX.MDP3/* "}, []string{"*/mbo", "*/mbp-10"}).describe()
	for _, want := range []string{"GLBX.MDP3/*", "*/mbo", "*/mbp-10", "allows", "denies"} {
		if !strings.Contains(got, want) {
			t.Errorf("describe %q does not say %q", got, want)
		}
	}
}

// fetch_range refuses to download what a rule denies, before it asks
// Databento anything: the request below has an API key that is not one, and
// nothing answers for it here.
func TestFetchRange_RefusesWhatARuleDenies(t *testing.T) {
	s := testServer(t)
	s.Server = mcp_meta.NewServer("not-a-key", s.Logger)
	s.rules = mustFetchRules(t, nil, []string{"*/mbo"})

	req := mcp.CallToolRequest{}
	req.Params.Name = "fetch_range"
	req.Params.Arguments = map[string]any{
		"dataset": "GLBX.MDP3",
		"schema":  "mbo",
		"symbols": "ESH1",
		"start":   "2020-12-28",
		"end":     "2020-12-29",
	}
	res, err := s.fetchRangeHandler(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("fetch_range of a denied schema succeeded: %+v", res.Content)
	}
	text := res.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "--deny */mbo") {
		t.Errorf("fetch_range refused, but not by the rule: %q", text)
	}
}

// The rules bound what is downloaded, not what is read: a request for data
// the cache already holds is answered from the cache, whatever the rules.
func TestFetchRange_ServesTheCacheWhateverTheRules(t *testing.T) {
	s := testServer(t)
	s.Server = mcp_meta.NewServer("not-a-key", s.Logger)
	s.rules = mustFetchRules(t, []string{"XNAS.ITCH/trades"}, []string{"*/mbo"})

	m := CacheManifest{Symbols: []string{"ESH1"}, StypeIn: "raw_symbol", StypeOut: "instrument_id", Start: "2020-12-28", End: "2020-12-29"}
	path := s.cacheParquetPath("GLBX.MDP3", "mbo", "ESH1", m.StypeIn, m.StypeOut, m.Start, m.End)
	if err := s.writeCacheParquet("../../../../tests/data/test_data.mbo.v3.dbn.zst", true, path, &m); err != nil {
		t.Fatal(err)
	}
	initTestCache(t, s)

	req := mcp.CallToolRequest{}
	req.Params.Name = "fetch_range"
	req.Params.Arguments = map[string]any{
		"dataset": "GLBX.MDP3",
		"schema":  "mbo",
		"symbols": "ESH1",
		"start":   "2020-12-28",
		"end":     "2020-12-29",
	}
	res, err := s.fetchRangeHandler(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `"status":"cache_hit"`) {
		t.Errorf("fetch_range of cached data under a deny rule: %q", text)
	}
}

// A model is told the rules in the description of fetch_range, and is told
// nothing of rules when there are none.
func TestFetchRangeDescriptionGivesTheRules(t *testing.T) {
	s := testServer(t)
	if got := s.fetchRangeDescription(); strings.Contains(got, "allows") || strings.Contains(got, "denies") {
		t.Errorf("a server with no rules describes some: %q", got)
	}
	s.rules = mustFetchRules(t, []string{"GLBX.MDP3/*"}, []string{"*/mbo"})
	got := s.fetchRangeDescription()
	for _, want := range []string{"allows fetch_range only for", "GLBX.MDP3/*", "denies fetch_range for", "*/mbo"} {
		if !strings.Contains(got, want) {
			t.Errorf("description %q does not say %q", got, want)
		}
	}
}

// A server is not made with a rule that could never apply.
func TestNewServerRefusesABadRule(t *testing.T) {
	logger := testServer(t).Logger
	if _, err := NewServer(ServerConfig{Deny: []string{"*/mbp1"}}, logger); err == nil {
		t.Error("a server was made with a deny rule that names no schema")
	}
	s, err := NewServer(ServerConfig{Allow: []string{"GLBX.MDP3/*"}, Deny: []string{"*/mbo"}}, logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.rules.check("GLBX.MDP3", "mbo"); err == nil {
		t.Error("the server's rules allow what was denied")
	}
}
