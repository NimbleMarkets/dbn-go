// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// writeTradeWithTimes writes a v3 GLBX.MDP3 trades file for instrument 5482
// holding one trade with the given ts_event and ts_recv. The metadata starts
// at start and carries the given mappings (nil for none).
func writeTradeWithTimes(t GinkgoTInterface, dir string, start, tsEvent, tsRecv uint64, mappings []dbn.SymbolMapping) string {
	t.Helper()
	meta := dbn.Metadata{
		VersionNum:    dbn.HeaderVersion3,
		Schema:        dbn.Schema_Trades,
		Start:         start,
		End:           tsRecv + 1,
		StypeIn:       dbn.SType_RawSymbol,
		StypeOut:      dbn.SType_InstrumentId,
		SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		Dataset:       testServerDataset,
		Mappings:      mappings,
	}
	if len(mappings) > 0 {
		meta.Symbols = []string{mappings[0].RawSymbol}
	}

	path := filepath.Join(dir, "one-trade.trades.dbn")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	if err := meta.Write(w); err != nil {
		t.Fatalf("write metadata: %v", err)
	}
	m := dbn.NewMbp0Msg()
	m.Header.InstrumentID = 5482
	m.Header.PublisherID = 1
	m.Header.TsEvent = tsEvent
	m.TsRecv = tsRecv
	m.Price = 3_700_000_000_000
	m.Size = 1
	m.Action = uint8(dbn.Action_Trade)
	var rec bytes.Buffer
	if err := binary.Write(&rec, binary.LittleEndian, &m); err != nil {
		t.Fatalf("encode record: %v", err)
	}
	if _, err := w.Write(rec.Bytes()); err != nil {
		t.Fatalf("write record: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	return path
}

func esh1Mapping(ts uint64) []dbn.SymbolMapping {
	y, m, d := time.Unix(0, int64(ts)).UTC().Date()
	day := uint32(y*10000 + int(m)*100 + d)
	return []dbn.SymbolMapping{{
		RawSymbol: "ESH1",
		Intervals: []dbn.MappingInterval{{StartDate: day, EndDate: day + 1, Symbol: "5482"}},
	}}
}

var _ = Describe("Server replay from the first record", func() {
	// Historical files are cut by ts_recv, so a record's ts_event can precede
	// the metadata's start. The default start is the first record, and must
	// not drop it.
	It("sends a trade whose event time precedes the file's start", func() {
		start := syntheticT0
		path := writeTradeWithTimes(GinkgoT(), GinkgoT().TempDir(), start, start-5, start+5, esh1Mapping(start))
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Clock: ClockSession, AtEnd: AtEndClose})
		DeferCleanup(stop)

		_, scanner := connectClient(addr, nil, esh1("trades"))
		recs := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(recs[len(recs)-1].raw)).To(Equal(start + 5))
	})
})

var _ = Describe("Server replay by instrument ID", func() {
	// A file need not carry symbol mappings. A numeric instrument ID names
	// the records directly, as it does in stream mode.
	It("streams an instrument that the metadata does not map", func() {
		start := syntheticT0
		path := writeTradeWithTimes(GinkgoT(), GinkgoT().TempDir(), start, start, start, nil)
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Clock: ClockSession, AtEnd: AtEndClose})
		DeferCleanup(stop)

		sub := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_InstrumentId, Symbols: []string{"5482"}}
		_, scanner := connectClient(addr, nil, sub)
		recs := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(recs[len(recs)-1].raw)).To(Equal(start))
		for _, rec := range recs {
			Expect(rec.rtype).ToNot(Equal(dbn.RType_Error), "the subscription was rejected")
		}
	})

	It("still reports an instrument ID that is not a number", func() {
		start := syntheticT0
		path := writeTradeWithTimes(GinkgoT(), GinkgoT().TempDir(), start, start, start, nil)
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Clock: ClockSession, AtEnd: AtEndClose})
		DeferCleanup(stop)

		sub := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_InstrumentId, Symbols: []string{"ESH1"}}
		_, scanner := connectClient(addr, nil, sub)
		recs := readUntil(scanner, 2*time.Second, func(rec streamRecord) bool { return rec.rtype == dbn.RType_Error })
		Expect(recs[len(recs)-1].rtype).To(Equal(dbn.RType_Error))
	})
})
