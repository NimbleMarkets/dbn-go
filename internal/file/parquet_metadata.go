// Copyright (c) 2026 Neomantra Corp

package file

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/NimbleMarkets/dbn-go"
)

// metadataJSON returns DBN metadata as the JSON that upstream's encoder
// writes for it, which is what a Parquet file carries under
// "databento:metadata". The fields and their order are upstream's. Timestamps
// and the limit are strings, so that a reader does not round them, and a
// value the metadata does not have is null.
//
// version is the DBN version of the records written. When it is not the
// metadata's own, the records were upgraded, and the JSON describes the
// version they were upgraded to.
func metadataJSON(m *dbn.Metadata, version uint8) string {
	var b strings.Builder
	b.WriteString(`{"version":`)
	b.WriteString(strconv.Itoa(int(version)))
	b.WriteString(`,"dataset":`)
	b.WriteString(jsonString(m.Dataset))

	b.WriteString(`,"schema":`)
	if m.Schema == dbn.Schema_Mixed {
		b.WriteString("null")
	} else {
		b.WriteString(jsonString(m.Schema.String()))
	}

	b.WriteString(`,"start":"`)
	b.WriteString(strconv.FormatUint(m.Start, 10))
	b.WriteString(`","end":`)
	b.WriteString(jsonCount(m.End, m.End != math.MaxUint64))
	b.WriteString(`,"limit":`)
	b.WriteString(jsonCount(m.Limit, true))

	b.WriteString(`,"stype_in":`)
	if m.StypeIn == dbn.SType(math.MaxUint8) {
		b.WriteString("null")
	} else {
		b.WriteString(jsonString(m.StypeIn.String()))
	}
	b.WriteString(`,"stype_out":`)
	b.WriteString(jsonString(m.StypeOut.String()))

	b.WriteString(`,"ts_out":`)
	b.WriteString(strconv.FormatBool(m.TsOut != 0))

	symbolCstrLen := int(m.SymbolCstrLen)
	if version != m.VersionNum && version >= dbn.HeaderVersion2 {
		symbolCstrLen = dbn.MetadataV2_SymbolCstrLen
	}
	b.WriteString(`,"symbol_cstr_len":`)
	b.WriteString(strconv.Itoa(symbolCstrLen))

	// The layout and the intervals belong to DBN version 4.
	b.WriteString(`,"layout":null`)
	for _, list := range []struct {
		key     string
		symbols []string
	}{{"symbols", m.Symbols}, {"partial", m.Partial}, {"not_found", m.NotFound}} {
		b.WriteString(`,"` + list.key + `":[`)
		for i, symbol := range list.symbols {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(jsonString(symbol))
		}
		b.WriteByte(']')
	}

	b.WriteString(`,"mappings":[`)
	for i, mapping := range m.Mappings {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"raw_symbol":`)
		b.WriteString(jsonString(mapping.RawSymbol))
		b.WriteString(`,"intervals":[`)
		for j, interval := range mapping.Intervals {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"start_date":`)
			b.WriteString(strconv.FormatUint(uint64(interval.StartDate), 10))
			b.WriteString(`,"end_date":`)
			b.WriteString(strconv.FormatUint(uint64(interval.EndDate), 10))
			b.WriteString(`,"symbol":`)
			b.WriteString(jsonString(interval.Symbol))
			b.WriteByte('}')
		}
		b.WriteString("]}")
	}
	b.WriteString(`],"intervals":[]}`)
	return b.String()
}

// jsonCount returns a count as a JSON string of its digits, or null when it
// is zero or not set: upstream holds such a value as an optional non-zero
// integer.
func jsonCount(v uint64, set bool) string {
	if v == 0 || !set {
		return "null"
	}
	return `"` + strconv.FormatUint(v, 10) + `"`
}

// jsonString returns s as a JSON string, without the escapes of <, > and &
// that encoding/json adds for HTML.
func jsonString(s string) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(s); err != nil {
		return `""`
	}
	return strings.TrimSuffix(b.String(), "\n")
}
