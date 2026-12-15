// Copyright (c) 2026 Neomantra Corp

package mcp_data

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/NimbleMarkets/dbn-go"
	"github.com/NimbleMarkets/dbn-go/internal/mcp_meta"
)

// The operator of a server can say which datasets and schemas fetch_range may
// download, with rules of the form
//
//	DATASET/SCHEMA
//
// where either side may be, or hold, a "*" that stands for any run of
// characters: "*/mbo" is order book events of any dataset, "OPRA.PILLAR/*" is
// everything of one dataset, and "*/ohlcv-*" is every bar.
//
// A request that matches a deny rule is refused. When there are allow rules,
// a request that matches none of them is refused too. A deny rule wins over
// an allow rule.
//
// The rules bound what is downloaded, which is what is billed. They do not
// hide what the cache already holds.

// fetchRule is one rule: a pattern for the dataset and one for the schema.
type fetchRule struct {
	dataset string // upper case, as datasets are named
	schema  string // lower case, as schemas are named
}

func (r fetchRule) String() string { return r.dataset + "/" + r.schema }

func (r fetchRule) matches(dataset, schema string) bool {
	return wildcardMatch(r.dataset, strings.ToUpper(dataset)) && wildcardMatch(r.schema, strings.ToLower(schema))
}

// fetchRules are the operator's rules for fetch_range. The zero value has
// none, and allows everything.
type fetchRules struct {
	allow []fetchRule
	deny  []fetchRule
}

// rulePartChars are the characters of one side of a rule: those of a dataset
// or schema name, and the wildcard.
var rulePartChars = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

// newFetchRules parses the operator's allow and deny rules. A rule that could
// never apply is an error: a deny rule that names no schema would deny
// nothing, and nobody would know.
func newFetchRules(allow, deny []string) (fetchRules, error) {
	var rules fetchRules
	for _, text := range allow {
		rule, err := parseFetchRule(text)
		if err != nil {
			return fetchRules{}, fmt.Errorf("--allow %q: %w", text, err)
		}
		rules.allow = append(rules.allow, rule)
	}
	for _, text := range deny {
		rule, err := parseFetchRule(text)
		if err != nil {
			return fetchRules{}, fmt.Errorf("--deny %q: %w", text, err)
		}
		rules.deny = append(rules.deny, rule)
	}
	return rules, nil
}

// CheckFetchRules returns an error for an allow or deny rule that could never
// apply, so that a command can refuse to start with one.
func CheckFetchRules(allow, deny []string) error {
	_, err := newFetchRules(allow, deny)
	return err
}

func parseFetchRule(text string) (fetchRule, error) {
	dataset, schema, ok := strings.Cut(strings.TrimSpace(text), "/")
	if !ok || dataset == "" || schema == "" || strings.Contains(schema, "/") {
		return fetchRule{}, fmt.Errorf("a rule is DATASET/SCHEMA, such as */mbo or GLBX.MDP3/*")
	}
	if !rulePartChars.MatchString(dataset) || strings.Trim(dataset, "._-") == "" {
		return fetchRule{}, fmt.Errorf("%q is not a dataset or a pattern for one", dataset)
	}
	if !rulePartChars.MatchString(schema) {
		return fetchRule{}, fmt.Errorf("%q is not a schema or a pattern for one", schema)
	}
	rule := fetchRule{dataset: strings.ToUpper(dataset), schema: strings.ToLower(schema)}

	known := false
	for _, name := range mcp_meta.ValidSchemas {
		if wildcardMatch(rule.schema, name) {
			known = true
			break
		}
	}
	if !known {
		return fetchRule{}, fmt.Errorf("%q matches no schema; the schemas are %s", schema, strings.Join(mcp_meta.ValidSchemas, ", "))
	}
	return rule, nil
}

// empty reports whether there are no rules.
func (r fetchRules) empty() bool { return len(r.allow) == 0 && len(r.deny) == 0 }

// check returns nil when the rules let fetch_range download a schema of a
// dataset, and otherwise an error that says which rule is in the way. The
// error is read by the model that asked, so it says what to do about it.
func (r fetchRules) check(dataset, schema string) error {
	const advice = "Tell the user rather than retrying; only the operator of this server can change it. Data already in the cache can still be queried."
	for _, rule := range r.deny {
		if rule.matches(dataset, schema) {
			return fmt.Errorf("fetch_range is not allowed for %s/%s: the operator of this server denies it (--deny %s). %s",
				strings.ToUpper(dataset), strings.ToLower(schema), rule, advice)
		}
	}
	if len(r.allow) == 0 {
		return nil
	}
	for _, rule := range r.allow {
		if rule.matches(dataset, schema) {
			return nil
		}
	}
	return fmt.Errorf("fetch_range is not allowed for %s/%s: the operator of this server allows only %s (--allow). %s",
		strings.ToUpper(dataset), strings.ToLower(schema), joinRules(r.allow), advice)
}

// describe returns a sentence or two on what the rules allow and deny, for
// the description of fetch_range, or nothing when there are no rules.
func (r fetchRules) describe() string {
	var parts []string
	if len(r.allow) > 0 {
		parts = append(parts, "This server allows fetch_range only for these datasets and schemas (DATASET/SCHEMA, * is any): "+joinRules(r.allow)+".")
	}
	if len(r.deny) > 0 {
		parts = append(parts, "This server denies fetch_range for these datasets and schemas (DATASET/SCHEMA, * is any): "+joinRules(r.deny)+".")
	}
	return strings.Join(parts, " ")
}

// unknownDatasets returns the datasets that rules name in full and that this
// build does not know. Such a rule still applies, since Databento adds
// datasets, but the name may be a slip.
func (r fetchRules) unknownDatasets() []string {
	var unknown []string
	for _, rule := range append(append([]fetchRule(nil), r.allow...), r.deny...) {
		if strings.Contains(rule.dataset, "*") {
			continue
		}
		if _, err := dbn.DatasetFromString(rule.dataset); err != nil {
			unknown = append(unknown, rule.dataset)
		}
	}
	return unknown
}

func joinRules(rules []fetchRule) string {
	texts := make([]string, len(rules))
	for i, rule := range rules {
		texts[i] = rule.String()
	}
	return strings.Join(texts, ", ")
}

// wildcardMatch reports whether name matches pattern, in which each "*"
// stands for any run of characters, an empty one included.
func wildcardMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(name, part)
		if i < 0 {
			return false
		}
		name = name[i+len(part):]
	}
	return strings.HasSuffix(name, last)
}
