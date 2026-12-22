// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// syntheticT0 is the first timestamp used by the synthetic trades files.
var syntheticT0 = uint64(time.Date(2021, 1, 4, 14, 30, 0, 0, time.UTC).UnixNano())

// writeSyntheticTrades writes a v3 GLBX.MDP3 trades file mapping ESH1 to
// instrument 5482, with one record per timestamp (TsEvent = TsRecv = ts),
// and returns its path.
func writeSyntheticTrades(t GinkgoTInterface, dir string, tsRecvs []uint64) string {
	t.Helper()
	first, last := tsRecvs[0], tsRecvs[len(tsRecvs)-1]
	day := func(ts uint64) uint32 {
		y, m, d := time.Unix(0, int64(ts)).UTC().Date()
		return uint32(y*10000 + int(m)*100 + d)
	}
	mappings := []dbn.SymbolMapping{{
		RawSymbol: "ESH1",
		Intervals: []dbn.MappingInterval{{StartDate: day(first), EndDate: day(last + nanosPerDay), Symbol: "5482"}},
	}}
	return writeSyntheticFile(t, filepath.Join(dir, "synthetic.trades.dbn"), dbn.Schema_Trades, []string{"ESH1"}, mappings, tsRecvs)
}

// writeSyntheticFile writes a v3 GLBX.MDP3 file with the given metadata schema,
// symbols and mappings, holding one trade record for instrument 5482 per
// timestamp (TsEvent = TsRecv = ts), and returns its path.
func writeSyntheticFile(t GinkgoTInterface, path string, schema dbn.Schema, symbols []string, mappings []dbn.SymbolMapping, tsRecvs []uint64) string {
	t.Helper()
	meta := dbn.Metadata{
		VersionNum:    dbn.HeaderVersion3,
		Schema:        schema,
		Start:         tsRecvs[0],
		End:           tsRecvs[len(tsRecvs)-1] + 1,
		StypeIn:       dbn.SType_RawSymbol,
		StypeOut:      dbn.SType_InstrumentId,
		SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		Dataset:       testServerDataset,
		Symbols:       symbols,
		Mappings:      mappings,
	}
	return writeSyntheticDBN(t, path, &meta, tsRecvs)
}

// writeSyntheticDBN writes meta followed by one trade record for instrument
// 5482 per timestamp (TsEvent = TsRecv = ts), and returns path.
func writeSyntheticDBN(t GinkgoTInterface, path string, meta *dbn.Metadata, tsRecvs []uint64) string {
	t.Helper()
	return writeSyntheticDBNFor(t, path, meta, tsRecvs, []uint32{5482})
}

// writeSyntheticDBNFor is writeSyntheticDBN with record i for instrument ids[i%len(ids)].
func writeSyntheticDBNFor(t GinkgoTInterface, path string, meta *dbn.Metadata, tsRecvs []uint64, ids []uint32) string {
	t.Helper()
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
	m.Price = 3_700_000_000_000
	m.Size = 1
	m.Action = uint8(dbn.Action_Trade)
	var tmpl bytes.Buffer
	if err := binary.Write(&tmpl, binary.LittleEndian, &m); err != nil {
		t.Fatalf("encode record: %v", err)
	}
	rec := tmpl.Bytes()
	for i, ts := range tsRecvs {
		binary.LittleEndian.PutUint32(rec[4:], ids[i%len(ids)])
		binary.LittleEndian.PutUint64(rec[8:], ts)  // header ts_event
		binary.LittleEndian.PutUint64(rec[32:], ts) // ts_recv
		binary.LittleEndian.PutUint32(rec[44:], uint32(i))
		if _, err := w.Write(rec); err != nil {
			t.Fatalf("write record: %v", err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	return path
}

// fakeNow is an injectable clock that only moves when advanced.
type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeNow() *fakeNow {
	return &fakeNow{t: time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)}
}

func (f *fakeNow) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeNow) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}

// connectClient authenticates, sends the subscriptions, and starts.
func connectClient(addr *net.TCPAddr, mutate func(*dbn_live.LiveConfig), subs ...dbn_live.SubscriptionRequestMsg) (*dbn_live.LiveClient, *dbn.DbnScanner) {
	GinkgoHelper()
	cfg := dbn_live.LiveConfig{
		ApiKey:  strings.Repeat("a", dbn_live.API_KEY_LENGTH),
		Dataset: testServerDataset,
		Gateway: "127.0.0.1",
		Port:    uint16(addr.Port),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := dbn_live.NewLiveClient(cfg)
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = client.Stop() })
	_, err = client.Authenticate(cfg.ApiKey)
	Expect(err).ToNot(HaveOccurred())
	for _, sub := range subs {
		Expect(client.Subscribe(sub)).To(Succeed())
	}
	Expect(client.Start()).To(Succeed())
	return client, client.GetDbnScanner()
}

