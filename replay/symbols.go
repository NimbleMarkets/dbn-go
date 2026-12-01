// Copyright (c) 2026 Neomantra Corp

package dbn_replay

import (
	"errors"
	"fmt"

	dbn "github.com/NimbleMarkets/dbn-go"
)

// Symbols resolves instrument IDs to symbols for the streams of a replay.
//
// An instrument ID is only meaningful within its dataset: two datasets can
// give the same ID to different instruments. So every lookup is by source as
// well as ID, where a source is the index a Player's Add returned.
//
// A source's mappings come from two places: its DBN metadata, which maps IDs
// by date, and SymbolMappingMsg records inside the stream, which a live
// capture has in place of metadata. Give it both and it uses both.
//
// The zero value is not ready to use: call NewSymbols. A Symbols is not safe
// for concurrent use.
type Symbols struct {
	sources []sourceSymbols
}

// sourceSymbols are one source's mappings.
type sourceSymbols struct {
	metadata *dbn.TsSymbolMap // from the stream's metadata
	inline   *dbn.TsSymbolMap // from SymbolMappingMsg records in the stream
}

// NewSymbols returns an empty Symbols.
func NewSymbols() *Symbols { return &Symbols{} }

// source returns the mappings of a source, making room for it.
func (s *Symbols) source(index int) (*sourceSymbols, error) {
	if index < 0 {
		return nil, fmt.Errorf("replay: source %d is not a source", index)
	}
	for len(s.sources) <= index {
		s.sources = append(s.sources, sourceSymbols{})
	}
	return &s.sources[index], nil
}

// AddMetadata takes a source's symbol mappings from its DBN metadata. It
// replaces any metadata given for the source before.
func (s *Symbols) AddMetadata(source int, meta *dbn.Metadata) error {
	if meta == nil {
		return errors.New("replay: no metadata")
	}
	if source < 0 {
		return fmt.Errorf("replay: source %d is not a source", source)
	}
	mappings := dbn.NewTsSymbolMap()
	if err := mappings.FillFromMetadata(meta); err != nil {
		return fmt.Errorf("replay: source %d: %w", source, err)
	}
	s.setMetadata(source, mappings)
	return nil
}

// setMetadata gives a source, whose index is not negative, mappings already
// built from its metadata.
func (s *Symbols) setMetadata(source int, mappings *dbn.TsSymbolMap) {
	entry, _ := s.source(source)
	entry.metadata = mappings
}

// Observe looks at a record a Player delivered and, when it is a symbol
// mapping, learns it. Call it with every record, before resolving that
// record's own symbol. Other records are ignored.
func (s *Symbols) Observe(rec *Record) error {
	if len(rec.Raw) < dbn.RHeader_Size || dbn.RType(rec.Raw[1]) != dbn.RType_SymbolMapping {
		return nil
	}
	entry, err := s.source(rec.Source)
	if err != nil {
		return err
	}
	// The record is as long as its length byte says, whatever the caller's
	// buffer holds after it.
	raw := rec.Raw
	if declared := 4 * int(raw[0]); declared < len(raw) {
		raw = raw[:declared]
	}
	var mapping dbn.SymbolMappingMsgV2
	if err := mapping.Fill_Raw(raw); err != nil {
		return fmt.Errorf("replay: source %d: a symbol mapping: %w", rec.Source, err)
	}
	// Mappings are kept by the time as recorded. On a later pass of a loop
	// the record's timestamps were carried forward; take that off again.
	if rec.Offset != 0 {
		if mapping.StartTs != 0 && mapping.StartTs != dbn.UNDEF_TIMESTAMP {
			mapping.StartTs -= rec.Offset
		}
		if mapping.EndTs != 0 && mapping.EndTs != dbn.UNDEF_TIMESTAMP {
			mapping.EndTs -= rec.Offset
		}
	}
	if entry.inline == nil {
		entry.inline = dbn.NewTsSymbolMap()
	}
	if err := entry.inline.OnSymbolMappingMsg(&mapping); err != nil {
		return fmt.Errorf("replay: source %d: %w", rec.Source, err)
	}
	return nil
}

// Symbol returns the symbol of a source's instrument at a time, or "" when
// nothing maps it. The time is the time as recorded: for a record from a
// Player, its DataTs, not its Ts, which a loop moves on.
func (s *Symbols) Symbol(source int, instrumentID uint32, dataTs uint64) string {
	if source < 0 || source >= len(s.sources) {
		return ""
	}
	entry := &s.sources[source]
	if entry.inline != nil {
		if symbol := entry.inline.GetForTs(dataTs, instrumentID); symbol != "" {
			return symbol
		}
	}
	if entry.metadata != nil {
		return entry.metadata.GetForTs(dataTs, instrumentID)
	}
	return ""
}

// Resolve returns the symbol of a record a Player delivered, or "".
func (s *Symbols) Resolve(rec *Record) string {
	return s.Symbol(rec.Source, rec.InstrumentID(), rec.DataTs())
}
