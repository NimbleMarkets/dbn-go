// Copyright (c) 2026 Neomantra Corp

package dbn

import (
	"errors"
	"io"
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

// TemporalMerger merges several RecordSources into one stream ordered by
// each record's index timestamp (see RecordIndexTs): `ts_recv` where the record has one,
// otherwise the header `ts_event`.  Each source is assumed to be itself ordered.
// Ties go to the source that was added first.
//
// The records are raw bytes, and the merger does not upgrade or modify them.
// Sources can be added between calls to Next.
//
// A source is not advanced until the following call to Next (or PeekTs),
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
	sources []RecordSource
	seqs    []uint64 // add order of each source
	heap    mergeHeap
	nextSeq uint64
	last    int  // index of the source whose record was emitted last, or -1
	pending bool // `last` has not been advanced yet
	lastRec []byte
	err     error
}

// NewTemporalMerger returns an empty TemporalMerger.
func NewTemporalMerger() *TemporalMerger {
	return &TemporalMerger{last: -1}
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
	m.heap.push(mergeItem{ts: RecordIndexTs(raw[:4*int(raw[0])]), seq: m.seqs[idx], idx: idx})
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

// PeekTs returns the index timestamp of the next record without consuming it.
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

// GetLastRecord returns the exact bytes of the record found by the last Next,
// valid until the next call to Next or PeekTs.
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
