// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"path/filepath"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("fileSource scan hook", func() {
	// scanSource returns a source over a file of trades whose record i is for
	// instrument ids[i], filtered to instrument want, with a counting hook.
	scanSource := func(ids []uint32, want uint32) (*fileSource, *int) {
		tsRecvs := make([]uint64, len(ids))
		for i := range tsRecvs {
			tsRecvs[i] = syntheticT0 + uint64(i)
		}
		meta := dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Schema:        dbn.Schema_Trades,
			Start:         tsRecvs[0],
			End:           tsRecvs[len(tsRecvs)-1] + 1,
			StypeIn:       dbn.SType_RawSymbol,
			StypeOut:      dbn.SType_InstrumentId,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset:       testServerDataset,
		}
		path := writeSyntheticDBNFor(GinkgoT(), filepath.Join(GinkgoT().TempDir(), "scan.trades.dbn"), &meta, tsRecvs, ids)
		index, err := newFileIndex([]string{path})
		Expect(err).ToNot(HaveOccurred())

		calls := new(int)
		filter := map[uint32][]tsRange{want: {{start: 0, end: dbn.UNDEF_TIMESTAMP}}}
		src := newFileSource(index.files(testServerDataset, dbn.Schema_Trades), filter, nil, 0, 0, func() error {
			*calls++
			return nil
		})
		return src, calls
	}

	// The hook flushes the session's output. Calling it for every record
	// defeats the output buffer, and with zstd it ends a block per record.
	It("is not called while every record is sent", func() {
		ids := make([]uint32, 500)
		for i := range ids {
			ids[i] = 5482
		}
		src, calls := scanSource(ids, 5482)

		sent := 0
		for src.Next() {
			sent++
		}
		Expect(src.Error()).ToNot(HaveOccurred())
		Expect(sent).To(Equal(500))
		Expect(*calls).To(BeZero())
	})

	It("is not called for a short gap between sent records", func() {
		// The wanted instrument is every tenth record.
		ids := make([]uint32, 500)
		for i := range ids {
			ids[i] = 1
			if i%10 == 0 {
				ids[i] = 5482
			}
		}
		src, calls := scanSource(ids, 5482)

		sent := 0
		for src.Next() {
			sent++
		}
		Expect(sent).To(Equal(50))
		Expect(*calls).To(BeZero())
	})

	// A long scan sends nothing, so buffered output is flushed first and the
	// session is serviced (heartbeats, disconnects) as the scan goes on.
	It("is called during a long run of records that are not sent", func() {
		ids := make([]uint32, 10_001)
		for i := range ids {
			ids[i] = 1
		}
		ids[len(ids)-1] = 5482
		src, calls := scanSource(ids, 5482)

		Expect(src.Next()).To(BeTrue())
		Expect(*calls).To(BeNumerically(">=", 2))
		Expect(src.Next()).To(BeFalse())
	})
})
