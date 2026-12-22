// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/NimbleMarkets/dbn-go"
)

// tsRange is a half-open recorded-timestamp interval [start, end) during which
// an instrument ID matches a subscribed symbol. An end of 0 or UNDEF_TIMESTAMP
// is open-ended.
type tsRange struct {
	start, end uint64
}

func (r tsRange) contains(ts uint64) bool {
	return ts >= r.start && (r.end == 0 || r.end == dbn.UNDEF_TIMESTAMP || ts < r.end)
}

func (r tsRange) overlaps(firstTs, lastTs uint64) bool {
	end := r.end
	if end == 0 {
		end = dbn.UNDEF_TIMESTAMP
	}
	return r.start <= lastTs && end > firstTs
}

func rangesContain(ranges []tsRange, ts uint64) bool {
	for _, r := range ranges {
		if r.contains(ts) {
			return true
		}
	}
	return false
}

func subtractRange(ranges []tsRange, drop tsRange) []tsRange {
	dropEnd := drop.end
	if dropEnd == 0 {
		dropEnd = dbn.UNDEF_TIMESTAMP
	}
	var out []tsRange
	for _, r := range ranges {
		rEnd := r.end
		if rEnd == 0 {
			rEnd = dbn.UNDEF_TIMESTAMP
		}
		if dropEnd <= r.start || drop.start >= rEnd {
			out = append(out, r)
			continue
		}
		if r.start < drop.start {
			out = append(out, tsRange{start: r.start, end: drop.start})
		}
		if dropEnd < rEnd {
			out = append(out, tsRange{start: dropEnd, end: r.end})
		}
	}
	return out
}

func subtractRanges(ranges []tsRange, drops []tsRange) []tsRange {
	out := ranges
	for _, d := range drops {
		out = subtractRange(out, d)
		if len(out) == 0 {
			return nil
		}
	}
	return out
}

// fileSource is a dbn.RecordSource over a sequence of non-overlapping DBN files
// for one schema. It opens files lazily one at a time, upgrades records to v3,
// keeps only the instrument IDs and date intervals in its filter set (or, when
// that set is nil, every instrument/timestamp not in its exclude set) and records
// whose cutoff timestamp (ts_event, except BBO and CBBO which use ts_recv) is at
// least fromRecTs, and shifts their timestamps by wireOffset.
type fileSource struct {
	files      []indexedFile
	fileIdx    int
	scanner    *dbn.DbnScanner
	schema     dbn.Schema
	ids        map[uint32][]tsRange // nil means all instruments
	exclude    map[uint32][]tsRange // with nil ids, instrument intervals to skip
	fromRecTs  uint64
	wireOffset int64
	onScan     func() error

	replay *replaySub // the replay subscription this source serves, if any

	head         uint64 // wire index timestamp of the record found by the last Next
	reuseCurrent bool   // return the current buf on the next Next without advancing scanner
	canceled     bool   // unsubscribed; no instruments remain
	exhausted    bool   // the last Next returned false
	closers      []func()
	buf          []byte
	err          error
}

const (
	// scanHookAfter is how many records one Next call passes over without
	// sending before it first calls onScan.
	scanHookAfter = 64
	// scanHookEvery is how often onScan is called as a long scan goes on.
	scanHookEvery = 4096
)

// newFileSource constructs a lazy fileSource over a non-overlapping sequence of files.
// A nil ids selects every instrument except those in exclude.
func newFileSource(files []indexedFile, ids, exclude map[uint32][]tsRange, fromRecTs uint64, wireOffset int64, onScan func() error) *fileSource {
	return &fileSource{
		files:      files,
		schema:     files[0].Meta.Schema,
		ids:        ids,
		exclude:    exclude,
		fromRecTs:  fromRecTs,
		wireOffset: wireOffset,
		onScan:     onScan,
	}
}

func (s *fileSource) openCurrentFile() error {
	f := s.files[s.fileIdx]
	reader, closer, err := dbn.MakeCompressedReader(f.Path, false)
	if err != nil {
		return err
	}
	s.scanner = dbn.NewDbnScanner(reader)
	s.schema = f.Meta.Schema
	if zr, ok := reader.(interface{ Close() }); ok { // zstd decoder
		s.closers = append(s.closers, zr.Close)
	}
	if closer != nil {
		s.closers = append(s.closers, func() { _ = closer.Close() })
	}
	if _, err := s.scanner.Metadata(); err != nil {
		s.close()
		return fmt.Errorf("%s: %w", f.Path, err)
	}
	return nil
}

