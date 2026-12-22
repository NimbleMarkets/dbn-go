// Copyright (c) 2026 Neomantra Corp

package dbn_live_server_test

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"time"

	"github.com/NimbleMarkets/dbn-go"
	dbn_live "github.com/NimbleMarkets/dbn-go/live"
	dbn_live_server "github.com/NimbleMarkets/dbn-go/live/server"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// loadingSource calls load before its first record is read.
type loadingSource struct {
	sliceRecordSource
	load   func()
	loaded bool
}

func (s *loadingSource) Next() bool {
	if !s.loaded {
		s.loaded = true
		s.load()
	}
	return s.sliceRecordSource.Next()
}

var _ = Describe("StreamServer metadata mapping intervals", func() {
	const testKey = "db-0123456789abcdef0123456789abc"
	const dataset = "GLBX.MDP3"

	day1 := uint64(time.Date(2021, 1, 4, 0, 0, 0, 0, time.UTC).UnixNano())
	day2 := day1 + uint64(24*time.Hour)
	hour := uint64(time.Hour)

	ohlcv := func(id uint32, ts uint64) []byte {
		msg := dbn.OhlcvMsg{
			Header: dbn.RHeader{
				Length:       uint8(dbn.OhlcvMsg_Size / 4),
				RType:        dbn.RType_Ohlcv1S,
				PublisherID:  1,
				InstrumentID: id,
				TsEvent:      ts,
			},
			Open: 1, High: 1, Low: 1, Close: 1, Volume: 1,
		}
		raw, err := binary.Append(nil, binary.LittleEndian, &msg)
		Expect(err).ToNot(HaveOccurred())
		return raw
	}

	// A client can subscribe and start before the stream's metadata arrives.
	// Its subscription is pending until the metadata's mappings are loaded,
	// and must be resolved by them.
	It("resolves a subscription made before the metadata was loaded", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{
			Datasets:      []string{dataset},
			AtEnd:         dbn_live_server.AtEndClose,
			WaitForClient: true,
		})
		meta := &dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Schema:        dbn.Schema_Ohlcv1S,
			Start:         day1,
			End:           day2,
			StypeIn:       dbn.SType_RawSymbol,
			StypeOut:      dbn.SType_InstrumentId,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset:       dataset,
			Symbols:       []string{"ESH1"},
			Mappings: []dbn.SymbolMapping{{
				RawSymbol: "ESH1",
				Intervals: []dbn.MappingInterval{{StartDate: 20210104, EndDate: 20210105, Symbol: "5482"}},
			}},
		}

		// IngestSource waits for the first client to start, then reads the
		// source. The metadata is loaded on the first read, so the client's
		// session is already running when its mappings arrive.
		src := &loadingSource{
			sliceRecordSource: sliceRecordSource{records: [][]byte{ohlcv(5482, day1+1*hour)}},
			load:              func() { srv.LoadMetadata(meta) },
		}
		ingestDone := make(chan error, 1)
		go func() {
			err := srv.IngestSource(dataset, dbn.Schema_Ohlcv1S, dbn.HeaderVersion3, src)
			srv.EndInput()
			ingestDone <- err
		}()

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  dataset,
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "ohlcv-1s",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())

		scanner := client.GetDbnScanner()
		var gotMapping, gotBar bool
		for scanner.Next() {
			hdr, err := scanner.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			switch hdr.RType {
			case dbn.RType_SymbolMapping:
				Expect(hdr.InstrumentID).To(Equal(uint32(5482)))
				gotMapping = true
			case dbn.RType_Ohlcv1S:
				Expect(gotMapping).To(BeTrue(), "the mapping must arrive before the first bar")
				gotBar = true
			case dbn.RType_Error:
				errMsg, err := dbn.DbnScannerDecode[dbn.ErrorMsg](scanner)
				Expect(err).ToNot(HaveOccurred())
				Fail("the server reported: " + string(bytes.TrimRight(errMsg.Error[:], "\x00")))
			}
		}
		Expect(gotMapping).To(BeTrue(), "no symbol mapping arrived")
		Expect(gotBar).To(BeTrue(), "no bar arrived")
		Eventually(ingestDone, 2*time.Second).Should(Receive(BeNil()))
	})

	// "mixed" names a file that holds several schemas. It is not a schema a
	// client can subscribe to: acknowledging it would deliver nothing.
	It("rejects a subscription to schema mixed", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{Datasets: []string{dataset}, AtEnd: dbn_live_server.AtEndClose})
		srv.MapSymbol(dataset, dbn.SType_RawSymbol, "ESH1", "ESH1", 5482, day1, day2)

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  dataset,
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "mixed",
			StypeIn: dbn.SType_RawSymbol,
			Symbols: []string{"ESH1"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())
		srv.EndInput()

		scanner := client.GetDbnScanner()
		var gotError, gotAck bool
		for scanner.Next() {
			hdr, err := scanner.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			switch hdr.RType {
			case dbn.RType_Error:
				gotError = true
			case dbn.RType_System:
				sys, err := scanner.DecodeSystemMsg()
				Expect(err).ToNot(HaveOccurred())
				if sys.Code == dbn.SystemCode(dbn.SystemCode_SubscriptionAck) {
					gotAck = true
				}
			}
		}
		Expect(gotError).To(BeTrue(), "the subscription was not rejected")
		Expect(gotAck).To(BeFalse(), "the subscription was acknowledged")
	})

	// A continuous symbol maps to one contract, then rolls to the next. The
	// metadata lists both intervals up front; each must take effect when the
	// stream reaches it, not when the metadata is loaded.
	It("follows a continuous symbol's roll at the record timestamps", func() {
		srv, addr := startStreamServer(dbn_live_server.StreamConfig{Datasets: []string{dataset}, AtEnd: dbn_live_server.AtEndClose})
		srv.LoadMetadata(&dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Schema:        dbn.Schema_Ohlcv1S,
			Start:         day1,
			End:           day2 + uint64(24*time.Hour),
			StypeIn:       dbn.SType_Continuous,
			StypeOut:      dbn.SType_InstrumentId,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
			Dataset:       dataset,
			Symbols:       []string{"ES.c.0"},
			Mappings: []dbn.SymbolMapping{{
				RawSymbol: "ES.c.0",
				Intervals: []dbn.MappingInterval{
					{StartDate: 20210104, EndDate: 20210105, Symbol: "5482"},
					{StartDate: 20210105, EndDate: 20210106, Symbol: "5602"},
				},
			}},
		})

		client, err := dbn_live.NewLiveClient(dbn_live.LiveConfig{
			Logger:   slog.New(slog.DiscardHandler),
			ApiKey:   testKey,
			Dataset:  dataset,
			Gateway:  "127.0.0.1",
			Port:     uint16(addr.Port),
			Encoding: dbn.Encoding_Dbn,
		})
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(func() { _ = client.Stop() })
		_, err = client.Authenticate(testKey)
		Expect(err).ToNot(HaveOccurred())
		Expect(client.Subscribe(dbn_live.SubscriptionRequestMsg{
			Schema:  "ohlcv-1s",
			StypeIn: dbn.SType_Continuous,
			Symbols: []string{"ES.c.0"},
		})).To(Succeed())
		Expect(client.Start()).To(Succeed())
		scanner := client.GetDbnScanner()

		// Before any record, the symbol is the first contract.
		Expect(scanner.Next()).To(BeTrue())
		mapping, err := scanner.DecodeSymbolMappingMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(mapping.Header.InstrumentID).To(Equal(uint32(5482)), "the subscription resolved to the wrong contract")
		Expect(scanner.Next()).To(BeTrue())
		ack, err := scanner.DecodeSystemMsg()
		Expect(err).ToNot(HaveOccurred())
		Expect(ack.Code).To(Equal(dbn.SystemCode(dbn.SystemCode_SubscriptionAck)))

		// Both contracts trade on both days; the symbol is one of them at a time.
		for _, rec := range [][]byte{
			ohlcv(5482, day1+1*hour),
			ohlcv(5602, day1+2*hour),
			ohlcv(5602, day2+1*hour),
			ohlcv(5482, day2+2*hour),
		} {
			Expect(srv.Publish(dataset, rec)).To(Succeed())
		}
		srv.EndInput()

		type seen struct {
			rtype dbn.RType
			id    uint32
			ts    uint64
		}
		var got []seen
		for scanner.Next() {
			hdr, err := scanner.GetLastHeader()
			Expect(err).ToNot(HaveOccurred())
			if hdr.RType == dbn.RType_Ohlcv1S || hdr.RType == dbn.RType_SymbolMapping {
				ts := hdr.TsEvent
				if hdr.RType == dbn.RType_SymbolMapping {
					ts = 0 // stamped with the wall clock
				}
				got = append(got, seen{hdr.RType, hdr.InstrumentID, ts})
			}
		}
		Expect(got).To(Equal([]seen{
			{dbn.RType_Ohlcv1S, 5482, day1 + 1*hour},
			{dbn.RType_SymbolMapping, 5602, 0},
			{dbn.RType_Ohlcv1S, 5602, day2 + 1*hour},
		}))
	})
})
