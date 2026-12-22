// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"os"
	"path/filepath"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("fileIndex", func() {
	const mbp1 = "../../tests/data/test_data.mbp-1.v3.dbn.zst"
	const trades = "../../tests/data/test_data.trades.v3.dbn.zst"

	var idx *fileIndex

	BeforeEach(func() {
		var err error
		idx, err = newFileIndex([]string{"../../tests/data/test_data.mbp-1.v3.dbn.zst", "../../tests/data/test_data.trades.v3.*"})
		Expect(err).ToNot(HaveOccurred())
	})

	It("indexes fixtures by glob", func() {
		Expect(idx.datasets()).To(Equal([]string{"GLBX.MDP3"}))

		mbp := idx.files("GLBX.MDP3", dbn.Schema_Mbp1)
		Expect(mbp).To(HaveLen(1))
		Expect(mbp[0].Path).To(Equal(mbp1))
		Expect(mbp[0].Meta.Dataset).To(Equal("GLBX.MDP3"))

		tr := idx.files("GLBX.MDP3", dbn.Schema_Trades)
		Expect(tr).To(HaveLen(1))
		Expect(tr[0].Path).To(Equal(trades))

		Expect(idx.files("GLBX.MDP3", dbn.Schema_Ohlcv1S)).To(BeEmpty())
		Expect(idx.files("XNAS.ITCH", dbn.Schema_Mbp1)).To(BeEmpty())
	})

	It("de-duplicates overlapping patterns", func() {
		dup, err := newFileIndex([]string{mbp1, "../../tests/data/test_data.mbp-1.v3.*", mbp1})
		Expect(err).ToNot(HaveOccurred())
		Expect(dup.files("GLBX.MDP3", dbn.Schema_Mbp1)).To(HaveLen(1))
	})

	It("computes a timeline from the first and last records", func() {
		first, last := idx.timeline("GLBX.MDP3")
		Expect(first).ToNot(BeZero())
		Expect(last).To(BeNumerically(">=", first))
		Expect(first).To(BeNumerically(">=", idx.files("GLBX.MDP3", dbn.Schema_Mbp1)[0].Meta.Start))
		f0, l0 := idx.timeline("NOPE.DATASET")
		Expect(f0).To(BeZero())
		Expect(l0).To(BeZero())
	})

	It("resolves raw symbols", func() {
		resolved, notFound := idx.resolve("GLBX.MDP3", dbn.Schema_Mbp1, dbn.SType_RawSymbol, []string{"ESH1"})
		Expect(notFound).To(BeEmpty())
		Expect(resolved).To(Equal([]resolvedSymbol{{
			Requested: "ESH1", RawSymbol: "ESH1", InstrumentID: 5482, StartDate: 20201228, EndDate: 20201229,
		}}))
	})

	It("resolves instrument_id and ALL_SYMBOLS", func() {
		resolved, notFound := idx.resolve("GLBX.MDP3", dbn.Schema_Trades, dbn.SType_InstrumentId, []string{"5482"})
		Expect(notFound).To(BeEmpty())
		Expect(resolved).To(Equal([]resolvedSymbol{{
			Requested: "5482", RawSymbol: "ESH1", InstrumentID: 5482, StartDate: 20201228, EndDate: 20201229,
		}}))

		resolved, notFound = idx.resolve("GLBX.MDP3", dbn.Schema_Trades, dbn.SType_RawSymbol, []string{"ALL_SYMBOLS"})
		Expect(notFound).To(BeEmpty())
		Expect(resolved).ToNot(BeEmpty())
		Expect(resolved).To(ContainElement(resolvedSymbol{
			Requested: "ESH1", RawSymbol: "ESH1", InstrumentID: 5482, StartDate: 20201228, EndDate: 20201229,
		}))
	})

	It("reports unknown symbols", func() {
		resolved, notFound := idx.resolve("GLBX.MDP3", dbn.Schema_Mbp1, dbn.SType_RawSymbol, []string{"ESH1", "NOPE"})
		Expect(resolved).To(HaveLen(1))
		Expect(notFound).To(Equal([]string{"NOPE"}))

		// a mismatched stype_in, unknown schema or unknown dataset resolves nothing
		_, notFound = idx.resolve("GLBX.MDP3", dbn.Schema_Mbp1, dbn.SType_Parent, []string{"ESH1"})
		Expect(notFound).To(Equal([]string{"ESH1"}))
		_, notFound = idx.resolve("GLBX.MDP3", dbn.Schema_Ohlcv1S, dbn.SType_RawSymbol, []string{"ESH1"})
		Expect(notFound).To(Equal([]string{"ESH1"}))
		_, notFound = idx.resolve("NOPE", dbn.Schema_Mbp1, dbn.SType_RawSymbol, []string{"ESH1"})
		Expect(notFound).To(Equal([]string{"ESH1"}))
	})

	It("errors on an empty glob and names unreadable files", func() {
		_, err := newFileIndex([]string{"../../tests/data/does-not-exist-*.dbn"})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("does-not-exist-*.dbn"))

		bad := filepath.Join(GinkgoT().TempDir(), "garbage.dbn")
		Expect(os.WriteFile(bad, []byte("this is not a dbn file"), 0o644)).To(Succeed())
		_, err = newFileIndex([]string{mbp1, bad})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring(bad))
	})

	It("indexes v1 definition files and replays them as version 3", func() {
		v1, err := newFileIndex([]string{"../../tests/data/test_data.definition.v1.dbn.zst"})
		Expect(err).ToNot(HaveOccurred())
		files := v1.files("XNAS.ITCH", dbn.Schema_Definition)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Meta.VersionNum).To(Equal(uint8(dbn.HeaderVersion1)))

		// The version 2 file holds the same two records, so it has the same timeline.
		v2, err := newFileIndex([]string{"../../tests/data/test_data.definition.v2.dbn.zst"})
		Expect(err).ToNot(HaveOccurred())
		first1, last1 := v1.timeline("XNAS.ITCH")
		first2, last2 := v2.timeline("XNAS.ITCH")
		Expect(first1).ToNot(BeZero())
		Expect([]uint64{first1, last1}).To(Equal([]uint64{first2, last2}))

		src := newFileSource(files, nil, nil, 0, 0, nil)
		count := 0
		for src.Next() {
			rec := src.GetLastRecord()
			Expect(rec).To(HaveLen(dbn.InstrumentDefMsgV3_Size))
			var def dbn.InstrumentDefMsgV3
			Expect(def.Fill_Raw(rec)).To(Succeed())
			Expect(def.Header.Length).To(Equal(uint8(dbn.InstrumentDefMsgV3_Size / 4)))
			Expect(dbn.TrimNullBytes(def.RawSymbol[:])).To(Equal("MSFT"))
			count++
		}
		Expect(src.Error()).ToNot(HaveOccurred())
		Expect(count).To(Equal(2))
	})

	It("de-duplicates the same file spelled differently", func() {
		dup, err := newFileIndex([]string{mbp1, "../../tests/../tests/data/test_data.mbp-1.v3.dbn.zst"})
		Expect(err).ToNot(HaveOccurred())
		files := dup.files("GLBX.MDP3", dbn.Schema_Mbp1)
		Expect(files).To(HaveLen(1))
		Expect(files[0].Path).To(Equal(mbp1))
	})

	Context("with synthetic files", func() {
		var dir string
		t0 := syntheticT0
		baseMeta := func() *dbn.Metadata {
			return &dbn.Metadata{
				VersionNum:    dbn.HeaderVersion3,
				Schema:        dbn.Schema_Trades,
				Start:         t0,
				End:           t0 + 100,
				StypeIn:       dbn.SType_RawSymbol,
				StypeOut:      dbn.SType_InstrumentId,
				SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
				Dataset:       testServerDataset,
			}
		}
		write := func(name string, meta *dbn.Metadata, tss ...uint64) string {
			return writeSyntheticDBN(GinkgoT(), filepath.Join(dir, name), meta, tss)
		}
		timelineOf := func(paths ...string) (uint64, uint64) {
			x, err := newFileIndex(paths)
			Expect(err).ToNot(HaveOccurred())
			return x.timeline(testServerDataset)
		}

		BeforeEach(func() {
			dir = GinkgoT().TempDir()
		})

		It("uses the metadata End when it is usable", func() {
			first, last := timelineOf(write("a.dbn", baseMeta(), t0+10, t0+20))
			Expect(first).To(Equal(t0 + 10))
			Expect(last).To(Equal(t0 + 100))
		})

		It("scans to the last record when End is unusable", func() {
			for _, end := range []uint64{0, dbn.UNDEF_TIMESTAMP} {
				meta := baseMeta()
				meta.End = end
				first, last := timelineOf(write("a.dbn", meta, t0+10, t0+20, t0+30))
				Expect(first).To(Equal(t0 + 10))
				Expect(last).To(Equal(t0 + 30))
			}
		})

		It("clamps the first record to the metadata Start", func() {
			meta := baseMeta()
			meta.Start = t0 + 15
			first, _ := timelineOf(write("a.dbn", meta, t0+10, t0+20))
			Expect(first).To(Equal(t0 + 15))
		})

		It("uses the metadata range for a file without records", func() {
			first, last := timelineOf(write("a.dbn", baseMeta()))
			Expect(first).To(Equal(t0))
			Expect(last).To(Equal(t0 + 100))

			meta := baseMeta()
			meta.End = dbn.UNDEF_TIMESTAMP
			first, last = timelineOf(write("b.dbn", meta))
			Expect(first).To(Equal(t0))
			Expect(last).To(Equal(t0))
		})

		It("never ends before it starts", func() {
			meta := baseMeta()
			meta.End = t0 + 5
			first, last := timelineOf(write("a.dbn", meta, t0+10))
			Expect(first).To(Equal(t0 + 10))
			Expect(last).To(Equal(t0 + 10))
		})

		It("spans every file of the dataset", func() {
			early, late := baseMeta(), baseMeta()
			late.Start, late.End = t0+500, t0+900
			first, last := timelineOf(write("a.dbn", early, t0+10), write("b.dbn", late, t0+600))
			Expect(first).To(Equal(t0 + 10))
			Expect(last).To(Equal(t0 + 900))
		})

		It("resolves an inverse mapping and skips unresolved intervals", func() {
			meta := baseMeta()
			meta.StypeIn, meta.StypeOut = dbn.SType_InstrumentId, dbn.SType_RawSymbol
			meta.Symbols = []string{"5482", "9999"}
			meta.Mappings = []dbn.SymbolMapping{
				{RawSymbol: "5482", Intervals: []dbn.MappingInterval{{StartDate: 20210104, EndDate: 20210105, Symbol: "ESH1"}}},
				{RawSymbol: "9999", Intervals: []dbn.MappingInterval{{StartDate: 20210104, EndDate: 20210105, Symbol: ""}}},
			}
			x, err := newFileIndex([]string{write("a.dbn", meta, t0+10)})
			Expect(err).ToNot(HaveOccurred())

			want := resolvedSymbol{Requested: "5482", RawSymbol: "ESH1", InstrumentID: 5482, StartDate: 20210104, EndDate: 20210105}
			resolved, notFound := x.resolve(testServerDataset, dbn.Schema_Trades, dbn.SType_InstrumentId, []string{"5482", "9999"})
			Expect(resolved).To(Equal([]resolvedSymbol{want}))
			Expect(notFound).To(Equal([]string{"9999"}))

			resolved, notFound = x.resolve(testServerDataset, dbn.Schema_Trades, dbn.SType_RawSymbol, []string{"ESH1"})
			want.Requested = "ESH1"
			Expect(resolved).To(Equal([]resolvedSymbol{want}))
			Expect(notFound).To(BeEmpty())

			resolved, _ = x.resolve(testServerDataset, dbn.Schema_Trades, dbn.SType_RawSymbol, []string{allSymbols})
			Expect(resolved).To(HaveLen(1))
			Expect(resolved[0].RawSymbol).To(Equal("ESH1"))
		})
	})
})