// recordCutoffTs returns the timestamp used by the Live gateway for start/join
// filtering: ts_recv for BBO and CBBO records, otherwise header ts_event (falling
// back to RecordIndexTs when ts_event is unset).
func recordCutoffTs(schema dbn.Schema, raw []byte) uint64 {
	if len(raw) < dbn.RHeader_Size {
		return 0
	}
	switch schema {
	case dbn.Schema_Bbo1S, dbn.Schema_Bbo1M, dbn.Schema_Cbbo1S, dbn.Schema_Cbbo1M:
		return dbn.RecordIndexTs(raw)
	}
	switch dbn.RType(raw[1]) {
	case dbn.RType_Bbo1S, dbn.RType_Bbo1M, dbn.RType_Cbbo1S, dbn.RType_Cbbo1M:
		return dbn.RecordIndexTs(raw)
	}
	if tsEvent := binary.LittleEndian.Uint64(raw[8:16]); tsEvent != 0 && tsEvent != dbn.UNDEF_TIMESTAMP {
		return tsEvent
	}
	return dbn.RecordIndexTs(raw)
}

// keeps reports whether instrument id at recorded index timestamp recTs passes the source's filter.
func (s *fileSource) keeps(id uint32, recTs uint64) bool {
	if s.ids != nil {
		return rangesContain(s.ids[id], recTs)
	}
	return !rangesContain(s.exclude[id], recTs)
}

// keepsCurrent reports whether the source has a prefetched record whose
// instrument and recorded timestamp still pass the filter.
func (s *fileSource) keepsCurrent() bool {
	if s.err != nil || s.exhausted || len(s.buf) < dbn.RHeader_Size {
		return false
	}
	recTs := uint64(int64(s.head) - s.wireOffset)
	return s.keeps(binary.LittleEndian.Uint32(s.buf[4:8]), recTs)
}

// Next advances to the next record that passes the filters.
func (s *fileSource) Next() bool {
	if s.err != nil || s.exhausted {
		return false
	}
	if s.reuseCurrent {
		s.reuseCurrent = false
		return true
	}
	scanned := 0
	for s.fileIdx < len(s.files) {
		if s.scanner == nil {
			if err := s.openCurrentFile(); err != nil {
				s.err = err
				s.exhausted = true
				return false
			}
		}
		for s.scanner.Next() {
			scanned++
			// Call the hook only once this call has passed over a run of
			// records without sending one, and then every so often while the
			// scan goes on. Calling it for every record would flush the
			// session's output once per record.
			if s.onScan != nil && (scanned == scanHookAfter+1 || scanned%scanHookEvery == 0) {
				if err := s.onScan(); err != nil {
					s.err = err
					s.close()
					s.exhausted = true
					return false
				}
			}
			raw := s.scanner.GetLastRecord()[:s.scanner.GetLastSize()]
			if len(raw) < dbn.RHeader_Size {
				continue
			}
			switch dbn.RType(raw[1]) {
			case dbn.RType_System, dbn.RType_Error:
				// Gateway control records are generated per session.
				continue
			}
			id := binary.LittleEndian.Uint32(raw[4:8])
			recTs := dbn.RecordIndexTs(raw)
			if !s.keeps(id, recTs) {
				continue
			}
			buf, err := s.scanner.LastRecordV3(s.buf[:0])
			if err != nil {
				s.err = err
				s.close()
				s.exhausted = true
				return false
			}
			s.buf = buf
			if recordCutoffTs(s.schema, buf) < s.fromRecTs {
				continue
			}
			dbn.ShiftRecordTimestamps(buf, s.wireOffset)
			s.head = dbn.RecordIndexTs(buf)
			return true
		}
		if err := s.scanner.Error(); err != nil && !errors.Is(err, io.EOF) {
			s.err = err
			s.close()
			s.exhausted = true
			return false
		}
		s.close()
		s.fileIdx++
	}
	s.exhausted = true
	return false
}

// GetLastRecord returns the v3 record found by the last Next.
func (s *fileSource) GetLastRecord() []byte {
	return s.buf
}

// Error returns the first read or upgrade error, or nil at a clean end.
func (s *fileSource) Error() error {
	return s.err
}

// close releases the currently open file, if any. It is safe to call more than once.
func (s *fileSource) close() {
	for _, c := range s.closers {
		c()
	}
	s.closers = nil
	s.scanner = nil
}
