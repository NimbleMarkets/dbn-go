// Copyright (c) 2026 Neomantra Corp

package dbn_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/NimbleMarkets/dbn-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// openRawFixture returns a scanner over a fixture and a closer for it.
func openRawFixture(name string) (*dbn.DbnScanner, io.Closer) {
	reader, closer, err := dbn.MakeCompressedReader("./tests/data/"+name, false)
	Expect(err).To(BeNil())
	return dbn.NewDbnScanner(reader), closer
}

// firstRawRecord returns a copy of the first record of a fixture.
func firstRawRecord(name string) []byte {
	scanner, closer := openRawFixture(name)
	defer closer.Close()
	Expect(scanner.Next()).To(BeTrue())
	return append([]byte(nil), scanner.GetLastRecord()[:scanner.GetLastSize()]...)
}

var _ = Describe("raw records", func() {
	const dayNs = int64(86_400e9)

	It("RecordIndexTs uses ts_recv for mbp-1", func() {
		raw := firstRawRecord("test_data.mbp-1.v3.dbn.zst")
		Expect(dbn.RecordIndexTs(raw)).To(Equal(uint64(1609160400006136329)))
	})

	It("RecordIndexTs uses ts_event for ohlcv", func() {
		raw := firstRawRecord("test_data.ohlcv-1s.v3.dbn.zst")
		var msg dbn.OhlcvMsg
		Expect(msg.Fill_Raw(raw)).To(Succeed())
		Expect(dbn.RecordIndexTs(raw)).To(Equal(msg.Header.TsEvent))
	})

	It("ShiftRecordTimestamps shifts event and recv", func() {
		raw := firstRawRecord("test_data.mbp-1.v3.dbn.zst")
		dbn.ShiftRecordTimestamps(raw, dayNs)
		var msg dbn.Mbp1Msg
		Expect(msg.Fill_Raw(raw)).To(Succeed())
		Expect(msg.Header.TsEvent).To(Equal(uint64(1609160400006001487 + 86_400e9)))
		Expect(msg.TsRecv).To(Equal(uint64(1609160400006136329 + 86_400e9)))
		Expect(msg.TsInDelta).To(Equal(int32(17214)))
	})

	// A scanner's record buffer can be longer than the record in it. The bytes
	// past the record's declared length belong to something else.
	Describe("with a buffer longer than the record", func() {
		// shortRecord returns a header-only trade record (16 bytes, so it has
		// no ts_recv) at the front of a 48-byte buffer whose tail holds
		// another value where a full record's ts_recv would be.
		shortRecord := func() []byte {
			buf := make([]byte, 48)
			buf[0] = uint8(dbn.RHeader_Size / 4)
			buf[1] = uint8(dbn.RType_Mbp0)
			binary.LittleEndian.PutUint64(buf[8:], 1000)  // ts_event
			binary.LittleEndian.PutUint64(buf[32:], 9999) // not part of the record
			return buf
		}

		It("RecordIndexTs reads only the record", func() {
			Expect(dbn.RecordIndexTs(shortRecord())).To(Equal(uint64(1000)))
		})

		It("ShiftRecordTimestamps changes only the record", func() {
			buf := shortRecord()
			dbn.ShiftRecordTimestamps(buf, 5)
			Expect(binary.LittleEndian.Uint64(buf[8:])).To(Equal(uint64(1005)))
			Expect(binary.LittleEndian.Uint64(buf[32:])).To(Equal(uint64(9999)))
		})
	})

	It("ShiftRecordTimestamps leaves UNDEF and zero untouched", func() {
		stat := dbn.NewStatMsgV3()
		stat.Header.TsEvent = 1000
		stat.TsRecv = 2000
		stat.TsRef = dbn.UNDEF_TIMESTAMP
		raw, err := dbn.AppendRecord(nil, &stat)
		Expect(err).To(BeNil())
		Expect(raw).To(HaveLen(dbn.StatMsgV3_Size))
		dbn.ShiftRecordTimestamps(raw, dayNs)
		var gotStat dbn.StatMsgV3
		Expect(gotStat.Fill_Raw(raw)).To(Succeed())
		Expect(gotStat.TsRef).To(Equal(dbn.UNDEF_TIMESTAMP))
		Expect(gotStat.Header.TsEvent).To(Equal(uint64(1000 + dayNs)))
		Expect(gotStat.TsRecv).To(Equal(uint64(2000 + dayNs)))

		stat.TsRef = 0
		raw, err = dbn.AppendRecord(nil, &stat)
		Expect(err).To(BeNil())
		dbn.ShiftRecordTimestamps(raw, dayNs)
		Expect(gotStat.Fill_Raw(raw)).To(Succeed())
		Expect(gotStat.TsRef).To(Equal(uint64(0)))

		stat.TsRef = 3000
		raw, err = dbn.AppendRecord(nil, &stat)
		Expect(err).To(BeNil())
		dbn.ShiftRecordTimestamps(raw, dayNs)
		Expect(gotStat.Fill_Raw(raw)).To(Succeed())
		Expect(gotStat.TsRef).To(Equal(uint64(3000 + dayNs)))

		def := dbn.NewInstrumentDefMsgV3()
		def.Header.TsEvent = 1000
		def.TsRecv = 2000
		def.Expiration = 1234567890
		def.Activation = 987654321
		raw, err = dbn.AppendRecord(nil, &def)
		Expect(err).To(BeNil())
		Expect(raw).To(HaveLen(dbn.InstrumentDefMsgV3_Size))
		dbn.ShiftRecordTimestamps(raw, dayNs)
		var gotDef dbn.InstrumentDefMsgV3
		Expect(gotDef.Fill_Raw(raw)).To(Succeed())
		Expect(gotDef.Expiration).To(Equal(uint64(1234567890)))
		Expect(gotDef.Activation).To(Equal(uint64(987654321)))
		Expect(gotDef.TsRecv).To(Equal(uint64(2000 + dayNs)))
		Expect(gotDef.Header.TsEvent).To(Equal(uint64(1000 + dayNs)))
	})

	It("ShiftRecordTimestamps shifts symbol mapping start and end", func() {
		msg := dbn.NewSymbolMappingMsgV2()
		msg.Header.TsEvent = 500
		msg.StartTs = 1000
		msg.EndTs = dbn.UNDEF_TIMESTAMP
		raw, err := dbn.AppendRecord(nil, &msg)
		Expect(err).To(BeNil())
		dbn.ShiftRecordTimestamps(raw, dayNs)
		var got dbn.SymbolMappingMsgV2
		Expect(got.Fill_Raw(raw)).To(Succeed())
		Expect(got.Header.TsEvent).To(Equal(uint64(500 + dayNs)))
		Expect(got.StartTs).To(Equal(uint64(1000 + dayNs)))
		Expect(got.EndTs).To(Equal(dbn.UNDEF_TIMESTAMP))
	})

	It("ShiftRecordTimestamps shifts imbalance recv and auction time", func() {
		raw := firstRawRecord("test_data.imbalance.v3.dbn.zst")
		var before, after dbn.ImbalanceMsg
		Expect(before.Fill_Raw(raw)).To(Succeed())
		dbn.ShiftRecordTimestamps(raw, dayNs)
		Expect(after.Fill_Raw(raw)).To(Succeed())
		Expect(after.TsRecv).To(Equal(before.TsRecv + uint64(dayNs)))
		Expect(after.Header.TsEvent).To(Equal(before.Header.TsEvent + uint64(dayNs)))
		if before.AuctionTime == 0 || before.AuctionTime == dbn.UNDEF_TIMESTAMP {
			Expect(after.AuctionTime).To(Equal(before.AuctionTime))
		} else {
			Expect(after.AuctionTime).To(Equal(before.AuctionTime + uint64(dayNs)))
		}
	})

	It("LastRecordV3 passes market data through", func() {
		v1, v1Closer := openRawFixture("test_data.mbp-1.v1.dbn.zst")
		defer v1Closer.Close()
		v3, v3Closer := openRawFixture("test_data.mbp-1.v3.dbn.zst")
		defer v3Closer.Close()
		count := 0
		for v1.Next() {
			Expect(v3.Next()).To(BeTrue())
			out1, err := v1.LastRecordV3(nil)
			Expect(err).To(BeNil())
			out3, err := v3.LastRecordV3(nil)
			Expect(err).To(BeNil())
			Expect(out1).To(Equal(out3))
			count++
		}
		Expect(count).To(BeNumerically(">", 0))
		Expect(v3.Next()).To(BeFalse())
	})

	It("LastRecordV3 appends to dst", func() {
		scanner, closer := openRawFixture("test_data.mbp-1.v3.dbn.zst")
		defer closer.Close()
		Expect(scanner.Next()).To(BeTrue())
		out, err := scanner.LastRecordV3([]byte{0xAA})
		Expect(err).To(BeNil())
		Expect(out[0]).To(Equal(byte(0xAA)))
		Expect(out[1:]).To(Equal(scanner.GetLastRecord()[:scanner.GetLastSize()]))
	})

	It("LastRecordV3 upgrades statistics", func() {
		scanner, closer := openRawFixture("test_data.statistics.v1.dbn.zst")
		defer closer.Close()
		count := 0
		for scanner.Next() {
			out, err := scanner.LastRecordV3(nil)
			Expect(err).To(BeNil())
			Expect(out).To(HaveLen(dbn.StatMsgV3_Size))
			Expect(out[0]).To(Equal(byte(dbn.StatMsgV3_Size / 4)))

			var got dbn.StatMsgV3
			Expect(got.Fill_Raw(out)).To(Succeed())
			want, err := scanner.DecodeStatMsg()
			Expect(err).To(BeNil())
			want.Header.Length = dbn.StatMsgV3_Size / 4
			Expect(got).To(Equal(*want))
			count++
		}
		Expect(count).To(BeNumerically(">", 0))
	})

	It("LastRecordV3 upgrades v2 definitions", func() {
		scanner, closer := openRawFixture("test_data.definition.v2.dbn.zst")
		defer closer.Close()
		Expect(scanner.Next()).To(BeTrue())
		out, err := scanner.LastRecordV3(nil)
		Expect(err).To(BeNil())
		Expect(out).To(HaveLen(dbn.InstrumentDefMsgV3_Size))
		var got dbn.InstrumentDefMsgV3
		Expect(got.Fill_Raw(out)).To(Succeed())
		want, err := scanner.DecodeInstrumentDefMsg()
		Expect(err).To(BeNil())
		want.Header.Length = dbn.InstrumentDefMsgV3_Size / 4
		Expect(got).To(Equal(*want))
	})

	It("LastRecordV3 upgrades v1 definitions", func() {
		scanner, closer := openRawFixture("test_data.definition.v1.dbn.zst")
		defer closer.Close()
		count := 0
		for scanner.Next() {
			out, err := scanner.LastRecordV3(nil)
			Expect(err).To(BeNil())
			Expect(out).To(HaveLen(dbn.InstrumentDefMsgV3_Size))
			Expect(out[0]).To(Equal(byte(dbn.InstrumentDefMsgV3_Size / 4)))
			var got dbn.InstrumentDefMsgV3
			Expect(got.Fill_Raw(out)).To(Succeed())
			Expect(dbn.TrimNullBytes(got.RawSymbol[:])).To(Equal("MSFT"))
			Expect(got.InstrumentClass).To(Equal(uint8('K')))
			count++
		}
		Expect(count).To(Equal(2))
	})

	It("LastRecordV3 upgrades v1 symbol mapping, error and system records", func() {
		var buf bytes.Buffer
		meta := dbn.Metadata{VersionNum: dbn.HeaderVersion1, Dataset: "TEST.DATA", Schema: dbn.Schema_Mixed,
			StypeIn: dbn.SType_RawSymbol, StypeOut: dbn.SType_InstrumentId}
		Expect(meta.Write(&buf)).To(Succeed())

		mapping := make([]byte, dbn.SymbolMappingMsgV1_Size)
		mapping[0] = dbn.SymbolMappingMsgV1_Size / 4
		mapping[1] = byte(dbn.RType_SymbolMapping)
		binary.LittleEndian.PutUint32(mapping[4:8], 42)
		binary.LittleEndian.PutUint64(mapping[8:16], 1000)
		copy(mapping[16:], "ESH1")
		copy(mapping[16+dbn.MetadataV1_SymbolCstrLen:], "42")
		tsOff := 16 + 2*dbn.MetadataV1_SymbolCstrLen + 4
		binary.LittleEndian.PutUint64(mapping[tsOff:], 2000)
		binary.LittleEndian.PutUint64(mapping[tsOff+8:], 3000)
		buf.Write(mapping)

		for _, rtype := range []dbn.RType{dbn.RType_Error, dbn.RType_System} {
			control := make([]byte, 80) // v1 control records: header + 64-byte text
			control[0] = 80 / 4
			control[1] = byte(rtype)
			binary.LittleEndian.PutUint64(control[8:16], 4000)
			copy(control[16:], "hello")
			buf.Write(control)
		}

		scanner := dbn.NewDbnScanner(bytes.NewReader(buf.Bytes()))

		Expect(scanner.Next()).To(BeTrue())
		out, err := scanner.LastRecordV3(nil)
		Expect(err).To(BeNil())
		Expect(out).To(HaveLen(dbn.SymbolMappingMsgV2_Size))
		var gotMapping dbn.SymbolMappingMsgV2
		Expect(gotMapping.Fill_Raw(out)).To(Succeed())
		Expect(gotMapping.Header.InstrumentID).To(Equal(uint32(42)))
		Expect(gotMapping.StypeInSymbol).To(Equal("ESH1"))
		Expect(gotMapping.StypeOutSymbol).To(Equal("42"))
		Expect(gotMapping.StartTs).To(Equal(uint64(2000)))
		Expect(gotMapping.EndTs).To(Equal(uint64(3000)))

		Expect(scanner.Next()).To(BeTrue())
		out, err = scanner.LastRecordV3(nil)
		Expect(err).To(BeNil())
		Expect(out).To(HaveLen(dbn.ErrorMsgV2_Size))
		var gotError dbn.ErrorMsgV2
		Expect(gotError.Fill_Raw(out)).To(Succeed())
		Expect(gotError.Header.Length).To(Equal(uint8(dbn.ErrorMsgV2_Size / 4)))
		Expect(gotError.Header.TsEvent).To(Equal(uint64(4000)))
		Expect(dbn.TrimNullBytes(gotError.Error[:])).To(Equal("hello"))

		Expect(scanner.Next()).To(BeTrue())
		out, err = scanner.LastRecordV3(nil)
		Expect(err).To(BeNil())
		Expect(out).To(HaveLen(dbn.SystemMsg_Size))
		var gotSystem dbn.SystemMsg
		Expect(gotSystem.Fill_Raw(out)).To(Succeed())
		Expect(gotSystem.Header.Length).To(Equal(uint8(dbn.SystemMsg_Size / 4)))
		Expect(dbn.TrimNullBytes(gotSystem.Message[:])).To(Equal("hello"))

		Expect(scanner.Next()).To(BeFalse())
	})

	It("LastRecordV3 returns ErrNoRecord before Next", func() {
		scanner, closer := openRawFixture("test_data.mbp-1.v3.dbn.zst")
		defer closer.Close()
		_, err := scanner.LastRecordV3(nil)
		Expect(errors.Is(err, dbn.ErrNoRecord)).To(BeTrue())
	})

	It("LastRecordV3 strips ts_out when metadata has TsOut=1", func() {
		var buf bytes.Buffer
		meta := dbn.Metadata{
			VersionNum:    dbn.HeaderVersion3,
			Dataset:       "GLBX.MDP3",
			Schema:        dbn.Schema_Mixed,
			StypeIn:       dbn.SType_RawSymbol,
			StypeOut:      dbn.SType_InstrumentId,
			TsOut:         1,
			SymbolCstrLen: dbn.MetadataV2_SymbolCstrLen,
		}
		Expect(meta.Write(&buf)).To(Succeed())

		trade := dbn.NewMbp0Msg()
		trade.Header.InstrumentID = 5482
		trade.Header.TsEvent = 1000
		trade.TsRecv = 2000
		trade.Price = 3700_000000000
		trade.Size = 5
		var rawTrade bytes.Buffer
		Expect(binary.Write(&rawTrade, binary.LittleEndian, &trade)).To(Succeed())
		withTsOut := append([]byte(nil), rawTrade.Bytes()...)
		withTsOut[0] += 2
		withTsOut = binary.LittleEndian.AppendUint64(withTsOut, 9999)
		buf.Write(withTsOut)

		scanner := dbn.NewDbnScanner(bytes.NewReader(buf.Bytes()))
		Expect(scanner.Next()).To(BeTrue())
		out, err := scanner.LastRecordV3(nil)
		Expect(err).To(BeNil())
		Expect(out).To(HaveLen(dbn.Mbp0Msg_Size))
		Expect(out[0]).To(Equal(byte(dbn.Mbp0Msg_Size / 4)))
		Expect(out).To(Equal(rawTrade.Bytes()))
	})

	It("SymbolMappingMsgV2 AppendRaw round-trips", func() {
		msg := dbn.NewSymbolMappingMsgV2()
		msg.Header.InstrumentID = 42
		msg.Header.TsEvent = 1609160400000000000
		msg.StypeIn = dbn.SType_RawSymbol
		msg.StypeInSymbol = "ESH1"
		msg.StypeOut = dbn.SType_InstrumentId
		msg.StypeOutSymbol = "42"
		msg.StartTs = 1609113600000000000
		msg.EndTs = 1609200000000000000
		raw := msg.AppendRaw(nil)
		Expect(raw).To(HaveLen(dbn.SymbolMappingMsgV2_Size))
		Expect(raw[16]).To(Equal(byte(dbn.SType_RawSymbol)))
		Expect(string(raw[17:21])).To(Equal("ESH1"))
		Expect(raw[88]).To(Equal(byte(dbn.SType_InstrumentId)))
		Expect(binary.LittleEndian.Uint64(raw[160:])).To(Equal(msg.StartTs))
		Expect(binary.LittleEndian.Uint64(raw[168:])).To(Equal(msg.EndTs))

		var got dbn.SymbolMappingMsgV2
		Expect(got.Fill_Raw(raw)).To(Succeed())
		Expect(got).To(Equal(msg))
		Expect(got.StypeInSymbol).To(Equal("ESH1"))

		viaRecord, err := dbn.AppendRecord(nil, &msg)
		Expect(err).To(BeNil())
		Expect(viaRecord).To(Equal(raw))
	})

	It("AppendRecord rejects unsupported types", func() {
		_, err := dbn.AppendRecord(nil, "nope")
		Expect(err).To(HaveOccurred())
	})
})
