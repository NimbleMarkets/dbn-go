// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// sliceSource is a test RecordSource over header-only OHLCV-typed records.
// Like DbnScanner, it copies each record into a single reused buffer.
type sliceSource struct {
	tss    []uint64
	pos    int
	buf    []byte
	err    error // returned by Error() once exhausted, in place of io.EOF
	failAt int   // if > 0, fail after emitting this many records
}

func newSliceSource(tss ...uint64) *sliceSource {
	return &sliceSource{tss: tss, buf: make([]byte, 1024)}
}

func (s *sliceSource) Next() bool {
	if s.failAt > 0 && s.pos >= s.failAt {
		s.err = errors.New("boom")
		return false
	}
	if s.pos >= len(s.tss) {
		return false
	}
	for i := range s.buf {
		s.buf[i] = 0xEE // poison the rest of the scratch buffer
	}
	s.buf[0] = dbn.RHeader_Size / 4
	s.buf[1] = byte(dbn.RType_Ohlcv1S)
	binary.LittleEndian.PutUint64(s.buf[8:16], s.tss[s.pos])
	s.pos++
	return true
}

func (s *sliceSource) GetLastRecord() []byte { return s.buf }

func (s *sliceSource) Error() error {
	if s.err != nil {
		return s.err
	}
	return io.EOF
}

// drainMerger returns the index timestamps and source indexes the merger emits.
func drainMerger(m *dbn.TemporalMerger) (tss []uint64, srcs []int) {
	for m.Next() {
		tss = append(tss, dbn.RecordIndexTs(m.GetLastRecord()))
		srcs = append(srcs, m.LastSource())
	}
	return tss, srcs
}

