// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	"github.com/klauspost/compress/zstd"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const testStreamMbp1File = "../../tests/data/test_data.mbp-1.v3.dbn.zst"
const testStreamTradesFile = "../../tests/data/test_data.trades.v3.dbn.zst"

const testStreamFirstTs uint64 = 1609160400006001487

var testStreamTsRecvs = []uint64{1609160400006136329, 1609160400006246513, 1609160400099150057, 1609160400108142648}

// startStreamServer starts a test server over the mbp-1 and trades v3 fixtures.
func startStreamServer(cfg ServerConfig) *net.TCPAddr {
	GinkgoHelper()
	cfg.Files = []string{testStreamMbp1File, testStreamTradesFile}
	addr, stop := startTestServer(cfg)
	DeferCleanup(stop)
	return addr
}

// startStreamClient authenticates, subscribes to mbp-1 and trades for ESH1, and starts.
func startStreamClient(addr *net.TCPAddr, mutate func(*dbn_live.LiveConfig)) (*dbn_live.LiveClient, *dbn.DbnScanner) {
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
	for _, schema := range []string{"mbp-1", "trades"} {
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema: schema, StypeIn: dbn.SType_RawSymbol, Symbols: []string{"ESH1"},
		})).To(Succeed())
	}
	Expect(client.Start()).To(Succeed())
	return client, client.GetDbnScanner()
}

// dialManual performs the handshake by hand, adding extraAuth to the auth request,
// and returns the connection and its reader positioned after the auth response.
func dialManual(addr *net.TCPAddr, extraAuth string) (net.Conn, *bufio.Reader) {
	GinkgoHelper()
	conn, err := net.Dial("tcp", addr.String())
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(func() { _ = conn.Close() })
	r := bufio.NewReader(conn)
	_, err = r.ReadBytes('\n') // greeting
	Expect(err).ToNot(HaveOccurred())
	_, err = r.ReadBytes('\n') // challenge
	Expect(err).ToNot(HaveOccurred())
	auth := generateCramReply(strings.Repeat("a", dbn_live.API_KEY_LENGTH), "x")
	_, err = conn.Write([]byte("auth=" + auth + "|dataset=" + testServerDataset + extraAuth + "\n"))
	Expect(err).ToNot(HaveOccurred())
	line, err := r.ReadBytes('\n')
	Expect(err).ToNot(HaveOccurred())
	Expect(dbn_live.NewAuthenticationResponseMsgFromBytes(line).Success).To(Equal("1"))
	return conn, r
}

type streamRecord struct {
	rtype dbn.RType
	raw   []byte
}

// readRecords reads up to n records (or until the stream ends if n < 0).
func readRecords(scanner *dbn.DbnScanner, n int) []streamRecord {
	GinkgoHelper()
	var out []streamRecord
	for n < 0 || len(out) < n {
		if !scanner.Next() {
			break
		}
		raw := append([]byte(nil), scanner.GetLastRecord()[:scanner.GetLastSize()]...)
		out = append(out, streamRecord{rtype: dbn.RType(raw[1]), raw: raw})
	}
	if n >= 0 {
		Expect(out).To(HaveLen(n))
	}
	return out
}

func recordTsRecv(raw []byte) uint64 { return dbn.RecordIndexTs(raw) }

func systemMsgOf(rec streamRecord) *dbn.SystemMsg {
	GinkgoHelper()
	Expect(rec.rtype).To(Equal(dbn.RType_System))
	var msg dbn.SystemMsg
	Expect(msg.Fill_Raw(rec.raw)).To(Succeed())
	return &msg
}

func errorMsgOf(rec streamRecord) *dbn.ErrorMsgV2 {
	GinkgoHelper()
	Expect(rec.rtype).To(Equal(dbn.RType_Error))
	var msg dbn.ErrorMsgV2
	Expect(msg.Fill_Raw(rec.raw)).To(Succeed())
	return &msg
}

func dataRecords(recs []streamRecord) []streamRecord {
	var out []streamRecord
	for _, r := range recs {
		if r.rtype == dbn.RType_Mbp0 || r.rtype == dbn.RType_Mbp1 {
			out = append(out, r)
		}
	}
	return out
}

