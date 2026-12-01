// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"encoding/binary"
	"io"
	"math"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// rawSource is a test RecordSource over whole records.
type rawSource struct {
	records [][]byte
	pos     int
	buf     []byte
}

func newRawSource(records ...[]byte) *rawSource { return &rawSource{records: records} }

func (s *rawSource) Next() bool {
	if s.pos >= len(s.records) {
		return false
	}
	s.buf = append(s.buf[:0], s.records[s.pos]...)
	s.pos++
	return true
}

func (s *rawSource) GetLastRecord() []byte { return s.buf }
func (s *rawSource) Error() error          { return io.EOF }

// orderTrade is a trades record with the event and receive times, in
// nanoseconds, and a sequence number to tell it by.
func orderTrade(tsEvent, tsRecv uint64, sequence uint32) []byte {
	rec := make([]byte, dbn.Mbp0Msg_Size)
	rec[0], rec[1] = dbn.Mbp0Msg_Size/4, byte(dbn.RType_Mbp0)
	binary.LittleEndian.PutUint64(rec[8:], tsEvent)
	binary.LittleEndian.PutUint64(rec[32:], tsRecv)
	binary.LittleEndian.PutUint32(rec[44:], sequence)
	return rec
}

// orderBar is an OHLCV record of the type whose interval starts at tsEvent. Its
// sequence number, for these tests, is kept where a bar has its open price.
func orderBar(rtype dbn.RType, tsEvent uint64, sequence uint32) []byte {
	rec := make([]byte, dbn.OhlcvMsg_Size)
	rec[0], rec[1] = dbn.OhlcvMsg_Size/4, byte(rtype)
	binary.LittleEndian.PutUint64(rec[8:], tsEvent)
	binary.LittleEndian.PutUint32(rec[16:], sequence)
	return rec
}

func orderSequence(raw []byte) uint32 {
	if dbn.RType(raw[1]) == dbn.RType_Mbp0 {
		return binary.LittleEndian.Uint32(raw[44:])
	}
	return binary.LittleEndian.Uint32(raw[16:])
}

// drainSequences returns the sequence numbers in the order the merger emits.
func drainSequences(m *dbn.TemporalMerger) []uint32 {
	var out []uint32
	for m.Next() {
		out = append(out, orderSequence(m.GetLastRecord()))
	}
	return out
}