var _ = Describe("TemporalMerger", func() {
	It("merges by index timestamp", func() {
		m := dbn.NewTemporalMerger()
		i0, err := m.Add(newSliceSource(1, 4, 7))
		Expect(err).To(BeNil())
		i1, err := m.Add(newSliceSource(2, 3, 8))
		Expect(err).To(BeNil())
		Expect(i0).To(Equal(0))
		Expect(i1).To(Equal(1))
		Expect(m.Len()).To(Equal(2))

		tss, srcs := drainMerger(m)
		Expect(tss).To(Equal([]uint64{1, 2, 3, 4, 7, 8}))
		Expect(srcs).To(Equal([]int{0, 1, 1, 0, 0, 1}))
		Expect(m.Error()).To(BeNil())
		Expect(m.Len()).To(Equal(0))
	})

	It("breaks ties by add order", func() {
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(newSliceSource(5))
		_, _ = m.Add(newSliceSource(5))
		tss, srcs := drainMerger(m)
		Expect(tss).To(Equal([]uint64{5, 5}))
		Expect(srcs).To(Equal([]int{0, 1}))
	})

	It("does not advance a source until the next call", func() {
		m := dbn.NewTemporalMerger()
		src := newSliceSource(1, 4)
		_, _ = m.Add(src)

		Expect(m.Next()).To(BeTrue())
		Expect(src.pos).To(Equal(1)) // only the primed record was read
		Expect(dbn.RecordIndexTs(m.GetLastRecord())).To(Equal(uint64(1)))
		Expect(m.GetLastRecord()).To(HaveLen(dbn.RHeader_Size))
		Expect(m.Next()).To(BeTrue())
		Expect(src.pos).To(Equal(2))
		Expect(dbn.RecordIndexTs(m.GetLastRecord())).To(Equal(uint64(4)))
	})

	It("peeks the next timestamp without consuming it", func() {
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(newSliceSource(1, 4))
		_, _ = m.Add(newSliceSource(2))

		ts, ok := m.PeekTs()
		Expect(ok).To(BeTrue())
		Expect(ts).To(Equal(uint64(1)))
		Expect(m.Next()).To(BeTrue())
		Expect(dbn.RecordIndexTs(m.GetLastRecord())).To(Equal(uint64(1)))
		ts, ok = m.PeekTs()
		Expect(ok).To(BeTrue())
		Expect(ts).To(Equal(uint64(2)))
		tss, _ := drainMerger(m)
		Expect(tss).To(Equal([]uint64{2, 4}))
		_, ok = m.PeekTs()
		Expect(ok).To(BeFalse())
	})

	It("keeps the emitted bytes valid until Next is called again", func() {
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(newSliceSource(1, 4))
		Expect(m.Next()).To(BeTrue())
		rec := m.GetLastRecord()
		Expect(binary.LittleEndian.Uint64(rec[8:16])).To(Equal(uint64(1)))
		// Adding a source must not disturb the held record.
		_, _ = m.Add(newSliceSource(0))
		Expect(binary.LittleEndian.Uint64(rec[8:16])).To(Equal(uint64(1)))
		Expect(m.Next()).To(BeTrue())
		Expect(dbn.RecordIndexTs(m.GetLastRecord())).To(Equal(uint64(0)))
	})

	It("accepts sources mid-merge", func() {
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(newSliceSource(1, 4, 7))
		Expect(m.Next()).To(BeTrue())
		Expect(dbn.RecordIndexTs(m.GetLastRecord())).To(Equal(uint64(1)))

		idx, err := m.Add(newSliceSource(0, 2))
		Expect(err).To(BeNil())
		Expect(idx).To(Equal(1))

		tss, srcs := drainMerger(m)
		Expect(tss).To(Equal([]uint64{0, 2, 4, 7}))
		Expect(srcs).To(Equal([]int{1, 1, 0, 0}))
	})

	It("accepts an immediately exhausted source", func() {
		m := dbn.NewTemporalMerger()
		idx, err := m.Add(newSliceSource())
		Expect(err).To(BeNil())
		Expect(idx).To(Equal(0))
		Expect(m.Len()).To(Equal(0))
		_, ok := m.PeekTs()
		Expect(ok).To(BeFalse())
		Expect(m.Next()).To(BeFalse())
		Expect(m.Error()).To(BeNil())
	})

	It("reports source errors", func() {
		m := dbn.NewTemporalMerger()
		bad := newSliceSource(1, 2, 3)
		bad.failAt = 2
		_, _ = m.Add(bad)
		Expect(m.Next()).To(BeTrue())
		Expect(m.Next()).To(BeTrue())
		Expect(m.Next()).To(BeFalse())
		Expect(m.Error()).To(MatchError("boom"))
		Expect(m.Next()).To(BeFalse())
	})

	It("reports a source error found while priming", func() {
		m := dbn.NewTemporalMerger()
		bad := newSliceSource(1)
		bad.failAt = 1
		bad.pos = 1
		_, err := m.Add(bad)
		Expect(err).To(MatchError("boom"))
		Expect(m.Error()).To(MatchError("boom"))
		Expect(m.Next()).To(BeFalse())
	})

	It("satisfies RecordSource and can be nested", func() {
		inner := dbn.NewTemporalMerger()
		_, _ = inner.Add(newSliceSource(1, 5))
		_, _ = inner.Add(newSliceSource(3))
		outer := dbn.NewTemporalMerger()
		var src dbn.RecordSource = inner
		_, err := outer.Add(src)
		Expect(err).To(BeNil())
		_, _ = outer.Add(newSliceSource(2, 4))
		tss, _ := drainMerger(outer)
		Expect(tss).To(Equal([]uint64{1, 2, 3, 4, 5}))
	})

	It("rejects a nil source", func() {
		m := dbn.NewTemporalMerger()
		idx, err := m.Add(nil)
		Expect(errors.Is(err, dbn.ErrNilRecordSource)).To(BeTrue())
		Expect(idx).To(Equal(-1))
		Expect(m.Error()).To(BeNil())
		_, err = m.Add(newSliceSource(5))
		Expect(err).To(BeNil())
		Expect(m.Next()).To(BeTrue())
	})

	It("reports a malformed record", func() {
		bad := newSliceSource(5)
		bad.buf = bad.buf[:8] // shorter than a record header
		m := dbn.NewTemporalMerger()
		_, err := m.Add(bad)
		Expect(errors.Is(err, dbn.ErrMalformedRecord)).To(BeTrue())
		Expect(m.Next()).To(BeFalse())
		Expect(errors.Is(m.Error(), dbn.ErrMalformedRecord)).To(BeTrue())
	})

	It("resumes after being drained when a source is added", func() {
		m := dbn.NewTemporalMerger()
		_, err := m.Add(newSliceSource(1, 2))
		Expect(err).To(BeNil())
		tss, _ := drainMerger(m)
		Expect(tss).To(Equal([]uint64{1, 2}))
		Expect(m.Len()).To(Equal(0))

		_, err = m.Add(newSliceSource(3, 4))
		Expect(err).To(BeNil())
		tss, srcs := drainMerger(m)
		Expect(tss).To(Equal([]uint64{3, 4}))
		Expect(srcs).To(Equal([]int{1, 1}))
		Expect(m.Error()).To(BeNil())
	})

	It("counts the emitted source as live until it is advanced", func() {
		m := dbn.NewTemporalMerger()
		_, _ = m.Add(newSliceSource(1))
		_, _ = m.Add(newSliceSource(2, 3))
		Expect(m.Len()).To(Equal(2))
		Expect(m.Next()).To(BeTrue()) // source 0, now pending
		Expect(m.Len()).To(Equal(2))
		Expect(m.Next()).To(BeTrue()) // source 0 found exhausted
		Expect(m.Len()).To(Equal(1))
	})

	It("keeps order across many interleaved sources", func() {
		m := dbn.NewTemporalMerger()
		const n = 7
		for i := range n {
			var tss []uint64
			for t := uint64(i); t < 100; t += n {
				tss = append(tss, t, t) // duplicate timestamps within a source
			}
			_, err := m.Add(newSliceSource(tss...))
			Expect(err).To(BeNil())
		}
		tss, _ := drainMerger(m)
		Expect(tss).To(HaveLen(200))
		for i := 1; i < len(tss); i++ {
			Expect(tss[i]).To(BeNumerically(">=", tss[i-1]))
		}
	})

	It("merges real DBN files", func() {
		r1, c1, err := dbn.MakeCompressedReader("./tests/data/test_data.mbp-1.v3.dbn.zst", false)
		Expect(err).To(BeNil())
		defer c1.Close()
		r2, c2, err := dbn.MakeCompressedReader("./tests/data/test_data.trades.v3.dbn.zst", false)
		Expect(err).To(BeNil())
		defer c2.Close()

		m := dbn.NewTemporalMerger()
		_, err = m.Add(dbn.NewDbnScanner(r2))
		Expect(err).To(BeNil())
		_, err = m.Add(dbn.NewDbnScanner(r1))
		Expect(err).To(BeNil())

		var rtypes []dbn.RType
		var last uint64
		for m.Next() {
			rec := m.GetLastRecord()
			Expect(rec).To(HaveLen(4 * int(rec[0])))
			ts := dbn.RecordIndexTs(rec)
			Expect(ts).To(BeNumerically(">=", last))
			last = ts
			rtypes = append(rtypes, dbn.RType(rec[1]))
		}
		Expect(m.Error()).To(BeNil())
		Expect(rtypes).To(Equal([]dbn.RType{dbn.RType_Mbp1, dbn.RType_Mbp1, dbn.RType_Mbp0, dbn.RType_Mbp0}))
	})
})

func BenchmarkTemporalMerger(b *testing.B) {
	const perSource = 1000
	tss := make([]uint64, perSource)
	for i := range tss {
		tss[i] = uint64(i)
	}
	b.ReportAllocs()
	for b.Loop() {
		m := dbn.NewTemporalMerger()
		for range 4 {
			if _, err := m.Add(newSliceSource(tss...)); err != nil {
				b.Fatal(err)
			}
		}
		for m.Next() {
		}
	}
}
