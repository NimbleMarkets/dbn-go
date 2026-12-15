// Copyright (c) 2026 Neomantra Corp

package mcp_meta

import (
	"slices"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
)

// The schema a tool takes is one of ValidSchemas, so a schema the library
// knows and the list lacks cannot be asked for at all.
func TestValidSchemasAreAllOfThem(t *testing.T) {
	for schema := dbn.Schema(0); schema < 64; schema++ {
		name := schema.String()
		if name == "" || name == "mixed" {
			continue // not a schema to ask for
		}
		if !slices.Contains(ValidSchemas, name) {
			t.Errorf("ValidSchemas lacks %s", name)
		}
	}
	for _, name := range ValidSchemas {
		if _, err := dbn.SchemaFromString(name); err != nil {
			t.Errorf("ValidSchemas has %q, which is not a schema: %v", name, err)
		}
	}
}
