// Copyright (c) 2026 Neomantra Corp

package dbn_live_server_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	dbn_live_server "github.com/NimbleMarkets/dbn-go/live/server"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type sliceRecordSource struct {
	records [][]byte
	idx     int
}

func (s *sliceRecordSource) Next() bool {
	if s.idx >= len(s.records) {
		return false
	}
	s.idx++
	return true
}

func (s *sliceRecordSource) GetLastRecord() []byte {
	return s.records[s.idx-1]
}

func (s *sliceRecordSource) Error() error {
	return nil
}

// gatedWriteConn wraps a net.Conn and blocks Write while gate is non-nil and open,
// deterministically simulating a slow reader whose socket send buffer is full.
type gatedWriteConn struct {
	net.Conn
	mu     sync.Mutex
	gate   <-chan struct{}
	closed chan struct{}
	once   sync.Once
}

func (c *gatedWriteConn) setGate(ch <-chan struct{}) {
	c.mu.Lock()
	c.gate = ch
	c.mu.Unlock()
}

func (c *gatedWriteConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	return c.Conn.Write(p)
}

func (c *gatedWriteConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
	})
	return c.Conn.Close()
}

type trackingListener struct {
	net.Listener
	mu    sync.Mutex
	conns []*gatedWriteConn
}

func (l *trackingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(1024)
	}
	gc := &gatedWriteConn{Conn: c, closed: make(chan struct{})}
	l.mu.Lock()
	l.conns = append(l.conns, gc)
	l.mu.Unlock()
	return gc, nil
}

func startStreamServer(cfg dbn_live_server.StreamConfig) (*dbn_live_server.StreamServer, *net.TCPAddr) {
	srv, addr, _ := startTrackedStreamServer(cfg)
	return srv, addr
}

func startTrackedStreamServer(cfg dbn_live_server.StreamConfig) (*dbn_live_server.StreamServer, *net.TCPAddr, *trackingListener) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	srv, err := dbn_live_server.NewStreamServer(cfg)
	Expect(err).ToNot(HaveOccurred())

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())
	addr := rawLn.Addr().(*net.TCPAddr)
	ln := &trackingListener{Listener: rawLn}

	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ln)
	}()
	DeferCleanup(func() {
		Expect(srv.Close()).To(Succeed())
		Eventually(done, 2*time.Second).Should(Receive(BeNil()))
	})
	return srv, addr, ln
}