var _ = Describe("MergeOrder", func() {
	const (
		second = uint64(time.Second)
		minute = uint64(time.Minute)
	)

	It("is receive time when nothing is asked for", func() {
		// Source A's trade happened first and arrived last.
		a := newRawSource(orderTrade(10, 40, 1))
		b := newRawSource(orderTrade(20, 30, 2))
		m := dbn.NewTemporalMergerOrdered(dbn.MergeOrder{})
		_, _ = m.Add(a)
		_, _ = m.Add(b)
		Expect(drainSequences(m)).To(Equal([]uint32{2, 1}))
		Expect(dbn.MergeOrder{}.KeyOf(orderTrade(10, 40, 1))).To(Equal(uint64(40)))
	})

	It("orders by event time when asked", func() {
		a := newRawSource(orderTrade(10, 40, 1))
		b := newRawSource(orderTrade(20, 30, 2))
		order := dbn.MergeOrder{Key: dbn.MergeKey_EventTs}
		m := dbn.NewTemporalMergerOrdered(order)
		_, _ = m.Add(a)
		_, _ = m.Add(b)
		ts, ok := m.PeekTs()
		Expect(ok).To(BeTrue())
		Expect(ts).To(Equal(uint64(10))) // PeekTs gives the key the merge orders by
		Expect(drainSequences(m)).To(Equal([]uint32{1, 2}))
		Expect(order.KeyOf(orderTrade(10, 40, 1))).To(Equal(uint64(10)))
	})

	It("keeps each source's own order, even where its keys go backwards", func() {
		// A file is in receive order. By event time its second record is
		// earlier than its first, and it still comes second: the merge never
		// reorders a source. Each step emits the least key among the records
		// at the front of the sources.
		a := newRawSource(orderTrade(50, 51, 1), orderTrade(20, 52, 2), orderTrade(60, 61, 3))
		b := newRawSource(orderTrade(30, 31, 4), orderTrade(55, 56, 5))
		m := dbn.NewTemporalMergerOrdered(dbn.MergeOrder{Key: dbn.MergeKey_EventTs})
		_, _ = m.Add(a)
		_, _ = m.Add(b)
		// Fronts: 50 and 30 -> 4. Then 50 and 55 -> 1. Then 20 and 55 -> 2.
		// Then 60 and 55 -> 5. Then 3.
		Expect(drainSequences(m)).To(Equal([]uint32{4, 1, 2, 5, 3}))
	})

	It("can order a bar by the end of its interval", func() {
		start := 1000 * minute
		bars := newRawSource(orderBar(dbn.RType_Ohlcv1M, start, 100), orderBar(dbn.RType_Ohlcv1M, start+minute, 101))
		trades := newRawSource(
			orderTrade(start+second, start+second, 1),
			orderTrade(start+59*second, start+59*second, 2),
			orderTrade(start+minute, start+minute, 3), // the first instant of the next bar
			orderTrade(start+minute+second, start+minute+second, 4),
		)

		// As stored, a bar is ordered by its start, ahead of what it summarizes.
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(bars)
		_, _ = m.Add(trades)
		Expect(drainSequences(m)).To(Equal([]uint32{100, 1, 2, 101, 3, 4}))

		bars.pos, trades.pos = 0, 0
		m = dbn.NewTemporalMergerOrdered(dbn.MergeOrder{BarsAtClose: true})
		_, _ = m.Add(bars)
		_, _ = m.Add(trades)
		// The bars were added first, so a bar wins the tie with the trade at
		// the instant it closes, which belongs to the next bar.
		Expect(drainSequences(m)).To(Equal([]uint32{1, 2, 100, 3, 4, 101}))
	})

	It("knows the interval of each bar type", func() {
		order := dbn.MergeOrder{BarsAtClose: true}
		for rtype, interval := range map[dbn.RType]time.Duration{
			dbn.RType_Ohlcv1S:  time.Second,
			dbn.RType_Ohlcv1M:  time.Minute,
			dbn.RType_Ohlcv1H:  time.Hour,
			dbn.RType_Ohlcv1D:  24 * time.Hour,
			dbn.RType_OhlcvEod: 24 * time.Hour,
		} {
			Expect(order.KeyOf(orderBar(rtype, 5000, 0))).To(Equal(5000+uint64(interval)), "rtype %#x", rtype)
		}
		// A bar of no stated interval, and anything that is not a bar, is left alone.
		Expect(order.KeyOf(orderBar(dbn.RType_OhlcvDeprecated, 5000, 0))).To(Equal(uint64(5000)))
		Expect(order.KeyOf(orderTrade(10, 40, 1))).To(Equal(uint64(40)))
		// Without the option a bar is ordered by its start.
		Expect(dbn.MergeOrder{}.KeyOf(orderBar(dbn.RType_Ohlcv1M, 5000, 0))).To(Equal(uint64(5000)))
		// It does not wrap around at the end of time.
		Expect(order.KeyOf(orderBar(dbn.RType_Ohlcv1D, math.MaxUint64-5, 0))).To(Equal(uint64(math.MaxUint64)))
		// Too short to be a record.
		Expect(order.KeyOf([]byte{1, 2, 3})).To(Equal(uint64(0)))
	})

	It("combines event time with bars at their close", func() {
		order := dbn.MergeOrder{Key: dbn.MergeKey_EventTs, BarsAtClose: true}
		Expect(order.KeyOf(orderBar(dbn.RType_Ohlcv1S, 7*second, 0))).To(Equal(8 * second))
		Expect(order.KeyOf(orderTrade(10, 40, 1))).To(Equal(uint64(10)))
	})

	It("reports the order it was made with", func() {
		order := dbn.MergeOrder{Key: dbn.MergeKey_EventTs, BarsAtClose: true}
		Expect(dbn.NewTemporalMergerOrdered(order).Order()).To(Equal(order))
		Expect(dbn.NewTemporalMerger().Order()).To(Equal(dbn.MergeOrder{}))
	})
})
