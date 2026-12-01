// Copyright (c) 2026 Neomantra Corp

package dbn

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// RecordSource is a stream of raw DBN records.  `*DbnScanner` and `*TemporalMerger` satisfy it.
//
// GetLastRecord returns a buffer that may be larger than the record, and which may be
// overwritten by the next call to Next.  The record's length is `4*raw[0]`.
// Error returns io.EOF or nil at a clean end of stream.
type RecordSource interface {
	Next() bool
	GetLastRecord() []byte
	Error() error
}

// MergeKey is the timestamp of a record that a merge orders by.
type MergeKey uint8

const (
	// MergeKey_IndexTs orders by the index timestamp (see RecordIndexTs):
	// `ts_recv` where the record has one, otherwise the header `ts_event`.
	// It is the order of a DBN file, and the default.
	MergeKey_IndexTs MergeKey = iota
	// MergeKey_EventTs orders by the header `ts_event`.
	MergeKey_EventTs
)

// MergeOrder says how a TemporalMerger orders records. The zero value is the
// order of a DBN file: by index timestamp.
//
// The merge never reorders a source. At each step it emits, from the records at
// the front of its sources, the one with the least key, and on a tie the one
// whose source was added first. So the output is sorted by key exactly when
// every source is.
//
// A DBN file is sorted by index timestamp, not by event time. With
// MergeKey_EventTs a source's keys can therefore step backwards, and the
// output is not a full sort by event time: a record is emitted in its source's
// order, after any earlier record of that source, whatever their keys. What is
// guaranteed is the rule above, and that each source's own order is kept.
type MergeOrder struct {
	// Key is the timestamp to order by.
	Key MergeKey
	// BarsAtClose orders an OHLCV record by the end of its interval rather
	// than the start. A bar's `ts_event` is the start of the interval it
	// summarizes, so ordered by it a bar comes ahead of its own trades. With
	// this set, a one-minute bar that starts at 15:30 has the key 15:31, and
	// is emitted after every record whose key is before 15:31 and that is not
	// behind a later-keyed record in its own source. Add the source of bars
	// first for a bar to also come ahead of a record at exactly 15:31, which
	// belongs to the next bar. A bar with no stated interval is not moved.
	BarsAtClose bool
}

// KeyOf returns the timestamp the order gives a raw v3-layout record, or 0 for
// one too short to hold a header.
func (o MergeOrder) KeyOf(raw []byte) uint64 {
	if len(raw) < RHeader_Size {
		return 0
	}
	var ts uint64
	if o.Key == MergeKey_EventTs {
		ts = binary.LittleEndian.Uint64(raw[recordTsEventOffset : recordTsEventOffset+8])
	} else {
		ts = RecordIndexTs(raw)
	}
	if o.BarsAtClose {
		switch rtype := RType(raw[1]); rtype {
		case RType_Ohlcv1S, RType_Ohlcv1M, RType_Ohlcv1H, RType_Ohlcv1D, RType_OhlcvEod:
			interval, _ := rtype.Interval()
			if closing := ts + uint64(interval); closing >= ts {
				return closing
			}
			return math.MaxUint64
		}
	}
	return ts
}

// TemporalMerger merges several RecordSources into one stream ordered by
// each record's index timestamp (see RecordIndexTs): `ts_recv` where the record has one,
// otherwise the header `ts_event`.  Each source is assumed to be itself ordered.
// Ties go to the source that was added first.  NewTemporalMergerOrdered makes one
// that orders by another key; see MergeOrder for what is then guaranteed.
//
// The records are raw bytes, and the merger does not upgrade or modify them.
// Sources can be added between calls to Next.
//
// A source is not advanced until the following call to Next (or PeekTs or PeekRecord),
// so a reused scanner buffer stays valid while the caller holds the last record.
//
// Usage:
//
//	merger := dbn.NewTemporalMerger()
//	for _, scanner := range scanners { // each a *dbn.DbnScanner
//	    if _, err := merger.Add(scanner); err != nil { ... }
//	}
//	for merger.Next() {
//	    raw := merger.GetLastRecord()       // valid until the next Next
//	    src := merger.LastSource()          // index returned by Add
//	    ts := dbn.RecordIndexTs(raw)
//	    // handle record
//	}
//	if err := merger.Error(); err != nil { ... }
//
// A TemporalMerger is not safe for concurrent use.
type TemporalMerger struct {
	order   MergeOrder
	sources []RecordSource
	seqs    []uint64 // add order of each source
	heap    mergeHeap
	nextSeq uint64
	last    int  // index of the source whose record was emitted last, or -1
	pending bool // `last` has not been advanced yet
	lastRec []byte
	err     error
}

// NewTemporalMerger returns an empty TemporalMerger that orders by index timestamp.
func NewTemporalMerger() *TemporalMerger {
	return &TemporalMerger{last: -1}
}

// NewTemporalMergerOrdered returns an empty TemporalMerger that orders as `order` says.
func NewTemporalMergerOrdered(order MergeOrder) *TemporalMerger {
	return &TemporalMerger{order: order, last: -1}
}

// Order returns the order the merger was made with.
func (m *TemporalMerger) Order() MergeOrder {
	return m.order
}