var _ = Describe("Server streaming", func() {
	It("streams mapping, ack and records in order", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		_, scanner := startStreamClient(addr, nil)

		meta, err := scanner.Metadata()
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.VersionNum).To(Equal(uint8(3)))
		Expect(meta.Schema).To(Equal(dbn.Schema_Mixed))
		Expect(meta.Dataset).To(Equal(testServerDataset))
		Expect(meta.Start).To(Equal(testStreamFirstTs))
		Expect(meta.End).To(Equal(dbn.UNDEF_TIMESTAMP))
		Expect(meta.StypeIn).To(Equal(dbn.SType(255)))
		Expect(meta.StypeOut).To(Equal(dbn.SType_InstrumentId))
		Expect(meta.TsOut).To(Equal(uint8(0)))

		recs := readRecords(scanner, 8)
		want := []dbn.RType{
			dbn.RType_SymbolMapping, dbn.RType_System, dbn.RType_SymbolMapping, dbn.RType_System,
			dbn.RType_Mbp1, dbn.RType_Mbp1, dbn.RType_Mbp0, dbn.RType_Mbp0,
		}
		for i, rec := range recs {
			Expect(rec.rtype).To(Equal(want[i]), "record %d", i)
		}

		var mapping dbn.SymbolMappingMsgV2
		Expect(mapping.Fill_Raw(recs[0].raw)).To(Succeed())
		Expect(mapping.Header.InstrumentID).To(Equal(uint32(5482)))
		Expect(mapping.Header.TsEvent).To(Equal(testStreamFirstTs))
		Expect(mapping.StypeIn).To(Equal(dbn.SType_RawSymbol))
		Expect(mapping.StypeInSymbol).To(Equal("ESH1"))
		Expect(mapping.StypeOut).To(Equal(dbn.SType_RawSymbol))
		Expect(mapping.StypeOutSymbol).To(Equal("ESH1"))
		Expect(mapping.StartTs).To(Equal(uint64(time.Date(2020, 12, 28, 0, 0, 0, 0, time.UTC).UnixNano())))
		Expect(mapping.EndTs).To(Equal(uint64(time.Date(2020, 12, 29, 0, 0, 0, 0, time.UTC).UnixNano())))

		ack := systemMsgOf(recs[1])
		Expect(ack.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_SubscriptionAck)))
		Expect(dbn.TrimNullBytes(ack.Message[:])).To(Equal("Subscription request 0 for mbp-1 data succeeded"))
		Expect(dbn.TrimNullBytes(systemMsgOf(recs[3]).Message[:])).To(Equal("Subscription request 0 for trades data succeeded"))

		for i, rec := range recs[4:] {
			Expect(recordTsRecv(rec.raw)).To(Equal(testStreamTsRecvs[i]))
		}
	})

	It("is byte-identical across runs", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		capture := func() (*dbn.Metadata, []byte) {
			client, scanner := startStreamClient(addr, nil)
			defer client.Stop()
			meta, err := scanner.Metadata()
			Expect(err).ToNot(HaveOccurred())
			var out []byte
			for _, rec := range readRecords(scanner, -1) {
				if rec.rtype != dbn.RType_System {
					out = append(out, rec.raw...)
				}
			}
			return meta, out
		}
		meta1, run1 := capture()
		meta2, run2 := capture()
		Expect(run1).ToNot(BeEmpty())
		Expect(run2).To(Equal(run1))
		Expect(meta2).To(Equal(meta1))
	})

	It("remaps by a fixed duration", func() {
		const shift = 72 * time.Hour
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose, Remap: RemapSpec{Kind: RemapOffset, Offset: shift}})
		_, scanner := startStreamClient(addr, nil)
		meta, err := scanner.Metadata()
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.Start).To(Equal(testStreamFirstTs + uint64(shift)))

		recs := readRecords(scanner, -1)
		var mapping dbn.SymbolMappingMsgV2
		Expect(mapping.Fill_Raw(recs[0].raw)).To(Succeed())
		Expect(mapping.StartTs).To(Equal(uint64(time.Date(2020, 12, 28, 0, 0, 0, 0, time.UTC).Add(shift).UnixNano())))

		data := dataRecords(recs)
		Expect(data).To(HaveLen(4))
		for i, rec := range data {
			Expect(recordTsRecv(rec.raw)).To(Equal(testStreamTsRecvs[i] + uint64(shift)))
		}
	})

	It("appends ts_out when requested", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		_, scanner := startStreamClient(addr, func(c *dbn_live.LiveConfig) { c.SendTsOut = true })
		meta, err := scanner.Metadata()
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.TsOut).To(Equal(uint8(1)))

		baseSizes := map[dbn.RType]int{
			dbn.RType_SymbolMapping: dbn.SymbolMappingMsgV2_Size,
			dbn.RType_System:        dbn.SystemMsg_Size,
			dbn.RType_Mbp1:          dbn.Mbp1Msg_Size,
			dbn.RType_Mbp0:          dbn.Mbp0Msg_Size,
		}
		recs := readRecords(scanner, -1)
		Expect(dataRecords(recs)).To(HaveLen(4))
		for _, rec := range recs {
			Expect(baseSizes).To(HaveKey(rec.rtype))
			Expect(rec.raw).To(HaveLen(baseSizes[rec.rtype] + 8))
			Expect(binary.LittleEndian.Uint64(rec.raw[len(rec.raw)-8:])).ToNot(BeZero())
		}
		Expect(recordTsRecv(dataRecords(recs)[0].raw)).To(Equal(testStreamTsRecvs[0]))
	})

	It("supports zstd compression", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		conn, r := dialManual(addr, "|compression=zstd")
		_, err := conn.Write([]byte("schema=mbp-1|stype_in=raw_symbol|symbols=ESH1\nschema=trades|stype_in=raw_symbol|symbols=ESH1\nstart_session\n"))
		Expect(err).ToNot(HaveOccurred())

		zr, err := zstd.NewReader(r)
		Expect(err).ToNot(HaveOccurred())
		defer zr.Close()
		scanner := dbn.NewDbnScanner(zr)
		meta, err := scanner.Metadata()
		Expect(err).ToNot(HaveOccurred())
		Expect(meta.Schema).To(Equal(dbn.Schema_Mixed))

		recs := readRecords(scanner, -1)
		data := dataRecords(recs)
		Expect(data).To(HaveLen(4))
		for i, rec := range data {
			Expect(recordTsRecv(rec.raw)).To(Equal(testStreamTsRecvs[i]))
		}
		last := systemMsgOf(recs[len(recs)-1])
		Expect(dbn.TrimNullBytes(last.Message[:])).To(Equal("End of replay data"))
	})

	It("merges is_last=0 chunks into one subscription", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		conn, r := dialManual(addr, "")
		_, err := conn.Write([]byte(
			"schema=mbp-1|stype_in=raw_symbol|id=7|is_last=0|symbols=ESH1\n" +
				"schema=mbp-1|stype_in=raw_symbol|is_last=1|symbols=ESH1\n" +
				"start_session\n"))
		Expect(err).ToNot(HaveOccurred())

		recs := readRecords(dbn.NewDbnScanner(r), -1)
		var acks []string
		for _, rec := range recs {
			if rec.rtype == dbn.RType_System {
				if msg := systemMsgOf(rec); msg.Code == dbn.SystemCode(dbn.SystemCode_SubscriptionAck) {
					acks = append(acks, dbn.TrimNullBytes(msg.Message[:]))
				}
			}
		}
		Expect(acks).To(Equal([]string{"Subscription request 7 for mbp-1 data succeeded"}))
		Expect(dataRecords(recs)).To(HaveLen(2))
	})

	It("reports unresolved symbols", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		client := newTestClient(addr, testServerDataset, dbn.Encoding_Dbn)
		_, err := client.Authenticate(strings.Repeat("a", dbn_live.API_KEY_LENGTH))
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{Schema: "mbp-1", StypeIn: dbn.SType_RawSymbol, Symbols: []string{"NOPE"}})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		recs := readRecords(client.GetDbnScanner(), -1)
		Expect(recs).ToNot(BeEmpty())
		errMsg := errorMsgOf(recs[0])
		Expect(errMsg.Code).To(Equal(dbn.ErrorCode_SymbolResolutionFailed))
		Expect(errMsg.IsLast).To(Equal(uint8(1)))
		Expect(dbn.TrimNullBytes(errMsg.Error[:])).To(Equal("Failed to resolve symbols: NOPE"))
		Expect(dataRecords(recs)).To(BeEmpty())
	})

	It("reports bad control lines, missing data and snapshots without dropping the session", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		conn, r := dialManual(addr, "")
		_, err := conn.Write([]byte(
			"garbage\n" +
				"schema=mbo|stype_in=raw_symbol|symbols=ESH1\n" +
				"schema=trades|stype_in=raw_symbol|snapshot=1|symbols=ESH1\n" +
				"schema=trades|stype_in=raw_symbol|symbols=ESH1\n" +
				"start_session\n"))
		Expect(err).ToNot(HaveOccurred())

		recs := readRecords(dbn.NewDbnScanner(r), -1)
		Expect(len(recs)).To(BeNumerically(">=", 3))
		Expect(errorMsgOf(recs[0]).Code).To(Equal(dbn.ErrorCode_InvalidSubscription))
		noData := errorMsgOf(recs[1])
		Expect(noData.Code).To(Equal(dbn.ErrorCode_InvalidSubscription))
		Expect(dbn.TrimNullBytes(noData.Error[:])).To(Equal("No data for schema mbo in dataset GLBX.MDP3"))
		snap := errorMsgOf(recs[2])
		Expect(snap.Code).To(Equal(dbn.ErrorCode_InvalidSubscription))
		Expect(dbn.TrimNullBytes(snap.Error[:])).To(Equal("Snapshot subscriptions are not supported"))
		Expect(dataRecords(recs)).To(HaveLen(2))
	})

	It("closes at end with AtEndClose", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndClose})
		_, scanner := startStreamClient(addr, nil)
		recs := readRecords(scanner, -1)
		Expect(dataRecords(recs)).To(HaveLen(4))
		last := systemMsgOf(recs[len(recs)-1])
		Expect(last.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_Unset)))
		Expect(dbn.TrimNullBytes(last.Message[:])).To(Equal("End of replay data"))
		Expect(scanner.Error()).To(MatchError(io.EOF))
	})

	It("loops with AtEndLoop", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndLoop})
		_, scanner := startStreamClient(addr, nil)
		var data []streamRecord
		for len(data) < 5 {
			data = append(data, dataRecords(readRecords(scanner, 1))...)
		}
		first, fifth := data[0], data[4]
		Expect(fifth.rtype).To(Equal(dbn.RType_Mbp1))
		Expect(recordTsRecv(fifth.raw)).To(Equal(recordTsRecv(first.raw) + uint64(24*time.Hour)))

		var m1, m5 dbn.Mbp1Msg
		Expect(m1.Fill_Raw(first.raw)).To(Succeed())
		Expect(m5.Fill_Raw(fifth.raw)).To(Succeed())
		Expect(m5.Header.TsEvent).To(Equal(m1.Header.TsEvent + uint64(24*time.Hour)))
		m5.Header.TsEvent, m5.TsRecv = m1.Header.TsEvent, m1.TsRecv
		Expect(m5).To(Equal(m1))
	})

	It("holds with heartbeats", func() {
		addr := startStreamServer(ServerConfig{Rate: 0, AtEnd: AtEndHold})
		_, scanner := startStreamClient(addr, func(c *dbn_live.LiveConfig) { c.HeartbeatInterval = time.Second })
		Expect(dataRecords(readRecords(scanner, 8))).To(HaveLen(4))

		next := make(chan []streamRecord, 1)
		go func() {
			defer GinkgoRecover()
			next <- readRecords(scanner, 1)
		}()
		var recs []streamRecord
		Eventually(next, 2500*time.Millisecond).Should(Receive(&recs))
		hb := systemMsgOf(recs[0])
		Expect(hb.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_Heartbeat)))
		Expect(dbn.TrimNullBytes(hb.Message[:])).To(Equal("Heartbeat"))
	})

	// The caller of wait takes a plain return to mean that the record it is
	// waiting for is due, and sends it.
	It("does not take a closing server for a record that is due", func() {
		srv, err := NewServer(ServerConfig{Files: []string{testStreamMbp1File}, Rate: 1})
		Expect(err).ToNot(HaveOccurred())
		s := newSession(srv, newStalledConn())
		s.auth = &dbn_live.AuthenticationRequestMsg{}
		s.heartbeat = time.Hour
		Expect(s.initWriter(testServerDataset, syntheticT0, time.Now())).To(Succeed())
		s.readerDone = make(chan struct{}) // the client is still there

		Expect(srv.Close()).To(Succeed())
		_, err = s.wait(time.Now().Add(time.Hour))
		Expect(err).To(MatchError(errClientGone))
	})

	It("Close returns after a client disconnects mid-stream", func() {
		srv, err := NewServer(ServerConfig{Files: []string{testStreamMbp1File, testStreamTradesFile}, Rate: 1})
		Expect(err).ToNot(HaveOccurred())
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		go func() { _ = srv.Serve(ln) }()
		DeferCleanup(srv.Close)

		client, _ := startStreamClient(ln.Addr().(*net.TCPAddr), nil)
		Expect(client.Stop()).To(Succeed())

		// The session notices the disconnect on its own, before Close.
		Eventually(func() int {
			srv.mu.Lock()
			defer srv.mu.Unlock()
			return len(srv.sessions)
		}, time.Second).Should(BeZero())

		closed := make(chan error, 1)
		go func() { closed <- srv.Close() }()
		Eventually(closed, time.Second).Should(Receive(BeNil()))
	})
})
