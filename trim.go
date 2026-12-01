// Copyright (c) 2026 Neomantra Corp

package dbn

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// TrimSpec says which records of a DBN stream to keep. A record is kept when
// it passes every part that is set.
type TrimSpec struct {
	// Start and End bound the record's index time: ts_recv for records that
	// have one, otherwise ts_event. Start is inside the window and End is
	// not. Zero leaves that side open.
	Start, End uint64
	// Symbols keeps the instruments these symbols name, in the symbology the
	// stream was requested with. They are resolved through the stream's own
	// metadata mappings, for the date of each record, so an instrument whose
	// ID changes from day to day is followed. Nil keeps every instrument.
	Symbols []string
	// Publishers keeps records from these publisher IDs. Nil keeps all.
	Publishers []uint16
}

// TrimResult describes what a trim wrote.
type TrimResult struct {
	// DbnVersion is the DBN version of the source, and so of the output.
	DbnVersion uint8
	// Records is the number of records written.
	Records uint64
	// FirstTs and LastTs are the index times of the first and last record
	// written. Both are zero when none was.
	FirstTs, LastTs uint64
	// Publishers lists the publisher IDs of the records written, in order.
	Publishers []uint16
	// OutsideWindow, OtherInstruments and OtherPublishers count the records
	// left out, each by the first test it failed, in that order.
	OutsideWindow, OtherInstruments, OtherPublishers uint64
	// OutOfOrder counts written records whose index time is before that of
	// the record written before them. A DBN file from the historical API has
	// none.
	OutOfOrder uint64
}

// Trim copies the records of the DBN stream src that spec keeps to dst, with
// a metadata header rewritten to be true of what is written.
//
// Record bytes are copied unchanged and the output has the source's DBN
// version, so nothing is re-encoded. In the header, the time range is
// narrowed to the window, the mappings are cut to the instruments kept and to
// the dates the window touches, and the source's record limit is dropped.
//
// When spec names symbols, the header's symbols become those, sorted, whatever
// the source was asked for: a download of every symbol, or of a parent symbol,
// names its instruments only in its mappings. The header's symbology types are
// left as the source's, so after such a cut its symbols are the names the
// mappings use, which for those downloads are raw symbols. When spec names no
// symbols, the symbols and the lists of those partially and not found stay as
// the source has them.
//
// The output is plain DBN and depends only on src and on what spec keeps, not
// on the order spec names things in. Nothing is written when spec names a
// symbol the source has no mapping for.
func Trim(dst io.Writer, src io.Reader, spec TrimSpec) (TrimResult, error) {
	scanner := NewDbnScanner(src)
	source, err := scanner.Metadata()
	if err != nil {
		return TrimResult{}, fmt.Errorf("reading the source's metadata: %w", err)
	}
	result := TrimResult{DbnVersion: source.VersionNum}

	meta, err := trimmedMetadata(source, spec)
	if err != nil {
		return result, err
	}
	var symbols *TsSymbolMap
	if spec.Symbols != nil {
		// The trimmed mappings hold exactly the wanted symbols, so an ID
		// that resolves through them, at a record's time, is one to keep.
		symbols = NewTsSymbolMap()
		if err := symbols.FillFromMetadata(meta); err != nil {
			return result, fmt.Errorf("the source's symbol mappings: %w", err)
		}
	}
	if err := meta.Write(dst); err != nil {
		return result, fmt.Errorf("writing the metadata: %w", err)
	}

	publishers := map[uint16]bool{}
	for scanner.Next() {
		raw := scanner.GetLastRecord()[:scanner.GetLastSize()]
		header, err := scanner.GetLastHeader()
		if err != nil {
			return result, fmt.Errorf("record %d: %w", result.Records, err)
		}
		ts := RecordIndexTs(raw)
		switch {
		case ts < spec.Start || (spec.End != 0 && ts >= spec.End):
			result.OutsideWindow++
			continue
		case symbols != nil && symbols.GetForTs(ts, header.InstrumentID) == "":
			result.OtherInstruments++
			continue
		case spec.Publishers != nil && !slices.Contains(spec.Publishers, header.PublisherID):
			result.OtherPublishers++
			continue
		}
		if _, err := dst.Write(raw); err != nil {
			return result, fmt.Errorf("writing record %d: %w", result.Records, err)
		}
		if result.Records == 0 {
			result.FirstTs = ts
		} else if ts < result.LastTs {
			result.OutOfOrder++
		}
		result.LastTs = ts
		result.Records++
		publishers[header.PublisherID] = true
	}
	if err := scanner.Error(); err != nil && err != io.EOF {
		return result, fmt.Errorf("reading the source after %d records: %w", result.Records, err)
	}
	for id := range publishers {
		result.Publishers = append(result.Publishers, id)
	}
	slices.Sort(result.Publishers)
	return result, nil
}