func esh1(schema string) dbn_live.SubscriptionRequestMsg {
	return dbn_live.SubscriptionRequestMsg{Schema: schema, StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ESH1"}}
}

// readUntil reads records up to and including the first one matching stop,
// failing if that takes longer than timeout or the stream ends first.
func readUntil(scanner *dbn.DbnScanner, timeout time.Duration, stop func(streamRecord) bool) []streamRecord {
	GinkgoHelper()
	result := make(chan []streamRecord, 1)
	go func() {
		defer GinkgoRecover()
		var out []streamRecord
		for scanner.Next() {
			raw := append([]byte(nil), scanner.GetLastRecord()[:scanner.GetLastSize()]...)
			rec := streamRecord{rtype: dbn.RType(raw[1]), raw: raw}
			out = append(out, rec)
			if stop(rec) {
				result <- out
				return
			}
		}
		result <- nil
	}()
	var out []streamRecord
	Eventually(result, timeout).Should(Receive(&out))
	Expect(out).ToNot(BeEmpty(), "stream ended before the expected record: %v", scanner.Error())
	return out
}

func isData(rec streamRecord) bool {
	return rec.rtype == dbn.RType_Mbp0 || rec.rtype == dbn.RType_Mbp1
}

func isSystemCode(code int) func(streamRecord) bool {
	return func(rec streamRecord) bool {
		return rec.rtype == dbn.RType_System && systemMsgOf(rec).Code == dbn.SystemCode(code)
	}
}

func countSystemCode(recs []streamRecord, code int) int {
	n := 0
	for _, rec := range recs {
		if isSystemCode(code)(rec) {
			n++
		}
	}
	return n
}

// startSyntheticServer starts a server over a synthetic trades file.
func startSyntheticServer(cfg ServerConfig, tsRecvs []uint64) *net.TCPAddr {
	GinkgoHelper()
	cfg.Files = []string{writeSyntheticTrades(GinkgoT(), GinkgoT().TempDir(), tsRecvs)}
	addr, stop := startTestServer(cfg)
	DeferCleanup(stop)
	return addr
}

var _ = Describe("Server pacing", func() {
	It("paces at the configured rate", func() {
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockSession, AtEnd: AtEndClose},
			[]uint64{syntheticT0, syntheticT0 + uint64(200*time.Millisecond)})
		_, scanner := connectClient(addr, nil, esh1("trades"))

		var arrivals []time.Time
		var all []streamRecord
		for len(arrivals) < 2 {
			recs := readUntil(scanner, 2*time.Second, isData)
			arrivals = append(arrivals, time.Now())
			all = append(all, recs...)
		}
		Expect(arrivals[1].Sub(arrivals[0])).To(BeNumerically(">=", 180*time.Millisecond))
		Expect(countSystemCode(all, dbn.SystemCode_SlowReaderWarning)).To(BeZero())
	})

	It("shared clock joins in progress", func() {
		clock := newFakeNow()
		sec := uint64(time.Second)
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockShared, Now: clock.Now},
			[]uint64{syntheticT0, syntheticT0 + 10*sec, syntheticT0 + 20*sec})
		clock.Advance(15 * time.Second)
		_, scanner := connectClient(addr, nil, esh1("trades"))
		clock.Advance(10 * time.Second) // the subscription was handled before the metadata arrived

		recs := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(recs[len(recs)-1].raw)).To(Equal(syntheticT0 + 20*sec))
	})

	It("session clock starts from the beginning", func() {
		clock := newFakeNow()
		sec := uint64(time.Second)
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockSession, Now: clock.Now},
			[]uint64{syntheticT0, syntheticT0 + 10*sec, syntheticT0 + 20*sec})
		clock.Advance(15 * time.Second)
		_, scanner := connectClient(addr, nil, esh1("trades"))

		recs := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(recs[len(recs)-1].raw)).To(Equal(syntheticT0))
	})

	It("accepts subscriptions after start", func() {
		clock := newFakeNow()
		addr := startStreamServer(ServerConfig{Rate: 1, Clock: ClockSession, Now: clock.Now})
		client, scanner := connectClient(addr, nil, esh1("mbp-1"))
		clock.Advance(200 * time.Microsecond) // advance from firstTs (ts_event) to first record's ts_recv
		first := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(first[len(first)-1].raw)).To(Equal(testStreamTsRecvs[0]))

		// Move playback past every record, so the trades replay is all in the past.
		clock.Advance(200 * time.Millisecond)
		sub := esh1("trades")
		sub.ID = 9
		sub.Start = time.Unix(0, int64(testStreamTsRecvs[0])).UTC()
		Expect(client.Subscribe(sub)).To(Succeed())

		recs := readUntil(scanner, 2*time.Second, isSystemCode(dbn.SystemCode_ReplayCompleted))
		done := systemMsgOf(recs[len(recs)-1])
		Expect(dbn.TrimNullBytes(done.Message[:])).To(Equal("Finished trades replay"))

		mappingAt, ackAt := -1, -1
		var trades []uint64
		for i, rec := range recs {
			switch rec.rtype {
			case dbn.RType_SymbolMapping:
				mappingAt = i
			case dbn.RType_System:
				if msg := systemMsgOf(rec); msg.Code == dbn.SystemCode(dbn.SystemCode_SubscriptionAck) {
					Expect(dbn.TrimNullBytes(msg.Message[:])).To(Equal("Subscription request 9 for trades data succeeded"))
					ackAt = i
				}
			case dbn.RType_Mbp0:
				Expect(ackAt).To(BeNumerically(">", mappingAt))
				Expect(mappingAt).To(BeNumerically(">=", 0))
				trades = append(trades, recordTsRecv(rec.raw))
			}
		}
		Expect(trades).To(Equal(testStreamTsRecvs[2:]))
		Expect(countSystemCode(recs, dbn.SystemCode_ReplayCompleted)).To(Equal(1))

		// A later subscription's ack arrives with no second ReplayCompleted.
		Expect(client.Subscribe(esh1("mbp-1"))).To(Succeed())
		later := readUntil(scanner, 2*time.Second, isSystemCode(dbn.SystemCode_SubscriptionAck))
		Expect(countSystemCode(later, dbn.SystemCode_ReplayCompleted)).To(BeZero())
	})

	It("does not duplicate records for overlapping subscriptions", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		_, scanner := connectClient(addr, nil, esh1("mbp-1"), esh1("mbp-1"))
		recs := readRecords(scanner, -1)
		mbp1 := 0
		for _, rec := range recs {
			if rec.rtype == dbn.RType_Mbp1 {
				mbp1++
			}
		}
		Expect(mbp1).To(Equal(2))
		Expect(countSystemCode(recs, dbn.SystemCode_SubscriptionAck)).To(Equal(2))
		mappings := 0
		for _, rec := range recs {
			if rec.rtype == dbn.RType_SymbolMapping {
				mappings++
			}
		}
		Expect(mappings).To(Equal(2)) // each subscription gets its own mapping
	})

	It("joins a looping shared clock in the gap after a later lap", func() {
		clock := newFakeNow()
		sec, day := uint64(time.Second), uint64(24*time.Hour)
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockShared, AtEnd: AtEndLoop, Now: clock.Now},
			[]uint64{syntheticT0, syntheticT0 + 10*sec})
		// One full lap plus past the last record: lap 1, after its data.
		clock.Advance(24*time.Hour + 15*time.Second)
		_, scanner := connectClient(addr, nil, esh1("trades"))
		clock.Advance(24 * time.Hour) // lap 2's first record is now due

		recs := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(recs[len(recs)-1].raw)).To(Equal(syntheticT0 + 2*day))
	})

	// slowReaderSetup streams records at t0 and t0+1s on a fake session clock,
	// reads the first, then moves the clock 2s so the second is taken late.
	slowReaderSetup := func(behavior dbn.SlowReaderBehavior) *dbn.DbnScanner {
		GinkgoHelper()
		clock := newFakeNow()
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockSession, AtEnd: AtEndClose,
			SlowReaderLag: 50 * time.Millisecond, Now: clock.Now},
			[]uint64{syntheticT0, syntheticT0 + uint64(time.Second)})
		_, scanner := connectClient(addr, func(c *dbn_live.LiveConfig) { c.SlowReaderBehavior = behavior }, esh1("trades"))
		first := readUntil(scanner, 2*time.Second, isData)
		Expect(recordTsRecv(first[len(first)-1].raw)).To(Equal(syntheticT0))
		clock.Advance(2 * time.Second)
		return scanner
	}
	isEndOfReplay := func(rec streamRecord) bool {
		return rec.rtype == dbn.RType_System && dbn.TrimNullBytes(systemMsgOf(rec).Message[:]) == "End of replay data"
	}

	It("warns slow readers", func() {
		scanner := slowReaderSetup(dbn.SlowReaderBehavior_Warn)
		recs := readUntil(scanner, 2*time.Second, isEndOfReplay)
		Expect(countSystemCode(recs, dbn.SystemCode_SlowReaderWarning)).To(Equal(1))
		for _, rec := range recs {
			if isSystemCode(dbn.SystemCode_SlowReaderWarning)(rec) {
				Expect(dbn.TrimNullBytes(systemMsgOf(rec).Message[:])).To(Equal("Warning: slow reading"))
			}
		}
		data := dataRecords(recs)
		Expect(data).To(HaveLen(1)) // the late record is still sent
		Expect(recordTsRecv(data[0].raw)).To(Equal(syntheticT0 + uint64(time.Second)))
	})

	It("skips late records for slow readers with slow_reader_behavior=skip", func() {
		scanner := slowReaderSetup(dbn.SlowReaderBehavior_Skip)
		recs := readUntil(scanner, 2*time.Second, isEndOfReplay)
		Expect(countSystemCode(recs, dbn.SystemCode_SlowReaderWarning)).To(Equal(1))
		var sawSkipErr bool
		for _, rec := range recs {
			if rec.rtype == dbn.RType_Error && errorMsgOf(rec).Code == dbn.ErrorCode(dbn.ErrorCode_SkippedRecordsAfterSlowReading) {
				sawSkipErr = true
			}
		}
		Expect(sawSkipErr).To(BeTrue())
		Expect(dataRecords(recs)).To(BeEmpty())
	})

	It("does not count the scan to a late join point against a slow reader", func() {
		// The records before the join point take a few milliseconds to scan
		// past before streaming begins. The record due right at the join is
		// late by that scan, which must not be reported as a slow reader, even
		// with a lag of a microsecond. (It is the only record after the join,
		// so no pacing jitter can trip the tiny lag.)
		const dense = 250_000
		joinTs := syntheticT0 + uint64(time.Hour)
		tsRecvs := make([]uint64, 0, dense+1)
		for i := range dense {
			tsRecvs = append(tsRecvs, syntheticT0+uint64(i)*1000)
		}
		tsRecvs = append(tsRecvs, joinTs)
		start := StartSpec{Kind: StartAt, At: time.Unix(0, int64(joinTs)).UTC()}
		addr := startSyntheticServer(ServerConfig{Rate: 1, Clock: ClockSession, Start: start, AtEnd: AtEndClose,
			SlowReaderLag: time.Microsecond}, tsRecvs)
		_, scanner := connectClient(addr, nil, esh1("trades"))

		recs := readUntil(scanner, 20*time.Second, isEndOfReplay)
		Expect(countSystemCode(recs, dbn.SystemCode_SlowReaderWarning)).To(BeZero())
		data := dataRecords(recs)
		Expect(data).To(HaveLen(1))
		Expect(recordTsRecv(data[0].raw)).To(Equal(joinTs))
	})

	It("streams ALL_SYMBOLS from a file without symbol mappings", func() {
		path := writeSyntheticFile(GinkgoT(), filepath.Join(GinkgoT().TempDir(), "nomap.trades.dbn"), dbn.Schema_Trades, nil, nil,
			[]uint64{syntheticT0, syntheticT0 + 1000})
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Rate: 0, AtEnd: AtEndClose})
		DeferCleanup(stop)
		sub := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ALL_SYMBOLS"}, ID: 3}
		_, scanner := connectClient(addr, nil, sub)

		recs := readUntil(scanner, 2*time.Second, isEndOfReplay)
		Expect(recs[0].rtype).To(Equal(dbn.RType_System))
		Expect(dbn.TrimNullBytes(systemMsgOf(recs[0]).Message[:])).To(Equal("Subscription request 3 for trades data succeeded"))
		data := dataRecords(recs)
		Expect(data).To(HaveLen(2))
		Expect(recordTsRecv(data[0].raw)).To(Equal(syntheticT0))
		for _, rec := range recs {
			Expect(rec.rtype).ToNot(Equal(dbn.RType_Error))
		}
	})

	It("keeps other instruments when ALL_SYMBOLS overlaps a symbol subscription", func() {
		day := func(ts uint64) uint32 {
			y, m, d := time.Unix(0, int64(ts)).UTC().Date()
			return uint32(y*10000 + int(m)*100 + d)
		}
		iv := func(id string) []dbn.MappingInterval {
			return []dbn.MappingInterval{{StartDate: day(syntheticT0), EndDate: day(syntheticT0 + nanosPerDay), Symbol: id}}
		}
		tss := []uint64{syntheticT0, syntheticT0 + 1, syntheticT0 + 2, syntheticT0 + 3}
		meta := dbn.Metadata{
			VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Trades, Start: tss[0], End: tss[3] + 1,
			StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset: testServerDataset, Symbols: []string{"ESH1", "NQH1"},
			Mappings: []dbn.SymbolMapping{{RawSymbol: "ESH1", Intervals: iv("5482")}, {RawSymbol: "NQH1", Intervals: iv("5483")}},
		}
		path := writeSyntheticDBNFor(GinkgoT(), filepath.Join(GinkgoT().TempDir(), "two.trades.dbn"), &meta, tss, []uint32{5482, 5483})
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Rate: 0, AtEnd: AtEndClose})
		DeferCleanup(stop)

		all := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ALL_SYMBOLS"}}
		_, scanner := connectClient(addr, nil, esh1("trades"), all, esh1("trades"))
		recs := readRecords(scanner, -1)
		var ids []uint32
		for _, rec := range dataRecords(recs) {
			ids = append(ids, binary.LittleEndian.Uint32(rec.raw[4:8]))
		}
		Expect(ids).To(Equal([]uint32{5482, 5483, 5482, 5483}))
	})

	It("reports a read error without completing the replay", func() {
		clock := newFakeNow()
		sec := uint64(time.Second)
		path := writeSyntheticTrades(GinkgoT(), GinkgoT().TempDir(), []uint64{syntheticT0, syntheticT0 + sec, syntheticT0 + 2*sec})
		info, err := os.Stat(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.Truncate(path, info.Size()-10)).To(Succeed()) // cut the last record short
		addr, stop := startTestServer(ServerConfig{Files: []string{path}, Rate: 1, Now: clock.Now})
		DeferCleanup(stop)
		clock.Advance(time.Minute) // all data is in the past, so the replay has history to send

		sub := esh1("trades")
		sub.Start = time.Unix(0, int64(syntheticT0)).UTC()
		_, scanner := connectClient(addr, nil, sub)
		recs := readUntil(scanner, 2*time.Second, func(rec streamRecord) bool { return rec.rtype == dbn.RType_Error })
		Expect(errorMsgOf(recs[len(recs)-1]).Code).To(Equal(dbn.ErrorCode(dbn.ErrorCode_InternalError)))
		Expect(countSystemCode(recs, dbn.SystemCode_ReplayCompleted)).To(BeZero())
		Expect(dataRecords(recs)).To(HaveLen(2))
	})

	It("does not duplicate records when ALL_SYMBOLS overlaps a symbol subscription", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		all := dbn_live.SubscriptionRequestMsg{Schema: "mbp-1", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ALL_SYMBOLS"}}
		_, scanner := connectClient(addr, nil, esh1("mbp-1"), all, esh1("mbp-1"))
		recs := readRecords(scanner, -1)
		Expect(countSystemCode(recs, dbn.SystemCode_SubscriptionAck)).To(Equal(3))
		Expect(dataRecords(recs)).To(HaveLen(2))
	})

	It("filters start cutoffs on ts_event except for BBO and CBBO which use ts_recv", func() {
		var trade dbn.Mbp0Msg
		trade.Header.Length = uint8(dbn.Mbp0Msg_Size / 4)
		trade.Header.RType = dbn.RType_Mbp0
		trade.Header.TsEvent = 100
		trade.TsRecv = 200
		rawTrade, err := binary.Append(nil, binary.LittleEndian, &trade)
		Expect(err).ToNot(HaveOccurred())

		Expect(recordCutoffTs(dbn.Schema_Trades, rawTrade)).To(Equal(uint64(100)))
		Expect(recordCutoffTs(dbn.Schema_Bbo1S, rawTrade)).To(Equal(uint64(200)))
		Expect(recordCutoffTs(dbn.Schema_Cbbo1M, rawTrade)).To(Equal(uint64(200)))

		var bbo dbn.BboMsg
		bbo.Header.Length = uint8(dbn.BboMsg_Size / 4)
		bbo.Header.RType = dbn.RType_Bbo1S
		bbo.Header.TsEvent = 100
		bbo.TsRecv = 200
		rawBbo, err := binary.Append(nil, binary.LittleEndian, &bbo)
		Expect(err).ToNot(HaveOccurred())
		Expect(recordCutoffTs(dbn.Schema_Mixed, rawBbo)).To(Equal(uint64(200)))
	})

	It("drops recorded SystemMsg and ErrorMsg records under ALL_SYMBOLS and preserves SymbolMappingMsg under skip", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "with_ctl.trades.dbn")
		f, err := os.Create(path)
		Expect(err).ToNot(HaveOccurred())
		meta := dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Schema:        dbn.Schema_Trades,
			Start:         syntheticT0,
			End:           syntheticT0 + uint64(3*time.Second),
			StypeIn:       dbn.SType_RawSymbol,
			StypeOut:      dbn.SType_InstrumentId,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset:       testServerDataset,
		}
		Expect(meta.Write(f)).To(Succeed())

		writeTrade := func(ts uint64) {
			m := dbn.NewMbp0Msg()
			m.Header.InstrumentID = 5482
			m.Header.TsEvent = ts
			m.TsRecv = ts
			Expect(binary.Write(f, binary.LittleEndian, &m)).To(Succeed())
		}
		writeTrade(syntheticT0)

		// Recorded gateway SystemMsg and ErrorMsg in the file (must be dropped).
		_, err = f.Write(encodeSystemRecord(nil, syntheticT0+100, dbn.SystemCode_Heartbeat, "Recorded heartbeat"))
		Expect(err).ToNot(HaveOccurred())
		_, err = f.Write(encodeErrorRecord(nil, syntheticT0+200, dbn.ErrorCode_InternalError, "Recorded error"))
		Expect(err).ToNot(HaveOccurred())

		// In-band SymbolMappingMsg and a late trade at t0 + 1s.
		sm := dbn.NewSymbolMappingMsgV2()
		sm.Header.InstrumentID = 9999
		sm.Header.TsEvent = syntheticT0 + uint64(time.Second)
		sm.StypeIn = dbn.SType_RawSymbol
		sm.StypeInSymbol = "NQH1"
		sm.StypeOut = dbn.SType_InstrumentId
		sm.StypeOutSymbol = "9999"
		sm.StartTs = syntheticT0
		sm.EndTs = dbn.UNDEF_TIMESTAMP
		_, err = f.Write(sm.AppendRaw(nil))
		Expect(err).ToNot(HaveOccurred())
		writeTrade(syntheticT0 + uint64(time.Second))
		Expect(f.Close()).To(Succeed())

		clock := newFakeNow()
		addr, stop := startTestServer(ServerConfig{
			Files:         []string{path},
			Rate:          1,
			Clock:         ClockSession,
			AtEnd:         AtEndClose,
			SlowReaderLag: 50 * time.Millisecond,
			Now:           clock.Now,
		})
		DeferCleanup(stop)

		sub := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ALL_SYMBOLS"}}
		_, scanner := connectClient(addr, func(c *dbn_live.LiveConfig) { c.SlowReaderBehavior = dbn.SlowReaderBehavior_Skip }, sub)

		first := readUntil(scanner, 2*time.Second, isData)
		for _, rec := range first {
			if rec.rtype == dbn.RType_System {
				Expect(dbn.TrimNullBytes(systemMsgOf(rec).Message[:])).ToNot(Equal("Recorded heartbeat"))
			}
			Expect(rec.rtype).ToNot(Equal(dbn.RType_Error))
		}

		// Advance 2s so the records at t0+1s are late: the trade should be skipped, but the SymbolMappingMsg preserved.
		clock.Advance(2 * time.Second)
		rest := readUntil(scanner, 2*time.Second, isEndOfReplay)
		Expect(dataRecords(rest)).To(BeEmpty())
		var sawMapping, sawSkipErr bool
		for _, rec := range rest {
			switch rec.rtype {
			case dbn.RType_SymbolMapping:
				sawMapping = true
			case dbn.RType_Error:
				Expect(errorMsgOf(rec).Code).To(Equal(dbn.ErrorCode(dbn.ErrorCode_SkippedRecordsAfterSlowReading)))
				sawSkipErr = true
			case dbn.RType_System:
				Expect(dbn.TrimNullBytes(systemMsgOf(rec).Message[:])).ToNot(Equal("Recorded heartbeat"))
			}
		}
		Expect(sawMapping).To(BeTrue())
		Expect(sawSkipErr).To(BeTrue())
	})

	It("clears partial subscription state on a parse error in subscriptionAssembler", func() {
		var asm subscriptionAssembler
		_, ok := asm.parse([]byte("schema=trades|stype_in=raw_symbol|symbols=ESH1|is_last=0\n"))
		Expect(ok).To(BeFalse())

		item, ok := asm.parse([]byte("not_a_valid_control_line\n"))
		Expect(ok).To(BeTrue())
		Expect(item.err).To(HaveOccurred())

		item, ok = asm.parse([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=NQH1|is_last=1\n"))
		Expect(ok).To(BeTrue())
		Expect(item.err).ToNot(HaveOccurred())
		Expect(item.sub.Schema).To(Equal("mbp-1"))
		Expect(item.sub.Symbols).To(Equal([]string{"NQH1"}))
	})

	It("unsubscribes specific symbols and ALL_SYMBOLS mid-session in Server", func() {
		day := func(ts uint64) uint32 {
			y, m, d := time.Unix(0, int64(ts)).UTC().Date()
			return uint32(y*10000 + int(m)*100 + d)
		}
		iv := func(id string) []dbn.MappingInterval {
			return []dbn.MappingInterval{{StartDate: day(syntheticT0), EndDate: day(syntheticT0 + nanosPerDay), Symbol: id}}
		}
		sec := uint64(time.Second)
		tss := []uint64{syntheticT0, syntheticT0 + sec, syntheticT0 + 2*sec, syntheticT0 + 3*sec}
		meta := dbn.Metadata{
			VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Trades, Start: tss[0], End: tss[3] + 1,
			StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset: testServerDataset, Symbols: []string{"ESH1", "NQH1"},
			Mappings: []dbn.SymbolMapping{{RawSymbol: "ESH1", Intervals: iv("5482")}, {RawSymbol: "NQH1", Intervals: iv("5483")}},
		}
		path := writeSyntheticDBNFor(GinkgoT(), filepath.Join(GinkgoT().TempDir(), "two.trades.dbn"), &meta, tss, []uint32{5482, 5483})

		clock := newFakeNow()
		addr, stop := startTestServer(ServerConfig{
			Files: []string{path},
			Rate:  1,
			Clock: ClockSession,
			AtEnd: AtEndClose,
			Now:   clock.Now,
		})
		DeferCleanup(stop)

		subAll := dbn_live.SubscriptionRequestMsg{Schema: "trades", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ALL_SYMBOLS"}}
		client, scanner := connectClient(addr, nil, subAll)

		// Read the first record (t0, instrument 5482). At this point the second record (t0+1s, 5483)
		// or third record (t0+2s, 5482) is prefetched inside the merger.
		first := readUntil(scanner, 2*time.Second, isData)
		Expect(binary.LittleEndian.Uint32(first[len(first)-1].raw[4:8])).To(Equal(uint32(5482)))

		// Unsubscribe ESH1 (5482) while NQH1 (5483) remains subscribed via ALL_SYMBOLS.
		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())

		ackRecs := readUntil(scanner, 2*time.Second, isSystemCode(dbn.SystemCode_UnsubscribeAck))
		ack := systemMsgOf(ackRecs[len(ackRecs)-1])
		Expect(dbn.TrimNullBytes(ack.Message[:])).To(Equal("Unsubscribe request for trades data succeeded"))

		// Advance clock past all remaining timestamps: only NQH1 (5483) records should arrive.
		clock.Advance(5 * time.Second)
		rest := readUntil(scanner, 2*time.Second, isEndOfReplay)
		var ids []uint32
		for _, rec := range dataRecords(rest) {
			ids = append(ids, binary.LittleEndian.Uint32(rec.raw[4:8]))
		}
		Expect(ids).To(Equal([]uint32{5483, 5483}))
	})

	It("supports chunked (>500 symbols) and ALL_SYMBOLS unsubscriptions in Server", func() {
		clock := newFakeNow()
		addr := startStreamServer(ServerConfig{Rate: 1, Clock: ClockSession, AtEnd: AtEndClose, Now: clock.Now})
		client, scanner := connectClient(addr, nil, esh1("mbp-1"), esh1("trades"))

		// Unsubscribe trades using >500 symbols (chunked with is_last=0) plus ALL_SYMBOLS for trades.
		syms := numberedSymbols(501)
		syms[500] = "ESH1"
		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: syms,
		})).To(Succeed())
		ackRecs := readUntil(scanner, 2*time.Second, isSystemCode(dbn.SystemCode_UnsubscribeAck))
		Expect(dbn.TrimNullBytes(systemMsgOf(ackRecs[len(ackRecs)-1]).Message[:])).To(Equal("Unsubscribe request for trades data succeeded"))

		// Reject invalid stype_in and non-numeric instrument_id on unsubscribe without dropping the session.
		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_Continuous,
			Symbols: []string{"ES.c.0"},
		})).To(Succeed())
		errRecs := readUntil(scanner, 2*time.Second, func(rec streamRecord) bool { return rec.rtype == dbn.RType_Error })
		Expect(errorMsgOf(errRecs[len(errRecs)-1]).Code).To(Equal(dbn.ErrorCode(dbn.ErrorCode_InvalidSubscription)))

		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_InstrumentId,
			Symbols: []string{"not-an-id"},
		})).To(Succeed())
		errRecs = readUntil(scanner, 2*time.Second, func(rec streamRecord) bool { return rec.rtype == dbn.RType_Error })
		Expect(errorMsgOf(errRecs[len(errRecs)-1]).Code).To(Equal(dbn.ErrorCode(dbn.ErrorCode_SymbolResolutionFailed)))

		// Advance clock: mbp-1 records arrive, while unsubscribed trades records do not.
		clock.Advance(time.Second)
		rest := readUntil(scanner, 2*time.Second, isEndOfReplay)
		for _, rec := range dataRecords(rest) {
			Expect(rec.rtype).To(Equal(dbn.RType_Mbp1))
		}
		Expect(dataRecords(rest)).To(HaveLen(2))
	})

	It("scopes symbol resolution to each mapping interval's date range across multi-day files", func() {
		day := func(ts uint64) uint32 {
			y, m, d := time.Unix(0, int64(ts)).UTC().Date()
			return uint32(y*10000 + int(m)*100 + d)
		}
		day0 := syntheticT0
		day1 := syntheticT0 + nanosPerDay
		day2 := syntheticT0 + 2*nanosPerDay

		// On day 0: ESH1 -> 100, NQH1 -> 200.
		// On day 1: ESH1 -> 200, NQH1 -> 100 (reassigned IDs).
		meta0 := dbn.Metadata{
			VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Trades, Start: day0, End: day0 + 2000,
			StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset: testServerDataset, Symbols: []string{"ESH1", "NQH1"},
			Mappings: []dbn.SymbolMapping{
				{RawSymbol: "ESH1", Intervals: []dbn.MappingInterval{{StartDate: day(day0), EndDate: day(day1), Symbol: "100"}}},
				{RawSymbol: "NQH1", Intervals: []dbn.MappingInterval{{StartDate: day(day0), EndDate: day(day1), Symbol: "200"}}},
			},
		}
		meta1 := dbn.Metadata{
			VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Trades, Start: day1, End: day1 + 2000,
			StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId, SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset: testServerDataset, Symbols: []string{"ESH1", "NQH1"},
			Mappings: []dbn.SymbolMapping{
				{RawSymbol: "ESH1", Intervals: []dbn.MappingInterval{{StartDate: day(day1), EndDate: day(day2), Symbol: "200"}}},
				{RawSymbol: "NQH1", Intervals: []dbn.MappingInterval{{StartDate: day(day1), EndDate: day(day2), Symbol: "100"}}},
			},
		}
		dir := GinkgoT().TempDir()
		f0 := writeSyntheticDBNFor(GinkgoT(), filepath.Join(dir, "d0.trades.dbn"), &meta0, []uint64{day0 + 100, day0 + 200}, []uint32{100, 200})
		f1 := writeSyntheticDBNFor(GinkgoT(), filepath.Join(dir, "d1.trades.dbn"), &meta1, []uint64{day1 + 100, day1 + 200}, []uint32{100, 200})

		addr, stop := startTestServer(ServerConfig{
			Files: []string{f0, f1},
			Rate:  0,
			AtEnd: AtEndClose,
		})
		DeferCleanup(stop)

		// Subscribing to ESH1 should deliver ID 100 on day 0 and ID 200 on day 1 (never NQH1's records).
		_, scanner := connectClient(addr, nil, esh1("trades"))
		recs := dataRecords(readUntil(scanner, 2*time.Second, isEndOfReplay))
		Expect(recs).To(HaveLen(2))
		var m0, m1 dbn.Mbp0Msg
		Expect(m0.Fill_Raw(recs[0].raw)).To(Succeed())
		Expect(m1.Fill_Raw(recs[1].raw)).To(Succeed())
		Expect(m0.Header.InstrumentID).To(Equal(uint32(100)))
		Expect(m0.Header.TsEvent).To(Equal(day0 + 100))
		Expect(m1.Header.InstrumentID).To(Equal(uint32(200)))
		Expect(m1.Header.TsEvent).To(Equal(day1 + 200))
	})

	It("normalises ts_out=1 input files for both ts_out=0 and ts_out=1 clients", func() {
		day := func(ts uint64) uint32 {
			y, m, d := time.Unix(0, int64(ts)).UTC().Date()
			return uint32(y*10000 + int(m)*100 + d)
		}
		meta := dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Schema:        dbn.Schema_Trades,
			Start:         syntheticT0,
			End:           syntheticT0 + 1000,
			StypeIn:       dbn.SType_RawSymbol,
			StypeOut:      dbn.SType_InstrumentId,
			TsOut:         1,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset:       testServerDataset,
			Symbols:       []string{"ESH1"},
			Mappings: []dbn.SymbolMapping{{
				RawSymbol: "ESH1",
				Intervals: []dbn.MappingInterval{{
					StartDate: day(syntheticT0),
					EndDate:   day(syntheticT0 + nanosPerDay),
					Symbol:    "5482",
				}},
			}},
		}
		path := filepath.Join(GinkgoT().TempDir(), "tsout.trades.dbn")
		f, err := os.Create(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.Write(f)).To(Succeed())

		rec := dbn.Mbp0Msg{
			Header: dbn.RHeader{
				Length:       uint8((dbn.Mbp0Msg_Size + 8) / 4),
				RType:        dbn.RType_Mbp0,
				PublisherID:  1,
				InstrumentID: 5482,
				TsEvent:      syntheticT0,
			},
			Price:  100 * 1_000_000_000,
			Size:   1,
			Action: uint8(dbn.Action_Trade),
			Side:   uint8(dbn.Side_Bid),
			TsRecv: syntheticT0,
		}
		Expect(binary.Write(f, binary.LittleEndian, &rec)).To(Succeed())
		Expect(binary.Write(f, binary.LittleEndian, uint64(123456789))).To(Succeed())
		Expect(f.Close()).To(Succeed())

		tSend := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
		addr, stop := startTestServer(ServerConfig{
			Files: []string{path},
			Rate:  0,
			AtEnd: AtEndClose,
			Now:   func() time.Time { return tSend },
		})
		DeferCleanup(stop)

		// Client with SendTsOut=false receives exact Mbp0Msg_Size bytes.
		_, scNoTsOut := connectClient(addr, nil, esh1("trades"))
		recsNoTsOut := dataRecords(readUntil(scNoTsOut, 2*time.Second, isEndOfReplay))
		Expect(recsNoTsOut).To(HaveLen(1))
		Expect(recsNoTsOut[0].raw).To(HaveLen(dbn.Mbp0Msg_Size))
		Expect(int(recsNoTsOut[0].raw[0]) * 4).To(Equal(dbn.Mbp0Msg_Size))

		// Client with SendTsOut=true receives Mbp0Msg_Size + 8 bytes with the server's fresh ts_out.
		_, scWithTsOut := connectClient(addr, func(c *dbn_live.LiveConfig) { c.SendTsOut = true }, esh1("trades"))
		recsWithTsOut := dataRecords(readUntil(scWithTsOut, 2*time.Second, isEndOfReplay))
		Expect(recsWithTsOut).To(HaveLen(1))
		Expect(recsWithTsOut[0].raw).To(HaveLen(dbn.Mbp0Msg_Size + 8))
		Expect(int(recsWithTsOut[0].raw[0]) * 4).To(Equal(dbn.Mbp0Msg_Size + 8))
		gotTsOut := binary.LittleEndian.Uint64(recsWithTsOut[0].raw[dbn.Mbp0Msg_Size:])
		Expect(gotTsOut).To(Equal(uint64(tSend.UnixNano())))
	})
})