// Add primes `src` and adds it to the merge, returning its stable index.
// A source that is already exhausted is accepted and never emits.
// It is safe to call between calls to Next; the last emitted record stays valid.
// If priming fails with an error other than io.EOF, the error is returned and
// recorded so that Next returns false.  A nil source returns ErrNilRecordSource
// and is not added.
func (m *TemporalMerger) Add(src RecordSource) (int, error) {
	if src == nil {
		return -1, ErrNilRecordSource
	}
	idx := len(m.sources)
	m.sources = append(m.sources, src)
	m.seqs = append(m.seqs, m.nextSeq)
	m.nextSeq++
	if err := m.prime(idx); err != nil {
		return idx, err
	}
	return idx, nil
}

// prime advances the source and, if it has a record, pushes it onto the heap.
func (m *TemporalMerger) prime(idx int) error {
	src := m.sources[idx]
	if !src.Next() {
		if err := src.Error(); err != nil && !errors.Is(err, io.EOF) {
			m.setErr(err)
			return err
		}
		return nil
	}
	raw := src.GetLastRecord()
	if len(raw) < RHeader_Size || 4*int(raw[0]) < RHeader_Size || 4*int(raw[0]) > len(raw) {
		m.setErr(ErrMalformedRecord)
		return ErrMalformedRecord
	}
	m.heap.push(mergeItem{ts: m.order.KeyOf(raw[:4*int(raw[0])]), seq: m.seqs[idx], idx: idx})
	return nil
}

func (m *TemporalMerger) setErr(err error) {
	if m.err == nil {
		m.err = err
	}
}

// advancePending advances the source emitted last, which invalidates the last record.
func (m *TemporalMerger) advancePending() {
	if !m.pending {
		return
	}
	m.pending = false
	m.lastRec = nil
	_ = m.prime(m.last) // errors are recorded in m.err
}

// Next advances to the next record in timestamp order.
// It returns false at the end of all sources or on a source error; see Error.
func (m *TemporalMerger) Next() bool {
	if m.err != nil {
		return false
	}
	m.advancePending()
	if m.err != nil || len(m.heap) == 0 {
		return false
	}
	item := m.heap.pop()
	raw := m.sources[item.idx].GetLastRecord()
	m.lastRec = raw[:4*int(raw[0])]
	m.last = item.idx
	m.pending = true
	return true
}

// PeekTs returns the timestamp the next record is ordered by, without consuming it:
// its index timestamp, unless the merger was made with another MergeOrder.
// It returns false if there is no next record.
// Peeking advances the previously emitted source, so it invalidates the
// bytes from the last GetLastRecord; copy the record first if it is still needed.
func (m *TemporalMerger) PeekTs() (uint64, bool) {
	if m.err != nil {
		return 0, false
	}
	m.advancePending()
	if m.err != nil || len(m.heap) == 0 {
		return 0, false
	}
	return m.heap[0].ts, true
}

// PeekRecord returns the exact bytes of the next record without consuming it,
// or nil if there is none. Like PeekTs it advances the previously emitted
// source, so it invalidates the bytes from the last GetLastRecord. The bytes
// it returns are those the following Next gives.
func (m *TemporalMerger) PeekRecord() []byte {
	if _, ok := m.PeekTs(); !ok {
		return nil
	}
	raw := m.sources[m.heap[0].idx].GetLastRecord()
	return raw[:4*int(raw[0])]
}

// GetLastRecord returns the exact bytes of the record found by the last Next,
// valid until the next call to Next, PeekTs or PeekRecord.
func (m *TemporalMerger) GetLastRecord() []byte {
	return m.lastRec
}

// LastSource returns the index (as returned by Add) of the source of the last record,
// or -1 if none has been emitted.
func (m *TemporalMerger) LastSource() int {
	return m.last
}

// Error returns the first non-EOF error from a source, or nil.
func (m *TemporalMerger) Error() error {
	return m.err
}

// Len returns the number of live sources: those not yet known to be exhausted.
func (m *TemporalMerger) Len() int {
	if m.pending {
		return len(m.heap) + 1
	}
	return len(m.heap)
}

/////////////////////////////////////////////////////////////////////////////

type mergeItem struct {
	ts  uint64
	seq uint64
	idx int
}

// mergeHeap is a min-heap ordered by (ts, seq).
// It is hand-rolled rather than built on container/heap, which boxes every
// pushed and popped item in an interface and so allocates twice per record.
type mergeHeap []mergeItem

func (h mergeHeap) less(i, j int) bool {
	if h[i].ts != h[j].ts {
		return h[i].ts < h[j].ts
	}
	return h[i].seq < h[j].seq
}

func (h *mergeHeap) push(item mergeItem) {
	*h = append(*h, item)
	q := *h
	for i := len(q) - 1; i > 0; {
		parent := (i - 1) / 2
		if !q.less(i, parent) {
			break
		}
		q[i], q[parent] = q[parent], q[i]
		i = parent
	}
}

// pop removes and returns the minimum item; the heap must not be empty.
func (h *mergeHeap) pop() mergeItem {
	q := *h
	n := len(q) - 1
	top := q[0]
	q[0] = q[n]
	q = q[:n]
	for i := 0; ; {
		least, left, right := i, 2*i+1, 2*i+2
		if left < n && q.less(left, least) {
			least = left
		}
		if right < n && q.less(right, least) {
			least = right
		}
		if least == i {
			break
		}
		q[i], q[least] = q[least], q[i]
		i = least
	}
	*h = q
	return top
}