// trimmedMetadata returns the header for a trim of source by spec.
func trimmedMetadata(source *Metadata, spec TrimSpec) (*Metadata, error) {
	if spec.End != 0 && spec.Start >= spec.End {
		return nil, fmt.Errorf("the window asked for ends at %s, at or before its start, %s",
			formatNanos(spec.End), formatNanos(spec.Start))
	}
	meta := *source
	meta.Limit = 0
	if spec.Start > meta.Start {
		meta.Start = spec.Start
	}
	if spec.End != 0 && spec.End < meta.End {
		meta.End = spec.End
	}
	if meta.Start >= meta.End {
		return nil, fmt.Errorf("the window does not overlap the source, which covers %s to %s",
			formatNanos(source.Start), formatNanos(source.End))
	}

	if spec.Symbols != nil {
		mapped := map[string]bool{}
		for _, mapping := range source.Mappings {
			mapped[mapping.RawSymbol] = true
		}
		var missing []string
		for _, symbol := range spec.Symbols {
			if !mapped[symbol] {
				missing = append(missing, symbol)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			missing = slices.Compact(missing)
			return nil, fmt.Errorf("the source has no symbol mapping for %s", strings.Join(missing, ", "))
		}
		// The header names the symbols kept, sorted, whatever the source was
		// asked for: a download of every symbol lists "ALL_SYMBOLS", which
		// is not true of a cut to two of them. All of them have mappings, so
		// none is not found; one the source found for only part of its range
		// is still partial.
		meta.Symbols = slices.Clone(spec.Symbols)
		slices.Sort(meta.Symbols)
		meta.Symbols = slices.Compact(meta.Symbols)
		meta.NotFound = nil
		meta.Partial = nil
		for _, symbol := range source.Partial {
			if slices.Contains(meta.Symbols, symbol) {
				meta.Partial = append(meta.Partial, symbol)
			}
		}
	}

	// Keep the mappings of the symbols kept, cut to the dates the range
	// touches. The header is then the same whether the source held only
	// those dates or many more.
	firstDate := dateOf(meta.Start)
	endDate := uint32(99991231) // the first date the range does not touch
	if meta.End != UNDEF_TIMESTAMP {
		endDate = dateNumber(timeOf(meta.End-1).AddDate(0, 0, 1))
	}
	meta.Mappings = nil
	for _, mapping := range source.Mappings {
		if spec.Symbols != nil && !slices.Contains(spec.Symbols, mapping.RawSymbol) {
			continue
		}
		kept := SymbolMapping{RawSymbol: mapping.RawSymbol}
		for _, interval := range mapping.Intervals {
			if interval.StartDate < endDate && interval.EndDate > firstDate {
				interval.StartDate = max(interval.StartDate, firstDate)
				interval.EndDate = min(interval.EndDate, endDate)
				kept.Intervals = append(kept.Intervals, interval)
			}
		}
		meta.Mappings = append(meta.Mappings, kept)
	}
	return &meta, nil
}

// timeOf returns a DBN timestamp as a time. The timestamp is unsigned and
// reaches the year 2554; as a signed count of nanoseconds it would run out in
// 2262, so it is split into seconds and the rest.
func timeOf(ts uint64) time.Time {
	return time.Unix(int64(ts/uint64(time.Second)), int64(ts%uint64(time.Second))).UTC()
}

// dateNumber returns a time's UTC date as YYYYMMDD.
func dateNumber(t time.Time) uint32 {
	return uint32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// dateOf returns the UTC date of a time in nanoseconds, as YYYYMMDD.
func dateOf(ts uint64) uint32 { return dateNumber(timeOf(ts)) }

// formatNanos writes a time in nanoseconds for a message.
func formatNanos(ts uint64) string {
	if ts == UNDEF_TIMESTAMP {
		return "no end"
	}
	return timeOf(ts).Format(time.RFC3339Nano)
}