var _ = Describe("StreamServer", func() {
	const testKey = "db-0123456789abcdef0123456789abc"

	It("fans out published records from a message bus to multiple subscribed clients", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1609113600000000000, 1609200000000000000)
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "NQH1", "NQH1", 9999, 1609113600000000000, 1609200000000000000)

		makeClient := func(sym string) *dbn_live.LiveClient {
			c, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
				Logger:   slog.New(slog.DiscardHandler),
				ApiKey:   testKey,
				Dataset:  "GLBX.MDP3",
				Gateway:  "127.0.0.1",
				Port:     uint16(addr.Port),
				Encoding: dbn.Encoding_Dbn,
			})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = c.Stop() })
			_, err = c.Authenticate(testKey)
			Expect(err).ToNot(HaveOccurred())
			Expect(c.Subscribe(dbn_live.SubscriptionRequestMsg{
				Schema:  "ohlcv-1s",
				StypeIn: dbn.SType_RawSymbol,
				Symbols: []string{sym},
			})).To(Succeed())
			Expect(c.Start()).To(Succeed())
			return c
		}

		esClient := makeClient("ESH1")
		nqClient := makeClient("NQH1")

		// Read initial SymbolMappingMsg + SubscriptionAck from both clients so we know both sessions are active.
		expectInitialRecords := func(c *dbn_live.LiveClient, wantID uint32) {
			sc := c.GetDbnScanner()
			Expect(sc.Next()).To(BeTrue())
			sm, err := sc.DecodeSymbolMappingMsg()
			Expect(err).ToNot(HaveOccurred())
			Expect(sm.Header.InstrumentID).To(Equal(wantID))
			Expect(sc.Next()).To(BeTrue())
			sys, err := sc.DecodeSystemMsg()
			Expect(err).ToNot(HaveOccurred())
			Expect(sys.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_SubscriptionAck)))
		}
		expectInitialRecords(esClient, 5482)
		expectInitialRecords(nqClient, 9999)

		// Publish 2 records for ESH1 (5482) and 1 record for NQH1 (9999).
		makeOhlcvRaw := func(id uint32, openPx int64, ts uint64) []byte {
			var b bytes.Buffer
			meta := dbn.Metadata{
				VersionNum: dbn.HeaderVersion3, Schema: dbn.Schema_Ohlcv1S,
				StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId,
				SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen, Dataset: "GLBX.MDP3",
			}
			Expect(meta.Write(&b)).To(Succeed())
			hdrLen := b.Len()
			msg := dbn.OhlcvMsg{
				Header: dbn.RHeader{
					Length:       uint8(dbn.OhlcvMsg_Size / 4),
					RType:        dbn.RType_Ohlcv1S,
					PublisherID:  1,
					InstrumentID: id,
					TsEvent:      ts,
				},
				Open: openPx, High: openPx, Low: openPx, Close: openPx, Volume: 10,
			}
			raw, err := binary.Append(nil, binary.LittleEndian, &msg)
			Expect(err).ToNot(HaveOccurred())
			_ = hdrLen
			return raw
		}

		Expect(srv.Publish("GLBX.MDP3", makeOhlcvRaw(5482, 3700_000000000, 1000))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeOhlcvRaw(9999, 12000_000000000, 2000))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeOhlcvRaw(5482, 3701_000000000, 3000))).To(Succeed())
		srv.EndInput()

		collectOhlcv := func(c *dbn_live.LiveClient) []dbn.OhlcvMsg {
			sc := c.GetDbnScanner()
			var out []dbn.OhlcvMsg
			for sc.Next() {
				hdr, err := sc.GetLastHeader()
				Expect(err).ToNot(HaveOccurred())
				if hdr.RType == dbn.RType_Ohlcv1S {
					rec, err := dbn.DbnScannerDecode[dbn.OhlcvMsg](sc)
					Expect(err).ToNot(HaveOccurred())
					out = append(out, *rec)
				}
			}
			Expect(sc.Error()).To(Equal(io.EOF))
			return out
		}

		var esRecs, nqRecs []dbn.OhlcvMsg
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			esRecs = collectOhlcv(esClient)
		}()
		go func() {
			defer wg.Done()
			nqRecs = collectOhlcv(nqClient)
		}()
		wg.Wait()

		Expect(esRecs).To(HaveLen(2))
		Expect(esRecs[0].Open).To(Equal(int64(3700_000000000)))
		Expect(esRecs[1].Open).To(Equal(int64(3701_000000000)))
		Expect(nqRecs).To(HaveLen(1))
		Expect(nqRecs[0].Open).To(Equal(int64(12000_000000000)))
	})

	It("prepares a version 1 definition stream", func() {
		srv, _ := startStreamServer(dbn_live_server.StreamConfig{AtEnd: dbn_live_server.AtEndClose})

		reader, closer, err := dbn.MakeCompressedReader("../../tests/data/test_data.definition.v1.dbn.zst", false)
		Expect(err).ToNot(HaveOccurred())
		defer closer.Close()

		scanner, meta, err := srv.PrepareReader(reader)
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.VersionNum).To(Equal(uint8(dbn.HeaderVersion1)))
		Expect(meta.Schema).To(Equal(dbn.Schema_Definition))
		Expect(scanner.Next()).To(BeTrue())
	})

	It("streams a DBN reader with WaitForClient and AtEndClose", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			AtEnd:         dbn_live_server.AtEndClose,
			WaitForClient: true,
		})

		reader, closer, err := dbn.MakeCompressedReader("../../tests/data/test_data.mbp-1.v3.dbn.zst", false)
		Expect(err).ToNot(HaveOccurred())
		defer closer.Close()

		scanner, meta, err := srv.PrepareReader(reader)
		Expect(err).ToNot(HaveOccurred())

		ingestDone := make(chan error, 1)
		go func() {
			err := srv.StreamScanner(scanner, meta)
			srv.EndInput()
			ingestDone <- err
		}()

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })

		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		sc := client.GetDbnScanner()
		var mbpCount int
		for sc.Next() {
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_Mbp1 {
				Expect(hdr.InstrumentID).To(Equal(uint32(5482)))
				mbpCount++
			}
		}
		Expect(sc.Error()).To(Equal(io.EOF))
		Expect(mbpCount).To(Equal(2))
		Eventually(ingestDone, 2*time.Second).Should(Receive(BeNil()))
	})

	It("resolves pending symbol subscriptions from in-band SymbolMappingMsg records", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets:      []string{"GLBX.MDP3"},
			AtEnd:         dbn_live_server.AtEndClose,
			WaitForClient: true,
		})

		// Build a custom RecordSource whose first record is a SymbolMappingMsgV2
		// and second record is an Mbp0Msg (trades) for that instrument.
		sm := dbn.NewSymbolMappingMsgV2()
		sm.Header.InstrumentID = 5482
		sm.Header.TsEvent = 1000
		sm.StypeIn = dbn.SType_RawSymbol
		sm.StypeInSymbol = "ESH1"
		sm.StypeOut = dbn.SType_RawSymbol
		sm.StypeOutSymbol = "ESH1"
		sm.StartTs = 1000
		sm.EndTs = dbn.UNDEF_TIMESTAMP
		smRaw := sm.AppendRaw(nil)

		trade := dbn.Mbp0Msg{
			Header: dbn.RHeader{
				Length:       uint8(dbn.Mbp0Msg_Size / 4),
				RType:        dbn.RType_Mbp0,
				PublisherID:  1,
				InstrumentID: 5482,
				TsEvent:      2000,
			},
			Price: 3720_000000000,
			Size:  5,
		}
		tradeRaw, err := binary.Append(nil, binary.LittleEndian, &trade)
		Expect(err).ToNot(HaveOccurred())

		src := &sliceRecordSource{records: [][]byte{smRaw, tradeRaw}}
		ingestDone := make(chan error, 1)
		go func() {
			err := srv.IngestSource("GLBX.MDP3", dbn.Schema_Mixed, dbn.HeaderVersion3, src)
			srv.EndInput()
			ingestDone <- err
		}()

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })

		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		sc := client.GetDbnScanner()
		var gotMapping, gotTrade bool
		for sc.Next() {
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			switch hdr.RType {
			case dbn.RType_SymbolMapping:
				m, err := sc.DecodeSymbolMappingMsg()
				Expect(err).ToNot(HaveOccurred())
				Expect(m.StypeInSymbol).To(Equal("ESH1"))
				Expect(m.Header.InstrumentID).To(Equal(uint32(5482)))
				gotMapping = true
			case dbn.RType_Mbp0:
				Expect(gotMapping).To(BeTrue(), "SymbolMappingMsg must arrive before first trade")
				rec, err := dbn.DbnScannerDecode[dbn.Mbp0Msg](sc)
				Expect(err).ToNot(HaveOccurred())
				Expect(rec.Price).To(Equal(int64(3720_000000000)))
				gotTrade = true
			}
		}
		Expect(gotMapping).To(BeTrue())
		Expect(gotTrade).To(BeTrue())
		Eventually(ingestDone, 2*time.Second).Should(Receive(BeNil()))
	})

	It("does not block Publish or fast clients when slow readers lag, preserving all records on warn and marking the exact gap on skip without dropping mappings", func() {
		srv, addr, ln := startTrackedStreamServer(dbn_live_server.StreamConfig{
			Datasets:   []string{"GLBX.MDP3"},
			BufferSize: 16,
			AtEnd:      dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1000, dbn.UNDEF_TIMESTAMP)

		connectSub := func(behavior dbn.SlowReaderBehavior) (*dbn_live.LiveClient, *gatedWriteConn) {
			c, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
				Logger:             slog.New(slog.DiscardHandler),
				ApiKey:             testKey,
				Dataset:            "GLBX.MDP3",
				Gateway:            "127.0.0.1",
				Port:               uint16(addr.Port),
				Encoding:           dbn.Encoding_Dbn,
				SlowReaderBehavior: behavior,
			})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = c.Stop() })
			_, err = c.Authenticate(testKey)
			Expect(err).ToNot(HaveOccurred())
			// ESH1 is already resolved; NQH1 is pending and will arrive in-band while lagging.
			Expect(c.Subscribe(dbn_live.SubscriptionRequestMsg{
				Schema:  "trades",
				StypeIn: dbn.SType_RawSymbol,
				Symbols: []string{"ESH1", "NQH1"},
			})).To(Succeed())
			Expect(c.Start()).To(Succeed())
			// Read initial ESH1 SymbolMappingMsg + SubscriptionAck so session is active
			sc := c.GetDbnScanner()
			Expect(sc.Next()).To(BeTrue())
			Expect(sc.Next()).To(BeTrue())
			ln.mu.Lock()
			serverConn := ln.conns[len(ln.conns)-1]
			ln.mu.Unlock()
			return c, serverConn
		}

		slowWarnClient, slowWarnConn := connectSub(dbn.SlowReaderBehavior_Warn)
		slowSkipClient, slowSkipConn := connectSub(dbn.SlowReaderBehavior_Skip)
		fastClient, _ := connectSub(dbn.SlowReaderBehavior_Warn)

		// Block server writes on both slow clients so their session goroutines stall in
		// flush() after the first batch, forcing their per-session queues past BufferSize.
		releaseSlowWrites := make(chan struct{})
		var releaseOnce sync.Once
		unblockSlow := func() {
			releaseOnce.Do(func() {
				close(releaseSlowWrites)
			})
		}
		DeferCleanup(unblockSlow)
		slowWarnConn.setGate(releaseSlowWrites)
		slowSkipConn.setGate(releaseSlowWrites)

		const total = 200
		type clientResult struct {
			beforeGap  []uint64
			afterGap   []uint64
			sawWarn    bool
			sawSkip    bool
			sawNQMap   bool
			sawNQTrade bool
			sawUnres   bool
		}
		drainClient := func(c *dbn_live.LiveClient, stopAt int, onCaughtUp func()) clientResult {
			sc := c.GetDbnScanner()
			var res clientResult
			notifiedCaughtUp := false
			for sc.Next() {
				hdr, err := sc.GetLastHeader()
				Expect(err).ToNot(HaveOccurred())
				switch hdr.RType {
				case dbn.RType_Mbp0:
					if hdr.InstrumentID == 9999 {
						res.sawNQTrade = true
						continue
					}
					if res.sawSkip {
						res.afterGap = append(res.afterGap, hdr.TsEvent)
					} else {
						res.beforeGap = append(res.beforeGap, hdr.TsEvent)
					}
					if stopAt > 0 && len(res.beforeGap)+len(res.afterGap) == stopAt {
						return res
					}
				case dbn.RType_SymbolMapping:
					m, err := sc.DecodeSymbolMappingMsg()
					Expect(err).ToNot(HaveOccurred())
					if m.Header.InstrumentID == 9999 && m.StypeInSymbol == "NQH1" {
						res.sawNQMap = true
						if onCaughtUp != nil && res.sawSkip && !notifiedCaughtUp {
							notifiedCaughtUp = true
							onCaughtUp()
						}
					}
				case dbn.RType_System:
					sys, err := sc.DecodeSystemMsg()
					Expect(err).ToNot(HaveOccurred())
					if sys.Code == dbn.SystemCode(dbn.SystemCode_SlowReaderWarning) {
						res.sawWarn = true
					}
				case dbn.RType_Error:
					e, err := sc.DecodeErrorMsg()
					Expect(err).ToNot(HaveOccurred())
					switch e.Code {
					case dbn.ErrorCode(dbn.ErrorCode_SkippedRecordsAfterSlowReading):
						res.sawSkip = true
						if onCaughtUp != nil && res.sawNQMap && !notifiedCaughtUp {
							notifiedCaughtUp = true
							onCaughtUp()
						}
					case dbn.ErrorCode(dbn.ErrorCode_SymbolResolutionFailed):
						res.sawUnres = true
					}
				}
			}
			return res
		}

		fastDone := make(chan clientResult, 1)
		go func() {
			defer GinkgoRecover()
			fastDone <- drainClient(fastClient, total, nil)
		}()

		makeTrade := func(id uint32, seq uint64) []byte {
			t := dbn.Mbp0Msg{
				Header: dbn.RHeader{
					Length:       uint8(dbn.Mbp0Msg_Size / 4),
					RType:        dbn.RType_Mbp0,
					PublisherID:  1,
					InstrumentID: id,
					TsEvent:      seq,
				},
				Price: int64(seq),
				Size:  1,
			}
			raw, err := binary.Append(nil, binary.LittleEndian, &t)
			Expect(err).ToNot(HaveOccurred())
			return raw
		}

		for i := uint64(1); i <= total; i++ {
			Expect(srv.Publish("GLBX.MDP3", makeTrade(5482, i))).To(Succeed())
			if i == 100 {
				// Publish in-band SymbolMappingMsg for NQH1 -> 9999 while slow clients are lagging.
				sm := dbn.NewSymbolMappingMsgV2()
				sm.Header.PublisherID = 1
				sm.Header.InstrumentID = 9999
				sm.Header.TsEvent = 5000
				sm.StypeIn = dbn.SType_RawSymbol
				sm.StypeInSymbol = "NQH1"
				sm.StypeOut = dbn.SType_InstrumentId
				sm.StypeOutSymbol = "9999"
				sm.StartTs = 1000
				sm.EndTs = dbn.UNDEF_TIMESTAMP
				Expect(srv.Publish("GLBX.MDP3", sm.AppendRaw(nil))).To(Succeed())
			}
			if i%4 == 0 {
				time.Sleep(100 * time.Microsecond)
			}
		}

		// fastClient must receive all 200 records in order BEFORE slow clients are unblocked.
		var fastRes clientResult
		Eventually(fastDone, 2*time.Second).Should(Receive(&fastRes))
		Expect(fastRes.sawWarn).To(BeFalse())
		Expect(fastRes.sawSkip).To(BeFalse())
		Expect(fastRes.sawNQMap).To(BeTrue())
		Expect(fastRes.beforeGap).To(HaveLen(total))
		for i, seq := range fastRes.beforeGap {
			Expect(seq).To(Equal(uint64(i + 1)))
		}

		// Unblock slow clients; once slowSkipClient drains its retained prefix, the
		// SkippedRecordsAfterSlowReading gap marker, and the NQH1 SymbolMappingMsg,
		// publish post-recovery trades for ESH1 (seq 201) and NQH1 (9999) and end input.
		unblockSlow()
		skipRes := drainClient(slowSkipClient, 0, func() {
			// Give onInboxFlushed a moment to mark the session caught up after flushing the batch.
			time.Sleep(5 * time.Millisecond)
			Expect(srv.Publish("GLBX.MDP3", makeTrade(5482, total+1))).To(Succeed())
			Expect(srv.Publish("GLBX.MDP3", makeTrade(9999, 901))).To(Succeed())
			srv.EndInput()
		})

		// Warn client must see SlowReaderWarning, no SkippedRecordsAfterSlowReading, and all 201 ESH1 records in order.
		warnRes := drainClient(slowWarnClient, 0, nil)
		Expect(warnRes.sawWarn).To(BeTrue())
		Expect(warnRes.sawSkip).To(BeFalse())
		Expect(warnRes.sawNQMap).To(BeTrue())
		Expect(warnRes.sawNQTrade).To(BeTrue())
		Expect(warnRes.sawUnres).To(BeFalse())
		Expect(warnRes.beforeGap).To(HaveLen(total + 1))
		for i, seq := range warnRes.beforeGap {
			Expect(seq).To(Equal(uint64(i + 1)))
		}

		// Skip client must see a contiguous prefix 1..K before SkippedRecordsAfterSlowReading,
		// followed by the post-recovery record 201 after the gap, plus the NQH1 mapping and trade.
		Expect(skipRes.sawWarn).To(BeTrue())
		Expect(skipRes.sawSkip).To(BeTrue())
		Expect(skipRes.sawNQMap).To(BeTrue())
		Expect(skipRes.sawNQTrade).To(BeTrue())
		Expect(skipRes.sawUnres).To(BeFalse())
		Expect(len(skipRes.beforeGap)).To(BeNumerically(">", 0))
		Expect(len(skipRes.beforeGap)).To(BeNumerically("<", total))
		for i, seq := range skipRes.beforeGap {
			Expect(seq).To(Equal(uint64(i + 1)))
		}
		Expect(skipRes.afterGap).To(Equal([]uint64{total + 1}))
	})

	It("does not cross-deliver mixed RType_Mbp1 to tbbo subscribers", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1000, dbn.UNDEF_TIMESTAMP)

		tbboClient, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = tbboClient.Stop() })
		_, err = tbboClient.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(tbboClient.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "tbbo",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(tbboClient.Start()).To(Succeed())

		sc := tbboClient.GetDbnScanner()
		Expect(sc.Next()).To(BeTrue()) // SymbolMappingMsg
		Expect(sc.Next()).To(BeTrue()) // SubscriptionAck

		mbp1 := dbn.Mbp1Msg{
			Header: dbn.RHeader{
				Length:       uint8(dbn.Mbp1Msg_Size / 4),
				RType:        dbn.RType_Mbp1,
				PublisherID:  1,
				InstrumentID: 5482,
				TsEvent:      1000,
			},
			Price: 100,
		}
		raw, err := binary.Append(nil, binary.LittleEndian, &mbp1)
		Expect(err).ToNot(HaveOccurred())

		// Mixed publish should route RType_Mbp1 to mbp-1 only, not tbbo.
		Expect(srv.Publish("GLBX.MDP3", raw)).To(Succeed())
		// Explicit Schema_Tbbo publish should reach the tbbo subscriber.
		mbp1.Price = 200
		rawTbbo, err := binary.Append(nil, binary.LittleEndian, &mbp1)
		Expect(err).ToNot(HaveOccurred())
		Expect(srv.PublishWithSchema("GLBX.MDP3", dbn.Schema_Tbbo, rawTbbo)).To(Succeed())
		srv.EndInput()

		var prices []int64
		for sc.Next() {
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_Mbp1 {
				rec, err := dbn.DbnScannerDecode[dbn.Mbp1Msg](sc)
				Expect(err).ToNot(HaveOccurred())
				prices = append(prices, rec.Price)
			}
		}
		Expect(prices).To(Equal([]int64{200}))
	})

	It("forwards in-band SymbolMappingMsgs to ALL_SYMBOLS and reports unresolved symbols at EndInput", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		// Pre-load one mapping so the table is already non-empty before clients subscribe.
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1000, dbn.UNDEF_TIMESTAMP)

		allClient, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = allClient.Stop() })
		_, err = allClient.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(allClient.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ALL_SYMBOLS"},
		})).To(Succeed())
		Expect(allClient.Start()).To(Succeed())

		lateClient, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = lateClient.Stop() })
		_, err = lateClient.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		// NQH1 will arrive in-band later; BOGUS will never arrive.
		Expect(lateClient.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"NQH1", "BOGUS"},
		})).To(Succeed())
		Expect(lateClient.Start()).To(Succeed())

		allSc := allClient.GetDbnScanner()
		Expect(allSc.Next()).To(BeTrue()) // initial ESH1 mapping
		Expect(allSc.Next()).To(BeTrue()) // SubscriptionAck

		lateSc := lateClient.GetDbnScanner()
		Expect(lateSc.Next()).To(BeTrue()) // SubscriptionAck

		// Publish an upstream-layout in-band SymbolMappingMsg for NQH1 -> 9999
		// (stype_in=raw_symbol "NQH1", stype_out=instrument_id "9999").
		sm := dbn.NewSymbolMappingMsgV2()
		sm.Header.PublisherID = 1
		sm.Header.InstrumentID = 9999
		sm.Header.TsEvent = 1609160400000000006
		sm.StypeIn = dbn.SType_RawSymbol
		sm.StypeInSymbol = "NQH1"
		sm.StypeOut = dbn.SType_InstrumentId
		sm.StypeOutSymbol = "9999"
		sm.StartTs = 1609113600000000000
		sm.EndTs = 1609200000000000000
		Expect(srv.Publish("GLBX.MDP3", sm.AppendRaw(nil))).To(Succeed())

		// A client subscribing after the in-band mapping was indexed must still
		// see the raw symbol ticker ("NQH1"), not the numeric ID ("9999").
		afterClient, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = afterClient.Stop() })
		_, err = afterClient.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(afterClient.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"NQH1"},
		})).To(Succeed())
		Expect(afterClient.Start()).To(Succeed())
		afterSc := afterClient.GetDbnScanner()
		Expect(afterSc.Next()).To(BeTrue())
		afterMap, err := afterSc.DecodeSymbolMappingMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(afterMap.Header.InstrumentID).To(Equal(uint32(9999)))
		Expect(afterMap.StypeInSymbol).To(Equal("NQH1"))
		Expect(afterMap.StypeOutSymbol).To(Equal("NQH1"))

		srv.EndInput()

		// ALL_SYMBOLS client must receive the original in-band NQH1 SymbolMappingMsg bytes intact.
		var allSawNQ bool
		for allSc.Next() {
			hdr, err := allSc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_SymbolMapping {
				m, err := allSc.DecodeSymbolMappingMsg()
				Expect(err).ToNot(HaveOccurred())
				if m.Header.InstrumentID == 9999 {
					Expect(m.Header.PublisherID).To(Equal(uint16(1)))
					Expect(m.Header.TsEvent).To(Equal(uint64(1609160400000000006)))
					Expect(m.StypeIn).To(Equal(dbn.SType_RawSymbol))
					Expect(m.StypeInSymbol).To(Equal("NQH1"))
					Expect(m.StypeOut).To(Equal(dbn.SType_InstrumentId))
					Expect(m.StypeOutSymbol).To(Equal("9999"))
					allSawNQ = true
				}
			}
		}
		Expect(allSawNQ).To(BeTrue())

		// lateClient must receive the original NQH1 SymbolMappingMsg AND an ErrorMsg for BOGUS at EndInput.
		var lateSawNQ, lateSawBogusErr bool
		for lateSc.Next() {
			hdr, err := lateSc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			switch hdr.RType {
			case dbn.RType_SymbolMapping:
				m, err := lateSc.DecodeSymbolMappingMsg()
				Expect(err).ToNot(HaveOccurred())
				if m.Header.InstrumentID == 9999 {
					Expect(m.Header.PublisherID).To(Equal(uint16(1)))
					Expect(m.Header.TsEvent).To(Equal(uint64(1609160400000000006)))
					Expect(m.StypeIn).To(Equal(dbn.SType_RawSymbol))
					Expect(m.StypeInSymbol).To(Equal("NQH1"))
					Expect(m.StypeOut).To(Equal(dbn.SType_InstrumentId))
					Expect(m.StypeOutSymbol).To(Equal("9999"))
					lateSawNQ = true
				}
			case dbn.RType_Error:
				e, err := lateSc.DecodeErrorMsg()
				Expect(err).ToNot(HaveOccurred())
				if e.Code == dbn.ErrorCode(dbn.ErrorCode_SymbolResolutionFailed) &&
					dbn.TrimNullBytes(e.Error[:]) == "Failed to resolve symbols: BOGUS" {
					lateSawBogusErr = true
				}
			}
		}
		Expect(lateSawNQ).To(BeTrue())
		Expect(lateSawBogusErr).To(BeTrue())
	})

	It("rejects subscriptions with start on StreamServer", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1000, dbn.UNDEF_TIMESTAMP)

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
			Start:   time.Unix(0, 0).UTC(),
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())
		srv.EndInput()

		sc := client.GetDbnScanner()
		var sawInvalidSub bool
		for sc.Next() {
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_Error {
				e, err := sc.DecodeErrorMsg()
				Expect(err).ToNot(HaveOccurred())
				if e.Code == dbn.ErrorCode(dbn.ErrorCode_InvalidSubscription) {
					sawInvalidSub = true
				}
			}
			Expect(hdr.RType).ToNot(Equal(dbn.RType_SymbolMapping))
		}
		Expect(sawInvalidSub).To(BeTrue())
	})

	It("accepts multiple datasets when StreamConfig.Datasets is empty until datasets are registered", func() {
		_, addr := startStreamServer(dbn_live_server.StreamConfig{
			AtEnd: dbn_live_server.AtEndClose,
		})

		for _, ds := range []string{"GLBX.MDP3", "XNAS.ITCH"} {
			client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
				Logger:   slog.New(slog.DiscardHandler),
				ApiKey:   testKey,
				Dataset:  ds,
				Gateway:  "127.0.0.1",
				Port:     uint16(addr.Port),
				Encoding: dbn.Encoding_Dbn,
			})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() { _ = client.Stop() })
			_, err = client.Authenticate(testKey)
			Expect(err).ToNot(HaveOccurred(), "expected %s to be accepted before any dataset is registered", ds)
		}
	})

	It("supports unsubscribing specific symbols, ALL_SYMBOLS, and pending symbols on StreamServer", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 1000, dbn.UNDEF_TIMESTAMP)
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "NQH1", "NQH1", 5483, 1000, dbn.UNDEF_TIMESTAMP)

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())

		// Subscribe to ALL_SYMBOLS for trades, a pending symbol "PENDING1" for trades, and ESH1 for mbp-1.
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ALL_SYMBOLS"},
		})).To(Succeed())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"PENDING1"},
		})).To(Succeed())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "mbp-1",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		sc := client.GetDbnScanner()
		_, err = sc.Metadata()
		Expect(err).ToNot(HaveOccurred())

		// Drain initial mappings and 3 SubscriptionAcks.
		acks := 0
		for acks < 3 {
			Expect(sc.Next()).To(BeTrue())
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_System {
				sys, err := sc.DecodeSystemMsg()
				Expect(err).ToNot(HaveOccurred())
				if sys.Code == dbn.SystemCode_SubscriptionAck {
					acks++
				}
			}
		}

		// Unsubscribe ESH1 (from ALL_SYMBOLS) and PENDING1 (from pending) on trades.
		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1", "PENDING1"},
		})).To(Succeed())

		Expect(sc.Next()).To(BeTrue())
		unsubAck, err := sc.DecodeSystemMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(unsubAck.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_UnsubscribeAck)))
		Expect(dbn.TrimNullBytes(unsubAck.Message[:])).To(Equal("Unsubscribe request for trades data succeeded"))

		// Publish trades for ESH1 (5482, should be filtered out) and NQH1 (5483, should be delivered),
		// plus mbp-1 for ESH1 (5482, should still be delivered).
		makeTrade := func(id uint32, ts uint64) []byte {
			m := dbn.NewMbp0Msg()
			m.Header.InstrumentID = id
			m.Header.TsEvent = ts
			m.TsRecv = ts
			var buf bytes.Buffer
			Expect(binary.Write(&buf, binary.LittleEndian, &m)).To(Succeed())
			return buf.Bytes()
		}
		makeMbp1 := func(id uint32, ts uint64) []byte {
			m := dbn.NewMbp1Msg()
			m.Header.InstrumentID = id
			m.Header.TsEvent = ts
			m.TsRecv = ts
			var buf bytes.Buffer
			Expect(binary.Write(&buf, binary.LittleEndian, &m)).To(Succeed())
			return buf.Bytes()
		}
		Expect(srv.Publish("GLBX.MDP3", makeTrade(5482, 2001))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeTrade(5483, 2002))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeMbp1(5482, 2003))).To(Succeed())

		Expect(sc.Next()).To(BeTrue())
		hdr1, err := sc.GetLastHeader()
		Expect(err).ToNot(HaveOccurred())
		Expect(hdr1.RType).To(Equal(dbn.RType_Mbp0))
		Expect(hdr1.InstrumentID).To(Equal(uint32(5483)))

		Expect(sc.Next()).To(BeTrue())
		hdr2, err := sc.GetLastHeader()
		Expect(err).ToNot(HaveOccurred())
		Expect(hdr2.RType).To(Equal(dbn.RType_Mbp1))
		Expect(hdr2.InstrumentID).To(Equal(uint32(5482)))

		// Unsubscribe ALL_SYMBOLS for trades, then publish NQH1 trade (should be filtered out).
		Expect(client.Unsubscribe(dbn_live.UnsubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ALL_SYMBOLS"},
		})).To(Succeed())
		Expect(sc.Next()).To(BeTrue())
		unsubAck2, err := sc.DecodeSystemMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(unsubAck2.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_UnsubscribeAck)))

		Expect(srv.Publish("GLBX.MDP3", makeTrade(5483, 2004))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeMbp1(5482, 2005))).To(Succeed())
		srv.EndInput()

		// Only the mbp-1 record and End of stream data should arrive, with NO SymbolResolutionFailed for PENDING1.
		var postRecs []dbn.RType
		for sc.Next() {
			hdr, err := sc.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			Expect(hdr.RType).ToNot(Equal(dbn.RType_Error))
			postRecs = append(postRecs, hdr.RType)
		}
		Expect(postRecs).To(Equal([]dbn.RType{dbn.RType_Mbp1, dbn.RType_System}))
	})

	It("rolls an already-resolved symbol subscription to a new InstrumentID when remapped mid-stream", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets: []string{"GLBX.MDP3"},
			AtEnd:    dbn_live_server.AtEndClose,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 0, dbn.UNDEF_TIMESTAMP)

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  "GLBX.MDP3",
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		sc := client.GetDbnScanner()
		_, err = sc.Metadata()
		Expect(err).ToNot(HaveOccurred())

		// Initial SymbolMappingMsg (5482) + SubscriptionAck.
		Expect(sc.Next()).To(BeTrue())
		sm1, err := sc.DecodeSymbolMappingMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(sm1.Header.InstrumentID).To(Equal(uint32(5482)))
		Expect(sc.Next()).To(BeTrue())
		ack, err := sc.DecodeSystemMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(ack.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_SubscriptionAck)))

		makeTrade := func(id uint32, ts uint64) []byte {
			m := dbn.NewMbp0Msg()
			m.Header.InstrumentID = id
			m.Header.TsEvent = ts
			m.TsRecv = ts
			var buf bytes.Buffer
			Expect(binary.Write(&buf, binary.LittleEndian, &m)).To(Succeed())
			return buf.Bytes()
		}

		// Publish trade on initial ID 5482.
		Expect(srv.Publish("GLBX.MDP3", makeTrade(5482, 1001))).To(Succeed())
		Expect(sc.Next()).To(BeTrue())
		hdr, err := sc.GetLastHeader()
		Expect(err).ToNot(HaveOccurred())
		Expect(hdr.RType).To(Equal(dbn.RType_Mbp0))
		Expect(hdr.InstrumentID).To(Equal(uint32(5482)))

		// Remap ESH1 -> 6000 via in-band SymbolMappingMsg.
		smRoll := dbn.NewSymbolMappingMsgV2()
		smRoll.Header.InstrumentID = 6000
		smRoll.Header.TsEvent = 1002
		smRoll.StypeIn = dbn.SType_RawSymbol
		smRoll.StypeInSymbol = "ESH1"
		smRoll.StypeOut = dbn.SType_RawSymbol
		smRoll.StypeOutSymbol = "ESH1"
		smRoll.EndTs = dbn.UNDEF_TIMESTAMP
		Expect(srv.Publish("GLBX.MDP3", smRoll.AppendRaw(nil))).To(Succeed())

		// Old ID 5482 should no longer match; new ID 6000 should be delivered after the new SymbolMappingMsg.
		Expect(srv.Publish("GLBX.MDP3", makeTrade(5482, 1003))).To(Succeed())
		Expect(srv.Publish("GLBX.MDP3", makeTrade(6000, 1004))).To(Succeed())
		srv.EndInput()

		Expect(sc.Next()).To(BeTrue())
		sm2, err := sc.DecodeSymbolMappingMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(sm2.Header.InstrumentID).To(Equal(uint32(6000)))

		Expect(sc.Next()).To(BeTrue())
		hdr2, err := sc.GetLastHeader()
		Expect(err).ToNot(HaveOccurred())
		Expect(hdr2.RType).To(Equal(dbn.RType_Mbp0))
		Expect(hdr2.InstrumentID).To(Equal(uint32(6000)))
	})

	It("disconnects a stalled warn client whose inbox reaches MaxBufferSize", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets:      []string{"GLBX.MDP3"},
			BufferSize:    4,
			MaxBufferSize: 12,
			AtEnd:         dbn_live_server.AtEndHold,
		})
		srv.MapSymbol("GLBX.MDP3", dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, 0, dbn.UNDEF_TIMESTAMP)

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:             slog.New(slog.DiscardHandler),
			ApiKey:             testKey,
			Dataset:            "GLBX.MDP3",
			Gateway:            "127.0.0.1",
			Port:               uint16(addr.Port),
			Encoding:           dbn.Encoding_Dbn,
			SlowReaderBehavior: dbn.SlowReaderBehavior_Warn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "trades",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		// Do not read from client.GetDbnScanner(); publish enough records to fill the OS socket
		// buffer and exceed MaxBufferSize in the session's inbox.
		m := dbn.NewMbp0Msg()
		m.Header.InstrumentID = 5482
		m.Header.TsEvent = 1000
		m.TsRecv = 1000
		var buf bytes.Buffer
		Expect(binary.Write(&buf, binary.LittleEndian, &m)).To(Succeed())
		raw := buf.Bytes()

		Eventually(func() error {
			for range 256 {
				if err := srv.Publish("GLBX.MDP3", raw); err != nil {
					return err
				}
			}
			// Once the stalled session is disconnected by MaxBufferSize, draining the client scanner hits EOF/error.
			sc := client.GetDbnScanner()
			for sc.Next() {
			}
			return nil
		}, 5*time.Second, 20*time.Millisecond).Should(Succeed())
	})
})
